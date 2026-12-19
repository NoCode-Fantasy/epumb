// unpack.go: Converts an EPUB archive into book.md + images/ (+ optional removed.md and fonts/).
package unpack

import (
	"bytes"
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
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
	book       *epub.Book
	opt        Options
	sheets     map[string]*Sheet // per-spine-file CSS rules
	outDir     string
	images     map[string]string // archive zip path -> images/name
	usedNames  map[string]bool
	unknown    map[string]*classStat
	warn       []string
	noteRefs   map[*html.Node]string // <a> element -> footnote ID
	noteBodies map[*html.Node]bool   // target footnote blocks (skipped in main body flow)
	noteList   []footnoteItem
}

func (u *unpacker) sheetFor(filePath string) *Sheet {
	if s := u.sheets[filePath]; s != nil {
		return s
	}
	return NewSheet()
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
		sheets:     map[string]*Sheet{},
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
		coverName = u.registerArchiveImage(book.Cover)
	}

	mainBlocks, removedBlocks, removedNames := u.extractSections(docs, &coverName)

	PromoteBackMatter(mainBlocks, book.MetaValue("language"))
	if book.MetaValue("title") == "" {
		// Fall back to filename because pack requires a non-empty title.
		book.Meta["title"] = []string{strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath))}
	}

	mdText, referencedImgs := u.renderBookMarkdown(mainBlocks, coverName)
	var removedBuf strings.Builder
	markdown.WriteBlocks(&removedBuf, imagesAsText(removedBlocks))

	imageCount, fontCount, err := u.writeOutput(mdPath, mdText, removedBuf.String(), referencedImgs)
	if err != nil {
		return nil, err
	}

	return u.buildReport(mdPath, mainBlocks, imageCount, fontCount, removedNames), nil
}

// loadDocuments parses spine XHTML documents, detects footnotes, and builds a scoped CSS
// stylesheet per spine file from its linked stylesheets and inline <style> blocks.
func (u *unpacker) loadDocuments() (map[string]*html.Node, error) {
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
		doc, err := epub.ParseXHTML(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filePath, err)
		}
		docs[filePath] = doc
	}

	u.findNotes(docs)

	// Check whether any spine document explicitly links stylesheets via <link rel="stylesheet">.
	// If none do (e.g. minimal EPUBs), fall back to loading all manifest CSS files per document.
	anyLinkedCSS := false
	for _, filePath := range u.book.Spine {
		if doc := docs[filePath]; doc != nil && docHasStylesheetLink(doc) {
			anyLinkedCSS = true
			break
		}
	}

	cssCache := map[string]string{}
	readCSS := func(cssPath string) string {
		if cached, ok := cssCache[cssPath]; ok {
			return cached
		}
		data, err := u.book.Read(cssPath)
		if err != nil {
			cssCache[cssPath] = ""
			return ""
		}
		cssCache[cssPath] = string(data)
		return cssCache[cssPath]
	}

	for _, filePath := range u.book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}
		sheet := NewSheet()
		if !anyLinkedCSS {
			for _, cssPath := range u.book.CSS {
				if css := readCSS(cssPath); css != "" {
					sheet.Add(css)
				}
			}
		}
		each(doc, func(node *html.Node) {
			if node.Type != html.ElementNode {
				return
			}
			switch node.Data {
			case "link":
				if isStylesheetLink(node) {
					if href := strings.TrimSpace(attr(node, "href")); href != "" {
						cssPath, _ := epub.Resolve(filePath, href)
						if css := readCSS(cssPath); css != "" {
							sheet.Add(css)
						}
					}
				}
			case "style":
				if css := rawText(node); css != "" {
					sheet.Add(css)
				}
			}
		})
		u.sheets[filePath] = sheet
	}

	return docs, nil
}

func isStylesheetLink(node *html.Node) bool {
	if node.Type != html.ElementNode || node.Data != "link" {
		return false
	}
	if slices.Contains(strings.Fields(strings.ToLower(attr(node, "rel"))), "stylesheet") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(attr(node, "type")), "text/css")
}

func docHasStylesheetLink(doc *html.Node) bool {
	found := false
	each(doc, func(node *html.Node) {
		if !found && isStylesheetLink(node) {
			found = true
		}
	})
	return found
}

func rawText(node *html.Node) string {
	var b strings.Builder
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

func isLikelyCoverPage(filePath, imgSrc string) bool {
	for _, s := range []string{strings.ToLower(path.Base(filePath)), strings.ToLower(path.Base(imgSrc))} {
		if strings.Contains(s, "cover") || strings.Contains(s, "kapak") || strings.Contains(s, "titlepage") {
			return true
		}
	}
	return false
}

// extractSections converts each spine document's <body> into main content or removed.md boilerplate.
func (u *unpacker) extractSections(docs map[string]*html.Node, coverName *string) (mainBlocks, removedBlocks []markdown.Block, removedNames []string) {
	prevWasShort := false
	firstContentSeen := false

	for _, filePath := range u.book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}
		bodyNode := findElement(doc, "body")
		if bodyNode == nil {
			continue
		}

		w := &walker{unpacker: u, file: filePath, sheet: u.sheetFor(filePath)}
		w.Block(bodyNode, walkContext{style: Style{Size: 1}})

		// Promote a non-manifest opening cover page (e.g. cover.xhtml or Calibre titlepage.xhtml with 1 image).
		if !firstContentSeen && *coverName == "" && len(w.blocks) == 1 && w.blocks[0].Kind == markdown.KindImage &&
			isLikelyCoverPage(filePath, w.blocks[0].Src) {
			*coverName = w.blocks[0].Src
			firstContentSeen = true
			continue
		}
		firstContentSeen = firstContentSeen || len(w.blocks) > 0

		// Strip duplicate cover image blocks from the text flow.
		blocks := slices.DeleteFunc(w.blocks, func(b markdown.Block) bool {
			return *coverName != "" && b.Kind == markdown.KindImage && b.Src == *coverName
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

// imagesAsText replaces images with "[image]" placeholders. Images that only appear on removed
// pages are not extracted, so removed.md must not link to files that do not exist.
func imagesAsText(blocks []markdown.Block) []markdown.Block {
	placeholder := func(runs []markdown.Run) {
		for i, r := range runs {
			if r.Img != "" {
				runs[i] = markdown.Run{Text: "[image]"}
			}
		}
	}
	out := slices.Clone(blocks)
	for i, b := range out {
		if b.Kind == markdown.KindImage {
			out[i] = markdown.Block{Kind: markdown.KindParagraph, Wrap: b.Wrap, Runs: []markdown.Run{{Text: "[image]"}}}
			continue
		}
		b.Runs = slices.Clone(b.Runs)
		placeholder(b.Runs)
		for r, row := range b.Rows {
			for c, cell := range row {
				cell = slices.Clone(cell)
				placeholder(cell)
				b.Rows[r][c] = cell
			}
		}
		out[i] = b
	}
	return out
}

func collectRunsImages(runs []markdown.Run, dst map[string]bool) {
	for _, r := range runs {
		if r.Img != "" {
			dst[r.Img] = true
		}
	}
}

func collectBlockImages(blocks []markdown.Block, dst map[string]bool) {
	for _, b := range blocks {
		if b.Kind == markdown.KindImage && b.Src != "" {
			dst[b.Src] = true
		}
		collectRunsImages(b.Runs, dst)
		for _, row := range b.Rows {
			for _, cell := range row {
				collectRunsImages(cell, dst)
			}
		}
	}
}

func (u *unpacker) renderBookMarkdown(mainBlocks []markdown.Block, coverName string) (string, map[string]bool) {
	referenced := map[string]bool{}
	if coverName != "" {
		referenced[coverName] = true
	}
	collectBlockImages(mainBlocks, referenced)

	var out strings.Builder
	meta := markdown.Meta(u.book.Meta).Clone()
	if coverName != "" {
		meta.Set("cover", coverName)
	}
	markdown.WriteFrontmatter(&out, meta)
	markdown.WriteBlocks(&out, mainBlocks)

	for _, note := range u.noteList {
		text, noteImgs := u.noteText(note.file, note.node)
		for _, img := range noteImgs {
			referenced[img] = true
		}
		fmt.Fprintf(&out, "[^%s]: %s\n\n", note.id, text)
	}
	return out.String(), referenced
}

// registerArchiveImage assigns a unique output name under images/ for a resolved archive path.
func (u *unpacker) registerArchiveImage(archivePath string) string {
	if existing, ok := u.images[archivePath]; ok {
		return existing
	}
	if _, ok := u.book.Files[archivePath]; !ok {
		u.warn = append(u.warn, "image not found: "+archivePath)
		return ""
	}

	ext := strings.ToLower(path.Ext(archivePath))
	stem := strings.TrimSuffix(path.Base(archivePath), path.Ext(archivePath))
	if archivePath == u.book.Cover {
		stem = "cover"
	}

	outName := "images/" + epub.UniqueName(u.usedNames, stem, ext)
	u.images[archivePath] = outName
	return outName
}

// registerImage resolves an image src relative to baseFile and registers it under images/.
func (u *unpacker) registerImage(baseFile, src string) string {
	if src == "" || strings.HasPrefix(src, "data:") || strings.Contains(src, "://") {
		return ""
	}
	archivePath, _ := epub.Resolve(baseFile, src)
	return u.registerArchiveImage(archivePath)
}

// isSmallImage returns true when an image's height is 80px or less (likely a small ornament).
func (u *unpacker) isSmallImage(baseFile, src string) bool {
	archivePath, _ := epub.Resolve(baseFile, src)
	data, err := u.book.Read(archivePath)
	if err != nil {
		return false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && config.Height <= 80
}

func (u *unpacker) writeOutput(mdPath, mdText, removedText string, referencedImgs map[string]bool) (imageCount, fontCount int, err error) {
	if err := os.MkdirAll(u.outDir, 0o755); err != nil {
		return 0, 0, err
	}

	imageCount, err = u.writeReferencedImages(referencedImgs)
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

// writeReferencedImages writes every registered image present in referenced, creating images/ lazily.
func (u *unpacker) writeReferencedImages(referenced map[string]bool) (int, error) {
	writtenCount := 0
	imagesDir := filepath.Join(u.outDir, "images")

	for archivePath, outName := range u.images {
		if !referenced[outName] {
			continue
		}
		data, err := u.book.Read(archivePath)
		if err != nil {
			return writtenCount, err
		}
		if writtenCount == 0 {
			if err := os.MkdirAll(imagesDir, 0o755); err != nil {
				return writtenCount, err
			}
		}
		if err := os.WriteFile(filepath.Join(u.outDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}
	return writtenCount, nil
}

// writeFonts extracts un-obfuscated embedded fonts into the fonts/ output directory.
// Obfuscated fonts cannot be reused cleanly without the original book's key, so they are skipped.
func (u *unpacker) writeFonts() (int, error) {
	writtenCount := 0
	seenLower := map[string]bool{}
	fontsDir := filepath.Join(u.outDir, "fonts")

	for _, fontPath := range u.book.Fonts {
		if u.book.Scrambled[fontPath] {
			u.warn = append(u.warn, "skipped obfuscated font: "+path.Base(fontPath))
			continue
		}

		data, err := u.book.Read(fontPath)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}

		ext := path.Ext(fontPath)
		stem := strings.TrimSuffix(path.Base(fontPath), ext)
		outName := epub.UniqueName(seenLower, stem, ext)

		if writtenCount == 0 {
			if err := os.MkdirAll(fontsDir, 0o755); err != nil {
				return writtenCount, err
			}
		}
		if err := os.WriteFile(filepath.Join(fontsDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}

	return writtenCount, nil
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
