package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"epubmd/internal/pack"
	"epubmd/internal/unpack"
	"image"
	"image/jpeg"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sampleMarkdown = `## One[^1]

Text and _italic_ **_bold italic_** word, 5 \* 3 and a\_b.\
\- after a line break is not a list

::: epigraph

Quote.

:::

\- dashed dialogue

- item
- two

| a | b |

* * *

---

### Subheading

End<sup>2</sup>.

`

func TestMarkdownRoundTrip(t *testing.T) {
	doc := markdown.ParseMD(sampleMarkdown)
	if len(doc.Warn) != 0 {
		t.Fatal(doc.Warn)
	}

	var firstOut strings.Builder
	markdown.WriteBlocks(&firstOut, doc.Blocks)

	reparsed := markdown.ParseMD(firstOut.String())
	var secondOut strings.Builder
	markdown.WriteBlocks(&secondOut, reparsed.Blocks)

	if firstOut.String() != secondOut.String() {
		t.Errorf("round-trip unstable:\n%s\n---\n%s", firstOut.String(), secondOut.String())
	}

	expectedSnippets := []string{
		"## One[^1]",
		"a\\_b.\\\n\\- after",
		"\\- dashed",
		"::: epigraph",
		"- item\n- two\n",
		"End<sup>2</sup>.",
	}
	for _, want := range expectedSnippets {
		if !strings.Contains(firstOut.String(), want) {
			t.Errorf("missing %q in:\n%s", want, firstOut.String())
		}
	}
}

func TestParseWarnings(t *testing.T) {
	doc := markdown.ParseMD("_unclosed\n\n::: quote\n\nx\n")
	if len(doc.Warn) != 2 {
		t.Errorf("expected 2 warnings, got: %v", doc.Warn)
	}
}

func writeTestZip(t *testing.T, zipPath string, files map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, content)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func messyBookFiles(encryptionXML string) map[string]string {
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Sample: Book</title><language>en</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/><item id="c" href="c.html" media-type="application/xhtml+xml"/>
<item id="s" href="s.css" media-type="text/css"/></manifest><spine><itemref idref="c"/><itemref idref="a"/></spine></package>`,
		"O/s.css":  `.it{font-style:italic} .dc{float:left;font-weight:bold} .ep{margin:1em 2em;font-style:italic}`,
		"O/c.html": `<html><body><p>Copyright notice</p></body></html>`,
		"O/a.html": `<html><head><title/></head><body><div class="ep"><p>Epigraph</p></div><h2>FIRST</h2>
<p><a id="p1"/><span class="dc">A</span>n <span class="it">italic</span> word<a href="#n1">1</a></p>
<p class="extract">New scene</p><aside id="n1"><p><a href="#x">1</a> Footnote text</p></aside></body></html>`,
	}
	if encryptionXML != "" {
		files["META-INF/encryption.xml"] = encryptionXML
	}
	return files
}

func TestUnpackMessy(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "m.epub")
	outDir := filepath.Join(dir, "m")

	writeTestZip(t, inPath, messyBookFiles(""))
	opt := unpack.Options{Map: map[string]string{"extract": "break"}}

	if _, err := unpack.Unpack(inPath, outDir, opt); err != nil {
		t.Fatal(err)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	want := "## FIRST\n\n::: epigraph\n\nEpigraph\n\n:::\n\nAn _italic_ word[^1]\n\n* * *\n\nNew scene"

	if !strings.Contains(got, want) || !strings.Contains(got, "[^1]: Footnote text") {
		t.Errorf("unexpected unpack output:\n%s", got)
	}
	if _, err := unpack.Unpack(inPath, outDir, opt); err == nil {
		t.Error("existing book.md should not be overwritten")
	}
}

func TestDRMRejected(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "d.epub")
	writeTestZip(t, inPath, messyBookFiles(`<encryption><EncryptedData><EncryptionMethod Algorithm="aes"/></EncryptedData></encryption>`))

	if _, err := epub.OpenBook(inPath); err == nil {
		t.Error("DRM-protected EPUB should be rejected")
	}
}

func generateNoiseJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = uint8(rand.IntN(256))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRecompress(t *testing.T) {
	data := generateNoiseJPEG(t)
	small, ok := pack.RecompressJPEG(data, 50)
	if !ok || len(small) >= len(data) {
		t.Fatal("expected recompressed JPEG to be smaller")
	}

	iccSegment := append([]byte{0xff, 0xd8, 0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	out, ok := pack.RecompressJPEG(append(iccSegment, data[2:]...), 50)
	if !ok || !bytes.HasPrefix(out, iccSegment) {
		t.Fatal("ICC color profile should be preserved")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
}

func TestPack(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")

	os.MkdirAll(filepath.Join(srcDir, "images"), 0o755)
	os.MkdirAll(filepath.Join(srcDir, "fonts"), 0o755)
	os.WriteFile(filepath.Join(srcDir, "images/k.jpg"), generateNoiseJPEG(t), 0o644)
	os.WriteFile(filepath.Join(srcDir, "fonts/X-BoldIt.otf"), []byte("font"), 0o644)

	mdContent := "---\ntitle: First & Last\nlanguage: en\ncover: images/k.jpg\n---\n\n# Part\n\n" + sampleMarkdown + "[^1]: Note.\n"
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(mdContent), 0o644)

	firstEPUB := filepath.Join(dir, "1.epub")
	secondEPUB := filepath.Join(dir, "2.epub")
	for _, outPath := range []string{firstEPUB, secondEPUB} {
		if _, err := pack.Pack(srcDir, outPath, pack.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if readTestFile(t, firstEPUB) != readTestFile(t, secondEPUB) {
		t.Error("packed EPUB output is not reproducible")
	}

	zr, err := zip.OpenReader(firstEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	if first := zr.File[0]; first.Name != "mimetype" || first.Method != zip.Store {
		t.Error("mimetype must be the first archive entry and stored uncompressed")
	}

	archivedFiles := map[string]string{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(r)
		r.Close()
		archivedFiles[f.Name] = string(data)

		if strings.HasSuffix(f.Name, ".xhtml") || strings.HasSuffix(f.Name, ".opf") || strings.HasSuffix(f.Name, ".ncx") {
			decoder := xml.NewDecoder(bytes.NewReader(data))
			for {
				if _, err := decoder.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", f.Name, err)
				}
			}
		}
	}

	requiredFiles := []string{
		"OEBPS/content.opf",
		"OEBPS/text/cover.xhtml",
		"OEBPS/text/toc.xhtml",
		"OEBPS/styles/style.css",
		"OEBPS/images/k.jpg",
		"OEBPS/fonts/X-BoldIt.otf",
	}
	for _, name := range requiredFiles {
		if _, ok := archivedFiles[name]; !ok {
			t.Errorf("missing expected file: %s", name)
		}
	}

	if !strings.Contains(archivedFiles["OEBPS/text/toc.xhtml"], "<ol>\n<li><a href=\"cover.xhtml\">First &amp; Last</a></li>") {
		t.Error("first TOC entry should be the book title:\n" + archivedFiles["OEBPS/text/toc.xhtml"])
	}
	if !strings.Contains(archivedFiles["OEBPS/styles/style.css"], "font-weight: bold; font-style: italic") {
		t.Error("expected bold italic @font-face rule in style.css")
	}
}

func TestBackMatter(t *testing.T) {
	doc := markdown.ParseMD("## Map\n\n# Part\n\n## 1\n\n## Epilogue\n\n## Index\n")
	unpack.PromoteBackMatter(doc.Blocks, "en")

	var levels []int
	for _, block := range doc.Blocks {
		levels = append(levels, block.Level)
	}
	want := []int{2, 1, 2, 1, 1}
	if !slices.Equal(levels, want) {
		t.Errorf("heading levels %v, expected %v", levels, want)
	}
}

func FuzzParseMD(f *testing.F) {
	f.Add(sampleMarkdown)
	f.Add("---\n:::\n[^a]: [^a]\n# [^a]\n| _ |\n")
	f.Fuzz(func(t *testing.T, s string) {
		doc := markdown.ParseMD(s)
		pack.NewPacker(doc).Chapters()
		var builder strings.Builder
		markdown.WriteBlocks(&builder, doc.Blocks)
	})
}

// unpackBody unpacks a one-file EPUB whose <body> is the given markup and returns
// book.md plus the (lower-cased) names found in images/.
func unpackBody(t *testing.T, body string, extraFiles map[string]string) (bookMD string, images []string) {
	t.Helper()
	dir := t.TempDir()
	inPath := filepath.Join(dir, "b.epub")
	outDir := filepath.Join(dir, "out")

	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title><language>tr</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"O/a.html": `<html><body>` + body + `</body></html>`,
	}
	maps.Copy(files, extraFiles)
	writeTestZip(t, inPath, files)

	if _, err := unpack.Unpack(inPath, outDir, unpack.Options{}); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(outDir, "images")); err == nil {
		for _, e := range entries {
			images = append(images, strings.ToLower(e.Name()))
		}
	}
	return readTestFile(t, filepath.Join(outDir, "book.md")), images
}

func TestUnpackNoteMarkers(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Bir</h2>
<p>A<a href="#n1">1</a> B<a href="#n2">2</a> C<a href="#n3">3</a>.</p>
<aside id="n1"><p>1914 yılında olmuştu.</p></aside>
<aside id="n2"><p><sup><a href="#r2">2</a></sup> Sup backlink.</p></aside>
<aside id="n3"><p><a href="#r3">3</a> Plain backlink.</p></aside>`, nil)

	for _, want := range []string{
		"[^1]: 1914 yılında olmuştu.", // a number that is real content must survive
		"[^2]: Sup backlink.",
		"[^3]: Plain backlink.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackImageNamesAreCaseInsensitiveUnique(t *testing.T) {
	_, images := unpackBody(t,
		`<h2>Bir</h2><p><img src="A/x.jpg"/></p><p>t</p><p><img src="B/X.jpg"/></p>`,
		map[string]string{"O/A/x.jpg": "a", "O/B/X.jpg": "b"})

	if len(images) != 2 || images[0] == images[1] {
		t.Errorf("x.jpg and X.jpg would collide on Windows/macOS, got %v", images)
	}
}

func TestUnpackTableTextNodesAreNotRows(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Bir</h2><table><tr><td>tr</td><td>td</td></tr></table>`, nil)
	if !strings.Contains(got, "| tr | td |\n\n") {
		t.Errorf("a cell whose text is \"tr\" must not create an extra empty row:\n%s", got)
	}
}

func TestPackFontSelection(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")
	os.MkdirAll(filepath.Join(srcDir, "fonts"), 0o755)
	for _, name := range []string{"Book-Light.ttf", "Book-Medium.ttf", "Book-Regular.ttf", "Book-Bold.ttf"} {
		os.WriteFile(filepath.Join(srcDir, "fonts", name), []byte("font"), 0o644)
	}
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte("---\ntitle: T\n---\n\n## One\n\nText.\n"), 0o644)

	outPath := filepath.Join(dir, "o.epub")
	if _, err := pack.Pack(srcDir, outPath, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var archived []string
	css := ""
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "OEBPS/fonts/") {
			archived = append(archived, filepath.Base(f.Name))
		}
		if f.Name == "OEBPS/styles/style.css" {
			r, _ := f.Open()
			data, _ := io.ReadAll(r)
			r.Close()
			css = string(data)
		}
	}

	slices.Sort(archived)
	if want := []string{"Book-Bold.ttf", "Book-Regular.ttf"}; !slices.Equal(archived, want) {
		t.Errorf("packaged fonts %v, want %v (Regular must beat Light/Medium; unused fonts are not packaged)", archived, want)
	}
	if !strings.Contains(css, "Book-Regular.ttf") || strings.Contains(css, "Book-Medium.ttf") {
		t.Errorf("unexpected @font-face rules:\n%s", css)
	}
}

func TestPackZipEntriesAreWellFormed(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte("---\ntitle: T\n---\n\n## One\n\nText.\n"), 0o644)

	outPath := filepath.Join(dir, "o.epub")
	if _, err := pack.Pack(srcDir, outPath, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		// A zero DOS date means "1980-00-00", which is not a real date.
		if y, m, d := f.Modified.Date(); y != 1980 || m != 1 || d != 1 {
			t.Errorf("%s: modified %v, want 1980-01-01", f.Name, f.Modified)
		}
	}
	if first := zr.File[0]; len(first.Extra) != 0 {
		t.Errorf("mimetype entry must not carry extra fields, got %d bytes", len(first.Extra))
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "in.epub")
	workDir := filepath.Join(dir, "work")
	outEPUB := filepath.Join(dir, "out.epub")

	opf := `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub-id">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
  <dc:title id="t1">The Way of Kings</dc:title>
  <dc:title id="t2">Book One</dc:title>
  <meta refines="#t2" property="title-type">subtitle</meta>
  <dc:creator>Brandon Sanderson</dc:creator>
  <dc:creator>Co-Author</dc:creator>
  <dc:contributor>Isaac Stewart</dc:contributor>
  <dc:language>en</dc:language>
  <dc:publisher>Tor Books</dc:publisher>
  <dc:date opf:event="modification">2022-01-01</dc:date>
  <dc:date opf:event="publication">2010-08-31</dc:date>
  <dc:identifier opf:scheme="ISBN">9780765326355</dc:identifier>
  <dc:identifier id="pub-id">urn:uuid:11111111-2222-3333-4444-555555555555</dc:identifier>
  <dc:subject>Fantasy</dc:subject>
  <dc:subject>Epic Fantasy</dc:subject>
  <dc:description>&lt;p&gt;Roshar is a world of stone and storms.&lt;/p&gt;&lt;p&gt;Tempests sweep&lt;br/&gt;the rocky terrain.&lt;/p&gt;</dc:description>
  <dc:rights>Copyright 2010</dc:rights>
  <dc:source>Print Edition</dc:source>
  <meta property="belongs-to-collection" id="c1">The Stormlight Archive</meta>
  <meta refines="#c1" property="collection-type">series</meta>
  <meta refines="#c1" property="group-position">1</meta>
  <meta name="calibre:rating" content="10"/>
  <meta name="calibre:title_sort" content="Way of Kings, The"/>
  <meta property="schema:accessMode">textual</meta>
  <meta property="rendition:layout">reflowable</meta>
  <meta name="Sigil version" content="1.9.0"/>
  <meta property="dcterms:modified">2020-01-01T00:00:00Z</meta>
</metadata>
<manifest><item id="ch" href="ch.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="ch"/></spine>
</package>`

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf":      opf,
		"OEBPS/ch.xhtml":         `<html><body><h2>Prologue</h2><p>Szeth wore white.</p></body></html>`,
	})

	if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
		t.Fatal(err)
	}

	md := readTestFile(t, filepath.Join(workDir, "book.md"))
	for _, want := range []string{
		"title: The Way of Kings\n",
		"subtitle: Book One\n",
		"author:\n  - Brandon Sanderson\n  - Co-Author\n",
		"contributor: Isaac Stewart\n",
		"series: The Stormlight Archive\n",
		"series_index: 1\n",
		"date: 2010-08-31\n",
		"tags:\n  - Fantasy\n  - Epic Fantasy\n",
		"description: |\n  Roshar is a world of stone and storms.\n\n  Tempests sweep\n  the rocky terrain.\n",
		"calibre:rating: 10\n",
		"schema:accessMode: textual\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in book.md:\n%s", want, md)
		}
	}
	for _, unwanted := range []string{"Sigil version", "rendition:layout", "dcterms:modified"} {
		if strings.Contains(md, unwanted) {
			t.Errorf("internal meta %q should not appear in book.md:\n%s", unwanted, md)
		}
	}

	if _, err := pack.Pack(workDir, outEPUB, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	// Re-open packed EPUB and verify all metadata survived the full round-trip.
	reopened, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	wantMeta := map[string][]string{
		"title":              {"The Way of Kings"},
		"subtitle":           {"Book One"},
		"author":             {"Brandon Sanderson", "Co-Author"},
		"contributor":        {"Isaac Stewart"},
		"language":           {"en"},
		"series":             {"The Stormlight Archive"},
		"series_index":       {"1"},
		"publisher":          {"Tor Books"},
		"date":               {"2010-08-31"},
		"identifier":         {"urn:uuid:11111111-2222-3333-4444-555555555555"},
		"identifiers":        {"9780765326355"},
		"tags":               {"Fantasy", "Epic Fantasy"},
		"description":        {"Roshar is a world of stone and storms.\n\nTempests sweep\nthe rocky terrain."},
		"rights":             {"Copyright 2010"},
		"source":             {"Print Edition"},
		"calibre:rating":     {"10"},
		"calibre:title_sort": {"Way of Kings, The"},
		"schema:accessMode":  {"textual"},
	}
	for key, want := range wantMeta {
		if got := reopened.Meta[key]; !slices.Equal(got, want) {
			t.Errorf("reopened Meta[%q] = %q, want %q", key, got, want)
		}
	}
}

func TestUnpackWrappedListItems(t *testing.T) {
	got, _ := unpackBody(t, `<h2>List</h2><ul>
<li><p>First item</p></li>
<li><p>Second line 1</p><p>Second line 2</p></li>
</ul><p>After list.</p>`, nil)

	want := "- First item\n- Second line 1\\\nSecond line 2\n\nAfter list."
	if !strings.Contains(got, want) {
		t.Errorf("wrapped <li><p> items should remain list items:\n%s", got)
	}
}

func TestEPUB3NavTOCWithoutNCX(t *testing.T) {
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "nav.epub")
	workDir := filepath.Join(dir, "work")

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package version="3.0"><metadata><title>Nav Book</title><language>en</language></metadata>
<manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="nav"/><itemref idref="c1"/></spine></package>`,
		"OEBPS/nav.xhtml": `<html><body><nav epub:type="toc"><ol><li><a href="c1.xhtml">Chapter From Nav</a></li></ol></nav></body></html>`,
		"OEBPS/c1.xhtml":  `<html><body><p>Opening paragraph without heading tag.</p></body></html>`,
	})

	if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(workDir, "book.md"))
	if !strings.Contains(got, "## Chapter From Nav\n\nOpening paragraph") {
		t.Errorf("expected heading injected from EPUB 3 nav.xhtml, got:\n%s", got)
	}
}

func TestHumanMarkdownInlineAndMultilineNotes(t *testing.T) {
	md := `---
title: Human Edits
language: en
---

## One

Text with __double underscore bold__, ***triple star***, ___triple underscore___, and *italic snake_case_var*[^1] plus[^2].

[^1]: Soft-wrapped footnote line one
line two.

[^2]: First footnote paragraph.

  Indented second footnote paragraph.

Body paragraph after footnotes.
`
	doc := markdown.ParseMD(md)
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}

	chapters := pack.NewPacker(doc).Chapters()
	if len(chapters) != 1 {
		t.Fatalf("expected 1 chapter, got %d", len(chapters))
	}

	// Verify via full pack round-trip into an EPUB archive.
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(md), 0o644)
	outEPUB := filepath.Join(dir, "out.epub")
	if _, err := pack.Pack(srcDir, outEPUB, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	book, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	chBytes, err := book.Read("OEBPS/text/ch001.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	xhtml := string(chBytes)

	for _, want := range []string{
		"<strong>double underscore bold</strong>",
		"<strong><em>triple star</em></strong>",
		"<strong><em>triple underscore</em></strong>",
		"<em>italic snake_case_var</em>",
		"<p>Body paragraph after footnotes.</p>",
		"Soft-wrapped footnote line one line two.",
		"First footnote paragraph.<br/>Indented second footnote paragraph.",
	} {
		if !strings.Contains(xhtml, want) {
			t.Errorf("missing %q in rendered XHTML:\n%s", want, xhtml)
		}
	}
}

func TestTablesWithHeadersPipesAndSeparators(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Tables</h2><table>
<thead><tr><th>Op</th><th>Syntax</th></tr></thead>
<tbody><tr><td>Pipe</td><td>a | b</td></tr></tbody>
</table>`, nil)

	wantMD := "| Op | Syntax |\n| --- | --- |\n| Pipe | a \\| b |\n"
	if !strings.Contains(got, wantMD) {
		t.Errorf("expected GFM header table with escaped pipe, got:\n%s", got)
	}

	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(got), 0o644)
	outEPUB := filepath.Join(dir, "out.epub")
	if _, err := pack.Pack(srcDir, outEPUB, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	book, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	chBytes, err := book.Read("OEBPS/text/ch001.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	xhtml := string(chBytes)
	if !strings.Contains(xhtml, "<tr><th>Op</th><th>Syntax</th></tr>") {
		t.Errorf("expected <th> header cells in:\n%s", xhtml)
	}
	if !strings.Contains(xhtml, "<tr><td>Pipe</td><td>a | b</td></tr>") {
		t.Errorf("expected uncorrupted literal '|' in cell:\n%s", xhtml)
	}
	if strings.Contains(xhtml, "<td>---</td>") {
		t.Errorf("GFM separator row must not render as data cells:\n%s", xhtml)
	}
}

func TestPackMultiFontFamilySelection(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")
	os.MkdirAll(filepath.Join(srcDir, "fonts"), 0o755)
	for _, name := range []string{
		"CinzelDecorative-Regular.otf",
		"JetBrainsMono-Regular.ttf",
		"Literata-Regular.ttf",
		"Literata-Italic.ttf",
	} {
		os.WriteFile(filepath.Join(srcDir, "fonts", name), []byte("font"), 0o644)
	}
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte("---\ntitle: T\n---\n\n## One\n\nText.\n"), 0o644)

	outEPUB := filepath.Join(dir, "o.epub")
	report, err := pack.Pack(srcDir, outEPUB, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Fonts != 2 {
		t.Errorf("expected 2 body family fonts packaged, got %d", report.Fonts)
	}

	book, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	cssBytes, err := book.Read("OEBPS/styles/style.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(cssBytes)
	if !strings.Contains(css, "Literata-Regular.ttf") || !strings.Contains(css, "Literata-Italic.ttf") {
		t.Errorf("expected Literata body family in CSS:\n%s", css)
	}
	if strings.Contains(css, "CinzelDecorative") || strings.Contains(css, "JetBrainsMono") {
		t.Errorf("decorative/mono fonts should not be chosen as body font:\n%s", css)
	}
}

func TestUnpackNoEmptyImagesDirAndNoProseFalsePositive(t *testing.T) {
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "b.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title><language>en</language></metadata>
<manifest>
  <item id="c" href="copyright.xhtml" media-type="application/xhtml+xml"/>
  <item id="a" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="i" href="ad.jpg" media-type="image/jpeg"/>
</manifest>
<spine><itemref idref="c"/><itemref idref="a"/></spine></package>`,
		"O/copyright.xhtml": `<html><body><p>Copyright</p><p><img src="ad.jpg"/></p></body></html>`,
		"O/ch1.xhtml":       `<html><body><h2>One</h2><p>Prose mentioning images/ad.jpg literally.</p></body></html>`,
		"O/ad.jpg":          "jpegbytes",
	})

	report, err := unpack.Unpack(inEPUB, outDir, unpack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Images != 0 {
		t.Errorf("expected 0 referenced images, got %d", report.Images)
	}
	if _, err := os.Stat(filepath.Join(outDir, "images")); !os.IsNotExist(err) {
		t.Errorf("images/ directory should not be created when 0 images are written")
	}

	// removed.md must not link to images that were never extracted.
	removed := readTestFile(t, filepath.Join(outDir, "removed.md"))
	if strings.Contains(removed, "images/") || !strings.Contains(removed, "[image]") {
		t.Errorf("removed.md should use an [image] placeholder, got:\n%s", removed)
	}
}

func TestUnpackMapHeadingActions(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "b.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title><language>en</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"O/a.html": `<html><body><p class="pt">Book One</p><p class="ch">First Chapter</p><p>Some prose.</p>
<p class="sub">A Subheading</p><p>More prose.</p></body></html>`,
	})
	opt := unpack.Options{Map: map[string]string{"pt": "h1", "ch": "h2", "sub": "h3"}}
	if _, err := unpack.Unpack(inPath, outDir, opt); err != nil {
		t.Fatal(err)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{"\n# Book One\n", "\n## First Chapter\n", "\n### A Subheading\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestOrderedListsCodeAndImageAlt(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Tech</h2>
<ol><li>First step</li><li>Second with <code>x := `+"`y`"+`</code></li></ol>
<ul><li>Bullet</li></ul>
<p>1. Plain numbered sentence.</p>
<pre>func main() {
    println("hi")
}</pre>
<p><img src="map.jpg" alt="World [Map]"/></p>`,
		map[string]string{"O/map.jpg": "imgbytes"})

	for _, want := range []string{
		"1. First step\n2. Second with `` x := `y` ``\n\n- Bullet\n",
		`1\. Plain numbered sentence.`,
		"```\nfunc main() {\n    println(\"hi\")\n}\n```",
		`![World \[Map\]](images/map.jpg)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in unpacked Markdown:\n%s", want, got)
		}
	}

	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	os.MkdirAll(filepath.Join(srcDir, "images"), 0o755)
	os.WriteFile(filepath.Join(srcDir, "images", "map.jpg"), []byte("imgbytes"), 0o644)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte(got), 0o644)

	outEPUB := filepath.Join(dir, "out.epub")
	if _, err := pack.Pack(srcDir, outEPUB, pack.Options{}); err != nil {
		t.Fatal(err)
	}

	book, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	chBytes, err := book.Read("OEBPS/text/ch001.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	xhtml := string(chBytes)
	for _, want := range []string{
		"<ol>\n<li>First step</li>\n<li>Second with <code>x := `y`</code></li>\n</ol>",
		"<ul>\n<li>Bullet</li>\n</ul>",
		"<p>1. Plain numbered sentence.</p>",
		"<pre><code>func main() {\n    println(&#34;hi&#34;)\n}</code></pre>",
		`<img src="../images/map.jpg" alt="World [Map]"/>`,
	} {
		if !strings.Contains(xhtml, want) {
			t.Errorf("missing %q in packed XHTML:\n%s", want, xhtml)
		}
	}
}

func TestNonManifestCoverDescendantCSSAndI18n(t *testing.T) {
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "de.epub")
	workDir := filepath.Join(dir, "work")
	outEPUB := filepath.Join(dir, "out.epub")

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Roman</title><language>de-DE</language></metadata>
<manifest>
  <item id="s" href="s.css" media-type="text/css"/>
  <item id="tp" href="titlepage.xhtml" media-type="application/xhtml+xml"/>
  <item id="imp" href="impressum.xhtml" media-type="application/xhtml+xml"/>
  <item id="p1" href="p1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
  <item id="ep" href="ep.xhtml" media-type="application/xhtml+xml"/>
  <item id="img" href="cover.jpg" media-type="image/jpeg"/>
</manifest>
<spine><itemref idref="tp"/><itemref idref="imp"/><itemref idref="p1"/><itemref idref="c1"/><itemref idref="ep"/></spine></package>`,
		"O/s.css":           `.epi p { font-style: italic; margin: 1em 2em }`,
		"O/titlepage.xhtml": `<html><body><div><svg><image xlink:href="cover.jpg"/></svg></div></body></html>`,
		"O/impressum.xhtml": `<html><body><p>Impressum &amp; Copyright</p></body></html>`,
		"O/p1.xhtml":        `<html><body><h1 class="part">Teil I</h1></body></html>`,
		"O/c1.xhtml":        `<html><body><p style="font-size: x-large">Kapitel 1</p><div class="epi"><p>Motto</p></div><p>Text.</p></body></html>`,
		"O/ep.xhtml":        `<html><body><h2>Nachwort</h2><p>Ende.</p></body></html>`,
		"O/cover.jpg":       "jpgbytes",
	})

	if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
		t.Fatal(err)
	}

	md := readTestFile(t, filepath.Join(workDir, "book.md"))
	for _, want := range []string{
		"cover: images/cover.jpg\n",
		"# Teil I\n",
		"## Kapitel 1\n\n::: epigraph\n\nMotto\n\n:::\n",
		"# Nachwort\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in book.md:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Impressum") {
		t.Errorf("German impressum boilerplate should move to removed.md:\n%s", md)
	}

	if _, err := pack.Pack(workDir, outEPUB, pack.Options{}); err != nil {
		t.Fatal(err)
	}
	reopened, err := epub.OpenBook(outEPUB)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	tocBytes, err := reopened.Read("OEBPS/text/toc.xhtml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tocBytes), "<h2>Inhalt</h2>") {
		t.Errorf("expected localized German TOC heading 'Inhalt', got:\n%s", string(tocBytes))
	}
}

func TestUnpackEmptyAnchorParagraphIsNotSceneBreak(t *testing.T) {
	got, _ := unpackBody(t, `<h2>One</h2>
<p>First paragraph.</p>
<p><a id="p1"/></p>
<p><span id="pg2"></span></p>
<p>Second paragraph.</p>
<p>&nbsp;</p>
<p>Third paragraph.</p>
<p><br/></p>
<p>Fourth paragraph.</p>`, nil)

	if strings.Contains(got, "First paragraph.\n\n* * *\n\nSecond paragraph.") {
		t.Errorf("anchor-only <p> must not create a scene break:\n%s", got)
	}
	if !strings.Contains(got, "First paragraph.\n\nSecond paragraph.") {
		t.Errorf("expected adjacent paragraphs without fake break:\n%s", got)
	}
	if !strings.Contains(got, "Second paragraph.\n\n* * *\n\nThird paragraph.\n\n* * *\n\nFourth paragraph.") {
		t.Errorf("intentional <p>&nbsp;</p> and <p><br/></p> breaks must remain:\n%s", got)
	}
}

func TestUnpackFootnoteImagesTablesAndOrdinals(t *testing.T) {
	got, images := unpackBody(t, `<h2>Tarih</h2>
<p>A<a href="#n1">1</a> B<a href="#n2">2</a> C<a href="#n3">3</a> D<a href="#n4">4</a> E<a href="#n5">5</a> F<a href="#n6">6</a>.</p>
<aside id="n1"><p>2. Dünya Savaşı sırasında.</p></aside>
<aside id="n2"><p><a href="#r2">2</a> 2. Dünya Savaşı sırasında.</p></aside>
<aside id="n3"><p><a href="#r3">3.</a> Noktalı geri bağlantı.</p></aside>
<aside id="n4"><p><a href="#r4">4</a>. Dışarıda nokta.</p></aside>
<aside id="n5"><p>Bakınız:</p><p><img src="fig.jpg" alt="Şema"/></p></aside>
<aside id="n6"><table><tr><th>Yıl</th><th>Olay</th></tr><tr><td>1914</td><td>Başlangıç</td></tr></table></aside>`,
		map[string]string{"O/fig.jpg": "jpgbytes"})

	if !slices.Equal(images, []string{"fig.jpg"}) {
		t.Errorf("expected fig.jpg extracted, got %v", images)
	}
	for _, want := range []string{
		"[^1]: 2. Dünya Savaşı sırasında.",
		"[^2]: 2. Dünya Savaşı sırasında.",
		"[^3]: Noktalı geri bağlantı.",
		"[^4]: Dışarıda nokta.",
		"[^5]: Bakınız:\\\n  ![Şema](images/fig.jpg)",
		"[^6]: Yıl | Olay\\\n  1914 | Başlangıç",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackPerDocumentCSSScope(t *testing.T) {
	dir := t.TempDir()
	inEPUB := filepath.Join(dir, "scoped.epub")
	workDir := filepath.Join(dir, "work")

	writeTestZip(t, inEPUB, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Scoped</title><language>en</language></metadata>
<manifest>
  <item id="s1" href="title.css" media-type="text/css"/>
  <item id="s2" href="book.css" media-type="text/css"/>
  <item id="p1" href="intro.xhtml" media-type="application/xhtml+xml"/>
  <item id="p2" href="ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="p1"/><itemref idref="p2"/></spine></package>`,
		"O/title.css": `p { text-align: center }`,
		"O/book.css":  `.em { font-style: italic }`,
		"O/intro.xhtml": `<html><head><link rel="stylesheet" href="title.css"/><style>p { font-weight: bold }</style></head>
<body><h2>Intro</h2><p>Centered bold intro.</p></body></html>`,
		"O/ch1.xhtml": `<html><head><link rel="stylesheet" href="book.css"/></head>
<body><h2>Chapter 1</h2><p>Plain <span class="em">prose</span> here.</p></body></html>`,
	})

	if _, err := unpack.Unpack(inEPUB, workDir, unpack.Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(workDir, "book.md"))
	if !strings.Contains(got, "## Intro\n\n::: center\n\n**Centered bold intro.**\n\n:::") {
		t.Errorf("intro.xhtml should use its own title.css and <style>:\n%s", got)
	}
	if !strings.Contains(got, "## Chapter 1\n\nPlain _prose_ here.") {
		t.Errorf("title.css / intro <style> leaked into ch1.xhtml:\n%s", got)
	}
}
