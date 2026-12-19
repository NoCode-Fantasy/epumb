// parse.go: Parses book.md frontmatter, blocks, fenced containers, inline runs, and footnotes.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	imgRe     = regexp.MustCompile(`^!\[[^\]]*\]\(([^)]+)\)`)
	noteRefRe = regexp.MustCompile(`^\[\^([^\]\s]+)\]`)
	noteDefRe = regexp.MustCompile(`^\[\^([^\]\s]+)\]:\s*(.*)$`)
	headRe    = regexp.MustCompile(`^(#{1,3})\s+(.*)$`)
)

// ParseInline parses inline Markdown formatting into Runs and reports any unclosed markers.
func ParseInline(src string) (runs []Run, unbalanced bool) {
	var cur Run
	var text strings.Builder

	flushText := func() {
		if text.Len() > 0 {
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

		case '*':
			flushText()
			if strings.HasPrefix(rest, "**") {
				cur.B = !cur.B
				i += 2
			} else {
				cur.I = !cur.I
				i++
			}
			continue

		case '_':
			flushText()
			cur.I = !cur.I
			i++
			continue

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
	unbalanced = cur.I || cur.B || cur.U || cur.Sup || cur.Sub
	return runs, unbalanced
}

// hardBreak reports whether a line ends with an odd number of trailing backslashes.
func hardBreak(line string) bool {
	trailingSlashes := len(line) - len(strings.TrimRight(line, `\`))
	return trailingSlashes%2 == 1
}

type mdParser struct {
	doc           Doc
	wrapStack     []string
	paraLines     []string
	paraStartLine int
	pendingKind   BlockKind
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

func (p *mdParser) flushParagraph() {
	if len(p.paraLines) == 0 {
		return
	}

	var joined strings.Builder
	for idx, line := range p.paraLines {
		isLast := idx == len(p.paraLines)-1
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

	p.doc.Blocks = append(p.doc.Blocks, Block{
		Kind: p.pendingKind,
		Wrap: p.currentWrap(),
		Runs: p.parseInline(joined.String(), p.paraStartLine),
	})
	p.paraLines = nil
	p.pendingKind = KindParagraph
}

func (p *mdParser) addBlock(block Block) {
	p.flushParagraph()
	block.Wrap = p.currentWrap()
	p.doc.Blocks = append(p.doc.Blocks, block)
}

// ParseMD parses a book.md document (frontmatter, blocks, fenced containers, and footnotes).
func ParseMD(src string) Doc {
	p := mdParser{
		doc: Doc{
			Meta:  map[string]string{},
			Notes: map[string][]Run{},
		},
		pendingKind: KindParagraph,
	}

	// Normalize UTF-8 BOM and CRLF line endings.
	normalized := strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	lineIdx := 0

	// Parse YAML-like frontmatter if present at top of file.
	if len(lines) > 0 && lines[0] == "---" {
		for lineIdx = 1; lineIdx < len(lines) && lines[lineIdx] != "---"; lineIdx++ {
			if key, val, ok := strings.Cut(lines[lineIdx], ":"); ok {
				p.doc.Meta[strings.TrimSpace(key)] = Unquote(strings.TrimSpace(val))
			}
		}
		lineIdx++
	}

	for ; lineIdx < len(lines); lineIdx++ {
		line := strings.TrimSpace(lines[lineIdx])
		lineNum := lineIdx + 1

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
				p.doc.Notes[match[1]] = p.parseInline(match[2], lineNum)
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
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			p.flushParagraph()
			if n := len(p.doc.Blocks); n > 0 && p.doc.Blocks[n-1].Kind == KindTable {
				p.doc.Blocks[n-1].Rows = append(p.doc.Blocks[n-1].Rows, cells)
			} else {
				p.addBlock(Block{Kind: KindTable, Rows: [][]string{cells}})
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
