// structure.go: Chapter heading detection, non-book page filtering, and back-matter promotion.
package unpack

import (
	"epubmd/internal/markdown"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// ============================================================================
// Run & Block Metrics
// ============================================================================

// hasInlineStyle reports whether runs carry formatting, code, images, or footnote refs.
func hasInlineStyle(runs []markdown.Run) bool {
	for _, r := range runs {
		switch r.Kind {
		case markdown.RunCode, markdown.RunImage, markdown.RunNote:
			return true
		case markdown.RunText:
			if r.Style != 0 {
				return true
			}
		}
	}
	return false
}

// stripUniformBold clears StyleBold when every non-empty text run in runs is bold,
// preventing CSS `p.ch { font-weight: bold }` from producing `## **Title**` while keeping partial bold.
func stripUniformBold(runs []markdown.Run) []markdown.Run {
	hasText, allBold := false, true
	for _, r := range runs {
		if r.Kind == markdown.RunText && strings.TrimSpace(r.Text) != "" {
			hasText = true
			if !r.Style.Has(markdown.StyleBold) {
				allBold = false
				break
			}
		}
	}
	if !hasText || !allBold {
		return runs
	}
	out := slices.Clone(runs)
	for i := range out {
		if out[i].Kind == markdown.RunText {
			out[i].Style &^= markdown.StyleBold
		}
	}
	return markdown.Normalize(out)
}

func textRuneCount(blocks []markdown.Block) int {
	total := 0
	for _, b := range blocks {
		switch b.Kind {
		case markdown.KindParagraph, markdown.KindListItem:
			total += utf8.RuneCountInString(markdown.PlainText(b.Runs))
		case markdown.KindCode:
			total += utf8.RuneCountInString(b.Code)
		case markdown.KindTable:
			for _, row := range b.Rows {
				for _, cell := range row {
					total += utf8.RuneCountInString(markdown.PlainText(cell))
				}
			}
		}
	}
	return total
}

func unpackBlocksToBlocks(ubs []unpackBlock) []markdown.Block {
	out := make([]markdown.Block, len(ubs))
	for i, ub := range ubs {
		out[i] = ub.block
	}
	return out
}

func hasAnyImage(blocks []markdown.Block) bool {
	runsHaveImage := func(runs []markdown.Run) bool {
		for _, r := range runs {
			if r.Kind == markdown.RunImage {
				return true
			}
		}
		return false
	}
	for _, b := range blocks {
		if b.Kind == markdown.KindImage || runsHaveImage(b.Runs) {
			return true
		}
		for _, row := range b.Rows {
			for _, cell := range row {
				if runsHaveImage(cell) {
					return true
				}
			}
		}
	}
	return false
}

// ============================================================================
// Section Headings
// ============================================================================

// sectionHeading determines the main heading of a spine file, normalizes heading levels,
// merges consecutive split headings, and moves the heading to the top when appropriate.
func (u *unpacker) sectionHeading(ubs []unpackBlock, tocLabel string) []markdown.Block {
	lang := u.book.MetaValue("language")
	isShortPage := textRuneCount(unpackBlocksToBlocks(ubs)) < 200
	firstIdx := slices.IndexFunc(ubs, func(ub unpackBlock) bool { return ub.block.Kind == markdown.KindHeading })

	seenH1 := false
	for i := range ubs {
		if ubs[i].block.Kind != markdown.KindHeading {
			continue
		}
		switch {
		case ubs[i].isPart:
			ubs[i].block.Level = 1
			ubs[i].isPart = false
		case ubs[i].block.Level == 1 && isShortPage:
		case ubs[i].block.Level <= 2:
			seenH1 = seenH1 || ubs[i].block.Level == 1
			if ubs[i].block.Level == 2 && seenH1 {
				ubs[i].block.Level = 3
			} else {
				ubs[i].block.Level = 2
			}
		default:
			ubs[i].block.Level = 3
		}
	}

	blocks := unpackBlocksToBlocks(ubs)

	if firstIdx < 0 {
		findCandidate := func(matchFn func(unpackBlock) bool) int {
			for i, ub := range ubs {
				if ub.block.Kind != markdown.KindParagraph {
					continue
				}
				if n := utf8.RuneCountInString(markdown.PlainText(ub.block.Runs)); n > 0 && n <= 80 && matchFn(ub) {
					return i
				}
				return -1
			}
			return -1
		}
		cand := findCandidate(func(ub unpackBlock) bool {
			return tocLabel != "" && normalizeKey(markdown.PlainText(ub.block.Runs), lang) == normalizeKey(tocLabel, lang)
		})
		if cand < 0 {
			cand = findCandidate(func(ub unpackBlock) bool { return ub.fontSize >= 1.4 })
		}
		switch {
		case cand >= 0:
			level := 2
			if isShortPage && tocLabel != "" {
				level = 1
			}
			blocks[cand] = markdown.Block{
				Kind:  markdown.KindHeading,
				Level: level,
				Runs:  stripUniformBold(blocks[cand].Runs),
			}
			firstIdx = cand
		case tocLabel != "" && (textRuneCount(blocks) > 0 || hasAnyImage(blocks)):
			return slices.Insert(blocks, 0, markdown.Block{
				Kind:  markdown.KindHeading,
				Level: 2,
				Runs:  []markdown.Run{{Kind: markdown.RunText, Text: tocLabel}},
			})
		default:
			return blocks
		}
	}

	h := blocks[firstIdx]
	h.Wrap = ""
	endIdx := firstIdx + 1
	for endIdx < len(blocks) && blocks[endIdx].Kind == markdown.KindHeading && blocks[endIdx].Level == h.Level {
		merged := make([]markdown.Run, 0, len(h.Runs)+1+len(blocks[endIdx].Runs))
		merged = append(merged, h.Runs...)
		merged = append(merged, markdown.Run{Kind: markdown.RunText, Text: " "})
		merged = append(merged, blocks[endIdx].Runs...)
		h.Runs = markdown.Normalize(merged)
		endIdx++
	}
	if tocLabel != "" && !hasInlineStyle(h.Runs) && normalizeKey(tocLabel, lang) == normalizeKey(markdown.PlainText(h.Runs), lang) {
		h.Runs = []markdown.Run{{Kind: markdown.RunText, Text: tocLabel}}
	}
	for _, prior := range blocks[:firstIdx] {
		if prior.Kind == markdown.KindParagraph && prior.Wrap == "" {
			return slices.Replace(blocks, firstIdx, endIdx, h)
		}
	}
	return slices.Insert(slices.Concat(blocks[:firstIdx], blocks[endIdx:]), 0, h)
}

// ============================================================================
// Boilerplate Filtering & Break Cleanup
// ============================================================================

// nonBookReason returns a short reason if a spine page looks like front/back boilerplate.
func (u *unpacker) nonBookReason(filePath, tocLabel string, blocks []markdown.Block, hasSubstantialBody bool) string {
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

	if hasSubstantialBody || hasAnyImage(blocks) {
		return ""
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

// dropEdgeBreaks removes scene breaks at section edges, adjacent to non-content blocks,
// or sandwiched between two blocks sharing the same ::: container wrapper.
func dropEdgeBreaks[T any](items []T, blockOf func(T) markdown.Block) []T {
	isContent := func(b markdown.Block) bool {
		return b.Kind == markdown.KindParagraph || b.Kind == markdown.KindListItem || b.Kind == markdown.KindTable || b.Kind == markdown.KindCode
	}
	out := make([]T, 0, len(items))
	for i, item := range items {
		b := blockOf(item)
		if b.Kind == markdown.KindBreak {
			if len(out) == 0 || !isContent(blockOf(out[len(out)-1])) {
				continue
			}
			next := i + 1
			for next < len(items) && blockOf(items[next]).Kind == markdown.KindBreak {
				next++
			}
			prev := blockOf(out[len(out)-1])
			if next == len(items) || !isContent(blockOf(items[next])) || (prev.Wrap != "" && prev.Wrap == blockOf(items[next]).Wrap) {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// promoteBackMatter elevates back-matter chapters after the final H1 part to top-level H1.
func promoteBackMatter(blocks []markdown.Block, lang string) {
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
