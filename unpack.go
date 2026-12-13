// unpack.go: EPUB -> book.md + images/ (+ removed.md).
package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type Options struct {
	Map              map[string]string
	KeepAll, NoSmall bool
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

// ---- dipnotlar ----

var noteTextRe = regexp.MustCompile(`^[\[(]?(\d{1,4}|\*{1,3}|†|‡)[\])]?$`)

func (u *unpacker) findNotes(docs map[string]*html.Node) {
	ids := map[string]*html.Node{}
	for file, d := range docs {
		each(d, func(n *html.Node) {
			if id := attr(n, "id"); id != "" {
				ids[file+"#"+id] = n
			}
		})
	}
	inNote := func(n *html.Node) bool {
		for ; n != nil; n = n.Parent {
			if u.notes[n] {
				return true
			}
		}
		return false
	}
	bodies := map[*html.Node]string{}
	for _, file := range u.book.Spine {
		d := docs[file]
		if d == nil {
			continue
		}
		each(d, func(a *html.Node) {
			if a.Data != "a" || a.Type != html.ElementNode || inNote(a) {
				return
			}
			isRef := attr(a, "epub:type") == "noteref"
			if !strings.Contains(attr(a, "href"), "#") || (!isRef && !noteTextRe.MatchString(textOf(a))) {
				return
			}
			f, frag := resolve(file, attr(a, "href"))
			t := ids[f+"#"+frag]
			for t != nil && !(t.Type == html.ElementNode && blockTags[t.Data]) {
				t = t.Parent
			}
			if t == nil || t.Data == "body" || (len(t.Data) == 2 && t.Data[0] == 'h') || inNote(t) && bodies[t] == "" {
				return
			}
			for p := a; p != nil; p = p.Parent {
				if p == t {
					return
				}
			}
			id := bodies[t]
			if id == "" {
				// Not, hedef bağlantının kendisiyle başlamıyorsa ve çok uzunsa not sayma.
				if len(textOf(t)) > 3000 {
					return
				}
				id = strconv.Itoa(len(u.list) + 1)
				bodies[t], u.notes[t] = id, true
				u.list = append(u.list, struct {
					file string
					node *html.Node
					id   string
				}{f, t, id})
			}
			u.refs[a] = id
		})
	}
}

// ---- resimler ----

func (u *unpacker) image(src string) string {
	if src == "" || strings.HasPrefix(src, "data:") || strings.Contains(src, "://") {
		return ""
	}
	p, _ := resolve(u.file, src)
	if name, ok := u.images[p]; ok {
		return name
	}
	if _, ok := u.book.Files[p]; !ok {
		u.warn = append(u.warn, "resim bulunamadı: "+p)
		return ""
	}
	ext := strings.ToLower(path.Ext(p))
	base := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, strings.TrimSuffix(path.Base(p), path.Ext(p)))
	if p == u.book.Cover {
		base = "cover"
	}
	name := "images/" + base + ext
	for i := 2; u.used[name]; i++ {
		name = fmt.Sprintf("images/%s-%d%s", base, i, ext)
	}
	u.images[p], u.used[name] = name, true
	return name
}

func (u *unpacker) small(src string) bool {
	p, _ := resolve(u.file, src)
	data, err := u.book.Read(p)
	if err != nil {
		return false
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && c.Height <= 80
}

// ---- ağaç gezme ----

type ctx struct {
	st    Style
	wrap  string
	inset bool // sağdan soldan içerlek bir kapsayıcıdayız
}

type walker struct {
	u      *unpacker
	blocks []Block
}

var breakRe = regexp.MustCompile(`^[\s*⁂⁑•·~◊♦❖✻✦—–\-#_=+o○●]+$`)

func (w *walker) paragraph(runs []Run, c ctx, kind string) {
	runs = normalize(runs)
	if len(runs) == 0 {
		return
	}
	text := plain(runs)
	imgs := 0
	for _, r := range runs {
		if r.Img != "" {
			imgs++
		}
	}
	if imgs > 0 && text == "" {
		for _, r := range runs {
			if r.Img != "" {
				w.blocks = append(w.blocks, Block{Kind: "img", Src: r.Img})
			}
		}
		return
	}
	if imgs == 0 && len(text) <= 24 && breakRe.MatchString(text) && strings.IndexFunc(text, func(r rune) bool { return r != 'o' && r != ' ' }) >= 0 {
		w.blocks = append(w.blocks, Block{Kind: "break"})
		return
	}
	wrap := c.wrap
	// "div {text-align:center}" gibi genel kurallar yüzünden hizaya paragrafta bakılır.
	if wrap == "" && c.inset && c.st.Align != "center" {
		wrap = "quote"
	}
	if wrap == "" {
		switch c.st.Align {
		case "center":
			wrap = "center"
		case "right":
			wrap = "right"
		}
	}
	if wrap == "quote" && c.st.Italic {
		wrap = "epigraph"
	}
	if wrap == "epigraph" && c.st.Italic {
		for i := range runs {
			runs[i].I = false
		}
		runs = normalize(runs)
	}
	w.blocks = append(w.blocks, Block{Kind: kind, Wrap: wrap, Runs: runs, Size: c.st.Size})
}

func (w *walker) inline(n *html.Node, c ctx, sup, sub bool, runs *[]Run) {
	switch n.Type {
	case html.TextNode:
		t := strings.NewReplacer("\u00ad", "", "\u00a0", " ", "\u200b", "").Replace(n.Data)
		*runs = append(*runs, Run{Text: t, I: c.st.Italic, B: c.st.Bold, U: c.st.Underline, Sup: sup, Sub: sub})
		return
	case html.ElementNode:
	default:
		return
	}
	if id := w.u.refs[n]; id != "" {
		*runs = append(*runs, Run{Note: id})
		return
	}
	switch n.Data {
	case "br":
		*runs = append(*runs, Run{Text: "\n"})
		return
	case "img", "image":
		src := attr(n, "src")
		if src == "" {
			src = attr(n, "xlink:href")
		}
		if src == "" {
			src = attr(n, "href")
		}
		if w.u.opt.NoSmall && w.u.small(src) {
			return
		}
		if name := w.u.image(src); name != "" {
			*runs = append(*runs, Run{Img: name})
		}
		return
	case "script", "style", "title":
		return
	case "sup":
		sup = true
	case "sub":
		sub = true
	}
	var ok bool
	if c.st, _, ok = w.style(n, c); !ok {
		return
	}
	for x := n.FirstChild; x != nil; x = x.NextSibling {
		w.inline(x, c, sup, sub, runs)
	}
}

// style elemanın biçimini hesaplar ve -map eylemini uygular.
func (w *walker) style(n *html.Node, c ctx) (Style, string, bool) {
	classes := strings.Fields(attr(n, "class"))
	st := w.u.sheet.Compute(c.st, n.Data, classes, attr(n, "style"))
	action := ""
	for _, cl := range classes {
		if a := w.u.opt.Map[cl]; a != "" {
			action = a
		} else if !w.u.sheet.classes[cl] && (n.Data == "p" || n.Data == "div" || n.Data == "span") {
			s := w.u.unknown[cl]
			if s == nil {
				sample := []rune(textOf(n))
				s = &classStat{sample: string(sample[:min(len(sample), 60)])}
				w.u.unknown[cl] = s
			}
			s.n++
		}
	}
	return st, action, action != "drop" && !st.Hidden
}

func (w *walker) block(n *html.Node, c ctx) {
	if w.u.notes[n] {
		return
	}
	st, action, ok := w.style(n, c)
	if !ok || n.Data == "nav" && strings.Contains(attr(n, "epub:type"), "toc") {
		return
	}
	c.st = st
	c.inset = c.inset || st.Inset
	classes := strings.ToLower(attr(n, "class") + " " + attr(n, "epub:type"))
	switch {
	case n.Data == "blockquote":
		c.wrap = "quote"
	case strings.Contains(classes, "epigraph"):
		c.wrap = "epigraph"
	case strings.Contains(classes, "quote") || strings.Contains(classes, "letter"):
		c.wrap = "quote"
	}
	level := 0
	if len(n.Data) == 2 && n.Data[0] == 'h' && n.Data[1] >= '1' && n.Data[1] <= '6' {
		level = int(n.Data[1] - '0')
	}
	switch action {
	case "break":
		w.blocks = append(w.blocks, Block{Kind: "break"})
	case "quote", "epigraph", "center", "right":
		c.wrap = action
	case "plain":
		c.wrap, c.st.Align, c.inset = "", "", false
	case "h1", "h2", "h3":
		level = int(action[1] - '0')
	}
	switch {
	case n.Data == "hr":
		w.blocks = append(w.blocks, Block{Kind: "break"})
		return
	case level > 0:
		var runs []Run
		for x := n.FirstChild; x != nil; x = x.NextSibling {
			w.inline(x, c, false, false, &runs)
		}
		var imgs []Block
		text := runs[:0]
		for _, r := range runs {
			if r.Img != "" {
				imgs = append(imgs, Block{Kind: "img", Src: r.Img})
			} else if r.Note == "" {
				text = append(text, r)
			}
		}
		if t := plain(text); t != "" {
			// Level: ham HTML seviyesi; sectionHeading() kesin seviyeyi verir.
			if strings.Contains(classes, "part") || strings.Contains(classes, "kisim") {
				level = -1
			} else if strings.Contains(classes, "chapter") || action != "" {
				level = max(level, 2)
			}
			w.blocks = append(w.blocks, Block{Kind: "h", Level: level, Runs: []Run{{Text: t}}})
		}
		w.blocks = append(w.blocks, imgs...)
		return
	case n.Data == "table":
		var rows [][]string
		each(n, func(tr *html.Node) {
			if tr.Data != "tr" {
				return
			}
			var cells []string
			for td := tr.FirstChild; td != nil; td = td.NextSibling {
				if td.Data == "td" || td.Data == "th" {
					var runs []Run
					w.inline(td, c, false, false, &runs)
					cells = append(cells, strings.NewReplacer("\\\n", " ", "|", "/").Replace(inlineMD(normalize(runs))))
				}
			}
			rows = append(rows, cells)
		})
		if len(rows) > 0 {
			w.blocks = append(w.blocks, Block{Kind: "table", Rows: rows})
		}
		return
	}
	kind := "p"
	if n.Data == "li" {
		kind = "li"
	}
	before := len(w.blocks)
	var runs []Run
	hasBlock, hasBr := false, false
	for x := n.FirstChild; x != nil; x = x.NextSibling {
		if isBlock(x) {
			w.paragraph(runs, c, kind)
			runs, hasBlock = nil, true
			w.block(x, c)
			continue
		}
		if x.Data == "br" {
			hasBr = true
		}
		w.inline(x, c, false, false, &runs)
	}
	w.paragraph(runs, c, kind)
	// Boş satır: olası sahne geçişi (kenardakiler sonra ayıklanır).
	if len(w.blocks) == before && !hasBlock && (n.Data == "p" || hasBr) {
		w.blocks = append(w.blocks, Block{Kind: "break"})
	}
}

// ---- bölüm başlıkları, kitap dışı sayfalar ----

func lower(s, lang string) string {
	if strings.HasPrefix(lang, "tr") {
		return strings.ToLowerSpecial(unicode.TurkishCase, s)
	}
	return strings.ToLower(s)
}

var foldTR = strings.NewReplacer("ı", "i", "ğ", "g", "ü", "u", "ş", "s", "ö", "o", "ç", "c", "â", "a", "î", "i", "\u0307", "")

// key karşılaştırma için yalnız harf ve rakamları bırakır.
func key(s, lang string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, foldTR.Replace(lower(s, lang)))
}

func textLen(bs []Block) (n int) {
	for _, b := range bs {
		if b.Kind == "p" || b.Kind == "li" {
			n += utf8.RuneCountInString(plain(b.Runs))
		}
	}
	return
}

// sectionHeading dosyanın başlığını belirler ve en başa taşır.
func (u *unpacker) sectionHeading(bs []Block, label string) []Block {
	lang := u.book.Meta["language"]
	short := textLen(bs) < 200
	at := slices.IndexFunc(bs, func(b Block) bool { return b.Kind == "h" })
	hasH1 := false
	for i := range bs {
		if bs[i].Kind != "h" {
			continue
		}
		switch {
		case bs[i].Level == -1:
			bs[i].Level = 1
		case bs[i].Level == 1 && short:
		case bs[i].Level <= 2:
			hasH1 = hasH1 || bs[i].Level == 1
			if bs[i].Level == 2 && hasH1 {
				bs[i].Level = 3
			} else {
				bs[i].Level = 2
			}
		default:
			bs[i].Level = 3
		}
	}
	if at < 0 { // başlık etiketi yok: içindekiler etiketi ya da büyük punto
		find := func(ok func(Block) bool) int {
			for i, b := range bs {
				if b.Kind == "p" {
					if n := utf8.RuneCountInString(plain(b.Runs)); n > 0 && n <= 80 && ok(b) {
						return i
					}
					return -1
				}
			}
			return -1
		}
		i := find(func(b Block) bool { return label != "" && key(plain(b.Runs), lang) == key(label, lang) })
		if i < 0 {
			i = find(func(b Block) bool { return b.Size >= 1.4 })
		}
		switch {
		case i >= 0:
			level := 2
			if short && label != "" {
				level = 1
			}
			bs[i] = Block{Kind: "h", Level: level, Runs: []Run{{Text: plain(bs[i].Runs)}}}
			at = i
		case label != "" && textLen(bs) > 0:
			bs = slices.Insert(bs, 0, Block{Kind: "h", Level: 2, Runs: []Run{{Text: label}}})
			return bs
		default:
			return bs
		}
	}
	h := bs[at]
	h.Wrap = ""
	// Bitişik başlıklar ("1" + "Ad") birleşir.
	end := at + 1
	for end < len(bs) && bs[end].Kind == "h" && bs[end].Level == h.Level {
		h.Runs = []Run{{Text: plain(h.Runs) + " " + plain(bs[end].Runs)}}
		end++
	}
	if label != "" && key(label, lang) == key(plain(h.Runs), lang) {
		h.Runs = []Run{{Text: label}}
	}
	// Öncesinde yalnız süs/epigraf varsa başlık en üste çıkar.
	for _, b := range bs[:at] {
		if b.Kind == "p" && b.Wrap == "" {
			return slices.Replace(bs, at, end, h)
		}
	}
	rest := slices.Concat(bs[:at], bs[end:])
	return slices.Insert(rest, 0, h)
}

var (
	junkFileRe = regexp.MustCompile(`^(toc|nav|contents|icindekiler|copyright|kunye|title|titlepage|halftitle|ickapak)\d*$|aboutthe(author|publisher)|about_the_(author|publisher)|otherbooks|alsoby|_(cop|toc|tp|adc|ath)_`)
	junkHeadRe = regexp.MustCompile(`^(contents|tableofcontents|icindekiler|copyright|titlepage|abouttheauthor|aboutthepublisher|alsoby.*|otherbooks.*|bythesameauthor|booksby.*|yazarhakkinda|yazarindiger.*|kunye)$`)
)

// junk, sayfanın kitap metni olmadığını düşündüren nedeni döndürür.
func (u *unpacker) junk(file, label string, bs []Block) string {
	lang := u.book.Meta["language"]
	base := foldTR.Replace(lower(strings.TrimSuffix(path.Base(file), path.Ext(file)), "tr"))
	if junkFileRe.MatchString(base) {
		return "dosya adı"
	}
	head := label
	if len(bs) > 0 && bs[0].Kind == "h" {
		head = plain(bs[0].Runs)
	}
	if junkHeadRe.MatchString(key(head, lang)) {
		return "başlık"
	}
	// Yalnız kitap adı/yazardan oluşan sayfa: iç kapak.
	known := map[string]bool{}
	for _, f := range strings.Fields(u.book.Meta["title"] + " " + u.book.Meta["author"]) {
		known[key(f, lang)] = true
	}
	words := 0
	for _, b := range bs {
		if b.Kind == "table" {
			return ""
		}
		for _, f := range strings.Fields(plain(b.Runs)) {
			if !known[key(f, lang)] {
				return ""
			}
			words++
		}
	}
	if words > 0 && words < 20 {
		return "iç kapak"
	}
	return ""
}

func dropEdgeBreaks(bs []Block) []Block {
	edge := func(b Block) bool { return b.Kind != "p" && b.Kind != "li" && b.Kind != "table" }
	var out []Block
	for i, b := range bs {
		if b.Kind == "break" {
			if len(out) == 0 || edge(out[len(out)-1]) {
				continue
			}
			j := i + 1
			for j < len(bs) && bs[j].Kind == "break" {
				j++
			}
			if j == len(bs) || edge(bs[j]) || (out[len(out)-1].Wrap != "" && out[len(out)-1].Wrap == bs[j].Wrap) {
				continue
			}
		}
		out = append(out, b)
	}
	return out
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
		u.file = n.file
		w := &walker{u: u}
		var runs []Run
		w.inline(n.node, ctx{}, false, false, &runs)
		// Geri dönüş bağlantısının numarasını at.
		text := strings.ReplaceAll(inlineMD(normalize(runs)), "\\\n", " ")
		text = regexp.MustCompile(`^(<sup>)?(\[\^\d+\]|\\?\[?(\d{1,4}|(\\\*){1,3}|†|‡)[\]).]?)(</sup>)?\s*`).ReplaceAllString(text, "")
		fmt.Fprintf(&md, "[^%s]: %s\n\n", n.id, text)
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
	if err := os.WriteFile(mdPath, []byte(text), 0o644); err != nil {
		return err
	}
	if rm.Len() > 0 {
		if err := os.WriteFile(filepath.Join(out, "removed.md"), []byte(rm.String()), 0o644); err != nil {
			return err
		}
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
	fmt.Printf("%s: %d kısım, %d bölüm, %d sahne geçişi, %d dipnot, %d resim\n", mdPath, heads[1], heads[2], breaks, len(u.list), nimg)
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
