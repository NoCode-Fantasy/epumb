// pack.go: book.md + images/ + fonts/ -> EPUB 3.
//
//	OEBPS/content.opf, toc.ncx
//	OEBPS/text/  styles/  images/  fonts/
package main

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha1"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const baseCSS = `body { margin: 0 0.6em; }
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

var wraps = map[string]bool{"epigraph": true, "quote": true, "center": true, "right": true}

var imageTypes = map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
	".gif": "image/gif", ".svg": "image/svg+xml", ".webp": "image/webp"}

var fontTypes = map[string]string{".otf": "font/otf", ".ttf": "font/ttf", ".woff": "font/woff", ".woff2": "font/woff2"}

type PackOptions struct {
	JPEGQuality int // 0: resimlere dokunma (kayıpsız)
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s)) // strings.Builder yazımı hata döndürmez
	return b.String()
}

type chapter struct {
	file, title string
	level       int
	body        strings.Builder
	notes       []string
}

type packer struct {
	d       Doc
	images  []string          // md içindeki kaynak yollar, ilk geçiş sırasıyla
	names   map[string]string // kaynak yol -> images/ad
	used    map[string]bool
	noteNum map[string]int // XML id'leri için güvenli sıra numarası
	refSeen map[string]bool
}

func newPacker(d Doc) *packer {
	return &packer{d: d, names: map[string]string{}, used: map[string]bool{}, noteNum: map[string]int{}, refSeen: map[string]bool{}}
}

func (p *packer) warn(format string, args ...any) {
	p.d.Warn = append(p.d.Warn, fmt.Sprintf(format, args...))
}

// image kaynak yolu EPUB içindeki images/ adına çevirir.
func (p *packer) image(src string) string {
	if name, ok := p.names[src]; ok {
		return name
	}
	ext := path.Ext(src)
	base := safeName(strings.TrimSuffix(path.Base(src), ext))
	ext = strings.ToLower(ext)
	name := "images/" + base + ext
	for i := 2; p.used[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("images/%s-%d%s", base, i, ext)
	}
	p.used[strings.ToLower(name)] = true
	p.names[src] = name
	p.images = append(p.images, src)
	return name
}

func (p *packer) img(src string) string {
	return fmt.Sprintf(`<img src="../%s" alt=""/>`, esc(p.image(src)))
}

func (p *packer) num(id string) int {
	if p.noteNum[id] == 0 {
		p.noteNum[id] = len(p.noteNum) + 1
	}
	return p.noteNum[id]
}

func (p *packer) inline(rs []Run, c *chapter) string {
	var b strings.Builder
	for _, r := range rs {
		switch {
		case r.Img != "":
			b.WriteString(p.img(r.Img))
		case r.Note != "":
			if _, ok := p.d.Notes[r.Note]; !ok {
				p.warn("tanımsız dipnot: [^%s]", r.Note)
				continue
			}
			n := p.num(r.Note)
			if !slices.Contains(c.notes, r.Note) {
				c.notes = append(c.notes, r.Note)
			}
			id := ""
			if key := c.file + "/" + r.Note; !p.refSeen[key] {
				p.refSeen[key] = true
				id = fmt.Sprintf(` id="ref%d"`, n)
			}
			fmt.Fprintf(&b, `<sup><a epub:type="noteref"%s href="#fn%d">%s</a></sup>`, id, n, esc(r.Note))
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
	closeList := func() {
		if list {
			c.body.WriteString("</ul>\n")
			list = false
		}
	}
	closeAll := func() {
		closeList()
		if wrap != "" {
			c.body.WriteString("</div>\n")
			wrap = ""
		}
	}
	start := func() {
		if c != nil {
			closeAll()
			if c.body.Len() == 0 {
				return
			}
		}
		c = &chapter{file: fmt.Sprintf("ch%03d.xhtml", len(out)+1)}
		out = append(out, c)
	}
	for _, b := range p.d.Blocks {
		if c == nil || b.Kind == "page" || (b.Kind == "h" && b.Level <= 2) {
			start()
			if b.Kind == "page" {
				continue
			}
		}
		if b.Wrap != "" && !wraps[b.Wrap] {
			p.warn("bilinmeyen blok adı ::: %s (düz metin sayıldı)", b.Wrap)
			b.Wrap = ""
		}
		if b.Kind != "li" || b.Wrap != wrap {
			closeList()
		}
		if b.Wrap != wrap {
			closeAll()
			if wrap = b.Wrap; wrap != "" {
				fmt.Fprintf(&c.body, "<div class=\"%s\">\n", wrap)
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
					writeAll(&c.body, "<td>", p.inline(rs, c), "</td>")
				}
				c.body.WriteString("</tr>\n")
			}
			c.body.WriteString("</table>\n")
		}
	}
	if c != nil {
		closeAll()
		if c.body.Len() == 0 {
			out = out[:len(out)-1]
		}
	}
	for _, ch := range out {
		// Not içinden nota atıf olabileceği için liste büyürken gezilir.
		for i := 0; i < len(ch.notes); i++ {
			id := ch.notes[i]
			n := p.num(id)
			text := p.inline(p.d.Notes[id], ch)
			fmt.Fprintf(&ch.body, "<aside epub:type=\"footnote\" class=\"footnote\" id=\"fn%d\"><p><a href=\"#ref%d\">%s</a>. %s</p></aside>\n",
				n, n, esc(id), text)
		}
	}
	for id := range p.d.Notes {
		if p.noteNum[id] == 0 {
			p.warn("hiç atıf yapılmayan dipnot atlandı: [^%s]", id)
		}
	}
	return out
}

func page(lang, title, body string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%[1]s" lang="%[1]s">
<head><title>%[2]s</title><link rel="stylesheet" type="text/css" href="../styles/style.css"/></head>
<body>
%[3]s</body>
</html>
`, esc(lang), esc(title), body)
}

type entry struct {
	title, href string
	level       int // 1: kısım; altındaki 2'ler içine girer
}

// tree girdileri iç içe listeye çevirir.
func tree(es []entry, item func(entry) (open, close string), list [2]string) string {
	var b strings.Builder
	part, nested := "", false
	end := func() {
		if nested {
			b.WriteString(list[1])
			nested = false
		}
		b.WriteString(part)
		part = ""
	}
	for _, e := range es {
		open, close := item(e)
		switch {
		case e.level == 1:
			end()
			b.WriteString(open)
			part = close
		case part != "" && e.level > 1:
			if !nested {
				b.WriteString(list[0])
				nested = true
			}
			writeAll(&b, open, close)
		default:
			end()
			writeAll(&b, open, close)
		}
	}
	end()
	return b.String()
}

// fontCSS dosya adından kalınlık/italik çıkarıp tek bir aile tanımlar.
func (p *packer) fontCSS(names []string) string {
	var b strings.Builder
	seen := map[string]bool{}
	for _, n := range names {
		base := strings.ToLower(strings.TrimSuffix(n, path.Ext(n)))
		weight, style := "normal", "normal"
		if strings.Contains(base, "bold") {
			weight = "bold"
		}
		if strings.Contains(base, "italic") || strings.Contains(base, "oblique") || strings.HasSuffix(base, "it") {
			style = "italic"
		}
		if seen[weight+style] {
			p.warn("fonts/%s kullanılmıyor: aynı kalınlık/stil zaten var", n)
			continue
		}
		seen[weight+style] = true
		fmt.Fprintf(&b, "@font-face { font-family: \"book\"; font-weight: %s; font-style: %s; src: url(\"../fonts/%s\"); }\n", weight, style, n)
	}
	if b.Len() > 0 {
		b.WriteString("body { font-family: \"book\", serif; }\n")
	}
	return b.String()
}

// modified, SOURCE_DATE_EPOCH verilirse tekrarlanabilir çıktı sağlar.
func modified() string {
	t := time.Now()
	if s, err := strconv.ParseInt(os.Getenv("SOURCE_DATE_EPOCH"), 10, 64); err == nil {
		t = time.Unix(s, 0)
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// epubWriter ilk hatayı saklar; çağıran sonda bir kez bakar.
type epubWriter struct {
	z   *zip.Writer
	err error
}

func newEPUBWriter(w io.Writer) *epubWriter {
	e := &epubWriter{z: zip.NewWriter(w)}
	e.z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(w, flate.BestCompression)
	})
	// mimetype ilk ve sıkıştırmasız olmalı.
	m, err := e.z.CreateRaw(&zip.FileHeader{Name: "mimetype", Method: zip.Store, CRC32: 0x2cab616f, CompressedSize64: 20, UncompressedSize64: 20})
	if err == nil {
		_, err = io.WriteString(m, "application/epub+zip")
	}
	e.err = err
	return e
}

func (e *epubWriter) write(name string, data []byte, method uint16) {
	if e.err != nil {
		return
	}
	w, err := e.z.CreateHeader(&zip.FileHeader{Name: name, Method: method})
	if err == nil {
		_, err = w.Write(data)
	}
	e.err = err
}

func (e *epubWriter) text(name, data string) { e.write(name, []byte(data), zip.Deflate) }

func Pack(in, out string, opt PackOptions) error {
	if !strings.EqualFold(filepath.Ext(out), ".epub") {
		return fmt.Errorf("çıktı .epub uzantılı olmalı: %s", out)
	}
	var fsys fs.FS
	if strings.HasSuffix(strings.ToLower(in), ".zip") {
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
		return fmt.Errorf("%s içinde book.md yok: %w", in, err)
	}
	p := newPacker(parseMD(string(src)))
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
	cover := meta["cover"]
	coverName := ""
	if cover != "" {
		coverName = p.image(cover) // çakışmada asıl ad kapağın olsun
	}
	chs := p.chapters()
	if len(chs) == 0 {
		return fmt.Errorf("book.md içinde metin yok")
	}

	var fonts []string
	if list, err := fs.ReadDir(fsys, "fonts"); err == nil {
		for _, f := range list {
			if !f.IsDir() && fontTypes[strings.ToLower(path.Ext(f.Name()))] != "" {
				if safeName(f.Name()[:len(f.Name())-len(path.Ext(f.Name()))])+path.Ext(f.Name()) != f.Name() {
					return fmt.Errorf("font adında boşluk ya da özel karakter var: %s", f.Name())
				}
				fonts = append(fonts, f.Name())
			}
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(out), ".epubmd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	w := newEPUBWriter(tmp)
	w.text("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	w.text("OEBPS/styles/style.css", p.fontCSS(fonts)+baseCSS)

	var manifest, spine strings.Builder
	item := func(id, href, typ, props string) {
		if props != "" {
			props = ` properties="` + props + `"`
		}
		fmt.Fprintf(&manifest, "<item id=\"%s\" href=\"%s\" media-type=\"%s\"%s/>\n", id, esc(href), typ, props)
	}
	add := func(id, file, body, t, props string) {
		w.text("OEBPS/text/"+file, page(lang, t, body))
		item(id, "text/"+file, "application/xhtml+xml", props)
		fmt.Fprintf(&spine, "<itemref idref=\"%s\"/>\n", id)
	}
	item("css", "styles/style.css", "text/css", "")

	shrunk := 0
	for n, source := range p.images {
		name := p.names[source]
		typ := imageTypes[path.Ext(name)]
		if typ == "" {
			return fmt.Errorf("EPUB'da desteklenmeyen resim türü: %s", source)
		}
		data, err := fs.ReadFile(fsys, path.Clean(source))
		if err != nil {
			return fmt.Errorf("resim okunamadı: %s: %w", source, err)
		}
		if opt.JPEGQuality > 0 && typ == "image/jpeg" {
			if small, ok := recompressJPEG(data, opt.JPEGQuality); ok {
				data, shrunk = small, shrunk+1
			}
		}
		props := ""
		if name == coverName {
			props = "cover-image"
		}
		item(fmt.Sprintf("img%d", n), name, typ, props)
		w.write("OEBPS/"+name, data, bestMethod(data))
	}
	for n, name := range fonts {
		data, err := fs.ReadFile(fsys, "fonts/"+name)
		if err != nil {
			return err
		}
		item(fmt.Sprintf("font%d", n), "fonts/"+name, fontTypes[strings.ToLower(path.Ext(name))], "")
		w.write("OEBPS/fonts/"+name, data, bestMethod(data))
	}

	start := chs[0].file
	if coverName != "" {
		start = "cover.xhtml"
		add("cover", start, fmt.Sprintf("<div class=\"cover\"><img src=\"../%s\" alt=\"%s\"/></div>\n", esc(coverName), esc(title)), title, "")
	}
	// İlk girdi kitabın adı: her zaman en başa döner.
	entries := []entry{{title: title, href: start}}
	for _, c := range chs {
		if c.title != "" {
			entries = append(entries, entry{c.title, c.file, c.level})
		}
	}
	heading := "Contents"
	if strings.HasPrefix(lang, "tr") {
		heading = "İçindekiler"
	}
	nav := "<nav epub:type=\"toc\" id=\"toc\">\n<h2>" + heading + "</h2>\n<ol>\n" +
		tree(entries, func(e entry) (string, string) {
			return fmt.Sprintf("<li><a href=\"%s\">%s</a>", e.href, esc(e.title)), "</li>\n"
		}, [2]string{"\n<ol>\n", "</ol>\n"}) + "</ol>\n</nav>\n"
	add("nav", "toc.xhtml", nav, heading, "nav")

	order := 0
	seenHref := map[string]int{}
	ncx := tree(entries, func(e entry) (string, string) {
		// Aynı hedefe giden girdiler aynı playOrder'ı paylaşmak zorunda.
		if seenHref[e.href] == 0 {
			order++
			seenHref[e.href] = order
		}
		return fmt.Sprintf("<navPoint id=\"\" playOrder=\"%d\"><navLabel><text>%s</text></navLabel><content src=\"text/%s\"/>\n",
			seenHref[e.href], esc(e.title), e.href), "</navPoint>\n"
	}, [2]string{"", ""})
	// id'ler benzersiz olmalı: sırayla yeniden numaralandır.
	parts := strings.Split(ncx, "<navPoint id=\"")
	for i := 1; i < len(parts); i++ {
		_, rest, _ := strings.Cut(parts[i], "\"")
		parts[i] = fmt.Sprintf("n%d\"%s", i, rest)
	}
	w.text("OEBPS/toc.ncx", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="%s"/></head><docTitle><text>%s</text></docTitle>
<navMap>
%s</navMap></ncx>`, esc(id), esc(title), strings.Join(parts, "<navPoint id=\"")))
	item("ncx", "toc.ncx", "application/x-dtbncx+xml", "")

	for n, c := range chs {
		t := c.title
		if t == "" {
			t = title
		}
		add(fmt.Sprintf("c%d", n), c.file, c.body.String(), t, "")
	}

	var extra strings.Builder
	for _, m := range [][2]string{{"author", "dc:creator"}, {"publisher", "dc:publisher"}} {
		if v := meta[m[0]]; v != "" {
			fmt.Fprintf(&extra, "<%s>%s</%s>\n", m[1], esc(v), m[1])
		}
	}
	for _, k := range []string{"series", "series_index"} {
		if meta[k] != "" {
			fmt.Fprintf(&extra, "<meta name=\"calibre:%s\" content=\"%s\"/>\n", k, esc(meta[k]))
		}
	}
	if coverName != "" {
		fmt.Fprintf(&extra, "<meta name=\"cover\" content=\"img%d\"/>\n", slices.Index(p.images, cover))
	}
	w.text("OEBPS/content.opf", fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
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
`, esc(id), esc(title), esc(lang), modified(), extra.String(), manifest.String(), spine.String()))

	if w.err != nil {
		return w.err
	}
	if err := w.z.Close(); err != nil {
		return err
	}
	info, err := tmp.Stat()
	if err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return err
	}
	fmt.Printf("%s: %.2f MB, %d sayfa dosyası, %d resim, %d font\n", out, float64(info.Size())/1e6, len(chs), len(p.images), len(fonts))
	if opt.JPEGQuality > 0 {
		fmt.Printf("%d resim kalite %d ile küçültüldü\n", shrunk, opt.JPEGQuality)
	}
	for _, m := range p.d.Warn {
		fmt.Println("uyarı:", m)
	}
	return nil
}