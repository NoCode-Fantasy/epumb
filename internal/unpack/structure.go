// structure.go: Chapter heading detection, non-book page filtering, and back-matter promotion.
package unpack

import (
	"epumb/internal/markdown"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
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
	for _, b := range blocks {
		if b.Kind == markdown.KindImage {
			return true
		}
		for runs := range b.RunLists() {
			for _, r := range runs {
				if r.Kind == markdown.RunImage {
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
// Section Extraction & Rules
// ============================================================================

const shortSectionRunes = 600

func (u *unpacker) walkSection(filePath string, doc *html.Node) *walker {
	if doc == nil {
		return nil
	}
	bodyNode := findElement(doc, "body")
	if bodyNode == nil {
		return nil
	}
	w := &walker{unpacker: u, file: filePath, sheet: u.sheetFor(filePath), unknown: map[string]*classStat{}}
	w.block(bodyNode, walkContext{style: style{size: 1}})
	return w
}

// walkSections converts each unique spine document's <body> into blocks, before any rule runs.
func (u *unpacker) walkSections(docs map[string]*html.Node) []*walker {
	seen := map[string]bool{}
	var sections []*walker
	for _, filePath := range u.book.Spine {
		if seen[filePath] {
			continue
		}
		seen[filePath] = true
		if w := u.walkSection(filePath, docs[filePath]); w != nil {
			sections = append(sections, w)
		}
	}
	return sections
}

func isOpeningCover(ubs []unpackBlock, filePath, coverName string, contentSeen bool) bool {
	return !contentSeen && coverName == "" && len(ubs) == 1 &&
		ubs[0].block.Kind == markdown.KindImage &&
		isLikelyCoverPage(filePath, ubs[0].block.Src)
}

func stripCover(ubs []unpackBlock, coverName string) []unpackBlock {
	ubs = slices.DeleteFunc(ubs, func(ub unpackBlock) bool {
		return coverName != "" && ub.block.Kind == markdown.KindImage && ub.block.Src == coverName
	})
	return dropEdgeBreaks(ubs, func(ub unpackBlock) markdown.Block { return ub.block })
}

func isNotesOnly(w *walker, ubs []unpackBlock) bool {
	if !w.skippedNotes {
		return false
	}
	rem := unpackBlocksToBlocks(ubs)
	return textRuneCount(rem) == 0 && !hasAnyImage(rem)
}

func (u *unpacker) mergeUnknown(src map[string]*classStat) {
	for cls, stat := range src {
		if dst := u.unknown[cls]; dst != nil {
			dst.count += stat.count
		} else {
			u.unknown[cls] = stat
		}
	}
}

func needsPageBreak(first markdown.Block, haveMain, isShort, prevShort bool) bool {
	return first.Kind != markdown.KindHeading && haveMain && (isShort || prevShort)
}

// applyRules decides cover, headings, non-book pages and page breaks for already-walked sections.
func (u *unpacker) applyRules(sections []*walker, coverName *string) (mainBlocks, removedBlocks []markdown.Block, removedNames []string) {
	prevWasShort := false
	firstContentSeen := false
	hasSubstantialBody := false
	indentedBook := isIndentedProse(sections)

	for _, w := range sections {
		filePath := w.file

		// Promote a non-manifest opening cover page (e.g. cover.xhtml or Calibre titlepage.xhtml with 1 image).
		if isOpeningCover(w.blocks, filePath, *coverName, firstContentSeen) {
			*coverName = w.blocks[0].block.Src
			firstContentSeen = true
			continue
		}
		firstContentSeen = firstContentSeen || len(w.blocks) > 0

		ubs := stripCover(w.blocks, *coverName)
		if len(ubs) == 0 || isNotesOnly(w, ubs) {
			continue
		}
		ubs = insertIndentSceneBreaks(ubs, indentedBook)

		tocLabel := u.book.TOC[filePath]
		blocks := u.sectionHeading(ubs, tocLabel, u.book.TOCParts[filePath])

		if reason := u.nonBookReason(filePath, tocLabel, blocks, hasSubstantialBody); reason != "" && !u.opt.KeepAll {
			removedBlocks = append(removedBlocks, blocks...)
			removedBlocks = append(removedBlocks, markdown.Block{Kind: markdown.KindPage})
			removedNames = append(removedNames, fmt.Sprintf("%s (%s)", path.Base(filePath), reason))
			continue
		}

		u.mergeUnknown(w.unknown)

		// Preserve explicit page breaks around short headingless sections.
		runes := textRuneCount(blocks)
		isShort := runes < shortSectionRunes
		if runes >= shortSectionRunes {
			hasSubstantialBody = true
		}
		if needsPageBreak(blocks[0], len(mainBlocks) > 0, isShort, prevWasShort) {
			mainBlocks = append(mainBlocks, markdown.Block{Kind: markdown.KindPage})
		}
		prevWasShort = isShort
		mainBlocks = append(mainBlocks, dropEdgeBreaks(blocks, func(b markdown.Block) markdown.Block { return b })...)
	}

	promoteBackMatter(mainBlocks, u.book.MetaValue("language"))
	return mainBlocks, removedBlocks, removedNames
}

// ============================================================================
// Section Headings
// ============================================================================

func isPureNumber(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func isPlainParagraph(ub unpackBlock) bool {
	return ub.block.Kind == markdown.KindParagraph && ub.block.Wrap == ""
}

func isIndentedProse(sections []*walker) bool {
	totalPlain, indented := 0, 0
	for _, w := range sections {
		for _, ub := range w.blocks {
			if isPlainParagraph(ub) {
				totalPlain++
				if ub.indent > 0 {
					indented++
				}
			}
		}
	}
	return indented >= 2 && indented*2 > totalPlain
}

// startsScene reports whether cur begins a new scene after prev inside an indented-prose section.
// flowing is true once indented prose has started since the last heading.
func startsScene(prev, cur unpackBlock, flowing bool) bool {
	if !isPlainParagraph(cur) || !cur.noIndent || !isPlainParagraph(prev) {
		return false
	}
	return prev.indent > 0 || (cur.topMargin >= 0.9 && (flowing || (prev.noIndent && prev.topMargin == cur.topMargin)))
}

// insertIndentSceneBreaks inserts a scene break before an explicitly unindented plain paragraph
// that follows an indented plain paragraph or starts a new spaced scene in indented prose.
func insertIndentSceneBreaks(ubs []unpackBlock, indentedBook bool) []unpackBlock {
	if !indentedBook || !slices.ContainsFunc(ubs, func(ub unpackBlock) bool {
		return isPlainParagraph(ub) && ub.indent > 0
	}) {
		return ubs
	}
	out := make([]unpackBlock, 0, len(ubs))
	flowing := false
	for i, ub := range ubs {
		if i > 0 && startsScene(ubs[i-1], ub, flowing) {
			out = append(out, unpackBlock{block: markdown.Block{Kind: markdown.KindBreak}})
		}
		if ub.block.Kind == markdown.KindHeading {
			flowing = false
		} else if isPlainParagraph(ub) && ub.indent > 0 {
			flowing = true
		}
		out = append(out, ub)
	}
	return out
}

func promoteParagraphHeading(ubs []unpackBlock, tocLabel, lang string, isTOCPart bool) []markdown.Block {
	blocks := unpackBlocksToBlocks(ubs)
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
		h := markdown.Block{
			Kind:  markdown.KindHeading,
			Level: 2,
			Runs:  stripUniformBold(blocks[cand].Runs),
		}
		if isTOCPart || (tocLabel != "" && !hasBodyContent(blocks)) {
			h.Level = 1
		}
		return placeHeading(blocks, cand, cand+1, h, tocLabel, lang)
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

func openingHeadingLevel(ub unpackBlock, isTOCPart, isHeadingOnlyPage bool, tocLabel string) int {
	switch {
	case ub.isPart || isTOCPart || (ub.block.Level == 1 && isHeadingOnlyPage):
		return 1
	case ub.block.Level <= 2 || tocLabel != "":
		return 2
	default:
		return 3
	}
}

func mergeSplitHeadings(ubs []unpackBlock, firstIdx, baseRawLevel, openLevel int, tocKey, lang string) (markdown.Block, int) {
	h := ubs[firstIdx].block
	h.Wrap = ""
	endIdx := firstIdx + 1
	for endIdx < len(ubs) && ubs[endIdx].block.Kind == markdown.KindHeading && !ubs[endIdx].isPart {
		nextRaw := ubs[endIdx].block.Level
		compatible := nextRaw == baseRawLevel || (openLevel == 3 && nextRaw >= 3) || (baseRawLevel == 2 && nextRaw == 1)
		if !compatible {
			break
		}
		if tocKey != "" && normalizeKey(markdown.PlainText(h.Runs), lang) == tocKey {
			break
		}
		nextText := markdown.PlainText(ubs[endIdx].block.Runs)
		if isPureNumber(nextText) && (tocKey == "" || normalizeKey(markdown.PlainText(h.Runs)+" "+nextText, lang) != tocKey) {
			break
		}
		merged := make([]markdown.Run, 0, len(h.Runs)+1+len(ubs[endIdx].block.Runs))
		merged = append(merged, h.Runs...)
		merged = append(merged, markdown.Run{Kind: markdown.RunText, Text: " "})
		merged = append(merged, ubs[endIdx].block.Runs...)
		h.Runs = markdown.Normalize(merged)
		endIdx++
	}
	return h, endIdx
}

func normalizeRemainingHeadings(ubs []unpackBlock, startIdx int, seenH1, isHeadingOnlyPage bool) {
	for i := startIdx; i < len(ubs); i++ {
		if ubs[i].block.Kind != markdown.KindHeading {
			continue
		}
		switch {
		case ubs[i].isPart:
			ubs[i].block.Level = 1
			ubs[i].isPart = false
		case isPureNumber(markdown.PlainText(ubs[i].block.Runs)):
			ubs[i].block.Level = 3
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
}

func placeHeading(blocks []markdown.Block, firstIdx, endIdx int, h markdown.Block, tocLabel, lang string) []markdown.Block {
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

// sectionHeading determines the main heading of a spine file, normalizes heading levels,
// merges consecutive split headings, and moves the heading to the top when appropriate.
func (u *unpacker) sectionHeading(ubs []unpackBlock, tocLabel string, isTOCPart bool) []markdown.Block {
	lang := u.book.MetaValue("language")
	firstIdx := slices.IndexFunc(ubs, func(ub unpackBlock) bool { return ub.block.Kind == markdown.KindHeading })
	if firstIdx < 0 {
		return promoteParagraphHeading(ubs, tocLabel, lang, isTOCPart)
	}

	isHeadingOnlyPage := !hasBodyContent(unpackBlocksToBlocks(ubs))
	baseRawLevel := ubs[firstIdx].block.Level
	wasPart := ubs[firstIdx].isPart
	openLevel := openingHeadingLevel(ubs[firstIdx], isTOCPart, isHeadingOnlyPage, tocLabel)
	ubs[firstIdx].block.Level = openLevel
	ubs[firstIdx].isPart = false

	tocKey := ""
	if tocLabel != "" {
		tocKey = normalizeKey(tocLabel, lang)
	}
	h, endIdx := mergeSplitHeadings(ubs, firstIdx, baseRawLevel, openLevel, tocKey, lang)
	normalizeRemainingHeadings(ubs, endIdx, baseRawLevel == 1 && !wasPart, isHeadingOnlyPage)
	return placeHeading(unpackBlocksToBlocks(ubs), firstIdx, endIdx, h, tocLabel, lang)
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
