// structure.go: bölüm başlıkları ve kitap dışı sayfalar.
package main

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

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

// retitle başlık metnini değiştirir, dipnot atıflarını korur.
func retitle(h *Block, title string) {
	runs := []Run{{Text: title}}
	for _, r := range h.Runs {
		if r.Note != "" {
			runs = append(runs, r)
		}
	}
	h.Runs = runs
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
		joined := plain(h.Runs) + " " + plain(bs[end].Runs)
		h.Runs = slices.Concat(h.Runs, bs[end].Runs)
		retitle(&h, joined)
		end++
	}
	if label != "" && key(label, lang) == key(plain(h.Runs), lang) {
		retitle(&h, label)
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

var backMatterRe = regexp.MustCompile(`^(sondeyis|sonsoz|epilog|epilogue|ek|ekler|afterword|appendix.*|glossary|sozluk|arsarcanum|tesekkur|acknowledge?ments?)$`)

// promoteBackMatter, son kısımdan sonraki sondeyiş/ek bölümlerini üst düzeye
// çıkarır; yoksa içindekilerde son kısmın altında görünürler.
func promoteBackMatter(bs []Block, lang string) {
	last := -1
	for i, b := range bs {
		if b.Kind == "h" && b.Level == 1 {
			last = i
		}
	}
	if last < 0 {
		return
	}
	back := false
	for i := last + 1; i < len(bs); i++ {
		if bs[i].Kind != "h" || bs[i].Level != 2 {
			continue
		}
		back = back || backMatterRe.MatchString(key(plain(bs[i].Runs), lang))
		if back {
			bs[i].Level = 1
		}
	}
}
