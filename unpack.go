// unpack.go: Converts an EPUB archive into book.md + images/ (+ optional removed.md and fonts/).
package main

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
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

var validActions = map[string]bool{
	"break": true, "quote": true, "epigraph": true, "center": true, "right": true,
	"plain": true, "h1": true, "h2": true, "h3": true, "drop": true,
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
	book        *Book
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

var (
	selfCloseRe = regexp.MustCompile(`<([A-Za-z][\w:-]*)((?:\s[^<>]*?)?)\s*/>`)
	voidTags    = map[string]bool{
		"br": true, "img": true, "hr": true, "meta": true,
		"link": true, "input": true, "col": true, "wbr": true,
	}
)

// parseXHTML parses XHTML using Go's lenient HTML5 parser.
// Self-closing non-void XHTML tags like <a id="x"/> are expanded first so HTML5
// does not treat subsequent elements as children of the anchor.
func parseXHTML(data []byte) (*html.Node, error) {
	expanded := selfCloseRe.ReplaceAllFunc(data, func(match []byte) []byte {
		groups := selfCloseRe.FindSubmatch(match)
		tagName := strings.ToLower(string(groups[1]))
		if voidTags[tagName] {
			return match
		}
		return []byte(fmt.Sprintf("<%s%s></%s>", groups[1], groups[2], groups[1]))
	})
	return html.Parse(bytes.NewReader(expanded))
}

func attr(node *html.Node, key string) string {
	for _, a := range node.Attr {
		fullKey := a.Key
		if a.Namespace != "" {
			fullKey = a.Namespace + ":" + fullKey
		}
		if fullKey == key {
			return a.Val
		}
	}
	return ""
}

func each(node *html.Node, fn func(*html.Node)) {
	fn(node)
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		each(child, fn)
	}
}

func textOf(node *html.Node) string {
	var builder strings.Builder
	each(node, func(x *html.Node) {
		if x.Type == html.TextNode {
			builder.WriteString(x.Data)
		}
	})
	return strings.Join(strings.Fields(builder.String()), " ")
}

var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "body": true,
	"center": true, "dd": true, "div": true, "dl": true, "dt": true, "figcaption": true,
	"figure": true, "footer": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true,
	"nav": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "ul": true,
}

func isBlock(node *html.Node) bool {
	if node.Type != html.ElementNode {
		return false
	}
	if blockTags[node.Data] {
		return true
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if isBlock(child) {
			return true
		}
	}
	return false
}

func quote(s string) string {
	if strings.ContainsAny(s, ":#\"\n") {
		return strconv.Quote(strings.ReplaceAll(s, "\n", " "))
	}
	return s
}

func unquote(s string) string {
	if strings.HasPrefix(s, `"`) {
		if unquoted, err := strconv.Unquote(s); err == nil {
			return unquoted
		}
	}
	return s
}

// Unpack extracts an EPUB file into a clean Markdown folder structure.
func Unpack(inputPath, outputDir string, opt Options) error {
	book, err := OpenBook(inputPath)
	if err != nil {
		return err
	}
	defer book.Close()

	//? Refuse to overwrite an existing book.md so manual edits are never lost
	mdPath := filepath.Join(outputDir, "book.md")
	if _, err := os.Stat(mdPath); err == nil {
		return fmt.Errorf("%s already exists; stopping to avoid overwriting manual edits", mdPath)
	}

	u := &unpacker{
		book:       book,
		opt:        opt,
		outDir:     outputDir,
		sheet:      &Sheet{rules: map[string]declarations{}, classes: map[string]bool{}},
		images:     map[string]string{},
		usedNames:  map[string]bool{},
		unknown:    map[string]*classStat{},
		noteRefs:   map[*html.Node]string{},
		noteBodies: map[*html.Node]bool{},
	}

	// Step 1: Load external CSS files and parse all spine XHTML documents
	for _, cssPath := range book.CSS {
		if data, err := book.Read(cssPath); err == nil {
			u.sheet.Add(string(data))
		}
	}

	docs := map[string]*html.Node{}
	for _, filePath := range book.Spine {
		data, err := book.Read(filePath)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}
		if !utf8.Valid(data) {
			u.warn = append(u.warn, "file is not valid UTF-8, characters may be corrupted: "+filePath)
		}
		doc, err := parseXHTML(data)
		if err != nil {
			return fmt.Errorf("%s: %w", filePath, err)
		}
		docs[filePath] = doc
	}

	// Step 2: Detect footnotes across all documents and collect inline <style> blocks
	u.findNotes(docs)

	for _, filePath := range book.Spine {
		if doc := docs[filePath]; doc != nil {
			each(doc, func(node *html.Node) {
				if node.Type == html.ElementNode && node.Data == "style" && node.FirstChild != nil {
					u.sheet.Add(node.FirstChild.Data)
				}
			})
		}
	}

	// Step 3: Walk each spine file's <body> into main content or removed.md boilerplate
	coverName := ""
	if book.Cover != "" {
		u.currentFile = book.Cover
		coverName = u.registerImage(path.Base(book.Cover))
	}

	var mainBlocks []Block
	var removedBlocks []Block
	var removedNames []string
	prevWasShort := false

	for _, filePath := range book.Spine {
		doc := docs[filePath]
		if doc == nil {
			continue
		}

		u.currentFile = filePath
		var bodyNode *html.Node
		each(doc, func(node *html.Node) {
			if node.Data == "body" && bodyNode == nil {
				bodyNode = node
			}
		})
		if bodyNode == nil {
			continue
		}

		walker := &walker{unpacker: u}
		walker.block(bodyNode, walkContext{style: Style{Size: 1}})

		// Strip duplicate cover image blocks from the text flow
		blocks := slices.DeleteFunc(walker.blocks, func(b Block) bool {
			return b.Kind == "img" && b.Src == coverName
		})
		blocks = dropEdgeBreaks(blocks)
		if len(blocks) == 0 {
			continue
		}

		tocLabel := book.TOC[filePath]
		blocks = u.sectionHeading(blocks, tocLabel)

		if reason := u.nonBookReason(filePath, tocLabel, blocks); reason != "" && !opt.KeepAll {
			removedBlocks = append(removedBlocks, blocks...)
			removedBlocks = append(removedBlocks, Block{Kind: "page"})
			removedNames = append(removedNames, fmt.Sprintf("%s (%s)", path.Base(filePath), reason))
			continue
		}

		// Preserve explicit page breaks around short headingless sections
		isShort := textRuneCount(blocks) < 600
		if blocks[0].Kind != "h" && len(mainBlocks) > 0 && (isShort || prevWasShort) {
			mainBlocks = append(mainBlocks, Block{Kind: "page"})
		}
		prevWasShort = isShort
		mainBlocks = append(mainBlocks, dropEdgeBreaks(blocks)...)
	}

	promoteBackMatter(mainBlocks, book.Meta["language"])
	if book.Meta["title"] == "" {
		// Fall back to filename because pack requires a non-empty title
		book.Meta["title"] = strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath))
	}

	// Step 4: Render Markdown strings (frontmatter, body blocks, footnotes)
	mdText := u.renderBookMarkdown(mainBlocks, coverName)
	var removedBuf strings.Builder
	writeBlocks(&removedBuf, removedBlocks)

	// Step 5: Write images, optional fonts, removed.md, and atomically commit book.md
	if err := os.MkdirAll(filepath.Join(outputDir, "images"), 0o755); err != nil {
		return err
	}

	imageCount, err := u.writeReferencedImages(mdText)
	if err != nil {
		return err
	}

	fontCount := 0
	if opt.Fonts {
		fontCount, err = u.writeFonts()
		if err != nil {
			return err
		}
	}

	if removedBuf.Len() > 0 {
		if err := os.WriteFile(filepath.Join(outputDir, "removed.md"), []byte(removedBuf.String()), 0o644); err != nil {
			return err
		}
	}

	// Write book.md last via temp+rename so its presence signals a completed unpack
	tmpPath := mdPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(mdText), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, mdPath); err != nil {
		return err
	}

	u.printSummary(mdPath, mainBlocks, imageCount, fontCount, removedNames)
	return nil
}

func (u *unpacker) renderBookMarkdown(mainBlocks []Block, coverName string) string {
	var out strings.Builder
	out.WriteString("---\n")

	metaKeys := []string{"title", "author", "language", "series", "series_index", "publisher", "identifier"}
	for _, key := range metaKeys {
		if val := u.book.Meta[key]; val != "" {
			fmt.Fprintf(&out, "%s: %s\n", key, quote(val))
		}
	}
	if coverName != "" {
		fmt.Fprintf(&out, "cover: %s\n", coverName)
	}
	out.WriteString("---\n\n")

	writeBlocks(&out, mainBlocks)

	for _, note := range u.noteList {
		fmt.Fprintf(&out, "[^%s]: %s\n\n", note.id, u.noteText(note.file, note.node))
	}
	return out.String()
}

func (u *unpacker) writeReferencedImages(mdText string) (int, error) {
	writtenCount := 0
	for archivePath, outName := range u.images {
		// Skip images that only appeared on removed pages
		if !strings.Contains(mdText, outName) {
			continue
		}
		data, err := u.book.Read(archivePath)
		if err != nil {
			return writtenCount, err
		}
		if err := os.WriteFile(filepath.Join(u.outDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}
	return writtenCount, nil
}

func (u *unpacker) printSummary(mdPath string, mainBlocks []Block, imageCount, fontCount int, removedNames []string) {
	headingCounts := map[int]int{}
	breakCount := 0
	for _, block := range mainBlocks {
		if block.Kind == "h" {
			headingCounts[block.Level]++
		}
		if block.Kind == "break" {
			breakCount++
		}
	}

	fmt.Printf("%s: %d parts (#), %d chapters (##), %d scene breaks, %d footnotes, %d images, %d fonts\n",
		mdPath, headingCounts[1], headingCounts[2], breakCount, len(u.noteList), imageCount, fontCount)

	if len(removedNames) > 0 {
		fmt.Printf("pages moved to removed.md: %s\n", strings.Join(removedNames, ", "))
	}

	var unknownClasses []string
	for cls, stat := range u.unknown {
		if stat.count > 1 && cls != "part" && cls != "chapter" {
			unknownClasses = append(unknownClasses, cls)
		}
	}
	sort.Strings(unknownClasses)

	if len(unknownClasses) > 0 {
		fmt.Println("CSS classes with no stylesheet definition (use -map if they carry meaning):")
		for _, cls := range unknownClasses {
			fmt.Printf("  %-22s %4d×  %q\n", cls, u.unknown[cls].count, u.unknown[cls].sample)
		}
	}

	for _, msg := range u.warn {
		fmt.Println("warning:", msg)
	}
}