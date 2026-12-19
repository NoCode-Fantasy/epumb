// write.go: Serializes Blocks and Runs into clean, round-trip-safe Markdown.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EscapeText escapes Markdown-significant punctuation so literal characters survive round-trips.
func EscapeText(s string) string {
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, ch := range runes {
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		if ch == '\\' || ch == '*' || ch == '_' || ch == '`' ||
			(ch == '<' && (next == '/' || unicode.IsLetter(next))) ||
			(ch == '[' && (next == '^' || (i > 0 && runes[i-1] == '!'))) {
			b.WriteByte('\\')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func escapeAlt(s string) string {
	return strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, "\n", " ").Replace(s)
}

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

var (
	blockStartRe = regexp.MustCompile(`^(#|- |:::|` + "```" + `|\||---|!\[|\[\^)`)
	olStartRe    = regexp.MustCompile(`^(\d+)\. `)
)

func guardBlockStart(line string) string {
	if m := olStartRe.FindStringSubmatch(line); m != nil {
		return m[1] + `\. ` + line[len(m[0]):]
	}
	if blockStartRe.MatchString(line) && !strings.HasPrefix(line, "![") && !strings.HasPrefix(line, "[^") {
		return "\\" + line
	}
	return line
}

// InlineMD serializes a slice of Runs into inline Markdown syntax.
func InlineMD(runs []Run) string {
	var b strings.Builder
	for idx, r := range runs {
		switch {
		case r.Img != "":
			fmt.Fprintf(&b, "![%s](%s)", escapeAlt(r.Alt), r.Img)
		case r.Note != "":
			fmt.Fprintf(&b, "[^%s]", r.Note)
		case r.Text == "\n":
			b.WriteString("\\\n")
		case r.Code:
			b.WriteString(formatCodeSpan(r.Text))
		default:
			core := strings.TrimSpace(r.Text)
			if core == "" {
				b.WriteString(r.Text)
				continue
			}
			leadIdx := strings.Index(r.Text, core)
			b.WriteString(r.Text[:leadIdx])

			italicDelim := "_"
			if r.I && !r.B && !r.U && !r.Sup && !r.Sub {
				firstCore, _ := utf8.DecodeRuneInString(core)
				lastCore, _ := utf8.DecodeLastRuneInString(core)
				prevWord := false
				if leadIdx == 0 && b.Len() > 0 {
					prevRune, _ := utf8.DecodeLastRuneInString(b.String())
					prevWord = isWordRune(prevRune)
				}
				nextWord := false
				if leadIdx+len(core) == len(r.Text) && idx+1 < len(runs) {
					nxt := runs[idx+1]
					if nxt.Img == "" && nxt.Note == "" && !nxt.Code && nxt.Text != "\n" &&
						!nxt.U && !nxt.Sup && !nxt.Sub && !nxt.B && !nxt.I {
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
				{r.U, "<u>", "</u>"},
				{r.Sup, "<sup>", "</sup>"},
				{r.Sub, "<sub>", "</sub>"},
				{r.B, "**", "**"},
				{r.I, italicDelim, italicDelim},
			}
			for _, t := range tags {
				if t.on {
					b.WriteString(t.open)
				}
			}
			b.WriteString(EscapeText(core))
			for i := len(tags) - 1; i >= 0; i-- {
				if tags[i].on {
					b.WriteString(tags[i].close)
				}
			}
			b.WriteString(r.Text[leadIdx+len(core):])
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

// WriteBlocks serializes Blocks into Markdown, grouping adjacent blocks with the same Wrap into one ::: fence.
func WriteBlocks(b *strings.Builder, blocks []Block) {
	currentWrap := ""
	var prevKind BlockKind
	prevOrdered := false
	olNum := 0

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
			olNum = 0
		}

		// Separate a list from a following non-list block or an opposite-ordered list.
		if prevKind == KindListItem && (block.Kind != KindListItem || block.Ordered != prevOrdered) {
			b.WriteByte('\n')
			olNum = 0
		}

		switch block.Kind {
		case KindHeading:
			var notes []Run
			for _, r := range block.Runs {
				if r.Note != "" {
					notes = append(notes, r)
				}
			}
			fmt.Fprintf(b, "%s %s%s\n\n", strings.Repeat("#", block.Level), EscapeText(PlainText(block.Runs)), InlineMD(notes))

		case KindParagraph:
			b.WriteString(guardBlockStart(InlineMD(block.Runs)))
			b.WriteString("\n\n")

		case KindListItem:
			if block.Ordered {
				olNum++
				fmt.Fprintf(b, "%d. %s\n", olNum, InlineMD(block.Runs))
			} else {
				b.WriteString("- ")
				b.WriteString(InlineMD(block.Runs))
				b.WriteString("\n")
			}

		case KindCode:
			code := ""
			if len(block.Runs) > 0 {
				code = block.Runs[0].Text
			}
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
				b.WriteString("| ")
				for colIdx, cell := range row {
					if colIdx > 0 {
						b.WriteString(" | ")
					}
					b.WriteString(formatTableCell(cell))
				}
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
		prevOrdered = block.Ordered
	}

	if currentWrap != "" {
		b.WriteString(":::\n\n")
	}
}
