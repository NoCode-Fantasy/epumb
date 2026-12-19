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

var foldTR = strings.NewReplacer(
	"ı", "i",
	"ğ", "g",
	"ü", "u",
	"ş", "s",
	"ö", "o",
	"ç", "c",
	"â", "a",
	"î", "i",
	"\u0307", "",
)

// normalizeKey strips punctuation/whitespace and folds Turkish characters for fuzzy matching.
func normalizeKey(s, lang string) string {
	folded := foldTR.Replace(lowerForLang(s, lang))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, folded)
}

// retitle replaces a heading block's text while preserving any footnote references attached to it.
func retitle(heading *markdown.Block, newTitle string) {
	runs := []markdown.Run{{Text: newTitle}}
	for _, run := range heading.Runs {
		if run.Note != "" {
			runs = append(runs, run)
		}
	}
	heading.Runs = runs
}

func textRuneCount(blocks []markdown.Block) int {
	total := 0
	for _, block := range blocks {
		if block.Kind == markdown.KindParagraph || block.Kind == markdown.KindListItem {
			total += utf8.RuneCountInString(markdown.PlainText(block.Runs))
		}
	}
	return total
}

// sectionHeading determines the main heading of a spine file, normalizes heading levels,
// merges consecutive split headings, and moves the heading to the top when appropriate.
func (u *unpacker) sectionHeading(blocks []markdown.Block, tocLabel string) []markdown.Block {
	lang := u.book.MetaValue("language")
	isShortPage := textRuneCount(blocks) < 200
	firstHeadingIdx := slices.IndexFunc(blocks, func(b markdown.Block) bool { return b.Kind == markdown.KindHeading })

	normalizeHeadingLevels(blocks, isShortPage)

	if firstHeadingIdx < 0 {
		var ok bool
		blocks, firstHeadingIdx, ok = inferHeading(blocks, tocLabel, lang, isShortPage)
		if !ok {
			return blocks
		}
	}

	return mergeAndHoistHeading(blocks, firstHeadingIdx, tocLabel, lang)
}

// normalizeHeadingLevels maps provisional HTML heading levels to clean Markdown H1/H2/H3 levels.
func normalizeHeadingLevels(blocks []markdown.Block, isShortPage bool) {
	seenH1 := false
	for i := range blocks {
		if blocks[i].Kind != markdown.KindHeading {
			continue
		}
		switch {
		case blocks[i].Level == -1:
			// Explicitly marked part headings (e.g. class="part") become H1.
			blocks[i].Level = 1
		case blocks[i].Level == 1 && isShortPage:
			// Short standalone pages (like part dividers) keep H1.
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
}

// inferHeading promotes an opening paragraph matching the TOC label or large font size,
// or injects a synthetic heading from tocLabel when no HTML heading exists.
// ok is true if a promoted heading at headingIdx should go through mergeAndHoistHeading.
func inferHeading(blocks []markdown.Block, tocLabel, lang string, isShortPage bool) (out []markdown.Block, headingIdx int, ok bool) {
	findCandidate := func(matchFn func(markdown.Block) bool) int {
		for i, block := range blocks {
			if block.Kind != markdown.KindParagraph {
				continue
			}
			length := utf8.RuneCountInString(markdown.PlainText(block.Runs))
			if length > 0 && length <= 80 && matchFn(block) {
				return i
			}
			return -1
		}
		return -1
	}

	candidateIdx := findCandidate(func(b markdown.Block) bool {
		return tocLabel != "" && normalizeKey(markdown.PlainText(b.Runs), lang) == normalizeKey(tocLabel, lang)
	})
	if candidateIdx < 0 {
		candidateIdx = findCandidate(func(b markdown.Block) bool { return b.Size >= 1.4 })
	}

	switch {
	case candidateIdx >= 0:
		level := 2
		if isShortPage && tocLabel != "" {
			level = 1
		}
		blocks[candidateIdx] = markdown.Block{
			Kind:  markdown.KindHeading,
			Level: level,
			Runs:  []markdown.Run{{Text: markdown.PlainText(blocks[candidateIdx].Runs)}},
		}
		return blocks, candidateIdx, true

	case tocLabel != "" && textRuneCount(blocks) > 0:
		synthetic := markdown.Block{
			Kind:  markdown.KindHeading,
			Level: 2,
			Runs:  []markdown.Run{{Text: tocLabel}},
		}
		return slices.Insert(blocks, 0, synthetic), 0, false

	default:
		return blocks, -1, false
	}
}

// mergeAndHoistHeading merges consecutive headings of the same level (e.g., "Chapter 1" + "The Beginning"),
// aligns casing with tocLabel when equivalent, and moves the heading above leading decorative/wrapped blocks.
func mergeAndHoistHeading(blocks []markdown.Block, firstHeadingIdx int, tocLabel, lang string) []markdown.Block {
	heading := blocks[firstHeadingIdx]
	heading.Wrap = ""

	mergeEndIdx := firstHeadingIdx + 1
	for mergeEndIdx < len(blocks) && blocks[mergeEndIdx].Kind == markdown.KindHeading && blocks[mergeEndIdx].Level == heading.Level {
		joinedTitle := markdown.PlainText(heading.Runs) + " " + markdown.PlainText(blocks[mergeEndIdx].Runs)
		heading.Runs = slices.Concat(heading.Runs, blocks[mergeEndIdx].Runs)
		retitle(&heading, joinedTitle)
		mergeEndIdx++
	}

	if tocLabel != "" && normalizeKey(tocLabel, lang) == normalizeKey(markdown.PlainText(heading.Runs), lang) {
		retitle(&heading, tocLabel)
	}

	// Only hoist the heading to the top if everything before it is decorative or wrapped (e.g., an epigraph).
	for _, prior := range blocks[:firstHeadingIdx] {
		if prior.Kind == markdown.KindParagraph && prior.Wrap == "" {
			return slices.Replace(blocks, firstHeadingIdx, mergeEndIdx, heading)
		}
	}

	remaining := slices.Concat(blocks[:firstHeadingIdx], blocks[mergeEndIdx:])
	return slices.Insert(remaining, 0, heading)
}

// Patterns recognize both English and Turkish non-book pages (TOC, copyright, title pages, author bios).
var (
	junkFileRe = regexp.MustCompile(`^(toc|nav|contents|icindekiler|copyright|kunye|title|titlepage|halftitle|ickapak)\d*$|aboutthe(author|publisher)|about_the_(author|publisher)|otherbooks|alsoby|_(cop|toc|tp|adc|ath)_`)
	junkHeadRe = regexp.MustCompile(`^(contents|tableofcontents|icindekiler|copyright|titlepage|abouttheauthor|aboutthepublisher|alsoby.*|otherbooks.*|bythesameauthor|booksby.*|yazarhakkinda|yazarindiger.*|kunye)$`)
)

// nonBookReason returns a short reason if the page looks like front/back boilerplate
// (TOC, copyright, title page, author bio), or "" if it should be kept.
func (u *unpacker) nonBookReason(filePath, tocLabel string, blocks []markdown.Block) string {
	lang := u.book.MetaValue("language")
	baseName := path.Base(filePath)
	stem := strings.TrimSuffix(baseName, path.Ext(baseName))
	normalizedStem := foldTR.Replace(lowerForLang(stem, "tr"))

	if junkFileRe.MatchString(normalizedStem) {
		return "filename"
	}

	headingText := tocLabel
	if len(blocks) > 0 && blocks[0].Kind == markdown.KindHeading {
		headingText = markdown.PlainText(blocks[0].Runs)
	}
	if junkHeadRe.MatchString(normalizeKey(headingText, lang)) {
		return "heading"
	}

	if isTitlePage(blocks, u.book.MetaValue("title"), strings.Join(u.book.Meta["author"], " "), lang) {
		return "title page"
	}
	return ""
}

// isTitlePage reports whether the page consists solely of a few words from the book's title and author.
func isTitlePage(blocks []markdown.Block, title, author, lang string) bool {
	knownWords := map[string]bool{}
	for _, word := range strings.Fields(title + " " + author) {
		knownWords[normalizeKey(word, lang)] = true
	}

	wordCount := 0
	for _, block := range blocks {
		if block.Kind == markdown.KindTable {
			return false
		}
		for _, word := range strings.Fields(markdown.PlainText(block.Runs)) {
			if !knownWords[normalizeKey(word, lang)] {
				return false
			}
			wordCount++
		}
	}
	return wordCount > 0 && wordCount < 20
}

// dropEdgeBreaks removes redundant scene breaks at the start/end of sections,
// adjacent to non-paragraph blocks, or between consecutive blocks of the same wrapper.
func dropEdgeBreaks(blocks []markdown.Block) []markdown.Block {
	isStructuralEdge := func(b markdown.Block) bool {
		return b.Kind != markdown.KindParagraph && b.Kind != markdown.KindListItem && b.Kind != markdown.KindTable
	}

	out := make([]markdown.Block, 0, len(blocks))
	for i, block := range blocks {
		if block.Kind == markdown.KindBreak {
			if len(out) == 0 || isStructuralEdge(out[len(out)-1]) {
				continue
			}

			nextIdx := i + 1
			for nextIdx < len(blocks) && blocks[nextIdx].Kind == markdown.KindBreak {
				nextIdx++
			}

			prevBlock := out[len(out)-1]
			atEnd := nextIdx == len(blocks)
			nextIsEdge := !atEnd && isStructuralEdge(blocks[nextIdx])
			sameNonEmptyWrap := !atEnd && prevBlock.Wrap != "" && prevBlock.Wrap == blocks[nextIdx].Wrap

			if atEnd || nextIsEdge || sameNonEmptyWrap {
				continue
			}
		}
		out = append(out, block)
	}
	return out
}

// Matches both English and Turkish back-matter section titles.
var backMatterRe = regexp.MustCompile(`^(sondeyis|sonsoz|epilog|epilogue|ek|ekler|afterword|appendix.*|glossary|sozluk|tesekkur|acknowledge?ments?)$`)

// PromoteBackMatter elevates back-matter chapters (epilogue, appendix, acknowledgments, etc.)
// after the final H1 part to top-level H1 so they don't appear nested under the last part in the TOC.
func PromoteBackMatter(blocks []markdown.Block, lang string) {
	lastH1Idx := -1
	for i, block := range blocks {
		if block.Kind == markdown.KindHeading && block.Level == 1 {
			lastH1Idx = i
		}
	}
	if lastH1Idx < 0 {
		return
	}

	inBackMatter := false
	for i := lastH1Idx + 1; i < len(blocks); i++ {
		if blocks[i].Kind != markdown.KindHeading || blocks[i].Level != 2 {
			continue
		}
		if backMatterRe.MatchString(normalizeKey(markdown.PlainText(blocks[i].Runs), lang)) {
			inBackMatter = true
		}
		if inBackMatter {
			blocks[i].Level = 1
		}
	}
}
