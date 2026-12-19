package epub

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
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
<body><nav epub:type="toc"><ol><li><a href="text/ch1.xhtml">Chapter One</a></li></ol></nav></body>
</html>`,
		"OEBPS/text/ch1.xhtml": `<html><body><p>Body</p></body></html>`,
	})

	book, err := OpenBook(epubPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	if got := book.TOC["OEBPS/text/ch1.xhtml"]; got != "Chapter One" {
		t.Errorf("TOC[OEBPS/text/ch1.xhtml] = %q, want %q", got, "Chapter One")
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
		"OEBPS/toc.ncx": `<ncx><navMap><navPoint id="n1"><navLabel><text>First</text></navLabel><content src="ch1.xhtml#top"/></navPoint></navMap></ncx>`,
		"OEBPS/ch1.xhtml": `<html><body><p>Hi</p></body></html>`,
		"OEBPS/img/cover.jpg": "jpg",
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

func TestResolveAndUniqueName(t *testing.T) {
	file, frag := Resolve("OEBPS/text/ch1.xhtml", "../images/my%20pic.jpg#fig1")
	if file != "OEBPS/images/my pic.jpg" || frag != "fig1" {
		t.Errorf("Resolve = (%q, %q)", file, frag)
	}
	file, frag = Resolve("OEBPS/text/ch1.xhtml", "#fn1")
	if file != "OEBPS/text/ch1.xhtml" || frag != "fn1" {
		t.Errorf("same-file Resolve = (%q, %q)", file, frag)
	}

	used := map[string]bool{}
	a := UniqueName(used, "Cover Pic!", ".jpg")
	b := UniqueName(used, "cover_pic_", ".jpg")
	if a != "Cover_Pic_.jpg" || b != "cover_pic_-2.jpg" {
		t.Errorf("UniqueName = %q, %q", a, b)
	}
}
