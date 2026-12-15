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

	if err := unpack.Unpack(inPath, outDir, opt); err != nil {
		t.Fatal(err)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	want := "## FIRST\n\n::: epigraph\n\nEpigraph\n\n:::\n\nAn _italic_ word[^1]\n\n* * *\n\nNew scene"

	if !strings.Contains(got, want) || !strings.Contains(got, "[^1]: Footnote text") {
		t.Errorf("unexpected unpack output:\n%s", got)
	}
	if unpack.Unpack(inPath, outDir, opt) == nil {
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
		if err := pack.Pack(srcDir, outPath, pack.PackOptions{}); err != nil {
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
