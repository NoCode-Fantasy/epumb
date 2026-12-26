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
		case markdown.RunText, markdown.RunLink:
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
		if (r.Kind == markdown.RunText || r.Kind == markdown.RunLink) && strings.TrimSpace(r.Text) != "" {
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
		if out[i].Kind == markdown.RunText || out[i].Kind == markdown.RunLink {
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

func hasBodyContent(blocks []markdown.Block) bool {
	if hasAnyImage(blocks) {
		return true
	}
	for _, b := range blocks {
		switch b.Kind {
		case markdown.KindImage, markdown.KindTable, markdown.KindCode, markdown.KindListItem:
			return true
		case markdown.KindParagraph:
			if b.Wrap != markdown.WrapEpigraph && strings.TrimSpace(markdown.PlainText(b.Runs)) != "" {
				return true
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
func (u *unpacker) sectionHeading(ubs []unpackBlock, tocLabel string, isTOCPart bool) []markdown.Block {
	lang := u.book.MetaValue("language")
	isHeadingOnlyPage := !hasBodyContent(unpackBlocksToBlocks(ubs))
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
		case isTOCPart && i == firstIdx:
			seenH1 = seenH1 || ubs[i].block.Level == 1
			ubs[i].block.Level = 1
		case ubs[i].block.Level == 1 && isHeadingOnlyPage:
			seenH1 = true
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
			blocks[cand] = markdown.Block{
				Kind:  markdown.KindHeading,
				Level: 2,
				Runs:  stripUniformBold(blocks[cand].Runs),
			}
			if isTOCPart || (tocLabel != "" && !hasBodyContent(blocks)) {
				blocks[cand].Level = 1
			}
			firstIdx = cand
		case tocLabel != "" && (textRuneCount(blocks) > 0 || hasAnyImage(blocks)):
			level := 2
			if isTOCPart {
				level = 1
			}
			return slices.Insert(blocks, 0, markdown.Block{
				Kind:  markdown.KindHeading,
				Level: level,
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

	if tocLabel == "" && isCopyrightPage(blocks, lang, hasSubstantialBody) {
		return "copyright"
	}
	if !hasSubstantialBody && tocLabel == "" && u.isTitlePage(blocks, lang) {
		return "title page"
	}
	return ""
}

func isCopyrightPage(blocks []markdown.Block, lang string, hasSubstantialBody bool) bool {
	var b strings.Builder
	runes := 0
	for _, blk := range blocks {
		if blk.Kind == markdown.KindTable || blk.Kind == markdown.KindCode {
			return false
		}
		txt := strings.TrimSpace(markdown.PlainText(blk.Runs))
		if txt == "" {
			continue
		}
		runes += utf8.RuneCountInString(txt)
		if runes >= 2500 {
			return false
		}
		b.WriteString(txt)
		b.WriteByte('\n')
	}
	if runes == 0 {
		return false
	}
	folded := foldDiacritics.Replace(lowerForLang(b.String(), lang))
	if copyrightStrongRe.MatchString(folded) {
		return true
	}
	hasCopy := strings.Contains(folded, "©") || strings.Contains(folded, "copyright")
	hasISBN := isbnRe.MatchString(folded)
	signals := 0
	for _, hit := range []bool{hasCopy, hasISBN, colophonMetaRe.MatchString(folded)} {
		if hit {
			signals++
		}
	}
	return signals >= 2 || (!hasSubstantialBody && runes < 600 && (hasCopy || hasISBN))
}

func (u *unpacker) isTitlePage(blocks []markdown.Block, lang string) bool {
	coreKnown := map[string]bool{}
	for _, key := range []string{"title", "subtitle", "author"} {
		for _, val := range u.book.Meta[key] {
			for _, w := range strings.Fields(val) {
				if k := normalizeKey(w, lang); k != "" {
					coreKnown[k] = true
				}
			}
		}
	}
	extraKnown := map[string]bool{}
	for _, key := range []string{"series", "publisher"} {
		for _, val := range u.book.Meta[key] {
			for _, w := range strings.Fields(val) {
				if k := normalizeKey(w, lang); k != "" {
					extraKnown[k] = true
				}
			}
		}
	}

	words := 0
	sawCore := false
	for _, blk := range blocks {
		if blk.Kind == markdown.KindTable || blk.Kind == markdown.KindCode {
			return false
		}
		for line := range strings.SplitSeq(markdown.PlainText(blk.Runs), "\n") {
			foldedLine := strings.TrimSpace(foldDiacritics.Replace(lowerForLang(line, lang)))
			if foldedLine == "" {
				continue
			}
			lineWords := strings.Fields(foldedLine)
			if len(lineWords) <= 6 && translatorLineRe.MatchString(foldedLine) {
				words += len(lineWords)
				continue
			}
			for _, w := range lineWords {
				k := normalizeKey(w, lang)
				if k == "" {
					continue
				}
				switch {
				case coreKnown[k]:
					sawCore = true
				case extraKnown[k] || titlePageTokens[k] || strings.TrimLeft(k, "0123456789") == "":
				default:
					return false
				}
				words++
			}
		}
	}
	return sawCore && words > 0 && words <= 25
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

// promoteBackMatter elevates back-matter headings after the first H1 part to top-level H1,
// while keeping child chapters nested beneath any structured back-matter H1 container.
func promoteBackMatter(blocks []markdown.Block, lang string) {
	firstH1, lastH1 := -1, -1
	for i, b := range blocks {
		if b.Kind == markdown.KindHeading && b.Level == 1 {
			if firstH1 < 0 {
				firstH1 = i
			}
			lastH1 = i
		}
	}
	if firstH1 < 0 {
		return
	}
	promote := false
	for i := firstH1 + 1; i < len(blocks); i++ {
		if blocks[i].Kind == markdown.KindHeading && blocks[i].Level == 1 {
			promote = false
			continue
		}
		if blocks[i].Kind != markdown.KindHeading || blocks[i].Level != 2 {
			continue
		}
		if backMatterRe.MatchString(normalizeKey(markdown.PlainText(blocks[i].Runs), lang)) {
			blocks[i].Level = 1
			promote = i > lastH1
		} else if promote {
			blocks[i].Level = 1
		}
	}
}
