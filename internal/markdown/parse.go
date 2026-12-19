// parse.go: Parses book.md frontmatter, blocks, fenced containers, inline runs, tables, and footnotes.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	imgRe      = regexp.MustCompile(`^!\[[^\]]*\]\(([^)]+)\)`)
	noteRefRe  = regexp.MustCompile(`^\[\^([^\]\s]+)\]`)
	noteDefRe  = regexp.MustCompile(`^\[\^([^\]\s]+)\]:\s*(.*)$`)
	headRe     = regexp.MustCompile(`^(#{1,3})\s+(.*)$`)
	tableSepRe = regexp.MustCompile(`^:?-{3,}:?$`)
)

// ParseInline parses inline Markdown formatting into Runs and reports any unclosed markers.
func ParseInline(src string) (runs []Run, unbalanced bool) {
	var cur Run
	var boldDelim, italicDelim byte
	var text strings.Builder

	syncStyle := func() {
		cur.B = boldDelim != 0
		cur.I = italicDelim != 0
	}

	flushText := func() {
		if text.Len() > 0 {
			syncStyle()
			run := cur
			run.Text = text.String()
			runs = append(runs, run)
			text.Reset()
		}
	}

	htmlTags := [...]struct {
		tag   string
		flag  *bool
		state bool
	}{
		{"<u>", &cur.U, true},
		{"</u>", &cur.U, false},
		{"<sup>", &cur.Sup, true},
		{"</sup>", &cur.Sup, false},
		{"<sub>", &cur.Sub, true},
		{"</sub>", &cur.Sub, false},
	}

	for i := 0; i < len(src); {
		rest := src[i:]

		switch rest[0] {
		case '\\':
			if len(rest) > 1 && rest[1] < 128 &&
				(unicode.IsPunct(rune(rest[1])) || unicode.IsSymbol(rune(rest[1]))) {
				text.WriteByte(rest[1])
				i += 2
				continue
			}

		case '\n':
			flushText()
			runs = append(runs, Run{Text: "\n"})
			i++
			continue

		case '*', '_':
			delim := rest[0]
			hasTriple := len(rest) >= 3 && rest[1] == delim && rest[2] == delim
			hasDouble := len(rest) >= 2 && rest[1] == delim

			switch {
			case hasTriple && boldDelim == delim && italicDelim == delim:
				flushText()
				boldDelim, italicDelim = 0, 0
				i += 3
				continue

			case hasTriple && boldDelim == 0 && italicDelim == 0:
				flushText()
				boldDelim, italicDelim = delim, delim
				i += 3
				continue

			case hasTriple && italicDelim == delim && boldDelim == 0:
				// Close italic first so the remaining "**"/"__" can open bold on the next step.
				flushText()
				italicDelim = 0
				i++
				continue

			case hasDouble:
				if boldDelim == delim {
					flushText()
					boldDelim = 0
					i += 2
					continue
				}
				if boldDelim == 0 {
					flushText()
					boldDelim = delim
					i += 2
					continue
				}
				// Bold is already open with the opposite marker; keep literal characters.
				text.WriteByte(delim)
				text.WriteByte(delim)
				i += 2
				continue

			default:
				if italicDelim == delim {
					flushText()
					italicDelim = 0
					i++
					continue
				}
				if italicDelim == 0 {
					flushText()
					italicDelim = delim
					i++
					continue
				}
				// Italic is already open with the opposite marker (e.g. "*italic snake_case*").
				text.WriteByte(delim)
				i++
				continue
			}

		case '!':
			if match := imgRe.FindStringSubmatch(rest); match != nil {
				flushText()
				runs = append(runs, Run{Img: match[1]})
				i += len(match[0])
				continue
			}

		case '[':
			if match := noteRefRe.FindStringSubmatch(rest); match != nil {
				flushText()
				runs = append(runs, Run{Note: match[1]})
				i += len(match[0])
				continue
			}

		case '<':
			matched := false
			for _, tag := range htmlTags {
				if strings.HasPrefix(rest, tag.tag) {
					flushText()
					*tag.flag = tag.state
					i += len(tag.tag)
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
	unbalanced = italicDelim != 0 || boldDelim != 0 || cur.U || cur.Sup || cur.Sub
	return runs, unbalanced
}

// hardBreak reports whether a line ends with an odd number of trailing backslashes.
func hardBreak(line string) bool {
	trailingSlashes := len(line) - len(strings.TrimRight(line, `\`))
	return trailingSlashes%2 == 1
}

// joinLines combines wrapped Markdown lines, turning trailing '\' hard breaks into '\n' and soft wraps into ' '.
func joinLines(lines []string) string {
	var joined strings.Builder
	for idx, line := range lines {
		isLast := idx == len(lines)-1
		if !isLast && hardBreak(line) {
			joined.WriteString(strings.TrimSuffix(line, `\`))
			joined.WriteByte('\n')
		} else {
			joined.WriteString(line)
			if !isLast {
				joined.WriteByte(' ')
			}
		}
	}
	return joined.String()
}

// splitTableRow splits a Markdown pipe-table row on unescaped '|' delimiters.
func splitTableRow(line string) []string {
	isEscapedAt := func(s string, pos int) bool {
		slashes := 0
		for j := pos - 1; j >= 0 && s[j] == '\\'; j-- {
			slashes++
		}
		return slashes%2 == 1
	}

	line = strings.TrimPrefix(line, "|")
	if len(line) > 0 && line[len(line)-1] == '|' && !isEscapedAt(line, len(line)-1) {
		line = line[:len(line)-1]
	}

	var cells []string
	start := 0
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && !isEscapedAt(line, i) {
			cells = append(cells, strings.TrimSpace(line[start:i]))
			start = i + 1
		}
	}
	cells = append(cells, strings.TrimSpace(line[start:]))
	return cells
}

func isTableDelimiterRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		if !tableSepRe.MatchString(cell) {
			return false
		}
	}
	return true
}

func startsBlockSyntax(line string) bool {
	if strings.HasPrefix(line, ":::") ||
		line == "---" ||
		line == "* * *" ||
		line == "***" ||
		strings.HasPrefix(line, "- ") ||
		strings.HasPrefix(line, "|") {
		return true
	}
	if strings.HasPrefix(line, "#") && headRe.MatchString(line) {
		return true
	}
	if strings.HasPrefix(line, "[^") && noteDefRe.MatchString(line) {
		return true
	}
	if strings.HasPrefix(line, "![") {
		if match := imgRe.FindStringSubmatch(line); match != nil && match[0] == line {
			return true
		}
	}
	return false
}

type mdParser struct {
	doc           Doc
	wrapStack     []string
	paraLines     []string
	paraStartLine int
	pendingKind   BlockKind
	noteID        string
	noteLines     []string
	noteStartLine int
}

func (p *mdParser) parseInline(raw string, lineNum int) []Run {
	runs, unbalanced := ParseInline(raw)
	if unbalanced {
		p.doc.Warn = append(p.doc.Warn, fmt.Sprintf("line %d: unclosed _ / ** / <u> marker", lineNum))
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
	if p.noteID == "" {
		return
	}
	p.doc.Notes[p.noteID] = p.parseInline(joinLines(p.noteLines), p.noteStartLine)
	p.noteID = ""
	p.noteLines = nil
}

func (p *mdParser) flushParagraph() {
	p.flushNote()
	if len(p.paraLines) == 0 {
		return
	}

	p.doc.Blocks = append(p.doc.Blocks, Block{
		Kind: p.pendingKind,
		Wrap: p.currentWrap(),
		Runs: p.parseInline(joinLines(p.paraLines), p.paraStartLine),
	})
	p.paraLines = nil
	p.pendingKind = KindParagraph
}

func (p *mdParser) addBlock(block Block) {
	p.flushParagraph()
	block.Wrap = p.currentWrap()
	p.doc.Blocks = append(p.doc.Blocks, block)
}

func isIndentedLine(raw string) bool {
	return strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t")
}

// ParseMD parses a book.md document (frontmatter, blocks, fenced containers, tables, and footnotes).
func ParseMD(src string) Doc {
	// Normalize UTF-8 BOM and CRLF line endings.
	normalized := strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	meta, lineIdx := parseFrontmatter(lines)

	p := mdParser{
		doc: Doc{
			Meta:  meta,
			Notes: map[string][]Run{},
		},
		pendingKind: KindParagraph,
	}

	for ; lineIdx < len(lines); lineIdx++ {
		rawLine := lines[lineIdx]
		line := strings.TrimSpace(rawLine)
		lineNum := lineIdx + 1

		// Handle multi-line and indented multi-paragraph footnote continuations.
		if p.noteID != "" {
			if line == "" {
				// Look ahead: if the next non-blank line is indented, keep the footnote open across paragraphs.
				nextNonBlank := lineIdx + 1
				for nextNonBlank < len(lines) && strings.TrimSpace(lines[nextNonBlank]) == "" {
					nextNonBlank++
				}
				if nextNonBlank < len(lines) && isIndentedLine(lines[nextNonBlank]) &&
					!noteDefRe.MatchString(strings.TrimSpace(lines[nextNonBlank])) {
					if last := len(p.noteLines) - 1; last >= 0 && !hardBreak(p.noteLines[last]) {
						p.noteLines[last] += `\`
					}
					lineIdx = nextNonBlank - 1
					continue
				}
				p.flushNote()
				continue
			}

			lastNoteLine := p.noteLines[len(p.noteLines)-1]
			if hardBreak(lastNoteLine) || (isIndentedLine(rawLine) && !noteDefRe.MatchString(line)) || !startsBlockSyntax(line) {
				p.noteLines = append(p.noteLines, line)
				continue
			}
			p.flushNote()
		}

		switch {
		case line == "":
			p.flushParagraph()

		// Continuation after a hard line break stays in the same paragraph even if it starts with "- " or "#".
		case len(p.paraLines) > 0 && hardBreak(p.paraLines[len(p.paraLines)-1]):
			p.paraLines = append(p.paraLines, line)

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
			if match := headRe.FindStringSubmatch(line); match != nil {
				p.addBlock(Block{
					Kind:  KindHeading,
					Level: len(match[1]),
					Runs:  p.parseInline(match[2], lineNum),
				})
				continue
			}
			p.appendParaLine(line, lineNum)

		case strings.HasPrefix(line, "[^"):
			if match := noteDefRe.FindStringSubmatch(line); match != nil {
				p.flushParagraph()
				p.noteID = match[1]
				p.noteLines = []string{match[2]}
				p.noteStartLine = lineNum
				continue
			}
			p.appendParaLine(line, lineNum)

		case strings.HasPrefix(line, "!["):
			if match := imgRe.FindStringSubmatch(line); match != nil && match[0] == line {
				p.addBlock(Block{Kind: KindImage, Src: match[1]})
				continue
			}
			p.appendParaLine(line, lineNum)

		case strings.HasPrefix(line, "- "):
			p.flushParagraph()
			p.pendingKind = KindListItem
			p.paraLines = []string{line[2:]}
			p.paraStartLine = lineNum

		case strings.HasPrefix(line, "|"):
			p.flushParagraph()
			rawCells := splitTableRow(line)
			inTable := len(p.doc.Blocks) > 0 && p.doc.Blocks[len(p.doc.Blocks)-1].Kind == KindTable

			if inTable && isTableDelimiterRow(rawCells) {
				tbl := &p.doc.Blocks[len(p.doc.Blocks)-1]
				if len(tbl.Rows) == 1 {
					tbl.Header = true
				}
				continue
			}

			parsedRow := make([][]Run, len(rawCells))
			for i, rawCell := range rawCells {
				parsedRow[i] = p.parseInline(rawCell, lineNum)
			}
			if inTable {
				tbl := &p.doc.Blocks[len(p.doc.Blocks)-1]
				tbl.Rows = append(tbl.Rows, parsedRow)
			} else {
				p.addBlock(Block{Kind: KindTable, Rows: [][][]Run{parsedRow}})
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
