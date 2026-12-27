// unpack.go: Converts an EPUB archive into book.md + images/ (+ optional removed.md and fonts/).
package unpack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"epumb/internal/epub"
	"epumb/internal/markdown"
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

// ============================================================================
// Options & Reporting
// ============================================================================

// Options configures EPUB unpacking behavior.
type Options struct {
	Map     map[string]string
	KeepAll bool
	NoSmall bool
	Fonts   bool
	Version string
}

// ValidActions lists all valid action names accepted by -map class=action.
var ValidActions = map[string]bool{
	"break": true, "quote": true, "epigraph": true, "center": true, "right": true,
	"plain": true, "h1": true, "h2": true, "h3": true, "drop": true,
}

// UnknownClass records a CSS class used in the book without a stylesheet definition.
type UnknownClass struct {
	Name   string `json:"name"`
	Count  int    `json:"count"`
	Sample string `json:"sample"`
}

// Report summarizes the outcome of an Unpack run.
type Report struct {
	Version        string         `json:"version,omitempty"`
	SourceSHA256   string         `json:"source_sha256,omitempty"`
	MarkdownPath   string         `json:"markdown_path"`
	Parts          int            `json:"parts"`
	Chapters       int            `json:"chapters"`
	SceneBreaks    int            `json:"scene_breaks"`
	Footnotes      int            `json:"footnotes"`
	Images         int            `json:"images"`
	Fonts          int            `json:"fonts"`
	RemovedPages   []string       `json:"removed_pages,omitempty"`
	UnknownClasses []UnknownClass `json:"unknown_classes,omitempty"`
	Warnings       []string       `json:"warnings,omitempty"`
}

// WriteSummary formats a deterministic human-readable unpack summary to w.
func (r *Report) WriteSummary(w io.Writer) {
	fmt.Fprintf(w, "Unpacked -> %s\n", r.MarkdownPath)
	fmt.Fprintf(w, "  Structure : %d parts (#), %d chapters (##), %d scene breaks, %d footnotes\n",
		r.Parts, r.Chapters, r.SceneBreaks, r.Footnotes)
	fmt.Fprintf(w, "  Assets    : %d images, %d fonts\n", r.Images, r.Fonts)
	if r.SourceSHA256 != "" {
		fmt.Fprintf(w, "  Source    : sha256:%s\n", r.SourceSHA256)
	}

	if len(r.RemovedPages) > 0 {
		removedPath := "removed.md"
		if r.MarkdownPath != "" {
			removedPath = filepath.Join(filepath.Dir(r.MarkdownPath), "removed.md")
		}
		fmt.Fprintf(w, "\nRemoved -> %s (%d pages):\n", removedPath, len(r.RemovedPages))
		for _, page := range r.RemovedPages {
			fmt.Fprintf(w, "  - %s\n", page)
		}
	}

	if len(r.UnknownClasses) > 0 {
		fmt.Fprintln(w, "\nUnstyled CSS classes (kept as plain text; use -map to style/drop):")
		maxName := 0
		for _, cls := range r.UnknownClasses {
			maxName = max(maxName, len(cls.Name))
		}
		for _, cls := range r.UnknownClasses {
			fmt.Fprintf(w, "  %-*s  %4dx  %q\n", maxName, cls.Name, cls.Count, cls.Sample)
		}
	}

	if len(r.Warnings) > 0 {
		fmt.Fprintf(w, "\nWarnings (%d):\n", len(r.Warnings))
		for _, msg := range r.Warnings {
			fmt.Fprintf(w, "  - %s\n", msg)
		}
	}
}

// ============================================================================
// Unpack Pipeline
// ============================================================================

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
	rtl        bool
	sheets     map[string]*sheet // per-spine-file CSS rules
	outDir     string
	images     map[string]string // archive zip path -> images/name
	usedNames  map[string]bool
	unknown    map[string]*classStat
	warn       []string
	warned     map[string]bool
	noteRefs   map[*html.Node]string // <a> element -> footnote ID
	noteBodies map[*html.Node]bool   // target footnote blocks (skipped in main body flow)
	noteList   []footnoteItem
}

func (u *unpacker) warnOnce(key, msg string) {
	if u.warned == nil {
		u.warned = map[string]bool{}
	}
	if !u.warned[key] {
		u.warned[key] = true
		u.warn = append(u.warn, msg)
	}
}

func (u *unpacker) sheetFor(filePath string) *sheet {
	if s := u.sheets[filePath]; s != nil {
		return s
	}
	return newSheet()
}

// sha256File streams path into a SHA-256 digest and returns its lowercase hex encoding.
func sha256File(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Unpack extracts an EPUB file into a clean Markdown folder structure.
func Unpack(inputPath, outputDir string, opt Options) (*Report, error) {
	book, err := epub.OpenBook(inputPath)
	if err != nil {
		return nil, err
	}
	defer book.Close()
	sourceSHA256, err := sha256File(inputPath)
	if err != nil {
		return nil, err
	}
	return unpackBook(book, inputPath, sourceSHA256, outputDir, opt)
}

func refuseOverwrite(mdPath string) error {
	if _, err := os.Stat(mdPath); err == nil {
		return fmt.Errorf("%s already exists; stopping to avoid overwriting manual edits", mdPath)
	}
	return nil
}

func newUnpacker(book *epub.Book, opt Options, outDir string) *unpacker {
	return &unpacker{
		book:       book,
		opt:        opt,
		rtl:        epub.IsRTL(book.MetaValue("direction"), book.MetaValue("language")),
		outDir:     outDir,
		sheets:     map[string]*sheet{},
		images:     map[string]string{},
		usedNames:  map[string]bool{},
		unknown:    map[string]*classStat{},
		noteRefs:   map[*html.Node]string{},
		noteBodies: map[*html.Node]bool{},
	}
}

func bookMeta(book *epub.Book, inputPath, version, sourceSHA256 string) markdown.Meta {
	meta := markdown.Meta(book.Meta).Clone()
	if meta.Get("title") == "" {
		// Fall back to filename because pack requires a non-empty title.
		meta.Set("title", strings.TrimSuffix(filepath.Base(inputPath), filepath.Ext(inputPath)))
	}
	if version != "" {
		meta.Set("epumb_version", version)
	}
	if sourceSHA256 != "" {
		meta.Set("epumb_source_sha256", sourceSHA256)
	}
	return meta
}

func renderRemoved(blocks []markdown.Block) string {
	var b strings.Builder
	markdown.WriteBlocks(&b, imagesAsText(blocks))
	return b.String()
}

// unpackBook runs the conversion on an already opened book; inputPath is only used for the title fallback.
func unpackBook(book *epub.Book, inputPath, sourceSHA256, outputDir string, opt Options) (*Report, error) {
	mdPath := filepath.Join(outputDir, "book.md")
	// Refuse to overwrite an existing book.md so manual edits are never lost.
	if err := refuseOverwrite(mdPath); err != nil {
		return nil, err
	}

	u := newUnpacker(book, opt, outputDir)
	docs, err := u.parseSpine()
	if err != nil {
		return nil, err
	}
	u.findNotes(docs)
	u.loadStyles(docs)

	coverName := ""
	if book.Cover != "" {
		coverName = u.registerArchiveImage(book.Cover)
	}

	mainBlocks, removedBlocks, removedNames := u.extractSections(docs, &coverName)
	notes := filterReferencedNotes(mainBlocks, u.extractNotes())
	promoteBackMatter(mainBlocks, book.MetaValue("language"))

	meta := bookMeta(book, inputPath, opt.Version, sourceSHA256)
	mdText, referencedImgs := renderBookMarkdown(meta, mainBlocks, notes, coverName)
	removedText := renderRemoved(removedBlocks)

	imageCount, fontCount, err := u.writeOutput(mdPath, mdText, removedText, referencedImgs)
	if err != nil {
		return nil, err
	}

	return u.buildReport(mdPath, sourceSHA256, mainBlocks, len(notes), imageCount, fontCount, removedNames), nil
}

// ============================================================================
// Document Loading & Section Extraction
// ============================================================================

// maxSpineBytes caps the total size of spine documents, since every parsed DOM is kept in memory
// until the Markdown is rendered. A variable so tests can lower it.
var maxSpineBytes = 256 << 20

// parseSpine parses spine XHTML documents into DOM trees.
func (u *unpacker) parseSpine() (map[string]*html.Node, error) {
	docs := make(map[string]*html.Node, len(u.book.Spine))
	spineBytes := 0
	for _, filePath := range u.book.Spine {
		if docs[filePath] != nil {
			continue // duplicate spine entries must not be parsed (or counted) twice
		}
		data, err := u.book.Read(filePath)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}
		if spineBytes += len(data); spineBytes > maxSpineBytes {
			return nil, fmt.Errorf("book text is too large: spine documents exceed %d MB", maxSpineBytes>>20)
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
	return docs, nil
}

// loadStyles builds a scoped CSS stylesheet per spine file from its linked stylesheets and inline <style> blocks.
func (u *unpacker) loadStyles(docs map[string]*html.Node) {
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
		if doc == nil || u.sheets[filePath] != nil {
			continue
		}
		s := newSheet()
		if !anyLinkedCSS {
			for _, cssPath := range u.book.CSS {
				if css := readCSS(cssPath); css != "" {
					s.add(css)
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
							s.add(css)
						}
					}
				}
			case "style":
				if css := rawText(node); css != "" {
					s.add(css)
				}
			}
		})
		u.sheets[filePath] = s
	}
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

// extractSections converts each spine document's <body> into main content or removed.md boilerplate.
func (u *unpacker) extractSections(docs map[string]*html.Node, coverName *string) (mainBlocks, removedBlocks []markdown.Block, removedNames []string) {
	prevWasShort := false
	firstContentSeen := false
	hasSubstantialBody := false
	seen := map[string]bool{}

	for _, filePath := range u.book.Spine {
		if seen[filePath] {
			continue
		}
		seen[filePath] = true
		doc := docs[filePath]
		if doc == nil {
			continue
		}
		bodyNode := findElement(doc, "body")
		if bodyNode == nil {
			continue
		}

		w := &walker{unpacker: u, file: filePath, sheet: u.sheetFor(filePath), unknown: map[string]*classStat{}}
		w.block(bodyNode, walkContext{style: style{size: 1}})

		// Promote a non-manifest opening cover page (e.g. cover.xhtml or Calibre titlepage.xhtml with 1 image).
		if !firstContentSeen && *coverName == "" && len(w.blocks) == 1 && w.blocks[0].block.Kind == markdown.KindImage &&
			isLikelyCoverPage(filePath, w.blocks[0].block.Src) {
			*coverName = w.blocks[0].block.Src
			firstContentSeen = true
			continue
		}
		firstContentSeen = firstContentSeen || len(w.blocks) > 0

		// Strip duplicate cover image blocks from the text flow.
		ubs := slices.DeleteFunc(w.blocks, func(ub unpackBlock) bool {
			return *coverName != "" && ub.block.Kind == markdown.KindImage && ub.block.Src == *coverName
		})
		ubs = dropEdgeBreaks(ubs, func(ub unpackBlock) markdown.Block { return ub.block })
		if len(ubs) == 0 {
			continue
		}
		if w.skippedNotes {
			if rem := unpackBlocksToBlocks(ubs); textRuneCount(rem) == 0 && !hasAnyImage(rem) {
				continue
			}
		}

		tocLabel := u.book.TOC[filePath]
		blocks := u.sectionHeading(ubs, tocLabel, u.book.TOCParts[filePath])

		if reason := u.nonBookReason(filePath, tocLabel, blocks, hasSubstantialBody); reason != "" && !u.opt.KeepAll {
			removedBlocks = append(removedBlocks, blocks...)
			removedBlocks = append(removedBlocks, markdown.Block{Kind: markdown.KindPage})
			removedNames = append(removedNames, fmt.Sprintf("%s (%s)", path.Base(filePath), reason))
			continue
		}

		for cls, stat := range w.unknown {
			if dst := u.unknown[cls]; dst != nil {
				dst.count += stat.count
			} else {
				u.unknown[cls] = stat
			}
		}

		// Preserve explicit page breaks around short headingless sections.
		runes := textRuneCount(blocks)
		isShort := runes < 600
		if runes >= 600 {
			hasSubstantialBody = true
		}
		if blocks[0].Kind != markdown.KindHeading && len(mainBlocks) > 0 && (isShort || prevWasShort) {
			mainBlocks = append(mainBlocks, markdown.Block{Kind: markdown.KindPage})
		}
		prevWasShort = isShort
		mainBlocks = append(mainBlocks, dropEdgeBreaks(blocks, func(b markdown.Block) markdown.Block { return b })...)
	}

	return mainBlocks, removedBlocks, removedNames
}

// ============================================================================
// Image & Note Filtering
// ============================================================================

// imagesAsText replaces images with "[image]" placeholders. Images that only appear on removed
// pages are not extracted, so removed.md must not link to files that do not exist.
func imagesAsText(blocks []markdown.Block) []markdown.Block {
	placeholder := func(runs []markdown.Run) {
		for i, r := range runs {
			if r.Kind == markdown.RunImage {
				runs[i] = markdown.Run{Kind: markdown.RunText, Text: "[image]"}
			}
		}
	}
	out := slices.Clone(blocks)
	for i, b := range out {
		if b.Kind == markdown.KindImage {
			out[i] = markdown.Block{Kind: markdown.KindParagraph, Wrap: b.Wrap, Runs: []markdown.Run{{Kind: markdown.RunText, Text: "[image]"}}}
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

func collectBlockImages(blocks []markdown.Block, dst map[string]bool) {
	for _, b := range blocks {
		if b.Kind == markdown.KindImage && b.Src != "" {
			dst[b.Src] = true
		}
		for runs := range b.RunLists() {
			for _, r := range runs {
				if r.Kind == markdown.RunImage && r.Src != "" {
					dst[r.Src] = true
				}
			}
		}
	}
}

// filterReferencedNotes keeps only footnotes reachable from mainBlocks (directly or via nested note refs),
// preventing orphan footnotes (and their images) from pages moved to removed.md.
func filterReferencedNotes(mainBlocks []markdown.Block, notes []extractedNote) []extractedNote {
	if len(notes) == 0 {
		return nil
	}
	byID := make(map[string]extractedNote, len(notes))
	for _, n := range notes {
		byID[n.id] = n
	}

	referenced := map[string]bool{}
	var queue []string
	enqueue := func(id string) {
		if id != "" && !referenced[id] {
			if _, ok := byID[id]; ok {
				referenced[id] = true
				queue = append(queue, id)
			}
		}
	}
	collectRuns := func(runs []markdown.Run) {
		for _, r := range runs {
			if r.Kind == markdown.RunNote {
				enqueue(r.Note)
			}
		}
	}
	for _, b := range mainBlocks {
		for runs := range b.RunLists() {
			collectRuns(runs)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		runs, _ := markdown.ParseInline(byID[id].text)
		collectRuns(runs)
	}

	out := make([]extractedNote, 0, len(referenced))
	for _, n := range notes {
		if referenced[n.id] {
			out = append(out, n)
		}
	}
	return out
}

// renderBookMarkdown is a pure serializer: it mutates no DOM, registers no images, and changes no unpacker state.
func renderBookMarkdown(meta markdown.Meta, mainBlocks []markdown.Block, notes []extractedNote, coverName string) (string, map[string]bool) {
	referenced := map[string]bool{}
	if coverName != "" {
		referenced[coverName] = true
	}
	collectBlockImages(mainBlocks, referenced)

	outMeta := meta.Clone()
	if coverName != "" {
		outMeta.Set("cover", coverName)
	}

	var out strings.Builder
	markdown.WriteFrontmatter(&out, outMeta)
	markdown.WriteBlocks(&out, mainBlocks)

	for _, note := range notes {
		for _, img := range note.images {
			referenced[img] = true
		}
		fmt.Fprintf(&out, "[^%s]: %s\n\n", note.id, note.text)
	}
	return out.String(), referenced
}

// ============================================================================
// Image Registration
// ============================================================================

func detectImageExt(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return ".jpg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return ".png"
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return ".gif"
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ".webp"
	case bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")):
		return ".tiff"
	}
	checkSVG := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if bytes.HasPrefix(checkSVG, []byte("<?xml")) {
		if end := bytes.Index(checkSVG, []byte("?>")); end >= 0 {
			checkSVG = bytes.TrimSpace(checkSVG[end+2:])
		}
	}
	if bytes.HasPrefix(bytes.ToLower(checkSVG), []byte("<svg")) {
		return ".svg"
	}
	return ""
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
	if epub.ImageTypes[ext] == "" {
		ext = epub.ImageExtForMIME(u.book.MediaTypes[archivePath])
	}
	if epub.ImageTypes[ext] == "" {
		if data, err := u.book.Read(archivePath); err == nil {
			ext = detectImageExt(data)
		}
	}
	if epub.ImageTypes[ext] == "" {
		u.warn = append(u.warn, "skipped unsupported image: "+archivePath)
		return ""
	}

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

// ============================================================================
// Output Writers & Summary Report
// ============================================================================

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
		os.Remove(tmpPath)
		return imageCount, fontCount, err
	}
	if err := os.Rename(tmpPath, mdPath); err != nil {
		os.Remove(tmpPath)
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

		rawExt := path.Ext(fontPath)
		stem := strings.TrimSuffix(path.Base(fontPath), rawExt)
		outName := epub.UniqueName(seenLower, stem, strings.ToLower(rawExt))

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

func (u *unpacker) buildReport(mdPath, sourceSHA256 string, mainBlocks []markdown.Block, footnoteCount, imageCount, fontCount int, removedNames []string) *Report {
	report := &Report{
		Version:      u.opt.Version,
		SourceSHA256: sourceSHA256,
		MarkdownPath: mdPath,
		Footnotes:    footnoteCount,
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
