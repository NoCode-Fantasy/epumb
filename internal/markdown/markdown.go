// markdown.go: Intermediate Markdown model (blocks/runs), serializer, and parser.
package markdown

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Run represents a styled inline text span, line break, inline image, or footnote reference.
type Run struct {
	Text              string
	I, B, U, Sup, Sub bool
	Img, Note         string
}

// Block represents a document-level Markdown element.
// Valid Kind values: "h", "p", "li", "break", "page", "img", "table".
type Block struct {
	Kind  string
	Level int    // heading level (1-3) for "h"
	Wrap  string // optional container for "p": "", "epigraph", "quote", "center", "right"
	Runs  []Run
	Src   string     // image path for "img"
	Rows  [][]string // cell matrix for "table"

	Size float64 // used only during unpack: font size in em
}

// Note represents a footnote definition.
type Note struct {
	ID   string
	Runs []Run
}

// Doc is the full parsed representation of a book.md file.
type Doc struct {
	Meta   map[string]string
	Blocks []Block
	Notes  map[string][]Run
	Warn   []string
}

// Quote wraps a frontmatter metadata value in quotes if it contains special YAML characters.
func Quote(s string) string {
	if strings.ContainsAny(s, ":#\"\n") {
		return strconv.Quote(strings.ReplaceAll(s, "\n", " "))
	}
	return s
}

// Unquote removes surrounding double quotes from a frontmatter metadata value.
func Unquote(s string) string {
	if strings.HasPrefix(s, `"`) {
		if unquoted, err := strconv.Unquote(s); err == nil {
			return unquoted
		}
	}
	return s
}

// PlainText extracts unformatted text from runs, collapsing line breaks into spaces.
func PlainText(runs []Run) string {
	var builder strings.Builder
	for _, run := range runs {
		if run.Text == "\n" {
			builder.WriteByte(' ')
		} else {
			builder.WriteString(run.Text)
		}
	}
	return strings.Join(strings.Fields(builder.String()), " ")
}

func sameStyle(a, b Run) bool {
	return a.I == b.I &&
		a.B == b.B &&
		a.U == b.U &&
		a.Sup == b.Sup &&
		a.Sub == b.Sub &&
		a.Img == "" && b.Img == "" &&
		a.Note == "" && b.Note == "" &&
		a.Text != "\n" && b.Text != "\n"
}

var spaceRe = regexp.MustCompile(`[ \t\r\n\f]+`)

// Normalize merges adjacent runs with identical styles, collapses whitespace, and trims edges.
func Normalize(runs []Run) []Run {
	var out []Run

	for _, run := range runs {
		if run.Text != "\n" {
			run.Text = spaceRe.ReplaceAllString(run.Text, " ")
			if run.Text == "" && run.Img == "" && run.Note == "" {
				continue
			}
		}

		if last := len(out) - 1; last >= 0 && sameStyle(out[last], run) {
			out[last].Text = spaceRe.ReplaceAllString(out[last].Text+run.Text, " ")
			continue
		}
		out = append(out, run)
	}

	isBlank := func(r Run) bool {
		return r.Img == "" && r.Note == "" && strings.TrimSpace(r.Text) == ""
	}

	// Trim leading and trailing whitespace-only runs
	for len(out) > 0 && isBlank(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && isBlank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}

	if len(out) > 0 {
		out[0].Text = strings.TrimLeft(out[0].Text, " ")
		out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " ")
	}

	// Trim spaces immediately adjacent to explicit "\n" line breaks
	for i := range out {
		if out[i].Text != "\n" {
			continue
		}
		if i > 0 && out[i-1].Text != "\n" {
			out[i-1].Text = strings.TrimRight(out[i-1].Text, " ")
		}
		if i+1 < len(out) && out[i+1].Text != "\n" {
			out[i+1].Text = strings.TrimLeft(out[i+1].Text, " ")
		}
	}

	return out
}

// EscapeText escapes Markdown-significant punctuation so literal characters survive round-trips.
func EscapeText(s string) string {
	runes := []rune(s)
	var builder strings.Builder

	for i, ch := range runes {
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}

		needsEscape := ch == '\\' || ch == '*' || ch == '_' ||
			(ch == '<' && (next == '/' || unicode.IsLetter(next))) ||
			(ch == '[' && (next == '^' || (i > 0 && runes[i-1] == '!')))

		if needsEscape {
			builder.WriteByte('\\')
		}
		builder.WriteRune(ch)
	}
	return builder.String()
}

// WriteAll writes multiple string parts sequentially without intermediate concatenation.
func WriteAll(builder *strings.Builder, parts ...string) {
	for _, part := range parts {
		builder.WriteString(part)
	}
}

// InlineMD serializes a slice of Runs into inline Markdown syntax.
func InlineMD(runs []Run) string {
	var builder strings.Builder

	for _, run := range runs {
		switch {
		case run.Img != "":
			fmt.Fprintf(&builder, "![](%s)", run.Img)
		case run.Note != "":
			fmt.Fprintf(&builder, "[^%s]", run.Note)
		case run.Text == "\n":
			builder.WriteString("\\\n")
		default:
			core := strings.TrimSpace(run.Text)
			if core == "" {
				builder.WriteString(run.Text)
				continue
			}

			// Keep surrounding spaces outside formatting markers (e.g. " _word_ ", not "_ word _")
			lead := run.Text[:strings.Index(run.Text, core)]
			trail := run.Text[len(lead)+len(core):]

			openTags, closeTags := "", ""
			markers := []struct {
				enabled bool
				open    string
				close   string
			}{
				{run.U, "<u>", "</u>"},
				{run.Sup, "<sup>", "</sup>"},
				{run.Sub, "<sub>", "</sub>"},
				{run.B, "**", "**"},
				{run.I, "_", "_"},
			}
			for _, m := range markers {
				if m.enabled {
					openTags = openTags + m.open
					closeTags = m.close + closeTags
				}
			}

			WriteAll(&builder, lead, openTags, EscapeText(core), closeTags, trail)
		}
	}

	// Guard continuation lines after hard line breaks so external Markdown viewers
	// do not misinterpret them as block-level syntax (e.g. "- dialogue").
	lines := strings.Split(builder.String(), "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = guardBlockStart(lines[i])
	}
	return strings.Join(lines, "\n")
}

var blockStartRe = regexp.MustCompile(`^(#|- |:::|\||---|!\[|\[\^)`)

func guardBlockStart(line string) string {
	if blockStartRe.MatchString(line) && !strings.HasPrefix(line, "![](") && !strings.HasPrefix(line, "[^") {
		return "\\" + line
	}
	return line
}

// WriteBlocks serializes Blocks into Markdown, grouping adjacent blocks with the same Wrap into one ::: fence.
func WriteBlocks(builder *strings.Builder, blocks []Block) {
	currentWrap := ""
	prevKind := ""

	for _, block := range blocks {
		if block.Wrap != currentWrap {
			if currentWrap != "" {
				builder.WriteString(":::\n\n")
			}
			if block.Wrap != "" {
				fmt.Fprintf(builder, "::: %s\n\n", block.Wrap)
			}
			currentWrap = block.Wrap
			prevKind = ""
		}

		// Add a blank line after a list ends before a non-list block
		if prevKind == "li" && block.Kind != "li" {
			builder.WriteByte('\n')
		}

		switch block.Kind {
		case "h":
			var noteRuns []Run
			for _, run := range block.Runs {
				if run.Note != "" {
					noteRuns = append(noteRuns, run)
				}
			}
			hashes := strings.Repeat("#", block.Level)
			fmt.Fprintf(builder, "%s %s%s\n\n", hashes, EscapeText(PlainText(block.Runs)), InlineMD(noteRuns))

		case "p":
			WriteAll(builder, guardBlockStart(InlineMD(block.Runs)), "\n\n")

		case "li":
			WriteAll(builder, "- ", InlineMD(block.Runs), "\n")

		case "break":
			builder.WriteString("* * *\n\n")

		case "page":
			builder.WriteString("---\n\n")

		case "img":
			fmt.Fprintf(builder, "![](%s)\n\n", block.Src)

		case "table":
			for _, row := range block.Rows {
				WriteAll(builder, "| ", strings.Join(row, " | "), " |\n")
			}
			builder.WriteByte('\n')
		}

		prevKind = block.Kind
	}

	if currentWrap != "" {
		builder.WriteString(":::\n\n")
	}
}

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

	htmlTags := []struct {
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

		// Backslash escape for ASCII punctuation/symbols
		if rest[0] == '\\' && len(rest) > 1 && rest[1] < 128 &&
			(unicode.IsPunct(rune(rest[1])) || unicode.IsSymbol(rune(rest[1]))) {
			text.WriteByte(rest[1])
			i += 2
			continue
		}

		if rest[0] == '\n' {
			flushText()
			runs = append(runs, Run{Text: "\n"})
			i++
			continue
		}

		if strings.HasPrefix(rest, "**") {
			flushText()
			cur.B = !cur.B
			i += 2
			continue
		}

		if rest[0] == '*' || rest[0] == '_' {
			flushText()
			cur.I = !cur.I
			i++
			continue
		}

		if match := imgRe.FindStringSubmatch(rest); match != nil {
			flushText()
			runs = append(runs, Run{Img: match[1]})
			i += len(match[0])
			continue
		}

		if match := noteRefRe.FindStringSubmatch(rest); match != nil {
			flushText()
			runs = append(runs, Run{Note: match[1]})
			i += len(match[0])
			continue
		}

		matchedTag := false
		for _, tag := range htmlTags {
			if strings.HasPrefix(rest, tag.tag) {
				flushText()
				*tag.flag = tag.state
				i += len(tag.tag)
				matchedTag = true
				break
			}
		}

		if !matchedTag {
			text.WriteByte(rest[0])
			i++
		}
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

// ParseMD parses a book.md document (frontmatter, blocks, fenced containers, and footnotes).
func ParseMD(src string) Doc {
	doc := Doc{
		Meta:  map[string]string{},
		Notes: map[string][]Run{},
	}

	// Normalize UTF-8 BOM and CRLF line endings
	normalized := strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	lineIdx := 0

	// Parse YAML-like frontmatter if present at top of file
	if len(lines) > 0 && lines[0] == "---" {
		for lineIdx = 1; lineIdx < len(lines) && lines[lineIdx] != "---"; lineIdx++ {
			if key, val, ok := strings.Cut(lines[lineIdx], ":"); ok {
				doc.Meta[strings.TrimSpace(key)] = Unquote(strings.TrimSpace(val))
			}
		}
		lineIdx++
	}

	var wrapStack []string
	var paraLines []string
	paraStartLine := 0
	pendingKind := "p"

	parseLineInline := func(raw string, lineNum int) []Run {
		runs, unbalanced := ParseInline(raw)
		if unbalanced {
			doc.Warn = append(doc.Warn, fmt.Sprintf("line %d: unclosed _ / ** / <u> marker", lineNum))
		}
		return Normalize(runs)
	}

	currentWrap := func() string {
		if len(wrapStack) == 0 {
			return ""
		}
		return wrapStack[len(wrapStack)-1]
	}

	flushParagraph := func() {
		if len(paraLines) == 0 {
			return
		}

		var joined strings.Builder
		for idx, line := range paraLines {
			if idx > 0 {
				if hardBreak(paraLines[idx-1]) {
					// Replace the trailing '\' from the previous line with an explicit "\n"
					trimmed := strings.TrimSuffix(joined.String(), `\`)
					joined.Reset()
					WriteAll(&joined, trimmed, "\n")
				} else {
					joined.WriteByte(' ')
				}
			}
			joined.WriteString(line)
		}

		doc.Blocks = append(doc.Blocks, Block{
			Kind: pendingKind,
			Wrap: currentWrap(),
			Runs: parseLineInline(joined.String(), paraStartLine),
		})
		paraLines = nil
		pendingKind = "p"
	}

	addBlock := func(block Block) {
		flushParagraph()
		block.Wrap = currentWrap()
		doc.Blocks = append(doc.Blocks, block)
	}

	for ; lineIdx < len(lines); lineIdx++ {
		line := strings.TrimSpace(lines[lineIdx])
		lineNum := lineIdx + 1

		switch {
		case line == "":
			flushParagraph()

		//? Continuation after a hard line break stays in the same paragraph even if it starts with "- " or "#"
		case len(paraLines) > 0 && hardBreak(paraLines[len(paraLines)-1]):
			paraLines = append(paraLines, line)

		case strings.HasPrefix(line, ":::"):
			flushParagraph()
			if wrapName := strings.TrimSpace(line[3:]); wrapName != "" {
				wrapStack = append(wrapStack, wrapName)
			} else if len(wrapStack) > 0 {
				wrapStack = wrapStack[:len(wrapStack)-1]
			} else {
				doc.Warn = append(doc.Warn, fmt.Sprintf("line %d: unexpected closing :::", lineNum))
			}

		case line == "---":
			addBlock(Block{Kind: "page"})

		case line == "* * *" || line == "***":
			addBlock(Block{Kind: "break"})

		case headRe.MatchString(line):
			match := headRe.FindStringSubmatch(line)
			addBlock(Block{
				Kind:  "h",
				Level: len(match[1]),
				Runs:  parseLineInline(match[2], lineNum),
			})

		case noteDefRe.MatchString(line):
			flushParagraph()
			match := noteDefRe.FindStringSubmatch(line)
			doc.Notes[match[1]] = parseLineInline(match[2], lineNum)

		case strings.HasPrefix(line, "!["):
			if match := imgRe.FindStringSubmatch(line); match != nil && match[0] == line {
				addBlock(Block{Kind: "img", Src: match[1]})
				continue
			}
			if len(paraLines) == 0 {
				paraStartLine = lineNum
			}
			paraLines = append(paraLines, line)

		case strings.HasPrefix(line, "- "):
			flushParagraph()
			pendingKind = "li"
			paraLines = []string{line[2:]}
			paraStartLine = lineNum

		case strings.HasPrefix(line, "|"):
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			flushParagraph()
			if n := len(doc.Blocks); n > 0 && doc.Blocks[n-1].Kind == "table" {
				doc.Blocks[n-1].Rows = append(doc.Blocks[n-1].Rows, cells)
			} else {
				addBlock(Block{Kind: "table", Rows: [][]string{cells}})
			}

		default:
			if len(paraLines) == 0 {
				paraStartLine = lineNum
			}
			paraLines = append(paraLines, line)
		}
	}

	flushParagraph()

	if len(wrapStack) > 0 {
		doc.Warn = append(doc.Warn, "unclosed ::: block: "+strings.Join(wrapStack, ", "))
	}

	return doc
}
