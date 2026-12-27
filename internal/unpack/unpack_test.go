package unpack

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/tiff"
)

func TestUnpackMessyAndNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "m.epub")
	outDir := filepath.Join(dir, "m")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Sample: Book</title><language>en</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/><item id="c" href="c.html" media-type="application/xhtml+xml"/>
<item id="s" href="s.css" media-type="text/css"/></manifest><spine><itemref idref="c"/><itemref idref="a"/></spine></package>`,
		"O/s.css":  `.it{font-style:italic} .dc{float:left;font-weight:bold} .ep{margin:1em 2em;font-style:italic}`,
		"O/c.html": `<html><body><p>Copyright notice</p></body></html>`,
		"O/a.html": `<html><head><title/></head><body><div class="ep"><p>Epigraph</p></div><h2>FIRST</h2>
<p><a id="p1"/><span class="dc">A</span>n <span class="it">italic</span> word<a href="#n1">1</a></p>
<p class="extract">New scene</p><aside id="n1"><p><a href="#x">1</a> Footnote text</p></aside></body></html>`,
	})
	opt := Options{Map: map[string]string{"extract": "break"}}

	if _, err := Unpack(inPath, outDir, opt); err != nil {
		t.Fatal(err)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	want := "## FIRST\n\n::: epigraph\n\nEpigraph\n\n:::\n\nAn _italic_ word[^1]\n\n* * *\n\nNew scene"

	if !strings.Contains(got, want) || !strings.Contains(got, "[^1]: Footnote text") {
		t.Errorf("unexpected unpack output:\n%s", got)
	}
	if _, err := Unpack(inPath, outDir, opt); err == nil {
		t.Error("existing book.md should not be overwritten")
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

func TestUnpackTableNestedAndBlockCells(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Bir</h2>
<table><tr><td>tr</td><td>td</td></tr></table>
<table>
<tr><td><p>First</p><p>Second</p></td><td><table><tr><td>Inner</td></tr></table></td></tr>
</table>`, nil)

	if !strings.Contains(got, "| tr | td |\n\n") {
		t.Errorf("a cell whose text is \"tr\" must not create an extra empty row:\n%s", got)
	}
	if !strings.Contains(got, "| First Second |") {
		t.Errorf("block children inside <td> must be space-separated:\n%s", got)
	}
	if strings.Contains(got, "\n| Inner |") {
		t.Errorf("nested <table> rows must not be duplicated into outer table:\n%s", got)
	}

	hidden, _ := unpackBody(t, `<h2>Table</h2><table>
<tr><td>Show</td><td style="display:none">HideCell</td></tr>
<tr style="display:none"><td>HideRow</td><td>Gone</td></tr>
</table>`, nil)
	if !strings.Contains(hidden, "| Show |\n") || strings.Contains(hidden, "HideCell") || strings.Contains(hidden, "HideRow") {
		t.Errorf("hidden table row/cell must be skipped:\n%s", hidden)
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

func TestUnpackMidBookShortChapterNotDroppedAsTitlePage(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "mid.epub")
	outDir := filepath.Join(dir, "out")
	longBody := strings.Repeat("This is substantial body prose filling the first chapter. ", 20)

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Storm</title><language>en</language></metadata>
<manifest>
  <item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c2" href="c2.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
		"O/c1.xhtml": `<html><body><h2>One</h2><p>` + longBody + `</p></body></html>`,
		"O/c2.xhtml": `<html><body><h2>Storm</h2><p>Storm</p></body></html>`,
	})

	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	if !strings.Contains(got, "## Storm\n\nStorm") {
		t.Errorf("mid-book short chapter matching title word must NOT be dropped:\n%s", got)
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

func TestUnpackNoEmptyImagesDirAndRemovedPlaceholder(t *testing.T) {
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

	report, err := Unpack(inEPUB, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Images != 0 {
		t.Errorf("expected 0 referenced images, got %d", report.Images)
	}
	if _, err := os.Stat(filepath.Join(outDir, "images")); !os.IsNotExist(err) {
		t.Errorf("images/ directory should not be created when 0 images are written")
	}

	removed := readTestFile(t, filepath.Join(outDir, "removed.md"))
	if strings.Contains(removed, "images/") || !strings.Contains(removed, "[image]") {
		t.Errorf("removed.md should use an [image] placeholder, got:\n%s", removed)
	}
}

func TestUnpackMapHeadingActionsAndPerDocCSS(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "b.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title><language>en</language></metadata><manifest>
<item id="s1" href="title.css" media-type="text/css"/>
<item id="s2" href="book.css" media-type="text/css"/>
<item id="p1" href="intro.xhtml" media-type="application/xhtml+xml"/>
<item id="p2" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="p1"/><itemref idref="p2"/></spine></package>`,
		"O/title.css":   `p { text-align: center }`,
		"O/book.css":    `.em { font-style: italic }`,
		"O/intro.xhtml": `<html><head><link rel="stylesheet" href="title.css"/><style>p { font-weight: bold }</style></head><body><h2>Intro</h2><p>Centered bold intro.</p></body></html>`,
		"O/ch1.xhtml":   `<html><head><link rel="stylesheet" href="book.css"/></head><body><p class="pt">Book One</p><p class="ch">First Chapter</p><p>Plain <span class="em">prose</span> here.</p><p class="sub">A Subheading</p><p>More.</p></body></html>`,
	})
	opt := Options{Map: map[string]string{"pt": "h1", "ch": "h2", "sub": "h3"}}
	if _, err := Unpack(inPath, outDir, opt); err != nil {
		t.Fatal(err)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"## Intro\n\n::: center\n\n**Centered bold intro.**\n\n:::",
		"\n# Book One\n",
		"\n## First Chapter\n",
		"Plain _prose_ here.",
		"\n### A Subheading\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackRTLEPUBSetsDirection(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "ar.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf":                `<package version="3.0"><metadata><dc:title>كتاب</dc:title><dc:language>ar</dc:language></metadata><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/><item id="s" href="s.css" media-type="text/css"/></manifest><spine page-progression-direction="rtl"><itemref idref="c"/></spine></package>`,
		"O/s.css":                `body { text-align: right; }`,
		"O/c.xhtml":              `<html><head><link rel="stylesheet" href="s.css"/></head><body><h2>الفصل الأول</h2><p>مرحبا بالعالم.</p><p class="force-right">يدوي.</p></body></html>`,
	})
	if _, err := Unpack(inPath, outDir, Options{Map: map[string]string{"force-right": "right"}}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	if !strings.Contains(got, "direction: rtl\n") {
		t.Errorf("expected direction: rtl in frontmatter:\n%s", got)
	}
	if strings.Contains(got, "::: right\n\nمرحبا بالعالم.") {
		t.Errorf("RTL body text-align: right must not wrap prose in ::: right:\n%s", got)
	}
	if !strings.Contains(got, "::: right\n\nيدوي.\n\n:::") {
		t.Errorf("explicit -map class=right should still work in RTL books:\n%s", got)
	}
}

func TestUnpackExtensionlessAndUnsupportedImagesAndImageOnlyTOC(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "imgs.epub")
	outDir := filepath.Join(dir, "out")

	var tiffBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{10, 20, 30, 255})
	if err := tiff.Encode(&tiffBuf, img, nil); err != nil {
		t.Fatal(err)
	}

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><dc:title>Imgs</dc:title><dc:language>en</dc:language></metadata>
<manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="c1" href="map.xhtml" media-type="application/xhtml+xml"/>
  <item id="i1" href="img001" media-type="image/jpeg"/>
  <item id="i2" href="bad.bmp" media-type="image/bmp"/>
  <item id="i3" href="scan.tiff" media-type="image/tiff"/>
  <item id="i4" href="corrupt.tiff" media-type="image/tiff"/>
</manifest>
<spine><itemref idref="nav"/><itemref idref="c1"/><itemref idref="c1"/></spine></package>`,
		"O/nav.xhtml":    `<html><body><nav epub:type="toc"><ol><li><a href="map.xhtml">World Map</a></li></ol></nav></body></html>`,
		"O/map.xhtml":    `<html><body><p><img src="img001" alt="Map"/></p><p><img src="scan.tiff" alt="Scan"/></p><p><img src="corrupt.tiff" alt="Corrupt"/></p><p><img src="bad.bmp" alt="Bad"/></p></body></html>`,
		"O/img001":       "\xff\xd8\xff\xe0jpeg",
		"O/scan.tiff":    tiffBuf.String(),
		"O/corrupt.tiff": "II*\x00corrupt",
		"O/bad.bmp":      "BMbytes",
	})

	report, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Images != 2 {
		t.Errorf("expected 2 supported images, got %d (warnings: %v)", report.Images, report.Warnings)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	if strings.Count(got, "## World Map") != 1 {
		t.Errorf("expected image-only chapter TOC heading exactly once (deduped spine):\n%s", got)
	}
	if !strings.Contains(got, "![Map](images/img001.jpg)") || !strings.Contains(got, "![Scan](images/scan.png)") {
		t.Errorf("expected .jpg and converted .png images in book.md:\n%s", got)
	}
	pngBytes, err := os.ReadFile(filepath.Join(outDir, "images", "scan.png"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Errorf("converted scan.png is not valid PNG: %v", err)
	}
	if strings.Contains(got, "bad.bmp") || strings.Contains(got, "corrupt.tiff") {
		t.Errorf("unsupported/corrupt images should be skipped:\n%s", got)
	}
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{[]byte("\xff\xd8\xff\xe0jpeg"), ".jpg"},
		{[]byte("\x89PNG\r\n\x1a\npng"), ".png"},
		{[]byte("GIF89agif"), ".gif"},
		{[]byte("RIFF1234WEBPwebp"), ".webp"},
		{[]byte("II*\x00tiff"), ".tiff"},
		{[]byte("MM\x00*tiff"), ".tiff"},
		{[]byte("\xef\xbb\xbf<?xml version=\"1.0\"?><svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"), ".svg"},
		{[]byte("BMbytes"), ""},
	} {
		if ext := detectImageExt(tc.data); ext != tc.want {
			t.Errorf("detectImageExt(%q) = %q, want %q", tc.data, ext, tc.want)
		}
	}
}

func makePNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{10, 20, 30, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestUnpackNoSmallImagesAndFontsAndSummary(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "assets.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"META-INF/encryption.xml": `<encryption><EncryptedData>
<EncryptionMethod Algorithm="http://www.idpf.org/2008/embedding"/>
<CipherData><CipherReference URI="O/fonts/Locked.otf"/></CipherData>
</EncryptedData></encryption>`,
		"O/b.opf": `<package><metadata><title>Assets</title><language>en</language></metadata>
<manifest>
  <item id="cp" href="copyright.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="small" href="ornament.png" media-type="image/png"/>
  <item id="big" href="photo.png" media-type="image/png"/>
  <item id="f1" href="fonts/Clear.otf" media-type="font/otf"/>
  <item id="f2" href="fonts/Locked.otf" media-type="font/otf"/>
</manifest>
<spine><itemref idref="cp"/><itemref idref="c1"/></spine></package>`,
		"O/copyright.xhtml":  `<html><body><p class="removed-only">Copy 1</p><p class="removed-only">Copy 2</p></body></html>`,
		"O/ch1.xhtml":        `<html><body><h2>One</h2><p><img src="ornament.png" alt="dot"/></p><p><img src="photo.png" alt="pic"/></p><p class="unknown">A</p><p class="unknown">B</p></body></html>`,
		"O/ornament.png":     makePNG(t, 40, 40),
		"O/photo.png":        makePNG(t, 120, 120),
		"O/fonts/Clear.otf":  "clearfont",
		"O/fonts/Locked.otf": "obfuscatedfont",
	})

	report, err := Unpack(inPath, outDir, Options{NoSmall: true, Fonts: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Images != 1 {
		t.Errorf("NoSmall should keep only >80px image, got %d", report.Images)
	}
	if report.Fonts != 1 {
		t.Errorf("expected 1 un-obfuscated font extracted, got %d", report.Fonts)
	}
	if !strings.Contains(strings.Join(report.Warnings, "\n"), "skipped obfuscated font: Locked.otf") {
		t.Errorf("expected obfuscated font warning, got %v", report.Warnings)
	}
	if _, err := os.Stat(filepath.Join(outDir, "fonts", "Clear.otf")); err != nil {
		t.Errorf("expected Clear.otf extracted: %v", err)
	}

	for _, cls := range report.UnknownClasses {
		if cls.Name == "removed-only" {
			t.Errorf("unknown class from removed boilerplate page leaked into report: %+v", report.UnknownClasses)
		}
	}

	var summary strings.Builder
	report.WriteSummary(&summary)
	for _, want := range []string{"Unpacked -> ", "1 images, 1 fonts", "Removed -> ", "copyright.xhtml (filename)", "Source    : sha256:", "kept as plain text", "unknown", "Warnings (1):"} {
		if !strings.Contains(summary.String(), want) {
			t.Errorf("WriteSummary missing %q:\n%s", want, summary.String())
		}
	}

	// isSceneBreak positive and negative checks.
	if !isSceneBreak("* * *") || !isSceneBreak("◊") || !isSceneBreak("⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂") {
		t.Error("expected ornament strings to match isSceneBreak")
	}
	if isSceneBreak("ooo") || isSceneBreak(strings.Repeat("*", 30)) {
		t.Error("expected plain 'ooo' and >24-char strings not to match isSceneBreak")
	}
}

func TestUnpackTableOnlyChapterAndUnicodeSceneBreak(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "tbl.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><dc:title>Tables</dc:title><dc:language>en</dc:language></metadata>
<manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="t1" href="tbl.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="nav"/><itemref idref="t1"/></spine></package>`,
		"O/nav.xhtml": `<html><body><nav epub:type="toc"><ol><li><a href="tbl.xhtml">Data Table</a></li></ol></nav></body></html>`,
		"O/tbl.xhtml": `<html><body><table><tr><th>K</th><th>V</th></tr><tr><td>A</td><td>1</td></tr></table><p>⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂ ⁂</p><p>After.</p></body></html>`,
	})
	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{"## Data Table", "| K | V |", "* * *"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackCaptionLinksStartListNestedListStrikeAndMathML(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "rich.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><dc:title>Rich</dc:title><dc:language>en</dc:language></metadata>
<manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="c1"/></spine></package>`,
		"O/c1.xhtml": `<html><body><h2>One</h2>
<p>Visit <a href="https://example.com">Example</a>, <s>struck</s>, <span style="text-decoration: line-through">css-struck</span>.</p>
<p>Formula: <math><msup><mi>x</mi><mn>2</mn></msup></math></p>
<ol start="5"><li>Five</li><li>Six<ul><li>Sub</li></ul></li></ol>
<table><caption>Table 1: Data</caption><tr><th>A</th></tr><tr><td>1</td></tr></table>
</body></html>`,
	})

	rep, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Warnings, "\n"), "MathML formula simplified") {
		t.Errorf("expected MathML warning, got %v", rep.Warnings)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"[Example](https://example.com)",
		"~~struck~~",
		"~~css-struck~~",
		"x<sup>2</sup>",
		"5. Five\n6. Six\n  - Sub",
		"Table 1: Data\n\n| A |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackEpigraphPreservesInlineItalics(t *testing.T) {
	got, _ := unpackBody(t, `<style>.epigraph { font-style: italic } .ep { margin: 1em 2em; font-style: italic }</style>
<h2>One</h2>
<div class="epigraph"><p>Plain epigraph.</p><p>Rowell’s <em>The Piebald Conspiracy</em></p><p><em>Whole italic.</em></p></div>
<div class="ep"><p>Inset with <em>emphasis</em>.</p></div>
<p>Body.</p>`, nil)

	want := "::: epigraph\n\nPlain epigraph.\n\nRowell’s _The Piebald Conspiracy_\n\n_Whole italic._\n\nInset with _emphasis_.\n\n:::"
	if !strings.Contains(got, want) {
		t.Errorf("expected %q in:\n%s", want, got)
	}
}
