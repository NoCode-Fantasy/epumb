// pack.go: Builds a clean EPUB 3 archive from book.md, images/, and fonts/.
//
// Archive layout:
//
//	OEBPS/content.opf, toc.ncx
//	OEBPS/text/  styles/  images/  fonts/
package pack

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha1"
	"encoding/xml"
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const baseCSS = `body { margin: 0 0.6em; }
p { margin: 0; text-indent: 1.3em; }
h1, h2, h3 { text-align: center; text-indent: 0; page-break-after: avoid; }
h1 { margin: 3em 0 2em; }
h2 { margin: 2em 0 1.5em; }
h1 + p, h2 + p, h3 + p, .break + p, .img + p, div + p, li p { text-indent: 0; }
.break { text-align: center; text-indent: 0; margin: 1.2em 0; }
.img { text-align: center; text-indent: 0; margin: 0.8em 0; }
img { max-width: 100%; max-height: 100%; }
.epigraph, .quote { margin: 1em 2em; }
.epigraph { font-style: italic; }
.center, .right { margin: 1em 0; }
.center, .center p { text-align: center; text-indent: 0; }
.right, .right p { text-align: right; text-indent: 0; }
table { margin: 1em auto; border-collapse: collapse; }
td { border: 1px solid; padding: 0.2em 0.5em; }
.cover { text-align: center; margin: 0; }
nav ol { list-style: none; }
.footnote { font-size: 0.85em; margin-top: 1em; }
`

var validWraps = map[string]bool{
	"epigraph": true, "quote": true, "center": true, "right": true,
}

var imageTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// PackOptions configures EPUB packing behavior.
type PackOptions struct {
	JPEGQuality int // 0 leaves JPEG images untouched (lossless)
}

func escapeXML(s string) string {
	var builder strings.Builder
	xml.EscapeText(&builder, []byte(s))
	return builder.String()
}

type chapter struct {
	file  string
	title string
	level int
	body  strings.Builder
	notes []string
}

type Packer struct {
	doc       markdown.Doc
	images    []string          // source image paths in first-seen order
	names     map[string]string // source path -> EPUB path (images/name)
	usedNames map[string]bool
	noteNum   map[string]int // stable numeric IDs for XML footnote anchors
	refSeen   map[string]bool
}

func NewPacker(doc markdown.Doc) *Packer {
	return &Packer{
		doc:       doc,
		names:     map[string]string{},
		usedNames: map[string]bool{},
		noteNum:   map[string]int{},
		refSeen:   map[string]bool{},
	}
}

func (p *Packer) warn(format string, args ...any) {
	p.doc.Warn = append(p.doc.Warn, fmt.Sprintf(format, args...))
}

// registerImage assigns a unique EPUB path under images/ for a source image path.
func (p *Packer) registerImage(src string) string {
	if existing, ok := p.names[src]; ok {
		return existing
	}

	ext := path.Ext(src)
	base := epub.SafeName(strings.TrimSuffix(path.Base(src), ext))
	ext = strings.ToLower(ext)

	outName := "images/" + base + ext
	for suffix := 2; p.usedNames[strings.ToLower(outName)]; suffix++ {
		outName = fmt.Sprintf("images/%s-%d%s", base, suffix, ext)
	}

	p.usedNames[strings.ToLower(outName)] = true
	p.names[src] = outName
	p.images = append(p.images, src)
	return outName
}

func (p *Packer) imgTag(src string) string {
	return fmt.Sprintf(`<img src="../%s" alt=""/>`, escapeXML(p.registerImage(src)))
}

func (p *Packer) noteIndex(id string) int {
	if p.noteNum[id] == 0 {
		p.noteNum[id] = len(p.noteNum) + 1
	}
	return p.noteNum[id]
}

// inlineXHTML renders Runs into XHTML inline markup and tracks footnotes referenced by chapter ch.
func (p *Packer) inlineXHTML(runs []markdown.Run, ch *chapter) string {
	var builder strings.Builder

	for _, run := range runs {
		switch {
		case run.Img != "":
			builder.WriteString(p.imgTag(run.Img))

		case run.Note != "":
			if _, ok := p.doc.Notes[run.Note]; !ok {
				p.warn("undefined footnote: [^%s]", run.Note)
				continue
			}

			num := p.noteIndex(run.Note)
			if !slices.Contains(ch.notes, run.Note) {
				ch.notes = append(ch.notes, run.Note)
			}

			// Assign backlink id="refN" only on the first reference to this note in the chapter
			refIDAttr := ""
			seenKey := ch.file + "/" + run.Note
			if !p.refSeen[seenKey] {
				p.refSeen[seenKey] = true
				refIDAttr = fmt.Sprintf(` id="ref%d"`, num)
			}
			fmt.Fprintf(&builder, `<sup><a epub:type="noteref"%s href="#fn%d">%s</a></sup>`, refIDAttr, num, escapeXML(run.Note))

		case run.Text == "\n":
			builder.WriteString("<br/>")

		default:
			escaped := escapeXML(run.Text)
			wrappers := []struct {
				enabled bool
				tag     string
			}{
				{run.I, "em"},
				{run.B, "strong"},
				{run.U, "u"},
				{run.Sub, "sub"},
				{run.Sup, "sup"},
			}
			for _, w := range wrappers {
				if w.enabled {
					escaped = "<" + w.tag + ">" + escaped + "</" + w.tag + ">"
				}
			}
			builder.WriteString(escaped)
		}
	}

	return builder.String()
}

// Chapters splits document blocks into separate XHTML chapter files at #, ##, and --- boundaries.
func (p *Packer) Chapters() []*chapter {
	var result []*chapter
	var cur *chapter
	currentWrap := ""
	inList := false

	closeList := func() {
		if inList {
			cur.body.WriteString("</ul>\n")
			inList = false
		}
	}

	closeContainers := func() {
		closeList()
		if currentWrap != "" {
			cur.body.WriteString("</div>\n")
			currentWrap = ""
		}
	}

	startChapter := func() {
		if cur != nil {
			closeContainers()
			// Reuse an empty chapter buffer instead of creating an empty XHTML file
			if cur.body.Len() == 0 {
				return
			}
		}
		cur = &chapter{file: fmt.Sprintf("ch%03d.xhtml", len(result)+1)}
		result = append(result, cur)
	}

	for _, block := range p.doc.Blocks {
		if cur == nil || block.Kind == "page" || (block.Kind == "h" && block.Level <= 2) {
			startChapter()
			if block.Kind == "page" {
				continue
			}
		}

		if block.Wrap != "" && !validWraps[block.Wrap] {
			p.warn("unknown block type ::: %s (treated as plain text)", block.Wrap)
			block.Wrap = ""
		}

		if block.Kind != "li" || block.Wrap != currentWrap {
			closeList()
		}
		if block.Wrap != currentWrap {
			closeContainers()
			currentWrap = block.Wrap
			if currentWrap != "" {
				fmt.Fprintf(&cur.body, "<div class=\"%s\">\n", currentWrap)
			}
		}

		switch block.Kind {
		case "h":
			if block.Level <= 2 && cur.title == "" {
				cur.title = markdown.PlainText(block.Runs)
				cur.level = block.Level
			}
			fmt.Fprintf(&cur.body, "<h%d>%s</h%d>\n", block.Level, p.inlineXHTML(block.Runs, cur), block.Level)

		case "p":
			fmt.Fprintf(&cur.body, "<p>%s</p>\n", p.inlineXHTML(block.Runs, cur))

		case "li":
			if !inList {
				cur.body.WriteString("<ul>\n")
				inList = true
			}
			fmt.Fprintf(&cur.body, "<li>%s</li>\n", p.inlineXHTML(block.Runs, cur))

		case "break":
			cur.body.WriteString("<p class=\"break\">* * *</p>\n")

		case "img":
			fmt.Fprintf(&cur.body, "<p class=\"img\">%s</p>\n", p.imgTag(block.Src))

		case "table":
			cur.body.WriteString("<table>\n")
			for _, row := range block.Rows {
				cur.body.WriteString("<tr>")
				for _, cell := range row {
					runs, _ := markdown.ParseInline(cell)
					markdown.WriteAll(&cur.body, "<td>", p.inlineXHTML(runs, cur), "</td>")
				}
				cur.body.WriteString("</tr>\n")
			}
			cur.body.WriteString("</table>\n")
		}
	}

	if cur != nil {
		closeContainers()
		if cur.body.Len() == 0 {
			result = result[:len(result)-1]
		}
	}

	// Append footnote definitions referenced in each chapter (using index loop because notes can reference other notes)
	for _, ch := range result {
		for i := 0; i < len(ch.notes); i++ {
			id := ch.notes[i]
			num := p.noteIndex(id)
			noteBody := p.inlineXHTML(p.doc.Notes[id], ch)
			fmt.Fprintf(&ch.body,
				"<aside epub:type=\"footnote\" class=\"footnote\" id=\"fn%d\"><p><a href=\"#ref%d\">%s</a>. %s</p></aside>\n",
				num, num, escapeXML(id), noteBody)
		}
	}

	for id := range p.doc.Notes {
		if p.noteNum[id] == 0 {
			p.warn("unused footnote skipped: [^%s]", id)
		}
	}

	return result
}

func wrapXHTMLPage(lang, title, body string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%[1]s" lang="%[1]s">
<head><title>%[2]s</title><link rel="stylesheet" type="text/css" href="../styles/style.css"/></head>
<body>
%[3]s</body>
</html>
`, escapeXML(lang), escapeXML(title), body)
}

type tocEntry struct {
	title, href string
	level       int // 1: part; subsequent level-2 entries nest beneath it
}

// buildTOCTree formats flat TOC entries into nested HTML <ol> or NCX <navPoint> markup.
func buildTOCTree(entries []tocEntry, renderItem func(tocEntry) (open, close string), listTags [2]string) string {
	var builder strings.Builder
	pendingClose := ""
	inNestedList := false

	closePart := func() {
		if inNestedList {
			builder.WriteString(listTags[1])
			inNestedList = false
		}
		builder.WriteString(pendingClose)
		pendingClose = ""
	}

	for _, entry := range entries {
		open, closeTag := renderItem(entry)
		switch {
		case entry.level == 1:
			closePart()
			builder.WriteString(open)
			pendingClose = closeTag

		case pendingClose != "" && entry.level > 1:
			if !inNestedList {
				builder.WriteString(listTags[0])
				inNestedList = true
			}
			markdown.WriteAll(&builder, open, closeTag)

		default:
			closePart()
			markdown.WriteAll(&builder, open, closeTag)
		}
	}

	closePart()
	return builder.String()
}

// lighterWeights are name fragments of weights other than Regular/Bold. They are still mapped
// onto the "normal"/"bold" slots (the book uses a single family), but lose against a plain
// Regular/Bold file competing for the same slot.
var lighterWeights = []string{
	"thin", "hairline", "extralight", "ultralight", "light", "medium",
	"semibold", "demibold", "extrabold", "ultrabold", "black", "heavy",
}

// fontVariant infers the CSS weight and style of a font from its filename. rank orders files that
// compete for the same weight/style slot (lower wins): "Regular" beats "Light"/"Medium".
func fontVariant(filename string) (weight, style string, rank int) {
	stem := strings.ToLower(strings.TrimSuffix(filename, path.Ext(filename)))
	weight, style = "normal", "normal"

	if strings.Contains(stem, "bold") {
		weight = "bold"
	}
	if strings.Contains(stem, "italic") || strings.Contains(stem, "oblique") || strings.HasSuffix(stem, "it") {
		style = "italic"
	}
	for _, name := range lighterWeights {
		if strings.Contains(stem, name) {
			rank = 1
			break
		}
	}
	return weight, style, rank
}

// fontCSS picks one font file per weight/style slot and generates @font-face rules for them.
// It returns the CSS and the files that are actually used; unused files must not be packaged.
func (p *Packer) fontCSS(fontFiles []string) (css string, used []string) {
	type variant struct{ weight, style string }

	variants := make([]variant, len(fontFiles))
	best := map[variant]int{} // slot -> index into fontFiles of the preferred file
	bestRank := map[variant]int{}

	for i, filename := range fontFiles {
		weight, style, rank := fontVariant(filename)
		v := variant{weight, style}
		variants[i] = v
		if _, taken := best[v]; !taken || rank < bestRank[v] {
			best[v], bestRank[v] = i, rank
		}
	}

	var builder strings.Builder
	for i, filename := range fontFiles {
		v := variants[i]
		if best[v] != i {
			p.warn("fonts/%s skipped: another font with the same weight/style is preferred (fonts/%s)", filename, fontFiles[best[v]])
			continue
		}
		used = append(used, filename)
		fmt.Fprintf(&builder,
			"@font-face { font-family: \"book\"; font-weight: %s; font-style: %s; src: url(\"../fonts/%s\"); }\n",
			v.weight, v.style, filename)
	}

	if builder.Len() > 0 {
		builder.WriteString("body { font-family: \"book\", serif; }\n")
	}
	return builder.String(), used
}

// modifiedTimestamp returns an ISO-8601 UTC timestamp, honoring SOURCE_DATE_EPOCH for reproducible builds.
func modifiedTimestamp() string {
	t := time.Now()
	if epochStr := os.Getenv("SOURCE_DATE_EPOCH"); epochStr != "" {
		if sec, err := strconv.ParseInt(epochStr, 10, 64); err == nil {
			t = time.Unix(sec, 0)
		}
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// ZIP stores local time as a DOS date/time. A zero date means "1980-00-00", which is invalid and
// shows up as garbage in some tools, so every entry gets a fixed, valid 1980-01-01 00:00 instead.
// Setting the DOS fields directly (rather than FileHeader.Modified) keeps entries free of
// extra fields and the archive reproducible.
const (
	dosDate1980 = 1<<5 | 1 // year 1980 (0), month 1, day 1
	dosTimeZero = 0
)

// epubWriter writes entries to a zip archive and latches the first error encountered.
type epubWriter struct {
	zip *zip.Writer
	err error
}

func newEPUBWriter(out io.Writer) *epubWriter {
	writer := &epubWriter{zip: zip.NewWriter(out)}
	writer.zip.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestCompression)
	})

	// EPUB spec requires "mimetype" to be the very first entry, stored uncompressed with no extra fields
	mimetypeHeader := &zip.FileHeader{
		Name:               "mimetype",
		Method:             zip.Store,
		ModifiedDate:       dosDate1980,
		ModifiedTime:       dosTimeZero,
		CRC32:              0x2cab616f,
		CompressedSize64:   20,
		UncompressedSize64: 20,
	}
	entryWriter, err := writer.zip.CreateRaw(mimetypeHeader)
	if err == nil {
		_, err = io.WriteString(entryWriter, "application/epub+zip")
	}
	writer.err = err
	return writer
}

func (e *epubWriter) writeBytes(name string, data []byte, method uint16) {
	if e.err != nil {
		return
	}
	entryWriter, err := e.zip.CreateHeader(&zip.FileHeader{
		Name:         name,
		Method:       method,
		ModifiedDate: dosDate1980,
		ModifiedTime: dosTimeZero,
	})
	if err == nil {
		_, err = entryWriter.Write(data)
	}
	e.err = err
}

func (e *epubWriter) writeText(name, content string) {
	e.writeBytes(name, []byte(content), zip.Deflate)
}

// Pack compiles a directory or .zip archive containing book.md into an EPUB 3 file.
func Pack(inputPath, outputPath string, opt PackOptions) error {
	if !strings.EqualFold(filepath.Ext(outputPath), ".epub") {
		return fmt.Errorf("output path must end with .epub: %s", outputPath)
	}

	// Step 1: Open input source (either a .zip archive or a directory)
	var inputFS fs.FS
	if strings.HasSuffix(strings.ToLower(inputPath), ".zip") {
		zipReader, err := zip.OpenReader(inputPath)
		if err != nil {
			return err
		}
		defer zipReader.Close()
		inputFS = zipReader
	} else {
		inputFS = os.DirFS(inputPath)
	}

	mdBytes, err := fs.ReadFile(inputFS, "book.md")
	if err != nil {
		return fmt.Errorf("book.md not found in %s: %w", inputPath, err)
	}

	// Step 2: Parse Markdown, validate required metadata, and split chapters
	p := NewPacker(markdown.ParseMD(string(mdBytes)))
	meta := p.doc.Meta

	title := meta["title"]
	if title == "" {
		return fmt.Errorf("missing title in book.md frontmatter")
	}

	lang := meta["language"]
	if lang == "" {
		lang = "und"
	}

	bookID := meta["identifier"]
	if bookID == "" {
		bookID = fmt.Sprintf("urn:sha1:%x", sha1.Sum([]byte(title+meta["author"])))
	}

	coverSrc := meta["cover"]
	coverOutName := ""
	if coverSrc != "" {
		// Register cover first so it owns "images/cover.*" if filenames collide
		coverOutName = p.registerImage(coverSrc)
	}

	chapters := p.Chapters()
	if len(chapters) == 0 {
		return fmt.Errorf("no content found in book.md")
	}

	// Discover optional fonts under fonts/
	var fontFiles []string
	if dirEntries, err := fs.ReadDir(inputFS, "fonts"); err == nil {
		for _, entry := range dirEntries {
			if entry.IsDir() {
				continue
			}
			ext := path.Ext(entry.Name())
			if epub.FontTypes[strings.ToLower(ext)] == "" {
				continue
			}
			stem := strings.TrimSuffix(entry.Name(), ext)
			if epub.SafeName(stem)+ext != entry.Name() {
				return fmt.Errorf("font filename contains spaces or special characters: %s", entry.Name())
			}
			fontFiles = append(fontFiles, entry.Name())
		}
	}

	// Keep one file per weight/style slot; fonts that lose out are neither referenced nor packaged
	fontStyleCSS, fontFiles := p.fontCSS(fontFiles)

	// Step 3: Create temporary output file and write EPUB container boilerplate
	tmpFile, err := os.CreateTemp(filepath.Dir(outputPath), ".epubmd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()

	writer := newEPUBWriter(tmpFile)
	writer.writeText("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	writer.writeText("OEBPS/styles/style.css", fontStyleCSS+baseCSS)

	var manifestBuf, spineBuf strings.Builder
	addManifestItem := func(id, href, mediaType, props string) {
		propsAttr := ""
		if props != "" {
			propsAttr = ` properties="` + props + `"`
		}
		fmt.Fprintf(&manifestBuf, "<item id=\"%s\" href=\"%s\" media-type=\"%s\"%s/>\n", id, escapeXML(href), mediaType, propsAttr)
	}
	addXHTMLToSpine := func(id, filename, body, pageTitle, props string) {
		writer.writeText("OEBPS/text/"+filename, wrapXHTMLPage(lang, pageTitle, body))
		addManifestItem(id, "text/"+filename, "application/xhtml+xml", props)
		fmt.Fprintf(&spineBuf, "<itemref idref=\"%s\"/>\n", id)
	}

	addManifestItem("css", "styles/style.css", "text/css", "")

	// Step 4: Pack referenced images (with optional lossy JPEG recompression) and fonts
	shrunkCount := 0
	for idx, srcPath := range p.images {
		outName := p.names[srcPath]
		mediaType := imageTypes[path.Ext(outName)]
		if mediaType == "" {
			return fmt.Errorf("unsupported image format for EPUB: %s", srcPath)
		}

		data, err := fs.ReadFile(inputFS, path.Clean(srcPath))
		if err != nil {
			return fmt.Errorf("could not read image: %s: %w", srcPath, err)
		}

		if opt.JPEGQuality > 0 && mediaType == "image/jpeg" {
			if recompressed, ok := epub.RecompressJPEG(data, opt.JPEGQuality); ok {
				data = recompressed
				shrunkCount++
			}
		}

		props := ""
		if outName == coverOutName {
			props = "cover-image"
		}
		addManifestItem(fmt.Sprintf("img%d", idx), outName, mediaType, props)
		writer.writeBytes("OEBPS/"+outName, data, epub.BestMethod(data))
	}

	for idx, fontName := range fontFiles {
		data, err := fs.ReadFile(inputFS, "fonts/"+fontName)
		if err != nil {
			return err
		}
		mediaType := epub.FontTypes[strings.ToLower(path.Ext(fontName))]
		addManifestItem(fmt.Sprintf("font%d", idx), "fonts/"+fontName, mediaType, "")
		writer.writeBytes("OEBPS/fonts/"+fontName, data, epub.BestMethod(data))
	}

	// Step 5: Write cover page (if set), EPUB 3 HTML nav, EPUB 2 NCX, and chapter files
	firstPageHref := chapters[0].file
	if coverOutName != "" {
		firstPageHref = "cover.xhtml"
		coverBody := fmt.Sprintf("<div class=\"cover\"><img src=\"../%s\" alt=\"%s\"/></div>\n", escapeXML(coverOutName), escapeXML(title))
		addXHTMLToSpine("cover", firstPageHref, coverBody, title, "")
	}

	// First TOC entry always points to the start of the book (cover or first chapter)
	tocEntries := []tocEntry{{title: title, href: firstPageHref}}
	for _, ch := range chapters {
		if ch.title != "" {
			tocEntries = append(tocEntries, tocEntry{title: ch.title, href: ch.file, level: ch.level})
		}
	}

	// Localize the TOC heading when the book's language is Turkish
	tocHeading := "Contents"
	if strings.HasPrefix(lang, "tr") {
		tocHeading = "İçindekiler"
	}

	navHTML := "<nav epub:type=\"toc\" id=\"toc\">\n<h2>" + tocHeading + "</h2>\n<ol>\n" +
		buildTOCTree(tocEntries, func(e tocEntry) (string, string) {
			return fmt.Sprintf("<li><a href=\"%s\">%s</a>", e.href, escapeXML(e.title)), "</li>\n"
		}, [2]string{"\n<ol>\n", "</ol>\n"}) +
		"</ol>\n</nav>\n"
	addXHTMLToSpine("nav", "toc.xhtml", navHTML, tocHeading, "nav")

	// Build EPUB 2 NCX for legacy reader compatibility
	playOrder := 0
	playOrderByHref := map[string]int{}
	ncxRaw := buildTOCTree(tocEntries, func(e tocEntry) (string, string) {
		// Entries targeting the same file must share the same playOrder
		if playOrderByHref[e.href] == 0 {
			playOrder++
			playOrderByHref[e.href] = playOrder
		}
		openTag := fmt.Sprintf("<navPoint id=\"\" playOrder=\"%d\"><navLabel><text>%s</text></navLabel><content src=\"text/%s\"/>\n",
			playOrderByHref[e.href], escapeXML(e.title), e.href)
		return openTag, "</navPoint>\n"
	}, [2]string{"", ""})

	// Assign sequential unique XML IDs to each navPoint
	ncxParts := strings.Split(ncxRaw, "<navPoint id=\"")
	for i := 1; i < len(ncxParts); i++ {
		_, rest, _ := strings.Cut(ncxParts[i], "\"")
		ncxParts[i] = fmt.Sprintf("n%d\"%s", i, rest)
	}
	ncxXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="%s"/></head><docTitle><text>%s</text></docTitle>
<navMap>
%s</navMap></ncx>`, escapeXML(bookID), escapeXML(title), strings.Join(ncxParts, "<navPoint id=\""))
	writer.writeText("OEBPS/toc.ncx", ncxXML)
	addManifestItem("ncx", "toc.ncx", "application/x-dtbncx+xml", "")

	for idx, ch := range chapters {
		pageTitle := ch.title
		if pageTitle == "" {
			pageTitle = title
		}
		addXHTMLToSpine(fmt.Sprintf("c%d", idx), ch.file, ch.body.String(), pageTitle, "")
	}

	// Step 6: Build and write content.opf
	var extraMetaBuf strings.Builder
	for _, field := range [][2]string{{"author", "dc:creator"}, {"publisher", "dc:publisher"}} {
		if val := meta[field[0]]; val != "" {
			fmt.Fprintf(&extraMetaBuf, "<%s>%s</%s>\n", field[1], escapeXML(val), field[1])
		}
	}
	for _, calibreKey := range []string{"series", "series_index"} {
		if meta[calibreKey] != "" {
			fmt.Fprintf(&extraMetaBuf, "<meta name=\"calibre:%s\" content=\"%s\"/>\n", calibreKey, escapeXML(meta[calibreKey]))
		}
	}
	if coverOutName != "" {
		fmt.Fprintf(&extraMetaBuf, "<meta name=\"cover\" content=\"img%d\"/>\n", slices.Index(p.images, coverSrc))
	}

	opfXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="uid">%s</dc:identifier>
<dc:title>%s</dc:title>
<dc:language>%s</dc:language>
<meta property="dcterms:modified">%s</meta>
%s</metadata>
<manifest>
%s</manifest>
<spine toc="ncx">
%s</spine>
</package>
`, escapeXML(bookID), escapeXML(title), escapeXML(lang), modifiedTimestamp(), extraMetaBuf.String(), manifestBuf.String(), spineBuf.String())
	writer.writeText("OEBPS/content.opf", opfXML)

	// Step 7: Finalize archive and atomically move into place
	if writer.err != nil {
		return writer.err
	}
	if err := writer.zip.Close(); err != nil {
		return err
	}
	info, err := tmpFile.Stat()
	if err != nil {
		return err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpFile.Name(), outputPath); err != nil {
		return err
	}

	fmt.Printf("%s: %.2f MB, %d chapter files, %d images, %d fonts\n",
		outputPath, float64(info.Size())/1e6, len(chapters), len(p.images), len(fontFiles))
	if opt.JPEGQuality > 0 {
		fmt.Printf("%d images recompressed at quality %d\n", shrunkCount, opt.JPEGQuality)
	}
	for _, msg := range p.doc.Warn {
		fmt.Println("warning:", msg)
	}
	return nil
}
