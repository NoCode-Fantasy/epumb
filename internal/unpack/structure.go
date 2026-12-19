// structure.go: Chapter heading detection, non-book page filtering, and back-matter promotion.
package unpack

import (
	"epubmd/internal/markdown"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func lowerForLang(s, lang string) string {
	if strings.HasPrefix(lang, "tr") {
		return strings.ToLowerSpecial(unicode.TurkishCase, s)
	}
	return strings.ToLower(s)
}

var foldDiacritics = strings.NewReplacer(
	"ı", "i", "ğ", "g", "ü", "u", "ş", "s", "ö", "o", "ç", "c", "\u0307", "",
	"ä", "a", "ß", "ss", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"á", "a", "à", "a", "â", "a", "ã", "a", "ą", "a",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o",
	"ú", "u", "ù", "u", "û", "u",
	"ñ", "n", "ń", "n", "ć", "c", "ł", "l", "ś", "s", "ź", "z", "ż", "z",
)

// normalizeKey strips punctuation/whitespace and folds Latin/Turkish diacritics for fuzzy matching.
func normalizeKey(s, lang string) string {
	folded := foldDiacritics.Replace(lowerForLang(s, lang))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, folded)
}

func retitle(heading *markdown.Block, newTitle string) {
	runs := []markdown.Run{{Text: newTitle}}
	for _, r := range heading.Runs {
		if r.Note != "" {
			runs = append(runs, r)
		}
	}
	heading.Runs = runs
}

func textRuneCount(blocks []markdown.Block) int {
	total := 0
	for _, b := range blocks {
		if b.Kind == markdown.KindParagraph || b.Kind == markdown.KindListItem || b.Kind == markdown.KindCode {
			total += utf8.RuneCountInString(markdown.PlainText(b.Runs))
		}
	}
	return total
}

// sectionHeading determines the main heading of a spine file, normalizes heading levels,
// merges consecutive split headings, and moves the heading to the top when appropriate.
func (u *unpacker) sectionHeading(blocks []markdown.Block, tocLabel string) []markdown.Block {
	lang := u.book.MetaValue("language")
	isShortPage := textRuneCount(blocks) < 200
	firstIdx := slices.IndexFunc(blocks, func(b markdown.Block) bool { return b.Kind == markdown.KindHeading })

	seenH1 := false
	for i := range blocks {
		if blocks[i].Kind != markdown.KindHeading {
			continue
		}
		switch {
		case blocks[i].Level == -1:
			blocks[i].Level = 1
		case blocks[i].Level == 1 && isShortPage:
		case blocks[i].Level <= 2:
			seenH1 = seenH1 || blocks[i].Level == 1
			if blocks[i].Level == 2 && seenH1 {
				blocks[i].Level = 3
			} else {
				blocks[i].Level = 2
			}
		default:
			blocks[i].Level = 3
		}
	}

	if firstIdx < 0 {
		findCandidate := func(matchFn func(markdown.Block) bool) int {
			for i, b := range blocks {
				if b.Kind != markdown.KindParagraph {
					continue
				}
				if n := utf8.RuneCountInString(markdown.PlainText(b.Runs)); n > 0 && n <= 80 && matchFn(b) {
					return i
				}
				return -1
			}
			return -1
		}
		cand := findCandidate(func(b markdown.Block) bool {
			return tocLabel != "" && normalizeKey(markdown.PlainText(b.Runs), lang) == normalizeKey(tocLabel, lang)
		})
		if cand < 0 {
			cand = findCandidate(func(b markdown.Block) bool { return b.Size >= 1.4 })
		}
		switch {
		case cand >= 0:
			level := 2
			if isShortPage && tocLabel != "" {
				level = 1
			}
			blocks[cand] = markdown.Block{Kind: markdown.KindHeading, Level: level, Runs: []markdown.Run{{Text: markdown.PlainText(blocks[cand].Runs)}}}
			firstIdx = cand
		case tocLabel != "" && textRuneCount(blocks) > 0:
			return slices.Insert(blocks, 0, markdown.Block{Kind: markdown.KindHeading, Level: 2, Runs: []markdown.Run{{Text: tocLabel}}})
		default:
			return blocks
		}
	}

	h := blocks[firstIdx]
	h.Wrap = ""
	endIdx := firstIdx + 1
	for endIdx < len(blocks) && blocks[endIdx].Kind == markdown.KindHeading && blocks[endIdx].Level == h.Level {
		joined := markdown.PlainText(h.Runs) + " " + markdown.PlainText(blocks[endIdx].Runs)
		h.Runs = slices.Concat(h.Runs, blocks[endIdx].Runs)
		retitle(&h, joined)
		endIdx++
	}
	if tocLabel != "" && normalizeKey(tocLabel, lang) == normalizeKey(markdown.PlainText(h.Runs), lang) {
		retitle(&h, tocLabel)
	}
	for _, prior := range blocks[:firstIdx] {
		if prior.Kind == markdown.KindParagraph && prior.Wrap == "" {
			return slices.Replace(blocks, firstIdx, endIdx, h)
		}
	}
	return slices.Insert(slices.Concat(blocks[:firstIdx], blocks[endIdx:]), 0, h)
}

// Patterns recognize common non-book boilerplate pages across major languages (EN, TR, DE, FR, ES, IT, PT, NL, PL, RU).
var (
	junkFileRe = regexp.MustCompile(`^(toc|nav|contents|icindekiler|inhalt|sommaire|indice|sumario|inhoud|copyright|kunye|impressum|colophon|title|titlepage|halftitle|ickapak)\d*$|aboutthe(author|publisher)|about_the_(author|publisher)|otherbooks|alsoby|_(cop|toc|tp|adc|ath)_`)
	junkHeadRe = regexp.MustCompile(`^(contents|tableofcontents|icindekiler|inhalt|inhaltsverzeichnis|sommaire|tabledesmatieres|indice|sumario|inhoud|spistresci|содержание|оглавление|copyright|kunye|impressum|colophon|titlepage|abouttheauthor|aboutthepublisher|alsoby.*|otherbooks.*|bythesameauthor|booksby.*|yazarhakkinda|yazarindiger.*|uberdenautor|aproposdelauteur|sobreelautor|sobreoautor)$`)
)

func (u *unpacker) nonBookReason(filePath, tocLabel string, blocks []markdown.Block) string {
	lang := u.book.MetaValue("language")
	base := path.Base(filePath)
	stem := foldDiacritics.Replace(lowerForLang(strings.TrimSuffix(base, path.Ext(base)), "tr"))
	if junkFileRe.MatchString(stem) {
		return "filename"
	}

	heading := tocLabel
	if len(blocks) > 0 && blocks[0].Kind == markdown.KindHeading {
		heading = markdown.PlainText(blocks[0].Runs)
	}
	if junkHeadRe.MatchString(normalizeKey(heading, lang)) {
		return "heading"
	}

	known := map[string]bool{}
	for _, w := range strings.Fields(u.book.MetaValue("title") + " " + strings.Join(u.book.Meta["author"], " ")) {
		known[normalizeKey(w, lang)] = true
	}
	words := 0
	for _, b := range blocks {
		if b.Kind == markdown.KindTable || b.Kind == markdown.KindCode {
			return ""
		}
		for _, w := range strings.Fields(markdown.PlainText(b.Runs)) {
			if !known[normalizeKey(w, lang)] {
				return ""
			}
			words++
		}
	}
	if words > 0 && words < 20 {
		return "title page"
	}
	return ""
}

func dropEdgeBreaks(blocks []markdown.Block) []markdown.Block {
	isContent := func(b markdown.Block) bool {
		return b.Kind == markdown.KindParagraph || b.Kind == markdown.KindListItem || b.Kind == markdown.KindTable || b.Kind == markdown.KindCode
	}
	out := make([]markdown.Block, 0, len(blocks))
	for i, b := range blocks {
		if b.Kind == markdown.KindBreak {
			if len(out) == 0 || !isContent(out[len(out)-1]) {
				continue
			}
			next := i + 1
			for next < len(blocks) && blocks[next].Kind == markdown.KindBreak {
				next++
			}
			prev := out[len(out)-1]
			if next == len(blocks) || !isContent(blocks[next]) || (prev.Wrap != "" && prev.Wrap == blocks[next].Wrap) {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// Matches back-matter section titles across major languages (EN, TR, DE, FR, ES, IT, PT, NL, PL, RU).
var backMatterRe = regexp.MustCompile(`^(sondeyis|sonsoz|epilog|epilogue|epilogo|nachwort|postface|posfacio|afterword|ek|ekler|appendix.*|anhang.*|annexe.*|apendice.*|appendice.*|glossary|sozluk|glossar|glossaire|glosario|glossario|tesekkur|acknowledge?ments?|danksagung|remerciements|agradecimientos|agradecimentos|эпилог|послесловие|приложение|глоссарий)$`)

// PromoteBackMatter elevates back-matter chapters after the final H1 part to top-level H1.
func PromoteBackMatter(blocks []markdown.Block, lang string) {
	lastH1 := -1
	for i, b := range blocks {
		if b.Kind == markdown.KindHeading && b.Level == 1 {
			lastH1 = i
		}
	}
	if lastH1 < 0 {
		return
	}
	promote := false
	for i := lastH1 + 1; i < len(blocks); i++ {
		if blocks[i].Kind != markdown.KindHeading || blocks[i].Level != 2 {
			continue
		}
		if backMatterRe.MatchString(normalizeKey(markdown.PlainText(blocks[i].Runs), lang)) {
			promote = true
		}
		if promote {
			blocks[i].Level = 1
		}
	}
}
