// unpack.go: Converts an EPUB archive into book.md + images/ (+ optional removed.md and fonts/).
package unpack

import (
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Options configures EPUB unpacking behavior.
type Options struct {
	Map     map[string]string
	KeepAll bool
	NoSmall bool
	Fonts   bool
}

// ValidActions lists all valid action names accepted by -map class=action.
var ValidActions = map[string]bool{
	"break": true, "quote": true, "epigraph": true, "center": true, "right": true,
	"plain": true, "h1": true, "h2": true, "h3": true, "drop": true,
}

// UnknownClass records a CSS class used in the book without a stylesheet definition.
type UnknownClass struct {
	Name   string
	Count  int
	Sample string
}

// Report summarizes the outcome of an Unpack run.
type Report struct {
	MarkdownPath   string
	Parts          int
	Chapters       int
	SceneBreaks    int
	Footnotes      int
	Images         int
	Fonts          int
	RemovedPages   []string
	UnknownClasses []UnknownClass
	Warnings       []string
}

// WriteSummary formats a human-readable unpack summary to w.
func (r *Report) WriteSummary(w io.Writer) {
	fmt.Fprintf(w, "%s: %d parts (#), %d chapters (##), %d scene breaks, %d footnotes, %d images, %d fonts\n",
		r.MarkdownPath, r.Parts, r.Chapters, r.SceneBreaks, r.Footnotes, r.Images, r.Fonts)

	if len(r.RemovedPages) > 0 {
		fmt.Fprintf(w, "pages moved to removed.md: %s\n", strings.Join(r.RemovedPages, ", "))
	}

	if len(r.UnknownClasses) > 0 {
		fmt.Fprintln(w, "CSS classes with no stylesheet definition (use -map if they carry meaning):")
		for _, cls := range r.UnknownClasses {
			fmt.Fprintf(w, "  %-22s %4d×  %q\n", cls.Name, cls.Count, cls.Sample)
		}
	}

	for _, msg := range r.Warnings {
		fmt.Fprintln(w, "warning:", msg)
	}
}

type classStat struct {
	count  int
	sample string
}

type footnoteItem struct {
	file string
	node *html.Node
	id   string
}

type unpacker struct {
	book        *epub.Book
	opt         Options
	sheet       *Sheet
	outDir      string
	images      map[string]string // archive zip path -> images/name
	usedNames   map[string]bool
	unknown     map[string]*classStat
	warn        []string
	noteRefs    map[*html.Node]string // <a> element -> footnote ID
	noteBodies  map[*html.Node]bool   // target footnote blocks (skipped in main body flow)
	noteList    []footnoteItem
	currentFile string
}

// Unpack extracts an EPUB file into a clean Markdown folder structure.
func Unpack(inputPath, outputDir string, opt Options) (*Report, error) {
	book, err := epub.OpenBook(inputPath)
	if err != nil {
		return nil, err
	}
	defer book.Close()

	// Refuse to overwrite an existing book.md so manual edits are never lost.
	mdPath := filepath.Join(outputDir, "book.md")
	if _, err := os.Stat(mdPath); err == nil {
		return nil, fmt.Errorf("%s already exists; stopping to avoid overwriting manual edits", mdPath)
	}

	u := &unpacker{
		book:       book,
		opt:        opt,
		outDir:     outputDir,
		sheet:      NewSheet(),
		images:     map[string]string{},
		usedNames:  map[string]bool{},
		unknown:    map[string]*classStat{},
		noteRefs:   map[*html.Node]string{},
		noteBodies: map[*html.Node]bool{},
	}

	docs, err := u.loadDocuments()
	if err != nil {
		return nil, err
	}

	coverName := ""
	if book.Cover != "" {
		u.currentFile = book.Cover
		coverName = u.registerImage(path.Base(book.Cover))
	}

	mainBlocks, removedBlocks, removedNames := u.extractSections(docs, coverName)

	PromoteBackMatter(mainBlocks, book.Meta["language"])
	if book.Meta["title"] == "" {
		// Fall back to filename because pack requires a non-empty title.
		book.Meta["title"] = strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath))
	}

	mdText := u.renderBookMarkdown(mainBlocks, coverName)
	var removedBuf strings.Builder
	markdown.WriteBlocks(&removedBuf, removedBlocks)

	imageCount, fontCount, err := u.writeOutput(mdPath, mdText, removedBuf.String())
	if err != nil {
		return nil, err
	}

	return u.buildReport(mdPath, mainBlocks, imageCount, fontCount, removedNames), nil
}

// loadDocuments loads external CSS, parses spine XHTML documents, detects footnotes,
// and ingests inline <style> blocks.
func (u *unpacker) loadDocuments() (map[string]*html.Node, error) {
	for _, cssPath := range u.book.CSS {
		if data, err := u.book.Read(cssPath); err == nil {
			u.sheet.Add(string(data))
		}
	}

	docs := make(map[string]*html.Node, len(u.book.Spine))
	for _, filePath := range u.book.Spine {
		data, err := u.book.Read(filePath)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}
		if !utf8.Valid(data) {
			u.warn = append(u.warn, "file is not valid UTF-8, characters may be corrupted: "+filePath)
		}
		doc, err := parseXHTML(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filePath, err)
		}
		docs[filePath] = doc
	}

	u.findNotes(docs)

	for _, filePath := range u.book.Spine {
		if doc := docs[filePath]; doc != nil {
			each(doc, func(node *html.Node) {
				if node.Type == html.ElementNode && node.Data == "style" && node.FirstChild != nil {
					u.sheet.Add(node.FirstChild.Data)
				}
			})
		}
	}

	return docs, nil
}

// extractSections converts each spine document's <body> into main content or removed.md boilerplate.
func (u *unpacker) extractSections(docs map[string]*html.Node, coverName string) (mainBlocks, removedBlocks []markdown.Block, removedNames []string) {
	prevWasShort := false

	for _, filePath := range u.book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}

		bodyNode := findElement(doc, "body")
		if bodyNode == nil {
			continue
		}

		u.currentFile = filePath
		walker := &walker{unpacker: u}
		walker.Block(bodyNode, walkContext{style: Style{Size: 1}})

		// Strip duplicate cover image blocks from the text flow.
		blocks := slices.DeleteFunc(walker.blocks, func(b markdown.Block) bool {
			return b.Kind == markdown.KindImage && b.Src == coverName
		})
		blocks = dropEdgeBreaks(blocks)
		if len(blocks) == 0 {
			continue
		}

		tocLabel := u.book.TOC[filePath]
		blocks = u.sectionHeading(blocks, tocLabel)

		if reason := u.nonBookReason(filePath, tocLabel, blocks); reason != "" && !u.opt.KeepAll {
			removedBlocks = append(removedBlocks, blocks...)
			removedBlocks = append(removedBlocks, markdown.Block{Kind: markdown.KindPage})
			removedNames = append(removedNames, fmt.Sprintf("%s (%s)", path.Base(filePath), reason))
			continue
		}

		// Preserve explicit page breaks around short headingless sections.
		isShort := textRuneCount(blocks) < 600
		if blocks[0].Kind != markdown.KindHeading && len(mainBlocks) > 0 && (isShort || prevWasShort) {
			mainBlocks = append(mainBlocks, markdown.Block{Kind: markdown.KindPage})
		}
		prevWasShort = isShort
		mainBlocks = append(mainBlocks, dropEdgeBreaks(blocks)...)
	}

	return mainBlocks, removedBlocks, removedNames
}

func (u *unpacker) renderBookMarkdown(mainBlocks []markdown.Block, coverName string) string {
	var out strings.Builder
	out.WriteString("---\n")

	for _, key := range markdown.MetaKeys {
		if val := u.book.Meta[key]; val != "" {
			fmt.Fprintf(&out, "%s: %s\n", key, markdown.Quote(val))
		}
	}
	if coverName != "" {
		fmt.Fprintf(&out, "cover: %s\n", coverName)
	}
	out.WriteString("---\n\n")

	markdown.WriteBlocks(&out, mainBlocks)

	for _, note := range u.noteList {
		fmt.Fprintf(&out, "[^%s]: %s\n\n", note.id, u.noteText(note.file, note.node))
	}
	return out.String()
}

func (u *unpacker) writeOutput(mdPath, mdText, removedText string) (imageCount, fontCount int, err error) {
	if err := os.MkdirAll(filepath.Join(u.outDir, "images"), 0o755); err != nil {
		return 0, 0, err
	}

	imageCount, err = u.writeReferencedImages(mdText)
	if err != nil {
		return 0, 0, err
	}

	if u.opt.Fonts {
		fontCount, err = u.writeFonts()
		if err != nil {
			return imageCount, 0, err
		}
	}

	if removedText != "" {
		if err := os.WriteFile(filepath.Join(u.outDir, "removed.md"), []byte(removedText), 0o644); err != nil {
			return imageCount, fontCount, err
		}
	}

	// Write book.md last via temp+rename so its presence signals a completed unpack.
	tmpPath := mdPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(mdText), 0o644); err != nil {
		return imageCount, fontCount, err
	}
	if err := os.Rename(tmpPath, mdPath); err != nil {
		return imageCount, fontCount, err
	}

	return imageCount, fontCount, nil
}

func (u *unpacker) buildReport(mdPath string, mainBlocks []markdown.Block, imageCount, fontCount int, removedNames []string) *Report {
	report := &Report{
		MarkdownPath: mdPath,
		Footnotes:    len(u.noteList),
		Images:       imageCount,
		Fonts:        fontCount,
		RemovedPages: removedNames,
		Warnings:     u.warn,
	}

	for _, block := range mainBlocks {
		switch {
		case block.Kind == markdown.KindHeading && block.Level == 1:
			report.Parts++
		case block.Kind == markdown.KindHeading && block.Level == 2:
			report.Chapters++
		case block.Kind == markdown.KindBreak:
			report.SceneBreaks++
		}
	}

	for cls, stat := range u.unknown {
		if stat.count > 1 && cls != "part" && cls != "chapter" {
			report.UnknownClasses = append(report.UnknownClasses, UnknownClass{
				Name:   cls,
				Count:  stat.count,
				Sample: stat.sample,
			})
		}
	}
	sort.Slice(report.UnknownClasses, func(i, j int) bool {
		return report.UnknownClasses[i].Name < report.UnknownClasses[j].Name
	})

	return report
}
