// unpack.go: EPUB -> book.md + images/ (+ removed.md).
package main

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type Options struct {
	Map              map[string]string
	KeepAll, NoSmall bool
	Fonts            bool
}

var actions = map[string]bool{"break": true, "quote": true, "epigraph": true, "center": true, "right": true,
	"plain": true, "h1": true, "h2": true, "h3": true, "drop": true}

type classStat struct {
	n      int
	sample string
}

type unpacker struct {
	book    *Book
	opt     Options
	sheet   *Sheet
	out     string
	images  map[string]string // zip yolu -> images/ad
	used    map[string]bool
	unknown map[string]*classStat
	warn    []string

	refs  map[*html.Node]string // dipnot bağlantısı -> numara
	notes map[*html.Node]bool   // dipnot gövdeleri (akışta atlanır)
	list  []struct {
		file string
		node *html.Node
		id   string
	}
	file string
}

var selfCloseRe = regexp.MustCompile(`<([A-Za-z][\w:-]*)((?:\s[^<>]*?)?)\s*/>`)
var voidTags = map[string]bool{"br": true, "img": true, "hr": true, "meta": true, "link": true, "input": true, "col": true, "wbr": true}

// parseXHTML, HTML5 ayrıştırıcısını kullanır (bozuk dosyaları tolere eder).
// XHTML'deki <a id="x"/> gibi etiketler önce açılır, yoksa sonrasını yutarlar.
func parseXHTML(data []byte) (*html.Node, error) {
	data = selfCloseRe.ReplaceAllFunc(data, func(m []byte) []byte {
		g := selfCloseRe.FindSubmatch(m)
		if voidTags[strings.ToLower(string(g[1]))] {
			return m
		}
		return []byte(fmt.Sprintf("<%s%s></%s>", g[1], g[2], g[1]))
	})
	return html.Parse(bytes.NewReader(data))
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		k := a.Key
		if a.Namespace != "" {
			k = a.Namespace + ":" + k
		}
		if k == key {
			return a.Val
		}
	}
	return ""
}

func each(n *html.Node, f func(*html.Node)) {
	f(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		each(c, f)
	}
}

func textOf(n *html.Node) string {
	var b strings.Builder
	each(n, func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

var blockTags = map[string]bool{"address": true, "article": true, "aside": true, "blockquote": true, "body": true, "center": true,
	"dd": true, "div": true, "dl": true, "dt": true, "figcaption": true, "figure": true, "footer": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true,
	"p": true, "pre": true, "section": true, "table": true, "ul": true}

func isBlock(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if blockTags[n.Data] {
		return true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			return true
		}
	}
	return false
}

func quote(s string) string {
	if strings.ContainsAny(s, ":#\"\n") {
		return strconv.Quote(strings.ReplaceAll(s, "\n", " "))
	}
	return s
}

func unquote(s string) string {
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	return s
}

func Unpack(in, out string, opt Options) error {
	book, err := OpenBook(in)
	if err != nil {
		return err
	}
	defer book.Close()
	mdPath := filepath.Join(out, "book.md")
	if _, err := os.Stat(mdPath); err == nil {
		return fmt.Errorf("%s zaten var; elle yaptığın düzeltmeler ezilmesin diye durdum", mdPath)
	}
	u := &unpacker{book: book, opt: opt, out: out, sheet: &Sheet{rules: map[string]decls{}, classes: map[string]bool{}},
		images: map[string]string{}, used: map[string]bool{}, unknown: map[string]*classStat{},
		refs: map[*html.Node]string{}, notes: map[*html.Node]bool{}}
	for _, c := range book.CSS {
		if data, err := book.Read(c); err == nil {
			u.sheet.Add(string(data))
		}
	}
	docs := map[string]*html.Node{}
	for _, f := range book.Spine {
		data, err := book.Read(f)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}
		if !utf8.Valid(data) {
			u.warn = append(u.warn, "UTF-8 değil, karakterler bozulabilir: "+f)
		}
		if docs[f], err = parseXHTML(data); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
	}
	u.findNotes(docs)

	// Sayfa içi <style> blokları da kurallara katılır.
	for _, f := range book.Spine {
		if d := docs[f]; d != nil {
			each(d, func(n *html.Node) {
				if n.Data == "style" && n.Type == html.ElementNode && n.FirstChild != nil {
					u.sheet.Add(n.FirstChild.Data)
				}
			})
		}
	}

	var main, removed []Block
	var removedNames []string
	coverName := ""
	if book.Cover != "" {
		u.file = book.Cover
		coverName = u.image(path.Base(book.Cover))
	}
	prevShort := false
	for _, f := range book.Spine {
		d := docs[f]
		if d == nil {
			continue
		}
		u.file = f
		var body *html.Node
		each(d, func(n *html.Node) {
			if n.Data == "body" && body == nil {
				body = n
			}
		})
		if body == nil {
			continue
		}
		w := &walker{u: u}
		w.block(body, ctx{st: Style{Size: 1}})
		bs := slices.DeleteFunc(w.blocks, func(b Block) bool { return b.Kind == "img" && b.Src == coverName })
		bs = dropEdgeBreaks(bs)
		if len(bs) == 0 {
			continue
		}
		label := book.TOC[f]
		bs = u.sectionHeading(bs, label)
		if why := u.junk(f, label, bs); why != "" && !opt.KeepAll {
			removed = append(removed, bs...)
			removed = append(removed, Block{Kind: "page"})
			removedNames = append(removedNames, fmt.Sprintf("%s (%s)", path.Base(f), why))
			continue
		}
		short := textLen(bs) < 600
		if bs[0].Kind != "h" && len(main) > 0 && (short || prevShort) {
			main = append(main, Block{Kind: "page"})
		}
		prevShort = short
		main = append(main, dropEdgeBreaks(bs)...)
	}

	promoteBackMatter(main, book.Meta["language"])
	if book.Meta["title"] == "" { // pack başlıksız kitap üretmez
		book.Meta["title"] = strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))
	}

	var md strings.Builder
	md.WriteString("---\n")
	for _, k := range []string{"title", "author", "language", "series", "series_index", "publisher", "identifier"} {
		if v := book.Meta[k]; v != "" {
			fmt.Fprintf(&md, "%s: %s\n", k, quote(v))
		}
	}
	if coverName != "" {
		fmt.Fprintf(&md, "cover: %s\n", coverName)
	}
	md.WriteString("---\n\n")
	writeBlocks(&md, main)
	var rm strings.Builder
	writeBlocks(&rm, removed)
	for _, n := range u.list {
		fmt.Fprintf(&md, "[^%s]: %s\n\n", n.id, u.noteText(n.file, n.node))
	}

	if err := os.MkdirAll(filepath.Join(out, "images"), 0o755); err != nil {
		return err
	}
	text := md.String()
	nimg := 0
	for src, name := range u.images {
		if !strings.Contains(text, name) {
			continue // yalnız atılan sayfalarda geçiyor
		}
		data, err := book.Read(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			return err
		}
		nimg++
	}
	nfont := 0
	if opt.Fonts {
		if nfont, err = u.writeFonts(); err != nil {
			return err
		}
	}
	if rm.Len() > 0 {
		if err := os.WriteFile(filepath.Join(out, "removed.md"), []byte(rm.String()), 0o644); err != nil {
			return err
		}
	}
	// book.md en son ve tek adımda: varlığı "unpack tamamlandı" demektir.
	if err := os.WriteFile(mdPath+".tmp", []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Rename(mdPath+".tmp", mdPath); err != nil {
		return err
	}

	heads := map[int]int{}
	breaks := 0
	for _, b := range main {
		if b.Kind == "h" {
			heads[b.Level]++
		}
		if b.Kind == "break" {
			breaks++
		}
	}
	fmt.Printf("%s: %d üst başlık (#), %d bölüm (##), %d sahne geçişi, %d dipnot, %d resim, %d font\n", mdPath, heads[1], heads[2], breaks, len(u.list), nimg, nfont)
	if len(removedNames) > 0 {
		fmt.Printf("removed.md'ye ayrılan sayfalar: %s\n", strings.Join(removedNames, ", "))
	}
	var cls []string
	for c, s := range u.unknown {
		if s.n > 1 && c != "part" && c != "chapter" {
			cls = append(cls, c)
		}
	}
	sort.Strings(cls)
	if len(cls) > 0 {
		fmt.Println("CSS'te tanımı olmayan sınıflar (anlam taşıyorsa -map ile belirt):")
		for _, c := range cls {
			fmt.Printf("  %-22s %4d×  %q\n", c, u.unknown[c].n, u.unknown[c].sample)
		}
	}
	for _, m := range u.warn {
		fmt.Println("uyarı:", m)
	}
	return nil
}
