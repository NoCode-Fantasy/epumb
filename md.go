// md.go: ara format. Blok/satır içi model, yazıcı ve okuyucu.
package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Run, aynı biçime sahip bir metin parçası (ya da satır içi resim/dipnot).
type Run struct {
	Text              string
	I, B, U, Sup, Sub bool
	Img, Note         string
}

// Block türleri: h, p, li, break, page, img, table.
type Block struct {
	Kind  string
	Level int    // h
	Wrap  string // p: "", epigraph, quote, center, right
	Runs  []Run
	Src   string     // img
	Rows  [][]string // table

	Size float64 // yalnız unpack: font boyutu (em)
}

type Note struct {
	ID   string
	Runs []Run
}

func plain(rs []Run) string {
	var b strings.Builder
	for _, r := range rs {
		if r.Text == "\n" {
			b.WriteByte(' ')
		} else {
			b.WriteString(r.Text)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func sameStyle(a, b Run) bool {
	return a.I == b.I && a.B == b.B && a.U == b.U && a.Sup == b.Sup && a.Sub == b.Sub &&
		a.Img == "" && b.Img == "" && a.Note == "" && b.Note == "" && a.Text != "\n" && b.Text != "\n"
}

var spaceRe = regexp.MustCompile(`[ \t\r\n\f]+`)

// normalize komşu parçaları birleştirir, boşlukları sadeleştirir, uçları kırpar.
func normalize(rs []Run) []Run {
	var out []Run
	for _, r := range rs {
		if r.Text != "\n" {
			r.Text = spaceRe.ReplaceAllString(r.Text, " ")
			if r.Text == "" && r.Img == "" && r.Note == "" {
				continue
			}
		}
		if n := len(out); n > 0 && sameStyle(out[n-1], r) {
			out[n-1].Text = spaceRe.ReplaceAllString(out[n-1].Text+r.Text, " ")
			continue
		}
		out = append(out, r)
	}
	blank := func(r Run) bool { return r.Img == "" && r.Note == "" && strings.TrimSpace(r.Text) == "" }
	for len(out) > 0 && blank(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && blank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		out[0].Text = strings.TrimLeft(out[0].Text, " ")
		out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " ")
	}
	for i := range out {
		if out[i].Text == "\n" {
			if i > 0 && out[i-1].Text != "\n" {
				out[i-1].Text = strings.TrimRight(out[i-1].Text, " ")
			}
			if i+1 < len(out) && out[i+1].Text != "\n" {
				out[i+1].Text = strings.TrimLeft(out[i+1].Text, " ")
			}
		}
	}
	return out
}

func escapeText(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		var next rune
		if i+1 < len(r) {
			next = r[i+1]
		}
		switch {
		case c == '\\' || c == '*' || c == '_',
			c == '<' && (next == '/' || unicode.IsLetter(next)),
			c == '[' && (next == '^' || (i > 0 && r[i-1] == '!')):
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// writeAll parçaları önce birleştirmeden sırayla yazar.
func writeAll(b *strings.Builder, parts ...string) {
	for _, p := range parts {
		b.WriteString(p)
	}
}

func inlineMD(rs []Run) string {
	var b strings.Builder
	for _, r := range rs {
		switch {
		case r.Img != "":
			fmt.Fprintf(&b, "![](%s)", r.Img)
		case r.Note != "":
			fmt.Fprintf(&b, "[^%s]", r.Note)
		case r.Text == "\n":
			b.WriteString("\\\n")
		default:
			core := strings.TrimSpace(r.Text)
			if core == "" {
				b.WriteString(r.Text)
				continue
			}
			lead := r.Text[:strings.Index(r.Text, core)]
			trail := r.Text[len(lead)+len(core):]
			open, close := "", ""
			for _, m := range []struct {
				on   bool
				o, c string
			}{{r.U, "<u>", "</u>"}, {r.Sup, "<sup>", "</sup>"}, {r.Sub, "<sub>", "</sub>"}, {r.B, "**", "**"}, {r.I, "_", "_"}} {
				if m.on {
					open, close = open+m.o, m.c+close
				}
			}
			writeAll(&b, lead, open, escapeText(core), close, trail)
		}
	}
	// Satır kırmadan sonraki satır da blok başlangıcı gibi görünmemeli
	// (diğer Markdown görüntüleyiciler için).
	lines := strings.Split(b.String(), "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = guard(lines[i])
	}
	return strings.Join(lines, "\n")
}

var blockStartRe = regexp.MustCompile(`^(#|- |:::|\||---|!\[|\[\^)`)

func guard(s string) string {
	if blockStartRe.MatchString(s) && !strings.HasPrefix(s, "![](") && !strings.HasPrefix(s, "[^") {
		return "\\" + s
	}
	return s
}

// writeBlocks blokları Markdown'a döker; aynı Wrap'li komşular tek ::: bloğu olur.
func writeBlocks(b *strings.Builder, blocks []Block) {
	wrap := ""
	prev := ""
	for _, bl := range blocks {
		if bl.Wrap != wrap {
			if wrap != "" {
				b.WriteString(":::\n\n")
			}
			if bl.Wrap != "" {
				fmt.Fprintf(b, "::: %s\n\n", bl.Wrap)
			}
			wrap, prev = bl.Wrap, ""
		}
		if prev == "li" && bl.Kind != "li" {
			b.WriteByte('\n')
		}
		switch bl.Kind {
		case "h":
			var notes []Run
			for _, r := range bl.Runs {
				if r.Note != "" {
					notes = append(notes, r)
				}
			}
			fmt.Fprintf(b, "%s %s%s\n\n", strings.Repeat("#", bl.Level), escapeText(plain(bl.Runs)), inlineMD(notes))
		case "p":
			writeAll(b, guard(inlineMD(bl.Runs)), "\n\n")
		case "li":
			writeAll(b, "- ", inlineMD(bl.Runs), "\n")
		case "break":
			b.WriteString("* * *\n\n")
		case "page":
			b.WriteString("---\n\n")
		case "img":
			fmt.Fprintf(b, "![](%s)\n\n", bl.Src)
		case "table":
			for _, row := range bl.Rows {
				writeAll(b, "| ", strings.Join(row, " | "), " |\n")
			}
			b.WriteByte('\n')
		}
		prev = bl.Kind
	}
	if wrap != "" {
		b.WriteString(":::\n\n")
	}
}

var (
	imgRe     = regexp.MustCompile(`^!\[[^\]]*\]\(([^)]+)\)`)
	noteRefRe = regexp.MustCompile(`^\[\^([^\]\s]+)\]`)
	noteDefRe = regexp.MustCompile(`^\[\^([^\]\s]+)\]:\s*(.*)$`)
	headRe    = regexp.MustCompile(`^(#{1,3})\s+(.*)$`)
)

func parseInline(s string) (rs []Run, unbalanced bool) {
	var cur Run
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			r := cur
			r.Text = text.String()
			rs = append(rs, r)
			text.Reset()
		}
	}
	tags := []struct {
		tag  string
		flag *bool
		val  bool
	}{{"<u>", &cur.U, true}, {"</u>", &cur.U, false}, {"<sup>", &cur.Sup, true}, {"</sup>", &cur.Sup, false}, {"<sub>", &cur.Sub, true}, {"</sub>", &cur.Sub, false}}
	for i := 0; i < len(s); {
		rest := s[i:]
		if rest[0] == '\\' && len(rest) > 1 && rest[1] < 128 && (unicode.IsPunct(rune(rest[1])) || unicode.IsSymbol(rune(rest[1]))) {
			text.WriteByte(rest[1])
			i += 2
			continue
		}
		if rest[0] == '\n' {
			flush()
			rs = append(rs, Run{Text: "\n"})
			i++
			continue
		}
		if strings.HasPrefix(rest, "**") {
			flush()
			cur.B = !cur.B
			i += 2
			continue
		}
		if rest[0] == '*' || rest[0] == '_' {
			flush()
			cur.I = !cur.I
			i++
			continue
		}
		if m := imgRe.FindStringSubmatch(rest); m != nil {
			flush()
			rs = append(rs, Run{Img: m[1]})
			i += len(m[0])
			continue
		}
		if m := noteRefRe.FindStringSubmatch(rest); m != nil {
			flush()
			rs = append(rs, Run{Note: m[1]})
			i += len(m[0])
			continue
		}
		tagged := false
		for _, t := range tags {
			if strings.HasPrefix(rest, t.tag) {
				flush()
				*t.flag = t.val
				i += len(t.tag)
				tagged = true
				break
			}
		}
		if !tagged {
			text.WriteByte(rest[0])
			i++
		}
	}
	flush()
	return rs, cur.I || cur.B || cur.U || cur.Sup || cur.Sub
}

type Doc struct {
	Meta   map[string]string
	Blocks []Block
	Notes  map[string][]Run
	Warn   []string
}

// hardBreak: satır tek sayıda \ ile bitiyorsa satır kırmadır.
func hardBreak(s string) bool { return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1 }

func parseMD(src string) Doc {
	d := Doc{Meta: map[string]string{}, Notes: map[string][]Run{}}
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n"), "\n")
	i := 0
	if len(lines) > 0 && lines[0] == "---" {
		for i = 1; i < len(lines) && lines[i] != "---"; i++ {
			if k, v, ok := strings.Cut(lines[i], ":"); ok {
				d.Meta[strings.TrimSpace(k)] = unquote(strings.TrimSpace(v))
			}
		}
		i++
	}
	var stack []string
	var para []string
	paraLine := 0
	kind := "p"
	inline := func(s string, line int) []Run {
		rs, bad := parseInline(s)
		if bad {
			d.Warn = append(d.Warn, fmt.Sprintf("satır %d: kapanmamış _ / ** / <u> işareti", line))
		}
		return normalize(rs)
	}
	wrap := func() string {
		if len(stack) == 0 {
			return ""
		}
		return stack[len(stack)-1]
	}
	flush := func() {
		if len(para) == 0 {
			return
		}
		var s strings.Builder
		for n, l := range para {
			if n > 0 {
				prev := para[n-1]
				if hardBreak(prev) {
					t := strings.TrimSuffix(s.String(), `\`)
					s.Reset()
					writeAll(&s, t, "\n")
				} else {
					s.WriteByte(' ')
				}
			}
			s.WriteString(l)
		}
		d.Blocks = append(d.Blocks, Block{Kind: kind, Wrap: wrap(), Runs: inline(s.String(), paraLine)})
		para, kind = nil, "p"
	}
	add := func(b Block) {
		flush()
		b.Wrap = wrap()
		d.Blocks = append(d.Blocks, b)
	}
	for ; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		switch {
		case l == "":
			flush()
		case len(para) > 0 && hardBreak(para[len(para)-1]):
			para = append(para, l)
		case strings.HasPrefix(l, ":::"):
			flush()
			if name := strings.TrimSpace(l[3:]); name != "" {
				stack = append(stack, name)
			} else if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			} else {
				d.Warn = append(d.Warn, fmt.Sprintf("satır %d: fazladan :::", i+1))
			}
		case l == "---":
			add(Block{Kind: "page"})
		case l == "* * *" || l == "***":
			add(Block{Kind: "break"})
		case headRe.MatchString(l):
			m := headRe.FindStringSubmatch(l)
			add(Block{Kind: "h", Level: len(m[1]), Runs: inline(m[2], i+1)})
		case noteDefRe.MatchString(l):
			flush()
			m := noteDefRe.FindStringSubmatch(l)
			d.Notes[m[1]] = inline(m[2], i+1)
		case strings.HasPrefix(l, "!["):
			if m := imgRe.FindStringSubmatch(l); m != nil && m[0] == l {
				add(Block{Kind: "img", Src: m[1]})
				continue
			}
			if len(para) == 0 {
				paraLine = i + 1
			}
			para = append(para, l)
		case strings.HasPrefix(l, "- "):
			flush()
			kind, para, paraLine = "li", []string{l[2:]}, i+1
		case strings.HasPrefix(l, "|"):
			cells := strings.Split(strings.Trim(l, "|"), "|")
			for n := range cells {
				cells[n] = strings.TrimSpace(cells[n])
			}
			flush()
			if n := len(d.Blocks); n > 0 && d.Blocks[n-1].Kind == "table" {
				d.Blocks[n-1].Rows = append(d.Blocks[n-1].Rows, cells)
			} else {
				add(Block{Kind: "table", Rows: [][]string{cells}})
			}
		default:
			if len(para) == 0 {
				paraLine = i + 1
			}
			para = append(para, l)
		}
	}
	flush()
	if len(stack) > 0 {
		d.Warn = append(d.Warn, "kapatılmamış ::: bloğu: "+strings.Join(stack, ", "))
	}
	return d
}