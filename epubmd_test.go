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
	small, ok := epub.RecompressJPEG(data, 50)
	if !ok || len(small) >= len(data) {
		t.Fatal("expected recompressed JPEG to be smaller")
	}

	iccSegment := append([]byte{0xff, 0xd8, 0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	out, ok := epub.RecompressJPEG(append(iccSegment, data[2:]...), 50)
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
