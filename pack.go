// pack.go: book.md + images/ -> EPUB 3 (tek sade stil, otomatik içindekiler).
package main

import (
	"archive/zip"
	"crypto/sha1"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

const css = `body { margin: 0 0.6em; }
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

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

type chapter struct {
	file, title string
	level       int
	body        strings.Builder
	notes       []string
}

type packer struct {
	d      Doc
	images []string
	seen   map[string]bool
}

func (p *packer) img(src string) string {
	if !p.seen[src] {
		p.seen[src] = true
		p.images = append(p.images, src)
	}
	return fmt.Sprintf(`<img src="%s" alt=""/>`, esc(src))
}

func (p *packer) inline(rs []Run, c *chapter) string {
	var b strings.Builder
	for _, r := range rs {
		switch {
		case r.Img != "":
			b.WriteString(p.img(r.Img))
		case r.Note != "":
			if _, ok := p.d.Notes[r.Note]; !ok {
				p.d.Warn = append(p.d.Warn, "tanımsız dipnot: "+r.Note)
				continue
			}
			c.notes = append(c.notes, r.Note)
			fmt.Fprintf(&b, `<sup><a epub:type="noteref" id="ref-%[1]s" href="#fn-%[1]s">%[1]s</a></sup>`, esc(r.Note))
		case r.Text == "\n":
			b.WriteString("<br/>")
		default:
			s := esc(r.Text)
			for _, t := range []struct {
				on  bool
				tag string
			}{{r.I, "em"}, {r.B, "strong"}, {r.U, "u"}, {r.Sub, "sub"}, {r.Sup, "sup"}} {
				if t.on {
					s = "<" + t.tag + ">" + s + "</" + t.tag + ">"
				}
			}
			b.WriteString(s)
		}
	}
	return b.String()
}

// chapters blokları her #, ## ve --- noktasından ayrı dosyalara böler.
func (p *packer) chapters() []*chapter {
	var out []*chapter
	var c *chapter
	wrap, list := "", false
	closeAll := func() {
		if list {
			c.body.WriteString("</ul>\n")
			list = false
		}
		if wrap != "" {
			c.body.WriteString("</div>\n")
			wrap = ""
		}
	}
	start := func() {
		if c != nil {
			closeAll()
		}
		c = &chapter{file: fmt.Sprintf("c%03d.xhtml", len(out)+1)}
		out = append(out, c)
	}
	for _, b := range p.d.Blocks {
		if c == nil || b.Kind == "page" || (b.Kind == "h" && b.Level <= 2) {
			if c == nil || c.body.Len() > 0 {
				start()
			}
			if b.Kind == "page" {
				continue
			}
		}
		if list && (b.Kind != "li" || b.Wrap != wrap) {
			c.body.WriteString("</ul>\n")
			list = false
		}
		if b.Wrap != wrap {
			closeAll()
			if wrap = b.Wrap; wrap != "" {
				fmt.Fprintf(&c.body, "<div class=\"%s\">\n", esc(wrap))
			}
		}
		switch b.Kind {
		case "h":
			if b.Level <= 2 && c.title == "" {
				c.title, c.level = plain(b.Runs), b.Level
			}
			fmt.Fprintf(&c.body, "<h%d>%s</h%d>\n", b.Level, p.inline(b.Runs, c), b.Level)
		case "p":
			fmt.Fprintf(&c.body, "<p>%s</p>\n", p.inline(b.Runs, c))
		case "li":
			if !list {
				c.body.WriteString("<ul>\n")
				list = true
			}
			fmt.Fprintf(&c.body, "<li>%s</li>\n", p.inline(b.Runs, c))
		case "break":
			c.body.WriteString("<p class=\"break\">* * *</p>\n")
		case "img":
			fmt.Fprintf(&c.body, "<p class=\"img\">%s</p>\n", p.img(b.Src))
		case "table":
			c.body.WriteString("<table>\n")
			for _, row := range b.Rows {
				c.body.WriteString("<tr>")
				for _, cell := range row {
					rs, _ := parseInline(cell)
					c.body.WriteString("<td>" + p.inline(rs, c) + "</td>")
				}
				c.body.WriteString("</tr>\n")
			}
			c.body.WriteString("</table>\n")
		}
	}
	if c != nil {
		closeAll()
	}
	for _, ch := range out {
		for _, id := range ch.notes {
			fmt.Fprintf(&ch.body, "<aside epub:type=\"footnote\" class=\"footnote\" id=\"fn-%[1]s\"><p><a href=\"#ref-%[1]s\">%[1]s</a>. %[2]s</p></aside>\n",
				esc(id), p.inline(p.d.Notes[id], &chapter{}))
		}
	}
	return out
}

func page(lang, title, body string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%[1]s" lang="%[1]s">
<head><title>%[2]s</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
<body>
%[3]s</body>
</html>
`, esc(lang), esc(title), body)
}

// toc içindekiler ağacını kurar: bölümler varsa bir önceki kısmın altına girer.
func toc(chs []*chapter, open, close string, item func(*chapter) (string, string), sub [2]string) string {
	var b strings.Builder
	inPart, nested := "", false
	end := func() {
		if nested {
			b.WriteString(sub[1])
			nested = false
		}
		b.WriteString(inPart)
		inPart = ""
	}
	for _, c := range chs {
		if c.title == "" {
			continue
		}
		o, cl := item(c)
		switch {
		case c.level == 1:
			end()
			b.WriteString(o)
			inPart = cl
		case inPart != "":
			if !nested {
				b.WriteString(sub[0])
				nested = true
			}
			b.WriteString(o + cl)
		default:
			b.WriteString(o + cl)
		}
	}
	end()
	return open + b.String() + close
}

func mime(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	}
	return "application/octet-stream"
}

func Pack(in, out string) error {
	var fsys fs.FS
	if strings.HasSuffix(in, ".zip") {
		z, err := zip.OpenReader(in)
		if err != nil {
			return err
		}
		defer z.Close()
		fsys = z
	} else {
		fsys = os.DirFS(in)
	}
	src, err := fs.ReadFile(fsys, "book.md")
	if err != nil {
		return err
	}
	p := &packer{d: parseMD(string(src)), seen: map[string]bool{}}
	meta := p.d.Meta
	title, lang, id := meta["title"], meta["language"], meta["identifier"]
	if title == "" {
		return fmt.Errorf("book.md başında title yok")
	}
	if lang == "" {
		lang = "und"
	}
	if id == "" {
		id = fmt.Sprintf("urn:sha1:%x", sha1.Sum([]byte(title+meta["author"])))
	}
	chs := p.chapters()
	cover := meta["cover"]
	if cover != "" {
		p.img(cover)
	}

	f, err := os.Create(out + ".tmp")
	if err != nil {
		return err
	}
	defer os.Remove(out + ".tmp")
	defer f.Close()
	z := zip.NewWriter(f)
	write := func(name string, data []byte, method uint16) {
		if err != nil {
			return
		}
		var w io.Writer
		if w, err = z.CreateHeader(&zip.FileHeader{Name: name, Method: method}); err == nil {
			_, err = w.Write(data)
		}
	}
	add := func(name, data string) { write(name, []byte(data), zip.Deflate) }
	// mimetype ilk ve sıkıştırmasız olmalı.
	if w, e := z.CreateRaw(&zip.FileHeader{Name: "mimetype", Method: zip.Store, CRC32: 0x2cab616f, CompressedSize64: 20, UncompressedSize64: 20}); e != nil {
		return e
	} else if _, e = w.Write([]byte("application/epub+zip")); e != nil {
		return e
	}
	add("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	add("OEBPS/style.css", css)

	var manifest, spine strings.Builder
	item := func(id, href, typ, props string) {
		if props != "" {
			props = ` properties="` + props + `"`
		}
		fmt.Fprintf(&manifest, "<item id=\"%s\" href=\"%s\" media-type=\"%s\"%s/>\n", id, esc(href), typ, props)
	}
	item("css", "style.css", "text/css", "")
	for n, name := range p.images {
		data, e := fs.ReadFile(fsys, path.Clean(name))
		if e != nil {
			return fmt.Errorf("resim okunamadı: %s: %w", name, e)
		}
		props := ""
		if name == cover {
			props = "cover-image"
		}
		item(fmt.Sprintf("img%d", n), name, mime(name), props)
		write("OEBPS/"+name, data, zip.Store)
	}
	if cover != "" {
		add("OEBPS/cover.xhtml", page(lang, title, fmt.Sprintf("<div class=\"cover\"><img src=\"%s\" alt=\"%s\"/></div>\n", esc(cover), esc(title))))
		item("cover", "cover.xhtml", "application/xhtml+xml", "")
		spine.WriteString("<itemref idref=\"cover\"/>\n")
	}
	heading := "Contents"
	if strings.HasPrefix(lang, "tr") {
		heading = "İçindekiler"
	}
	nav := toc(chs, "<nav epub:type=\"toc\" id=\"toc\">\n<h2>"+heading+"</h2>\n<ol>\n", "</ol>\n</nav>\n",
		func(c *chapter) (string, string) {
			return fmt.Sprintf("<li><a href=\"%s\">%s</a>", c.file, esc(c.title)), "</li>\n"
		}, [2]string{"\n<ol>\n", "</ol>\n"})
	add("OEBPS/nav.xhtml", page(lang, heading, nav))
	item("nav", "nav.xhtml", "application/xhtml+xml", "nav")
	spine.WriteString("<itemref idref=\"nav\"/>\n")

	order := 0
	ncx := toc(chs, "<navMap>\n", "</navMap>\n", func(c *chapter) (string, string) {
		order++
		return fmt.Sprintf("<navPoint id=\"n%d\" playOrder=\"%d\"><navLabel><text>%s</text></navLabel><content src=\"%s\"/>\n", order, order, esc(c.title), c.file), "</navPoint>\n"
	}, [2]string{"", ""})
	add("OEBPS/toc.ncx", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="%s"/></head><docTitle><text>%s</text></docTitle>
%s</ncx>`, esc(id), esc(title), ncx))
	item("ncx", "toc.ncx", "application/x-dtbncx+xml", "")

	for n, c := range chs {
		t := c.title
		if t == "" {
			t = title
		}
		add("OEBPS/"+c.file, page(lang, t, c.body.String()))
		item(fmt.Sprintf("c%d", n), c.file, "application/xhtml+xml", "")
		fmt.Fprintf(&spine, "<itemref idref=\"c%d\"/>\n", n)
	}

	var extra strings.Builder
	for k, tag := range map[string]string{"author": "dc:creator", "publisher": "dc:publisher"} {
		if meta[k] != "" {
			fmt.Fprintf(&extra, "<%s>%s</%s>\n", tag, esc(meta[k]), tag)
		}
	}
	if meta["series"] != "" {
		fmt.Fprintf(&extra, "<meta name=\"calibre:series\" content=\"%s\"/>\n", esc(meta["series"]))
		if meta["series_index"] != "" {
			fmt.Fprintf(&extra, "<meta name=\"calibre:series_index\" content=\"%s\"/>\n", esc(meta["series_index"]))
		}
	}
	for n, name := range p.images {
		if name == cover {
			fmt.Fprintf(&extra, "<meta name=\"cover\" content=\"img%d\"/>\n", n)
		}
	}
	add("OEBPS/book.opf", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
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
`, esc(id), esc(title), esc(lang), time.Now().UTC().Format("2006-01-02T15:04:05Z"), extra.String(), manifest.String(), spine.String()))

	if err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(out+".tmp", out); err != nil {
		return err
	}
	fmt.Printf("%s: %d sayfa dosyası, %d resim\n", out, len(chs), len(p.images))
	for _, m := range p.d.Warn {
		fmt.Println("uyarı:", m)
	}
	return nil
}
