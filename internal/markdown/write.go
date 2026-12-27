// write.go: Serializes Blocks and Runs into clean, round-trip-safe Markdown.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ============================================================================
// Escaping & Block Guards
// ============================================================================

// EscapeText escapes Markdown-significant punctuation so literal characters survive round-trips.
func EscapeText(s string) string {
	// Zero-allocation fast path for plain prose with no escapable punctuation.
	if !strings.ContainsAny(s, "\\*_`<[~]") {
		return s
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, ch := range runes {
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		if ch == '\\' || ch == '*' || ch == '_' || ch == '`' || ch == '~' ||
			(ch == '<' && (next == '/' || next == '!' || unicode.IsLetter(next))) ||
			(ch == '[' && (next == '^' || (i > 0 && runes[i-1] == '!'))) ||
			(ch == ']' && next == '(') {
			b.WriteByte('\\')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// escapeAlt escapes characters that would break Markdown image alt syntax ![alt](src).
func escapeAlt(s string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, "\n", " ").Replace(s)
}

// formatCodeSpan wraps s in the shortest backtick fence not present in s, padding edge spaces/ticks.
func formatCodeSpan(s string) string {
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || (strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ") && strings.TrimSpace(s) != "") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// escapeLinkURL percent-encodes whitespace and unbalanced parentheses in u so [label](url) round-trips cleanly.
func escapeLinkURL(u string) string {
	parensBalanced := true
	depth := 0
	for i := range len(u) {
		switch u[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				parensBalanced = false
			}
		}
	}
	if depth != 0 {
		parensBalanced = false
	}
	var b strings.Builder
	b.Grow(len(u))
	for i := range len(u) {
		ch := u[i]
		if ch <= ' ' || ch == 0x7f || (!parensBalanced && (ch == '(' || ch == ')')) {
			fmt.Fprintf(&b, "%%%02X", ch)
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

var (
	blockStartRe   = regexp.MustCompile(`^(#|- |\+ |:::|\||---|>)`)
	olStartRe      = regexp.MustCompile(`^(\d+)([.)]) `)
	noteDefStartRe = regexp.MustCompile(`^(\[\^[^\]\s]+\]):`)
)

// guardBlockStart escapes line-leading tokens that ParseMD would interpret as block syntax.
func guardBlockStart(line string) string {
	if m := olStartRe.FindStringSubmatch(line); m != nil {
		return m[1] + `\` + m[2] + ` ` + line[len(m[0]):]
	}
	if m := noteDefStartRe.FindStringSubmatch(line); m != nil {
		return m[1] + `\:` + line[len(m[0]):]
	}
	if blockStartRe.MatchString(line) {
		return "\\" + line
	}
	return line
}

// ============================================================================
// Inline Serialization
// ============================================================================

// InlineMD serializes a slice of Runs into inline Markdown syntax.
func InlineMD(runs []Run) string {
	var b strings.Builder
	for idx := 0; idx < len(runs); idx++ {
		r := runs[idx]
		switch r.Kind {
		case RunImage:
			fmt.Fprintf(&b, "![%s](%s)", escapeAlt(r.Alt), r.Src)
		case RunNote:
			fmt.Fprintf(&b, "[^%s]", r.Note)
		case RunBreak:
			b.WriteString("\\\n")
		case RunCode:
			b.WriteString(formatCodeSpan(lineBreakRepl.Replace(r.Text)))
		default: // RunText, RunLink
			var lead, trail string
			end := idx
			if r.Kind == RunText {
				core := strings.Trim(r.Text, " ")
				if core == "" {
					b.WriteString(r.Text)
					continue
				}
				leadIdx := strings.Index(r.Text, core)
				lead = r.Text[:leadIdx]
				trail = r.Text[leadIdx+len(core):]
				if idx > 0 && runs[idx-1].Kind == RunText && strings.HasSuffix(b.String(), " ") {
					lead = strings.TrimLeft(lead, " ")
				}
				b.WriteString(lead)
			}

			// Group adjacent runs sharing the same non-zero style so closing/opening
			// italic delimiters never meet as __ on re-parse.
			if r.Style != 0 && trail == "" {
				for end+1 < len(runs) {
					nxt := runs[end+1]
					if (nxt.Kind != RunText && nxt.Kind != RunLink) || nxt.Style != r.Style {
						break
					}
					if nxt.Kind == RunText {
						nxtCore := strings.Trim(nxt.Text, " ")
						if nxtCore == "" || strings.HasPrefix(nxt.Text, " ") {
							break
						}
						end++
						if strings.HasSuffix(nxt.Text, " ") {
							trail = nxt.Text[len(nxtCore):]
							break
						}
					} else {
						end++
					}
				}
			}

			italicDelim := "_"
			if r.Style == StyleItalic {
				var firstCore, lastCore rune
				if r.Kind == RunText {
					firstCore, _ = utf8.DecodeRuneInString(strings.Trim(r.Text, " "))
				}
				if last := runs[end]; last.Kind == RunText {
					lastCore, _ = utf8.DecodeLastRuneInString(strings.Trim(last.Text, " "))
				}
				prevWord := false
				if lead == "" && b.Len() > 0 {
					prevRune, _ := utf8.DecodeLastRuneInString(b.String())
					prevWord = isWordRune(prevRune)
				}
				nextWord := false
				if trail == "" && end+1 < len(runs) {
					nxt := runs[end+1]
					if nxt.Kind == RunText && nxt.Style == 0 {
						nextRune, _ := utf8.DecodeRuneInString(nxt.Text)
						nextWord = isWordRune(nextRune)
					}
				}
				if (prevWord && isWordRune(firstCore)) || (isWordRune(lastCore) && nextWord) {
					italicDelim = "*"
				}
			}

			tags := [...]struct {
				on          bool
				open, close string
			}{
				{r.Style.Has(StyleUnderline), "<u>", "</u>"},
				{r.Style.Has(StyleSup), "<sup>", "</sup>"},
				{r.Style.Has(StyleSub), "<sub>", "</sub>"},
				{r.Style.Has(StyleStrike), "~~", "~~"},
				{r.Style.Has(StyleBold), "**", "**"},
				{r.Style.Has(StyleItalic), italicDelim, italicDelim},
			}
			for _, t := range tags {
				if t.on {
					b.WriteString(t.open)
				}
			}
			for k := idx; k <= end; k++ {
				rk := runs[k]
				if rk.Kind == RunLink {
					label := escapeAlt(rk.Text)
					if strings.HasPrefix(label, "^") {
						label = `\` + label
					}
					fmt.Fprintf(&b, "[%s](%s)", label, escapeLinkURL(rk.URL))
					continue
				}
				escaped := EscapeText(strings.Trim(rk.Text, " "))
				if (k < end || trail == "") && k+1 < len(runs) && runs[k+1].Kind == RunLink && runs[k+1].Style == r.Style && strings.HasSuffix(escaped, "!") {
					escaped = escaped[:len(escaped)-1] + `\!`
				}
				b.WriteString(escaped)
			}
			for i := len(tags) - 1; i >= 0; i-- {
				if tags[i].on {
					b.WriteString(tags[i].close)
				}
			}
			b.WriteString(trail)
			idx = end
		}
	}

	res := b.String()
	if !strings.Contains(res, "\n") {
		return res
	}
	lines := strings.Split(res, "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = guardBlockStart(lines[i])
	}
	return strings.Join(lines, "\n")
}

// formatTableCell formats a table cell, escaping "|" outside inline code spans while leaving
// backtick code spans untouched so literal pipes inside code round-trip cleanly.
func formatTableCell(runs []Run) string {
	s := strings.ReplaceAll(InlineMD(runs), "\\\n", " ")
	if !strings.Contains(s, "|") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteString(s[i : i+2])
			i += 2
			continue
		}
		if s[i] == '`' {
			tickLen := len(s[i:]) - len(strings.TrimLeft(s[i:], "`"))
			if end := findClosingTicks(s[i+tickLen:], tickLen); end >= 0 {
				next := i + tickLen + end + tickLen
				b.WriteString(s[i:next])
				i = next
				continue
			}
			b.WriteString(s[i : i+tickLen])
			i += tickLen
			continue
		}
		if s[i] == '|' {
			b.WriteString(`\|`)
		} else {
			b.WriteByte(s[i])
		}
		i++
	}
	return b.String()
}

// ============================================================================
// Block Serialization
// ============================================================================

// WriteBlocks serializes Blocks into Markdown, grouping adjacent blocks with the same Wrap into one ::: fence.
func WriteBlocks(b *strings.Builder, blocks []Block) {
	currentWrap := ""
	var prevKind BlockKind
	var olNums []int
	var orderedAtDepth []bool

	for _, block := range blocks {
		if block.Wrap != currentWrap {
			if currentWrap != "" {
				b.WriteString(":::\n\n")
			}
			if block.Wrap != "" {
				fmt.Fprintf(b, "::: %s\n\n", block.Wrap)
			}
			currentWrap = block.Wrap
			prevKind = ""
			olNums = olNums[:0]
			orderedAtDepth = orderedAtDepth[:0]
		}

		// Separate a list from a following non-list block, an opposite-ordered top-level list,
		// or a top-level ordered list with an explicit start > 1.
		if prevKind == KindListItem && (block.Kind != KindListItem ||
			(block.ListDepth == 0 && (block.Ordered != orderedAtDepth[0] || (block.Ordered && block.ListStart > 1)))) {
			b.WriteByte('\n')
			olNums = olNums[:0]
			orderedAtDepth = orderedAtDepth[:0]
		}

		switch block.Kind {
		case KindHeading:
			headingRuns := make([]Run, len(block.Runs))
			for i, r := range block.Runs {
				if r.Kind == RunBreak {
					headingRuns[i] = Run{Kind: RunText, Text: " "}
				} else {
					headingRuns[i] = r
				}
			}
			fmt.Fprintf(b, "%s %s\n\n", strings.Repeat("#", block.Level), InlineMD(Normalize(headingRuns)))

		case KindParagraph:
			b.WriteString(guardBlockStart(InlineMD(block.Runs)))
			b.WriteString("\n\n")

		case KindListItem:
			depth := block.ListDepth
			if prevKind != KindListItem {
				depth = 0
			} else if depth > len(orderedAtDepth) {
				depth = len(orderedAtDepth)
			}
			oldLen := len(orderedAtDepth)
			if depth >= oldLen {
				olNums = append(olNums, 0)
				orderedAtDepth = append(orderedAtDepth, block.Ordered)
			} else {
				olNums = olNums[:depth+1]
				orderedAtDepth = orderedAtDepth[:depth+1]
			}
			if depth >= oldLen || orderedAtDepth[depth] != block.Ordered || (block.Ordered && block.ListStart > 1) {
				olNums[depth] = max(block.ListStart-1, 0)
				orderedAtDepth[depth] = block.Ordered
			}
			indent := strings.Repeat("  ", depth)
			if block.Ordered {
				olNums[depth]++
				fmt.Fprintf(b, "%s%d. %s\n", indent, olNums[depth], InlineMD(block.Runs))
			} else {
				fmt.Fprintf(b, "%s- %s\n", indent, InlineMD(block.Runs))
			}

		case KindCode:
			code := block.Code
			fence := "```"
			for strings.Contains(code, fence) {
				fence += "`"
			}
			fmt.Fprintf(b, "%s\n%s\n%s\n\n", fence, code, fence)

		case KindBreak:
			b.WriteString("* * *\n\n")

		case KindPage:
			b.WriteString("---\n\n")

		case KindImage:
			fmt.Fprintf(b, "![%s](%s)\n\n", escapeAlt(block.Alt), block.Src)

		case KindTable:
			for rowIdx, row := range block.Rows {
				cells := make([]string, len(row))
				for colIdx, cell := range row {
					cells[colIdx] = formatTableCell(cell)
				}
				if rowIdx > 0 && isTableDelimiterRow(cells) {
					cells[0] = `\` + cells[0]
				}
				b.WriteString("| ")
				b.WriteString(strings.Join(cells, " | "))
				b.WriteString(" |\n")
				if block.Header && rowIdx == 0 && len(row) > 0 {
					b.WriteByte('|')
					for range len(row) {
						b.WriteString(" --- |")
					}
					b.WriteByte('\n')
				}
			}
			b.WriteByte('\n')
		}

		prevKind = block.Kind
	}

	if currentWrap != "" {
		b.WriteString(":::\n\n")
	}
}
