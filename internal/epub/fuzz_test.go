package epub

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"
)

// zipBytes builds an in-memory zip; fuzz targets avoid disk I/O, which is very slow on Windows.
func zipBytes(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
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
	return buf.Bytes()
}

func FuzzExpandSelfClosingXHTML(f *testing.F) {
	f.Add([]byte(`<html><head><title/></head><body><a id="x"/><p>t<br/>u</p></body></html>`))
	f.Add([]byte(`<!-- <a/> --><![CDATA[<b/>]]><p title="a/>b"/><img src='x'/>`))
	f.Add([]byte(`<a`))
	f.Add([]byte(`<a b="unterminated/>`))
	f.Add([]byte(`<!--`))
	f.Add([]byte(`</a/><?xml version="1.0"?><!DOCTYPE html>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		out := expandSelfClosingXHTML(data)
		if !bytes.ContainsRune(data, '<') && !bytes.Equal(out, data) {
			t.Fatalf("input without tags changed: %q -> %q", data, out)
		}
		_, _ = ParseXHTML(data)
	})
}

// FuzzOpenBook feeds arbitrary container, OPF, nav, and NCX documents through OpenBook.
// It must never panic or hang; returning an error is fine.
func FuzzOpenBook(f *testing.F) {
	f.Add(
		`<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		`<package version="3.0" unique-identifier="id"><metadata><title>T</title><identifier id="id">x</identifier></metadata>
<manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
<item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine toc="ncx" page-progression-direction="rtl"><itemref idref="nav"/><itemref idref="c1"/></spine></package>`,
		`<html><body><nav epub:type="toc"><ol><li><a href="ch1.xhtml">One</a></li></ol></nav></body></html>`,
		`<ncx><navMap><navPoint><navLabel><text>One</text></navLabel><content src="ch1.xhtml#a"/><navPoint/></navPoint></navMap></ncx>`,
		``,
	)
	f.Add(`<container><rootfiles><rootfile full-path="%2e%2e/x.opf"/></rootfiles></container>`, `<package>`, `<nav>`, `<ncx>`,
		`<encryption><EncryptedData><EncryptionMethod Algorithm="http://www.idpf.org/2008/embedding"/><CipherData><CipherReference URI="../f.otf"/></CipherData></EncryptedData></encryption>`)
	f.Fuzz(func(t *testing.T, container, opf, nav, ncx, encryption string) {
		files := map[string]string{
			"META-INF/container.xml": container,
			"OEBPS/content.opf":      opf,
			"OEBPS/nav.xhtml":        nav,
			"OEBPS/toc.ncx":          ncx,
			"OEBPS/ch1.xhtml":        `<html><body><p>Body</p></body></html>`,
		}
		if encryption != "" {
			files["META-INF/encryption.xml"] = encryption
		}
		data := zipBytes(t, files)
		book, err := OpenBookReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return
		}
		defer book.Close()
		for _, p := range book.Spine {
			_, _ = book.Read(p)
		}
	})
}
