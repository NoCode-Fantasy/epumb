// parse.go: Parses book.md frontmatter, blocks, fenced containers, code, lists, tables, and footnotes.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ============================================================================
// Inline Parsing
// ============================================================================

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// findClosingTicks returns the start index of the first run of exactly tickLen backticks in s, or -1.
func findClosingTicks(s string, tickLen int) int {
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] == '`' {
			j++
		}
		if j-i == tickLen {
			return i
		}
		i = j
	}
	return -1
}

var (
	imgRe      = regexp.MustCompile(`^!\[((?:\\.|[^\]])*)\]\(([^)]+)\)`)
	noteRefRe  = regexp.MustCompile(`^\[\^([^\]\s]+)\]`)
	noteDefRe  = regexp.MustCompile(`^\[\^([^\]\s]+)\]:\s*(.*)$`)
	headRe     = regexp.MustCompile(`^(#{1,3})\s+(.*)$`)
	olItemRe   = regexp.MustCompile(`^\d+\.\s+(.*)$`)
	tableSepRe = regexp.MustCompile(`^:?-{3,}:?$`)
)

func unescapeAlt(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ParseInline parses inline Markdown formatting into Runs and reports any unclosed markers.
func ParseInline(src string) (runs []Run, unbalanced bool) {
	var style Style
	var boldDelim, italicDelim byte
	var text strings.Builder

	flushText := func() {
		if text.Len() > 0 {
			s := style
			if boldDelim != 0 {
				s |= StyleBold
			}
			if italicDelim != 0 {
				s |= StyleItalic
			}
			runs = append(runs, Run{Kind: RunText, Style: s, Text: text.String()})
			text.Reset()
		}
	}

	htmlTags := [...]struct {
		tag   string
		flag  Style
		state bool
	}{
		{"<u>", StyleUnderline, true}, {"</u>", StyleUnderline, false},
		{"<sup>", StyleSup, true}, {"</sup>", StyleSup, false},
		{"<sub>", StyleSub, true}, {"</sub>", StyleSub, false},
	}

	for i := 0; i < len(src); {
		rest := src[i:]
		switch rest[0] {
		case '\\':
			if len(rest) > 1 && rest[1] < 128 && (unicode.IsPunct(rune(rest[1])) || unicode.IsSymbol(rune(rest[1]))) {
				text.WriteByte(rest[1])
				i += 2
				continue
			}

		case '\n':
			flushText()
			runs = append(runs, Run{Kind: RunBreak})
			i++
			continue

		case '`':
			tickLen := len(rest) - len(strings.TrimLeft(rest, "`"))
			fence := rest[:tickLen]
			if end := findClosingTicks(rest[tickLen:], tickLen); end >= 0 {
				flushText()
				code := rest[tickLen : tickLen+end]
				if len(code) >= 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.TrimSpace(code) != "" {
					code = code[1 : len(code)-1]
				}
				runs = append(runs, Run{Kind: RunCode, Text: code})
				i += tickLen + end + tickLen
				continue
			}
			// Unclosed backtick run: emit ticks literally and warn.
			unbalanced = true
			text.WriteString(fence)
			i += tickLen
			continue

		case '*', '_':
			d := rest[0]
			if d == '_' {
				runLen := len(rest) - len(strings.TrimLeft(rest, "_"))
				prevRune, nextRune := rune(0), rune(0)
				if i > 0 {
					prevRune, _ = utf8.DecodeLastRuneInString(src[:i])
				}
				if runLen < len(rest) {
					nextRune, _ = utf8.DecodeRuneInString(rest[runLen:])
				}
				if isWordRune(prevRune) && isWordRune(nextRune) {
					text.WriteString(rest[:runLen])
					i += runLen
					continue
				}
			}
			triple := len(rest) >= 3 && rest[1] == d && rest[2] == d
			double := len(rest) >= 2 && rest[1] == d
			switch {
			case triple && boldDelim == d && italicDelim == d:
				flushText()
				boldDelim, italicDelim = 0, 0
				i += 3
			case triple && boldDelim == 0 && italicDelim == 0:
				flushText()
				boldDelim, italicDelim = d, d
				i += 3
			case triple && italicDelim == d && boldDelim == 0:
				flushText()
				italicDelim = 0
				i++
			case double:
				if boldDelim == d || boldDelim == 0 {
					flushText()
					if boldDelim == d {
						boldDelim = 0
					} else {
						boldDelim = d
					}
				} else {
					text.WriteByte(d)
					text.WriteByte(d)
				}
				i += 2
			default:
				if italicDelim == d || italicDelim == 0 {
					flushText()
					if italicDelim == d {
						italicDelim = 0
					} else {
						italicDelim = d
					}
				} else {
					text.WriteByte(d)
				}
				i++
			}
			continue

		case '!':
			if m := imgRe.FindStringSubmatch(rest); m != nil {
				flushText()
				runs = append(runs, Run{Kind: RunImage, Src: m[2], Alt: unescapeAlt(m[1])})
				i += len(m[0])
				continue
			}

		case '[':
			if m := noteRefRe.FindStringSubmatch(rest); m != nil {
				flushText()
				runs = append(runs, Run{Kind: RunNote, Note: m[1]})
				i += len(m[0])
				continue
			}

		case '<':
			matched := false
			for _, t := range htmlTags {
				if strings.HasPrefix(rest, t.tag) {
					flushText()
					if t.state {
						style |= t.flag
					} else {
						style &^= t.flag
					}
					i += len(t.tag)
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}
		text.WriteByte(rest[0])
		i++
	}

	flushText()
	return runs, unbalanced || italicDelim != 0 || boldDelim != 0 || style != 0
}

// ============================================================================
// Line & Table Helpers
// ============================================================================

// hardBreak reports whether line ends with an odd number of backslashes (Markdown hard break).
func hardBreak(line string) bool {
	return (len(line)-len(strings.TrimRight(line, `\`)))%2 == 1
}

// joinLines joins paragraph lines with spaces, converting trailing-backslash lines into newlines.
func joinLines(lines []string) string {
	var b strings.Builder
	for i, line := range lines {
		last := i == len(lines)-1
		if !last && hardBreak(line) {
			b.WriteString(strings.TrimSuffix(line, `\`))
			b.WriteByte('\n')
		} else {
			b.WriteString(line)
			if !last {
				b.WriteByte(' ')
			}
		}
	}
	return b.String()
}

// splitTableRow splits a Markdown table row on unescaped "|" outside inline backtick spans.
func splitTableRow(line string) []string {
	escaped := func(s string, pos int) bool {
		n := 0
		for j := pos - 1; j >= 0 && s[j] == '\\'; j-- {
			n++
		}
		return n%2 == 1
	}
	line = strings.TrimPrefix(line, "|")
	if len(line) > 0 && line[len(line)-1] == '|' && !escaped(line, len(line)-1) {
		line = line[:len(line)-1]
	}
	var cells []string
	start := 0
	for i := 0; i < len(line); {
		if line[i] == '`' && !escaped(line, i) {
			tickLen := len(line[i:]) - len(strings.TrimLeft(line[i:], "`"))
			if end := findClosingTicks(line[i+tickLen:], tickLen); end >= 0 {
				i += tickLen + end + tickLen
				continue
			}
			i += tickLen
			continue
		}
		if line[i] == '|' && !escaped(line, i) {
			cells = append(cells, strings.TrimSpace(line[start:i]))
			start = i + 1
		}
		i++
	}
	return append(cells, strings.TrimSpace(line[start:]))
}

func isTableDelimiterRow(cells []string) bool {
	for _, c := range cells {
		if !tableSepRe.MatchString(c) {
			return false
		}
	}
	return len(cells) > 0
}

// startsCodeFence matches an opening ``` fence line without inline closing backticks.
func startsCodeFence(line string) bool {
	return strings.HasPrefix(line, "```") && !strings.Contains(strings.TrimLeft(line, "`"), "`")
}

// startsBlockSyntax reports whether a trimmed line begins a block-level Markdown construct.
func startsBlockSyntax(line string) bool {
	if strings.HasPrefix(line, ":::") || startsCodeFence(line) ||
		line == "---" || line == "* * *" || line == "***" ||
		strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "|") || olItemRe.MatchString(line) ||
		(strings.HasPrefix(line, "#") && headRe.MatchString(line)) ||
		(strings.HasPrefix(line, "[^") && noteDefRe.MatchString(line)) {
		return true
	}
	if strings.HasPrefix(line, "![") {
		if m := imgRe.FindStringSubmatch(line); m != nil && m[0] == line {
			return true
		}
	}
	return false
}

// ============================================================================
// Block Parser
// ============================================================================

type mdParser struct {
	doc            Doc
	wrapStack      []string
	paraLines      []string
	paraStartLine  int
	pendingKind    BlockKind
	pendingOrdered bool
	inTable        bool
	noteID         string
	noteLines      []string
	noteStartLine  int
}

func (p *mdParser) parseInline(raw string, lineNum int) []Run {
	runs, unbalanced := ParseInline(raw)
	if unbalanced {
		p.doc.Warn = append(p.doc.Warn, fmt.Sprintf("line %d: unclosed inline formatting marker", lineNum))
	}
	return Normalize(runs)
}

func (p *mdParser) currentWrap() string {
	if len(p.wrapStack) == 0 {
		return ""
	}
	return p.wrapStack[len(p.wrapStack)-1]
}

func (p *mdParser) appendParaLine(line string, lineNum int) {
	if len(p.paraLines) == 0 {
		p.paraStartLine = lineNum
	}
	p.paraLines = append(p.paraLines, line)
}

func (p *mdParser) flushNote() {
	if p.noteID != "" {
		p.doc.Notes[p.noteID] = p.parseInline(joinLines(p.noteLines), p.noteStartLine)
		p.noteID, p.noteLines = "", nil
	}
}

func (p *mdParser) flushParagraph() {
	p.flushNote()
	if len(p.paraLines) == 0 {
		return
	}
	if runs := p.parseInline(joinLines(p.paraLines), p.paraStartLine); len(runs) > 0 {
		p.doc.Blocks = append(p.doc.Blocks, Block{
			Kind:    p.pendingKind,
			Ordered: p.pendingOrdered,
			Wrap:    p.currentWrap(),
			Runs:    runs,
		})
	}
	p.paraLines, p.pendingKind, p.pendingOrdered = nil, KindParagraph, false
}

func (p *mdParser) addBlock(b Block) {
	p.flushParagraph()
	b.Wrap = p.currentWrap()
	p.doc.Blocks = append(p.doc.Blocks, b)
}

func isIndented(raw string) bool {
	return strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t")
}

// ParseMD parses a book.md document (frontmatter, blocks, fenced containers, code, lists, tables, and footnotes).
func ParseMD(src string) Doc {
	normalized := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimPrefix(src, "\ufeff"))
	lines := strings.Split(normalized, "\n")
	meta, lineIdx, closed := parseFrontmatter(lines)

	p := mdParser{
		doc:         Doc{Meta: meta, Notes: map[string][]Run{}},
		pendingKind: KindParagraph,
	}
	if !closed {
		p.doc.Warn = append(p.doc.Warn, "frontmatter is missing its closing ---; the rest of the file was read as metadata")
	}

	for ; lineIdx < len(lines); lineIdx++ {
		rawLine := lines[lineIdx]
		line := strings.TrimSpace(rawLine)
		lineNum := lineIdx + 1

		if p.noteID != "" {
			if line == "" {
				next := lineIdx + 1
				for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
					next++
				}
				if next < len(lines) && isIndented(lines[next]) && !noteDefRe.MatchString(strings.TrimSpace(lines[next])) {
					if last := len(p.noteLines) - 1; last >= 0 && !hardBreak(p.noteLines[last]) {
						p.noteLines[last] += `\`
					}
					lineIdx = next - 1
					continue
				}
				p.flushNote()
				continue
			}
			if hardBreak(p.noteLines[len(p.noteLines)-1]) || (isIndented(rawLine) && !noteDefRe.MatchString(line)) || !startsBlockSyntax(line) {
				p.noteLines = append(p.noteLines, line)
				continue
			}
			p.flushNote()
		}

		wasInTable := p.inTable
		p.inTable = false

		switch {
		case line == "":
			p.flushParagraph()

		case len(p.paraLines) > 0 && hardBreak(p.paraLines[len(p.paraLines)-1]):
			p.paraLines = append(p.paraLines, line)

		case startsCodeFence(line):
			fenceLen := len(line) - len(strings.TrimLeft(line, "`"))
			fence := line[:fenceLen]
			startLine := lineNum
			var codeLines []string
			closed := false
			for lineIdx++; lineIdx < len(lines); lineIdx++ {
				if t := strings.TrimSpace(lines[lineIdx]); strings.HasPrefix(t, fence) && strings.TrimLeft(t, "`") == "" {
					closed = true
					break
				}
				codeLines = append(codeLines, lines[lineIdx])
			}
			if !closed {
				p.doc.Warn = append(p.doc.Warn, fmt.Sprintf("line %d: unclosed ``` code block", startLine))
			}
			p.addBlock(Block{Kind: KindCode, Code: strings.Join(codeLines, "\n")})

		case strings.HasPrefix(line, ":::"):
			p.flushParagraph()
			if wrapName := strings.TrimSpace(line[3:]); wrapName != "" {
				p.wrapStack = append(p.wrapStack, wrapName)
			} else if len(p.wrapStack) > 0 {
				p.wrapStack = p.wrapStack[:len(p.wrapStack)-1]
			} else {
				p.doc.Warn = append(p.doc.Warn, fmt.Sprintf("line %d: unexpected closing :::", lineNum))
			}

		case line == "---":
			p.addBlock(Block{Kind: KindPage})

		case line == "* * *" || line == "***":
			p.addBlock(Block{Kind: KindBreak})

		case strings.HasPrefix(line, "#"):
			if m := headRe.FindStringSubmatch(line); m != nil {
				if runs := p.parseInline(m[2], lineNum); len(runs) > 0 {
					p.addBlock(Block{Kind: KindHeading, Level: len(m[1]), Runs: runs})
				}
			} else {
				p.appendParaLine(line, lineNum)
			}

		case strings.HasPrefix(line, "[^"):
			if m := noteDefRe.FindStringSubmatch(line); m != nil {
				p.flushParagraph()
				p.noteID, p.noteLines, p.noteStartLine = m[1], []string{m[2]}, lineNum
			} else {
				p.appendParaLine(line, lineNum)
			}

		case strings.HasPrefix(line, "!["):
			if m := imgRe.FindStringSubmatch(line); m != nil && m[0] == line {
				p.addBlock(Block{Kind: KindImage, Src: m[2], Alt: unescapeAlt(m[1])})
			} else {
				p.appendParaLine(line, lineNum)
			}

		case strings.HasPrefix(line, "- "):
			p.flushParagraph()
			p.pendingKind, p.pendingOrdered = KindListItem, false
			p.paraLines, p.paraStartLine = []string{line[2:]}, lineNum

		case olItemRe.MatchString(line):
			m := olItemRe.FindStringSubmatch(line)
			p.flushParagraph()
			p.pendingKind, p.pendingOrdered = KindListItem, true
			p.paraLines, p.paraStartLine = []string{m[1]}, lineNum

		case strings.HasPrefix(line, "|"):
			p.flushParagraph()
			rawCells := splitTableRow(line)
			inTable := wasInTable && len(p.doc.Blocks) > 0 && p.doc.Blocks[len(p.doc.Blocks)-1].Kind == KindTable
			p.inTable = true
			if inTable && isTableDelimiterRow(rawCells) {
				if tbl := &p.doc.Blocks[len(p.doc.Blocks)-1]; len(tbl.Rows) == 1 {
					tbl.Header = true
				}
				continue
			}
			row := make([][]Run, len(rawCells))
			for i, c := range rawCells {
				row[i] = p.parseInline(c, lineNum)
			}
			if inTable {
				tbl := &p.doc.Blocks[len(p.doc.Blocks)-1]
				tbl.Rows = append(tbl.Rows, row)
			} else {
				p.addBlock(Block{Kind: KindTable, Rows: [][][]Run{row}})
			}

		default:
			p.appendParaLine(line, lineNum)
		}
	}

	p.flushParagraph()
	if len(p.wrapStack) > 0 {
		p.doc.Warn = append(p.doc.Warn, "unclosed ::: block: "+strings.Join(p.wrapStack, ", "))
	}
	return p.doc
}
