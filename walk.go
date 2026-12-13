// walk.go: XHTML ağacını bloklara çevirir.
package main

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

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
			} else {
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
			h := Block{Kind: "h", Level: level, Runs: text}
			retitle(&h, t)
			w.blocks = append(w.blocks, h)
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
