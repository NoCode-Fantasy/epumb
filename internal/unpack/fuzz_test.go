package unpack

import (
	"archive/zip"
	"bytes"
	"epubmd/internal/epub"
	"io"
	"path/filepath"
	"testing"
)

// FuzzUnpack runs arbitrary OPF, chapter, CSS, and nav content through the full unpack pipeline
// (CSS parsing, DOM walking, footnote detection, Markdown rendering). It must never panic.
// The EPUB is built in memory because creating archives on disk is very slow on Windows.
func FuzzUnpack(f *testing.F) {
	f.Add(
		`<package><metadata><title>T</title><language>en</language></metadata><manifest>
<item id="nav" href="nav.html" media-type="application/xhtml+xml" properties="nav"/>
<item id="css" href="s.css" media-type="text/css"/>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="nav"/><itemref idref="a"/></spine></package>`,
		`<html><head><link rel="stylesheet" href="s.css"/></head><body><h2 class="ch">One</h2>
<p class="first">Text<a href="#n1" id="r1"><sup>1</sup></a> <i>it</i> <b>b</b></p><hr/>
<table><tr><td>a|b</td></tr></table><ol><li>x</li></ol><pre><code>c</code></pre>
<aside id="n1"><p><a href="#r1">1</a> Note.</p></aside></body></html>`,
		`.ch{font-size:2em;text-align:center} p.first{margin:0 !important} .x > .y i{font-style:normal}`,
		`<html><body><nav epub:type="toc"><ol><li><a href="a.html">One</a></li></ol></nav></body></html>`,
	)
	f.Add(`<package><manifest><item id="a" href="a.html"/></manifest><spine><itemref idref="a"/></spine></package>`,
		`<body><div style="font-weight:bold;margin-left:-5em"><span class="u">`+"`"+`*_[^x]|</span></div><img src="../../x.png"/>`,
		`@media{ .u { } } /* unterminated`, ``)
	f.Fuzz(func(t *testing.T, opf, body, css, nav string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for name, content := range map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
			"O/b.opf":                opf,
			"O/a.html":               body,
			"O/s.css":                css,
			"O/nav.html":             nav,
		} {
			w, _ := zw.Create(name)
			io.WriteString(w, content)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}

		book, err := epub.OpenBookReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			return
		}
		defer book.Close()
		_, _ = unpackBook(book, "f.epub", "", filepath.Join(t.TempDir(), "out"), Options{Map: map[string]string{"u": "quote"}})
	})
}
