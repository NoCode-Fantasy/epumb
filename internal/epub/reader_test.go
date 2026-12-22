package epub

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeZip(t *testing.T, zipPath string, files map[string]string) {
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
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReadNavWithSelfClosingTitle(t *testing.T) {
	epubPath := filepath.Join(t.TempDir(), "nav.epub")
	writeZip(t, epubPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package version="3.0"><metadata><title>Nav</title></metadata>
<manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="c1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="nav"/><itemref idref="c1"/></spine></package>`,
		"OEBPS/nav.xhtml": `<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head><title/></head>
<body><nav epub:type="toc"><ol><li><a href="text/ch1.xhtml">Chapter One</a><ol><li><a href="text/ch2.xhtml">Sub</a></li></ol></li></ol></nav></body>
</html>`,
		"OEBPS/text/ch1.xhtml": `<html><body><p>Body</p></body></html>`,
		"OEBPS/text/ch2.xhtml": `<html><body><p>Child</p></body></html>`,
	})

	book, err := OpenBook(epubPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if got := book.TOC["OEBPS/text/ch1.xhtml"]; got != "Chapter One" {
		t.Errorf("TOC[OEBPS/text/ch1.xhtml] = %q, want %q", got, "Chapter One")
	}
	if !book.TOCParts["OEBPS/text/ch1.xhtml"] || book.TOCParts["OEBPS/text/ch2.xhtml"] {
		t.Errorf("unexpected TOCParts: %v", book.TOCParts)
	}
}

func TestOpenBookNCXAndFontObfuscation(t *testing.T) {
	epubPath := filepath.Join(t.TempDir(), "obf.epub")
	writeZip(t, epubPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"META-INF/encryption.xml": `<encryption>
<EncryptedData>
  <EncryptionMethod Algorithm="http://www.idpf.org/2008/embedding"/>
  <CipherData><CipherReference URI="OEBPS/fonts/Book%20Regular.otf"/></CipherData>
</EncryptedData></encryption>`,
		"OEBPS/content.opf": `<package version="2.0"><metadata><dc:title>Book</dc:title><meta name="cover" content="cov"/></metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="cov" href="img/cover.jpg" media-type="image/jpeg"/>
  <item id="f1" href="fonts/Book%20Regular.otf" media-type="font/otf"/>
</manifest>
<spine toc="ncx"><itemref idref="c1"/></spine></package>`,
		"OEBPS/toc.ncx":                `<ncx><navMap><navPoint id="n1"><navLabel><text>First</text></navLabel><content src="ch1.xhtml#top"/></navPoint></navMap></ncx>`,
		"OEBPS/ch1.xhtml":              `<html><body><p>Hi</p></body></html>`,
		"OEBPS/img/cover.jpg":          "jpg",
		"OEBPS/fonts/Book Regular.otf": "font",
	})

	book, err := OpenBook(epubPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if book.Cover != "OEBPS/img/cover.jpg" {
		t.Errorf("Cover = %q", book.Cover)
	}
	if book.TOC["OEBPS/ch1.xhtml"] != "First" {
		t.Errorf("TOC = %v", book.TOC)
	}
	if !book.Scrambled["OEBPS/fonts/Book Regular.otf"] {
		t.Errorf("expected obfuscated font to be marked in Scrambled: %v", book.Scrambled)
	}
}

func TestDRMRejected(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "drm.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml":  `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"META-INF/encryption.xml": `<encryption><EncryptedData><EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#aes128-cbc"/></EncryptedData></encryption>`,
		"O/b.opf":                 `<package><metadata><title>Locked</title><language>en</language></metadata><manifest><item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"O/a.html":                `<html><body><p>Secret</p></body></html>`,
	})
	if _, err := OpenBook(inPath); err == nil {
		t.Error("DRM-protected EPUB should be rejected")
	}
}

func TestAdobeFontObfuscationAllowed(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "adobe.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"META-INF/encryption.xml": `<encryption><EncryptedData>
<EncryptionMethod Algorithm="http://ns.adobe.com/pdf/enc#RC"/>
<CipherData><CipherReference URI="O/fonts/Ad.otf"/></CipherData>
</EncryptedData></encryption>`,
		"O/b.opf": `<package><metadata><title>Adobe</title><language>en</language></metadata>
<manifest><item id="a" href="a.html" media-type="application/xhtml+xml"/><item id="f" href="fonts/Ad.otf" media-type="font/otf"/></manifest>
<spine><itemref idref="a"/></spine></package>`,
		"O/a.html":       `<html><body><p>Text</p></body></html>`,
		"O/fonts/Ad.otf": "obfuscated",
	})
	book, err := OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if !book.Scrambled["O/fonts/Ad.otf"] {
		t.Errorf("expected Adobe-obfuscated font in Scrambled: %v", book.Scrambled)
	}
}

func TestExpandSelfClosingXHTML(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"non-void self close", `<title/><a id="x"/>`, `<title></title><a id="x"></a>`},
		{"void tags untouched", `<br/><img src="a.jpg"/><hr/><source src="x"/>`, `<br/><img src="a.jpg"/><hr/><source src="x"/>`},
		{"quoted slash-gt ignored", `<a title="foo/>" href="bar">hi</a>`, `<a title="foo/>" href="bar">hi</a>`},
		{"single-quoted slash-gt ignored", `<a data-x='1/>2'/>`, `<a data-x='1/>2'></a>`},
		{"comment untouched", `<!-- <a/> --><p/>`, `<!-- <a/> --><p></p>`},
		{"cdata untouched", `<![CDATA[<a/>]]><div/>`, `<![CDATA[<a/>]]><div></div>`},
		{"namespaced tag", `<svg:path d="M0 0"/>`, `<svg:path d="M0 0"></svg:path>`},
	}
	for _, tc := range cases {
		got := string(expandSelfClosingXHTML([]byte(tc.in)))
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWindowsBackslashPathsAndURLContainer(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "win.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path=" My%20OPF\content.opf "/></rootfiles></container>`,
		"My OPF\\content.opf": `<package><metadata><dc:title>Win</dc:title></metadata>
<manifest><item id="c1" href="text\ch1.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="c1"/></spine></package>`,
		"My OPF\\text\\ch1.xhtml": `<html><body><p>Hello Windows</p></body></html>`,
	})
	book, err := OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if !slices.Equal(book.Spine, []string{"My OPF/text/ch1.xhtml"}) {
		t.Errorf("Spine = %v", book.Spine)
	}
	data, err := book.Read(book.Spine[0])
	if err != nil || !strings.Contains(string(data), "Hello Windows") {
		t.Errorf("Read spine failed: %q, %v", data, err)
	}
}

func TestRTLDetectionFromOPFAndPackage(t *testing.T) {
	// Case 1: spine page-progression-direction="rtl"
	p1 := filepath.Join(t.TempDir(), "rtl1.epub")
	writeZip(t, p1, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf":                `<package version="3.0"><metadata><dc:title>كتاب</dc:title><dc:language>ar</dc:language></metadata><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine page-progression-direction="rtl"><itemref idref="c"/></spine></package>`,
		"O/c.xhtml":              `<html><body><p>نص</p></body></html>`,
	})
	b1, err := OpenBook(p1)
	if err != nil {
		t.Fatal(err)
	}
	defer b1.Close()
	if b1.MetaValue("direction") != "rtl" {
		t.Errorf("expected direction=rtl from spine PPD, got %q", b1.MetaValue("direction"))
	}

	// Case 2: package dir="rtl"
	p2 := filepath.Join(t.TempDir(), "rtl2.epub")
	writeZip(t, p2, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf":                `<package version="3.0" dir="rtl"><metadata><dc:title>ספר</dc:title><dc:language>he</dc:language></metadata><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`,
		"O/c.xhtml":              `<html><body><p>טקסט</p></body></html>`,
	})
	b2, err := OpenBook(p2)
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	if b2.MetaValue("direction") != "rtl" {
		t.Errorf("expected direction=rtl from package dir, got %q", b2.MetaValue("direction"))
	}

	// Case 3: Arabic EPUB explicitly marked LTR keeps direction=ltr override.
	p3 := filepath.Join(t.TempDir(), "rtl_override_ltr.epub")
	writeZip(t, p3, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf":                `<package version="3.0"><metadata><dc:title>كتاب</dc:title><dc:language>ar</dc:language></metadata><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine page-progression-direction="ltr"><itemref idref="c"/></spine></package>`,
		"O/c.xhtml":              `<html><body><p>نص</p></body></html>`,
	})
	b3, err := OpenBook(p3)
	if err != nil {
		t.Fatal(err)
	}
	defer b3.Close()
	if b3.MetaValue("direction") != "ltr" {
		t.Errorf("expected direction=ltr override for Arabic EPUB, got %q", b3.MetaValue("direction"))
	}

	// Case 4: English EPUB with explicit ltr leaves direction unset to avoid frontmatter noise.
	p4 := filepath.Join(t.TempDir(), "en_ltr.epub")
	writeZip(t, p4, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf":                `<package version="3.0"><metadata><dc:title>Book</dc:title><dc:language>en</dc:language></metadata><manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine page-progression-direction="ltr"><itemref idref="c"/></spine></package>`,
		"O/c.xhtml":              `<html><body><p>Text</p></body></html>`,
	})
	b4, err := OpenBook(p4)
	if err != nil {
		t.Fatal(err)
	}
	defer b4.Close()
	if b4.MetaValue("direction") != "" {
		t.Errorf("expected empty direction for LTR-language EPUB, got %q", b4.MetaValue("direction"))
	}
}

func TestNCXFallbackViaSpineTOCAttrAndMetadata(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "ncx.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf": `<package version="3.0" unique-identifier="uid">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title id="t1">Main</dc:title>
  <dc:title id="t2">Sub</dc:title>
  <meta refines="#t2" property="title-type">subtitle</meta>
  <dc:creator>Author One</dc:creator>
  <dc:creator>Author Two</dc:creator>
  <dc:language>en</dc:language>
  <dc:language>fr</dc:language>
  <dc:identifier id="uid">urn:uuid:1234</dc:identifier>
  <dc:identifier>978-0-00-000000-0</dc:identifier>
  <dc:description>&lt;p&gt;Para 1.&lt;/p&gt;&lt;p&gt;Para 2.&lt;br/&gt;Line 2.&lt;/p&gt;</dc:description>
  <meta property="schema:accessMode">textual</meta>
  <meta property="a11y:certifiedBy">Example</meta>
  <meta property="belongs-to-collection" id="col">Saga</meta>
  <meta refines="#col" property="collection-type">series</meta>
  <meta refines="#col" property="group-position">3</meta>
</metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine toc="ncx"><itemref idref="c1"/></spine></package>`,
		"O/toc.ncx":   `<ncx><navMap><navPoint id="n1"><navLabel><text>Fallback Label</text></navLabel><content src="ch1.xhtml"/></navPoint></navMap></ncx>`,
		"O/ch1.xhtml": `<html><body><p>Body</p></body></html>`,
	})
	book, err := OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if book.TOC["O/ch1.xhtml"] != "Fallback Label" {
		t.Errorf("NCX fallback failed: %v", book.TOC)
	}
	if book.MetaValue("subtitle") != "Sub" || book.MetaValue("series") != "Saga" || book.MetaValue("series_index") != "3" {
		t.Errorf("unexpected meta: %+v", book.Meta)
	}
	if book.MetaValue("a11y:certifiedBy") != "Example" || book.MetaValue("schema:accessMode") != "textual" {
		t.Errorf("accessibility meta missing: %+v", book.Meta)
	}
	if !slices.Equal(book.Meta["language"], []string{"en", "fr"}) {
		t.Errorf("languages = %v", book.Meta["language"])
	}
	if want := "Para 1.\n\nPara 2.\nLine 2."; book.MetaValue("description") != want {
		t.Errorf("description = %q, want %q", book.MetaValue("description"), want)
	}
}

func TestResolveAndUniqueName(t *testing.T) {
	file, frag := Resolve("OEBPS/text/ch1.xhtml", "../images/my%20pic.jpg#fig1")
	if file != "OEBPS/images/my pic.jpg" || frag != "fig1" {
		t.Errorf("Resolve = (%q, %q)", file, frag)
	}
	file, frag = Resolve("OEBPS/text/ch1.xhtml", "#fn1")
	if file != "OEBPS/text/ch1.xhtml" || frag != "fn1" {
		t.Errorf("same-file Resolve = (%q, %q)", file, frag)
	}
	file, frag = Resolve(`OEBPS\text\ch1.xhtml`, `..\images\x.jpg#p1`)
	if file != "OEBPS/images/x.jpg" || frag != "p1" {
		t.Errorf("backslash Resolve = (%q, %q)", file, frag)
	}

	used := map[string]bool{}
	a := UniqueName(used, "Cover Pic!", ".jpg")
	b := UniqueName(used, "cover_pic_", ".jpg")
	if a != "Cover_Pic_.jpg" || b != "cover_pic_-2.jpg" {
		t.Errorf("UniqueName = %q, %q", a, b)
	}
	if SafeName("") != "file" {
		t.Errorf("SafeName empty fallback failed: %q", SafeName(""))
	}
	if SafeName("!!!") != "___" {
		t.Errorf("SafeName(!!!) = %q, want ___", SafeName("!!!"))
	}
	if got := SafeName("kapak_ö"); got != "kapak__" {
		t.Errorf("SafeName(kapak_ö) = %q, want kapak__", got)
	}
	for _, reserved := range []string{"CON", "nul", "com1", "LPT9"} {
		if got := SafeName(reserved); got != "_"+reserved {
			t.Errorf("SafeName(%q) = %q, want %q", reserved, got, "_"+reserved)
		}
	}
	if ImageExtForMIME("image/jpeg; charset=binary") != ".jpg" || ImageExtForMIME("IMAGE/WEBP") != ".webp" || ImageExtForMIME("image/tiff") != ".tiff" {
		t.Errorf("ImageExtForMIME failed")
	}
	if !IsRTL("", "ar-EG") || IsRTL("ltr", "ar") || !IsRTL("rtl", "en") {
		t.Errorf("IsRTL logic failed")
	}
}

func TestCoverEmptyIDAndMIMENormalizationAndMetaKeySanitization(t *testing.T) {
	inPath := filepath.Join(t.TempDir(), "edge.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="/O/c.opf"/></rootfiles></container>`,
		"O/c.opf": `<package version="3.0" unique-identifier="uid">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>Edge</dc:title>
  <dc:identifier id="uid">id-1</dc:identifier>
  <meta name="bad key" content="drop"/>
  <meta name="evil&#10;---&#10;x" content="drop"/>
  <meta name="good:key-1.0_a" content="keep"/>
  <meta property="schema:accessMode">textual</meta>
  <meta property="bad prop">drop</meta>
</metadata>
<manifest>
  <item id="" href="img/noid.png" media-type="IMAGE/PNG; charset=binary"/>
  <item id="s" href="style.css" media-type="TEXT/CSS; charset=utf-8"/>
  <item id="ncx" href="toc.ncx" media-type="Application/X-DTBNCX+XML; charset=utf-8"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/></spine></package>`,
		"O/toc.ncx":      `<ncx><navMap><navPoint id="n1"><navLabel><text>Ch 1</text></navLabel><content src="ch1.xhtml"/></navPoint></navMap></ncx>`,
		"O/ch1.xhtml":    `<html><body><p>Body</p></body></html>`,
		"O/style.css":    `p { color: black }`,
		"O/img/noid.png": "png",
	})

	book, err := OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if book.Cover != "" {
		t.Errorf("image with empty id must not become cover when no cover meta exists, got %q", book.Cover)
	}
	if !slices.Equal(book.CSS, []string{"O/style.css"}) {
		t.Errorf("CSS MIME with charset not detected: %v", book.CSS)
	}
	if book.TOC["O/ch1.xhtml"] != "Ch 1" {
		t.Errorf("NCX MIME with charset/case not detected: %v", book.TOC)
	}
	if book.MediaTypes["O/img/noid.png"] != "image/png" {
		t.Errorf("MediaTypes = %v", book.MediaTypes)
	}
	if book.MetaValue("good:key-1.0_a") != "keep" || book.MetaValue("schema:accessMode") != "textual" {
		t.Errorf("valid meta keys dropped: %+v", book.Meta)
	}
	for _, bad := range []string{"bad key", "evil\n---\nx", "bad prop"} {
		if _, exists := book.Meta[bad]; exists {
			t.Errorf("unsafe meta key %q should have been ignored", bad)
		}
	}
}

func TestResolveRootRelativeParseXHTMLBOMAndCoverHref(t *testing.T) {
	gotFile, gotFrag := Resolve("OEBPS/text/ch1.xhtml", "/OEBPS/images/pic.jpg#p1")
	if gotFile != "OEBPS/images/pic.jpg" || gotFrag != "p1" {
		t.Errorf("Resolve root-relative = (%q, %q), want (OEBPS/images/pic.jpg, p1)", gotFile, gotFrag)
	}

	doc, err := ParseXHTML([]byte("\xef\xbb\xbf<html><body><p>BOM</p></body></html>"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nodePlainText(doc), "BOM") {
		t.Errorf("ParseXHTML dropped BOM-prefixed body text: %q", nodePlainText(doc))
	}

	inPath := filepath.Join(t.TempDir(), "cover_href.epub")
	writeZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/c.opf"/></rootfiles></container>`,
		"O/c.opf": `<package version="2.0"><metadata><dc:title>Cov</dc:title><meta name="cover" content="images/cover.jpg"/></metadata>
<manifest>
  <item id="cov-id" href="images/cover.jpg" media-type="image/jpeg"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/></spine></package>`,
		"O/images/cover.jpg": "jpg",
		"O/ch1.xhtml":        `<html><body><p>Text</p></body></html>`,
	})
	book, err := OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if book.Cover != "O/images/cover.jpg" {
		t.Errorf("EPUB 2 cover href match failed: got %q, want O/images/cover.jpg", book.Cover)
	}
}
