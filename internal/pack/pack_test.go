package pack

import (
	"archive/zip"
	"bytes"
	"epumb/internal/epub"
	"epumb/internal/markdown"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/tiff"
)

func readEntry(t *testing.T, zr *zip.ReadCloser, name string) string {
	t.Helper()
	for _, f := range zr.File {
		if f.Name == name {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			data, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
	}
	t.Fatalf("entry %s not found in zip", name)
	return ""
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
	if _, err := Pack(srcDir, outPath, Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var archived []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "OEBPS/fonts/") {
			archived = append(archived, filepath.Base(f.Name))
		}
	}
	slices.Sort(archived)
	if want := []string{"Book-Bold.ttf", "Book-Regular.ttf"}; !slices.Equal(archived, want) {
		t.Errorf("packaged fonts %v, want %v", archived, want)
	}
	css := readEntry(t, zr, "OEBPS/styles/style.css")
	if !strings.Contains(css, "Book-Regular.ttf") || strings.Contains(css, "Book-Medium.ttf") {
		t.Errorf("unexpected @font-face rules:\n%s", css)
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
	report, err := Pack(srcDir, outEPUB, Options{})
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

func TestPackZipEntriesAreWellFormed(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte("---\ntitle: T\n---\n\n## One\n\nText.\n"), 0o644)

	outPath := filepath.Join(dir, "o.epub")
	if _, err := Pack(srcDir, outPath, Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if y, m, d := f.Modified.Date(); y != 1980 || m != 1 || d != 1 {
			t.Errorf("%s: modified %v, want 1980-01-01", f.Name, f.Modified)
		}
	}
	if first := zr.File[0]; len(first.Extra) != 0 {
		t.Errorf("mimetype entry must not carry extra fields, got %d bytes", len(first.Extra))
	}
}

func TestPackRTLAndLandmarksAndA11yAndNCXDepth(t *testing.T) {
	cases := []struct {
		name      string
		meta      string
		body      string
		wantRTL   bool
		wantDepth string
		wantTOCH  string
	}{
		{
			name:      "Arabic auto RTL with depth 2",
			meta:      "title: كتاب\nlanguage: ar\na11y:certifiedBy: Tester\nschema:accessMode: textual\n",
			body:      "# الجزء الأول\n\n## الفصل الأول\n\nمرحبا[^1].\n\n[^1]: هامش.\n",
			wantRTL:   true,
			wantDepth: `content="2"`,
			wantTOCH:  "الفهرس",
		},
		{
			name:      "Hebrew auto RTL with depth 1",
			meta:      "title: ספר\nlanguage: he\n",
			body:      "## פרק\n\nשלום.\n",
			wantRTL:   true,
			wantDepth: `content="1"`,
			wantTOCH:  "תוכן עניינים",
		},
		{
			name:      "Persian auto RTL",
			meta:      "title: کتاب\nlanguage: fa\n",
			body:      "## فصل\n\nسلام.\n",
			wantRTL:   true,
			wantDepth: `content="1"`,
			wantTOCH:  "فهرست مطالب",
		},
		{
			name:      "Explicit LTR overrides Arabic",
			meta:      "title: Kitab\nlanguage: ar\ndirection: ltr\n",
			body:      "## One\n\nText.\n",
			wantRTL:   false,
			wantDepth: `content="1"`,
			wantTOCH:  "الفهرس",
		},
		{
			name:      "Explicit RTL overrides English",
			meta:      "title: Book\nlanguage: en\ndirection: rtl\n",
			body:      "## One\n\nText.\n",
			wantRTL:   true,
			wantDepth: `content="1"`,
			wantTOCH:  "Contents",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "src")
			os.MkdirAll(src, 0o755)
			os.WriteFile(filepath.Join(src, "book.md"), []byte("---\n"+tc.meta+"---\n\n"+tc.body), 0o644)
			out := filepath.Join(dir, "out.epub")
			if _, err := Pack(src, out, Options{}); err != nil {
				t.Fatal(err)
			}

			zr, err := zip.OpenReader(out)
			if err != nil {
				t.Fatal(err)
			}
			defer zr.Close()

			opf := readEntry(t, zr, "OEBPS/content.opf")
			if strings.Contains(opf, `page-progression-direction="rtl"`) != tc.wantRTL {
				t.Errorf("OPF RTL mismatch (want %v):\n%s", tc.wantRTL, opf)
			}
			if tc.name == "Explicit LTR overrides Arabic" && !strings.Contains(opf, `page-progression-direction="ltr"`) {
				t.Errorf("expected explicit LTR attribute in OPF:\n%s", opf)
			}
			if strings.Contains(opf, `name="direction"`) {
				t.Errorf("direction should not be emitted as <meta name=\"direction\">:\n%s", opf)
			}
			if strings.Contains(tc.meta, "a11y:certifiedBy") && !strings.Contains(opf, `<meta property="a11y:certifiedBy">Tester</meta>`) {
				t.Errorf("a11y: metadata must use property= attribute:\n%s", opf)
			}

			ch := readEntry(t, zr, "OEBPS/text/ch001.xhtml")
			if strings.Contains(ch, `dir="rtl"`) != tc.wantRTL {
				t.Errorf("XHTML dir=\"rtl\" mismatch (want %v):\n%s", tc.wantRTL, ch)
			}
			if tc.name == "Explicit LTR overrides Arabic" && !strings.Contains(ch, `dir="ltr"`) {
				t.Errorf("expected explicit dir=\"ltr\" in XHTML:\n%s", ch)
			}
			if strings.Contains(tc.body, "[^1]") {
				noteCh := readEntry(t, zr, "OEBPS/text/ch002.xhtml")
				if !strings.Contains(noteCh, `role="doc-noteref"`) || !strings.Contains(noteCh, `role="doc-footnote"`) {
					t.Errorf("missing ARIA footnote roles:\n%s", noteCh)
				}
			}

			nav := readEntry(t, zr, "OEBPS/text/toc.xhtml")
			if !strings.Contains(nav, tc.wantTOCH) || !strings.Contains(nav, `role="doc-toc"`) || !strings.Contains(nav, `epub:type="landmarks"`) || !strings.Contains(nav, `epub:type="bodymatter"`) {
				t.Errorf("unexpected nav.xhtml:\n%s", nav)
			}

			ncx := readEntry(t, zr, "OEBPS/toc.ncx")
			if !strings.Contains(ncx, `name="dtb:depth" `+tc.wantDepth) || !strings.Contains(ncx, `dtb:totalPageCount`) {
				t.Errorf("unexpected toc.ncx:\n%s", ncx)
			}
		})
	}
}

func TestPackWindowsBackslashImagePath(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(filepath.Join(src, "images"), 0o755)
	os.WriteFile(filepath.Join(src, "images", "fig.jpg"), generateNoiseJPEG(t), 0o644)
	os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Win\n---\n\n## One\n\n![Fig](images\\fig.jpg)\n"), 0o644)
	out := filepath.Join(dir, "out.epub")
	report, err := Pack(src, out, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Images != 1 {
		t.Errorf("expected 1 image, got %d", report.Images)
	}
}

func TestPackErrorsAndWarnings(t *testing.T) {
	t.Run("bad output ext", func(t *testing.T) {
		if _, err := Pack(t.TempDir(), filepath.Join(t.TempDir(), "out.zip"), Options{}); err == nil {
			t.Error("expected error for non-.epub output")
		}
	})
	t.Run("missing book.md", func(t *testing.T) {
		if _, err := Pack(t.TempDir(), filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for missing book.md")
		}
	})
	t.Run("missing title", func(t *testing.T) {
		src := t.TempDir()
		os.WriteFile(filepath.Join(src, "book.md"), []byte("---\nlanguage: en\n---\n\n## One\n"), 0o644)
		if _, err := Pack(src, filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for missing title")
		}
	})
	t.Run("empty content", func(t *testing.T) {
		src := t.TempDir()
		os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Empty\n---\n"), 0o644)
		if _, err := Pack(src, filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for empty content")
		}
	})
	t.Run("missing image", func(t *testing.T) {
		src := t.TempDir()
		os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Img\n---\n\n![x](images/missing.jpg)\n"), 0o644)
		if _, err := Pack(src, filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for missing image")
		}
	})
	t.Run("unsupported image format", func(t *testing.T) {
		src := t.TempDir()
		os.MkdirAll(filepath.Join(src, "images"), 0o755)
		os.WriteFile(filepath.Join(src, "images", "pic.bmp"), []byte("bmp"), 0o644)
		os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Img\n---\n\n![x](images/pic.bmp)\n"), 0o644)
		if _, err := Pack(src, filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for unsupported image extension")
		}
	})
	t.Run("invalid font filename", func(t *testing.T) {
		src := t.TempDir()
		os.MkdirAll(filepath.Join(src, "fonts"), 0o755)
		os.WriteFile(filepath.Join(src, "fonts", "Bad Name.ttf"), []byte("font"), 0o644)
		os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Font\n---\n\n## One\n\nHi.\n"), 0o644)
		if _, err := Pack(src, filepath.Join(t.TempDir(), "out.epub"), Options{}); err == nil {
			t.Error("expected error for font filename with spaces")
		}
	})
	t.Run("warnings for footnotes and unknown wrap", func(t *testing.T) {
		doc := markdown.ParseMD("## One\n\nRef[^missing].\n\n::: weird\n\nText.\n\n:::\n\n[^unused]: Never used.\n")
		p := newPacker(doc)
		p.chapters()
		joined := strings.Join(p.doc.Warn, "\n")
		for _, want := range []string{"undefined footnote: [^missing]", "unused footnote skipped: [^unused]", "unknown block type ::: weird"} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing warning %q in:\n%s", want, joined)
			}
		}
	})
}

func TestPackFromZipArchive(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "input.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("book.md")
	io.WriteString(w, "---\ntitle: From Zip\nlanguage: en\n---\n\n## One\n\nHello zip.\n")
	zw.Close()
	f.Close()

	out := filepath.Join(dir, "out.epub")
	report, err := Pack(zipPath, out, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Chapters != 1 {
		t.Errorf("expected 1 chapter, got %d", report.Chapters)
	}

	wrappedZip := filepath.Join(dir, "wrapped.zip")
	f2, err := os.Create(wrappedZip)
	if err != nil {
		t.Fatal(err)
	}
	zw2 := zip.NewWriter(f2)
	w2, _ := zw2.Create("book/book.md")
	io.WriteString(w2, "---\ntitle: Wrapped\nlanguage: en\n---\n\n## One\n\n![Pic](images/pic.jpg)\n")
	wi, _ := zw2.Create("book/images/pic.jpg")
	wi.Write(generateNoiseJPEG(t))
	wm, _ := zw2.Create("__MACOSX/book/._book.md")
	io.WriteString(wm, "junk")
	zw2.Close()
	f2.Close()

	nestedOut := filepath.Join(dir, "sub", "dir", "wrapped.epub")
	report2, err := Pack(wrappedZip, nestedOut, Options{})
	if err != nil {
		t.Fatalf("wrapped zip pack into missing parent dirs failed: %v", err)
	}
	if report2.Chapters != 1 || report2.Images != 1 {
		t.Errorf("unexpected wrapped zip report: %+v", report2)
	}
}

func TestPackSingleDCDateLocalizedLandmarksAndFontsFileError(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "images.jpg"), generateNoiseJPEG(t), 0o644)
	os.WriteFile(filepath.Join(src, "book.md"), []byte("---\ntitle: Kitap\nlanguage: tr\ncover: images.jpg\ndate:\n  - \"\"\n  - 2021-01-01\n  - 2022-01-01\n---\n\n## Bir\n\nMerhaba.\n"), 0o644)
	out := filepath.Join(dir, "out.epub")
	if _, err := Pack(src, out, Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	opf := readEntry(t, zr, "OEBPS/content.opf")
	if got := strings.Count(opf, "<dc:date>"); got != 1 || !strings.Contains(opf, "<dc:date>2021-01-01</dc:date>") {
		t.Errorf("expected single non-empty <dc:date>2021-01-01</dc:date>, got count=%d:\n%s", got, opf)
	}
	nav := readEntry(t, zr, "OEBPS/text/toc.xhtml")
	if !strings.Contains(nav, ">Kapak</a>") || !strings.Contains(nav, ">Başlangıç</a>") || !strings.Contains(nav, ">İçindekiler</a>") {
		t.Errorf("expected localized Turkish landmarks:\n%s", nav)
	}

	// Regular file named "fonts" should return an error instead of being silently ignored.
	badSrc := filepath.Join(dir, "bad")
	os.MkdirAll(badSrc, 0o755)
	os.WriteFile(filepath.Join(badSrc, "fonts"), []byte("not a dir"), 0o644)
	os.WriteFile(filepath.Join(badSrc, "book.md"), []byte("---\ntitle: T\n---\n\n## One\n\nHi.\n"), 0o644)
	if _, err := Pack(badSrc, filepath.Join(dir, "bad.epub"), Options{}); err == nil {
		t.Error("expected error when fonts is a regular file")
	}
}

func TestPackBlocksMetadataAndSummary(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(filepath.Join(src, "images"), 0o755)
	os.WriteFile(filepath.Join(src, "images", "pic.jpg"), generateNoiseJPEG(t), 0o644)

	md := `---
title: Blocks Book
language:
  - en
  - de
custom_meta: val
schema:accessMode: textual
---

## One

- alpha
- beta

1. first
2. second

` + "```" + `
line <1>
line 2
` + "```" + `

| A | B |
| --- | --- |
| 1 | 2 |

* * *

![Pic](images/pic.jpg)
`
	os.WriteFile(filepath.Join(src, "book.md"), []byte(md), 0o644)
	out := filepath.Join(dir, "out.epub")
	report, err := Pack(src, out, Options{})
	if err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	ch := readEntry(t, zr, "OEBPS/text/ch001.xhtml")
	for _, want := range []string{"<ul>", "<li>alpha</li>", "<ol>", "<li>first</li>", "<pre><code>line &lt;1&gt;\nline 2</code></pre>", "<th>A</th>", "<td>1</td>", `class="break"`, `src="../images/pic.jpg"`} {
		if !strings.Contains(ch, want) {
			t.Errorf("missing %q in ch001.xhtml:\n%s", want, ch)
		}
	}
	opf := readEntry(t, zr, "OEBPS/content.opf")
	for _, want := range []string{"<dc:language>de</dc:language>", `<meta name="custom_meta" content="val"/>`, `<meta property="schema:accessMode">textual</meta>`} {
		if !strings.Contains(opf, want) {
			t.Errorf("missing %q in content.opf:\n%s", want, opf)
		}
	}

	var summary strings.Builder
	report.JPEGQuality = 80
	report.RecompressedImages = 1
	report.Warnings = []string{"sample warning"}
	report.WriteSummary(&summary)
	for _, want := range []string{"Packed -> ", "1 chapters, 1 images, 0 fonts", "1 recompressed (quality 80)", "Warnings (1):\n  - sample warning"} {
		if !strings.Contains(summary.String(), want) {
			t.Errorf("WriteSummary missing %q:\n%s", want, summary.String())
		}
	}
}

func TestPackNestedListsStartLinksAndStrike(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "book.md"), []byte(`---
title: Lists & Links
language: en
---

## One

See [Site](https://example.com) and ~~old~~.

5. Five
  - Sub A
  - Sub B
6. Six
`), 0o644)

	out := filepath.Join(dir, "out.epub")
	if _, err := Pack(src, out, Options{}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	ch := readEntry(t, zr, "OEBPS/text/ch001.xhtml")
	for _, want := range []string{
		`<a href="https://example.com">Site</a>`,
		`<s>old</s>`,
		`<ol start="5">`,
		"<li>Five\n<ul>\n<li>Sub A</li>\n<li>Sub B</li>\n</ul>\n</li>\n<li>Six</li>\n</ol>",
	} {
		if !strings.Contains(ch, want) {
			t.Errorf("missing %q in ch001.xhtml:\n%s", want, ch)
		}
	}

	// HTML comments are stripped from prose (preserving closing-line text) and kept inside code blocks.
	src2 := filepath.Join(dir, "src2")
	os.MkdirAll(src2, 0o755)
	os.WriteFile(filepath.Join(src2, "book.md"), []byte("---\ntitle: Comments\nlanguage: en\n---\n\n## One\n\n<!-- hidden note -->\n\n<!--\nmulti\n--> After comment.\n\nVisible<!-- inline --> text.\n\n```\n<!-- in code -->\n```\n"), 0o644)
	out2 := filepath.Join(dir, "out2.epub")
	if _, err := Pack(src2, out2, Options{}); err != nil {
		t.Fatal(err)
	}
	zr2, err := zip.OpenReader(out2)
	if err != nil {
		t.Fatal(err)
	}
	defer zr2.Close()
	ch2 := readEntry(t, zr2, "OEBPS/text/ch001.xhtml")
	if strings.Contains(ch2, "hidden note") || strings.Contains(ch2, "<!-- inline -->") {
		t.Errorf("HTML comment leaked into XHTML:\n%s", ch2)
	}
	if !strings.Contains(ch2, "<p>After comment.</p>") || !strings.Contains(ch2, "Visible text.") || !strings.Contains(ch2, "&lt;!-- in code --&gt;") {
		t.Errorf("expected closing-line text, visible prose, and preserved code comment in XHTML:\n%s", ch2)
	}

	// Unclosed HTML comments (block or inline) must fail Pack instead of silently dropping/corrupting text.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"unclosed block", "## One\n\n<!-- unclosed\n-- >\n\n## Two\n\nText.\n"},
		{"unclosed inline", "## One\n\nHello <!-- unclosed\n"},
	} {
		badDir := filepath.Join(dir, tc.name)
		os.MkdirAll(badDir, 0o755)
		os.WriteFile(filepath.Join(badDir, "book.md"), []byte("---\ntitle: Bad\nlanguage: en\n---\n\n"+tc.body), 0o644)
		if _, err := Pack(badDir, filepath.Join(dir, tc.name+".epub"), Options{}); err == nil || !strings.Contains(err.Error(), "unclosed <!-- comment") {
			t.Errorf("%s: expected unclosed comment error, got %v", tc.name, err)
		}
	}
}

func TestPackConvertsTIFFToPNG(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "book")
	os.MkdirAll(filepath.Join(srcDir, "images"), 0o755)

	var tiffBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{10, 20, 30, 255})
	if err := tiff.Encode(&tiffBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(srcDir, "images", "scan.tiff"), tiffBuf.Bytes(), 0o644)
	os.WriteFile(filepath.Join(srcDir, "book.md"), []byte("---\ntitle: TIFF Book\nlanguage: en\n---\n\n## One\n\n![Scan](images/scan.tiff)\n"), 0o644)

	out := filepath.Join(dir, "out.epub")
	if _, err := Pack(srcDir, out, Options{}); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	opf := readEntry(t, zr, "OEBPS/content.opf")
	if !strings.Contains(opf, `href="images/scan.png" media-type="image/png"`) {
		t.Errorf("expected PNG manifest item in OPF:\n%s", opf)
	}
	if strings.Contains(opf, "image/tiff") {
		t.Errorf("unexpected image/tiff in OPF:\n%s", opf)
	}
	ch := readEntry(t, zr, "OEBPS/text/ch001.xhtml")
	if !strings.Contains(ch, `src="../images/scan.png"`) {
		t.Errorf("expected PNG img src in ch001.xhtml:\n%s", ch)
	}
	pngData := readEntry(t, zr, "OEBPS/images/scan.png")
	if _, err := png.Decode(strings.NewReader(pngData)); err != nil {
		t.Errorf("packed scan.png is not valid PNG: %v", err)
	}
}
