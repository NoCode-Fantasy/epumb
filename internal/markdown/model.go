// model.go: Intermediate document model (Doc, Block, Run) and run normalization helpers.
package markdown

import (
	"iter"
	"strings"
	"unicode"
)

// ============================================================================
// Document Model
// ============================================================================

// BlockKind identifies the structural type of a document-level Markdown block.
type BlockKind string

const (
	KindHeading   BlockKind = "h"
	KindParagraph BlockKind = "p"
	KindListItem  BlockKind = "li"
	KindCode      BlockKind = "code"
	KindBreak     BlockKind = "break"
	KindPage      BlockKind = "page"
	KindImage     BlockKind = "img"
	KindTable     BlockKind = "table"
)

// Supported fenced container names (::: <wrap> ... :::).
const (
	WrapEpigraph = "epigraph"
	WrapQuote    = "quote"
	WrapCenter   = "center"
	WrapRight    = "right"
)

// ValidWraps lists all recognized ::: container names.
var ValidWraps = map[string]bool{
	WrapEpigraph: true, WrapQuote: true, WrapCenter: true, WrapRight: true,
}

// RunKind identifies the type of an inline run.
type RunKind uint8

const (
	RunText RunKind = iota
	RunCode
	RunBreak
	RunImage
	RunNote
	RunLink
)

// Style is a bitmask of inline formatting flags applied to a RunText or RunLink span.
type Style uint8

const (
	StyleItalic Style = 1 << iota
	StyleBold
	StyleUnderline
	StyleSup
	StyleSub
	StyleStrike
)

// Has reports whether flag is set in s.
func (s Style) Has(flag Style) bool { return s&flag != 0 }

// Run represents a styled inline text span, inline code span, line break, inline image, footnote reference, or external link.
type Run struct {
	Kind  RunKind
	Style Style
	Text  string // RunText, RunCode, and RunLink
	Src   string // RunImage
	Alt   string // RunImage
	Note  string // RunNote
	URL   string // RunLink
}

// Block represents a document-level Markdown element.
type Block struct {
	Kind      BlockKind
	Level     int       // heading level (1-3) for KindHeading
	Wrap      string    // optional container: "", epigraph, quote, center, right
	Ordered   bool      // true for numbered (<ol>) KindListItem blocks
	ListStart int       // 0 or 1 = default; > 1 = explicit start on first item of <ol>
	ListDepth int       // 0 = top-level, 1+ = nested list depth
	Runs      []Run     // inline content for KindHeading, KindParagraph, KindListItem
	Code      string    // raw text for KindCode
	Src       string    // image path for KindImage
	Alt       string    // image alt text for KindImage
	Rows      [][][]Run // cell runs [row][col] for KindTable
	Header    bool      // true when Rows[0] is a header row (<th>)
}

// RunLists yields every inline run list in b: Runs, then each table cell.
func (b Block) RunLists() iter.Seq[[]Run] {
	return func(yield func([]Run) bool) {
		if !yield(b.Runs) {
			return
		}
		for _, row := range b.Rows {
			for _, cell := range row {
				if !yield(cell) {
					return
				}
			}
		}
	}
}

// IsExternalURL reports whether u is a safe, non-empty external http(s) or mailto URL.
func IsExternalURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	for i := range len(u) {
		if u[i] <= ' ' || u[i] == 0x7f {
			return false
		}
	}
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "http://"):
		return len(u) > len("http://")
	case strings.HasPrefix(lower, "https://"):
		return len(u) > len("https://")
	case strings.HasPrefix(lower, "mailto:"):
		return len(u) > len("mailto:")
	default:
		return false
	}
}

// Doc is the full parsed representation of a book.md file.
type Doc struct {
	Meta   Meta
	Blocks []Block
	Notes  map[string][]Run
	Warn   []string
}

// PlainText extracts unformatted text from runs, collapsing line breaks into spaces.
func PlainText(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		switch r.Kind {
		case RunBreak:
			b.WriteByte(' ')
		case RunText, RunCode, RunLink:
			b.WriteString(r.Text)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// ============================================================================
// Run Normalization
// ============================================================================

var lineBreakRepl = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f' || b == '\v'
}

// collapseSpaces replaces runs of ASCII whitespace with a single space,
// returning s with zero allocations when it is already normalized.
func collapseSpaces(s string) string {
	clean := true
	prevSpace := false
	for i := range len(s) {
		b := s[i]
		if b == ' ' {
			if prevSpace {
				clean = false
				break
			}
			prevSpace = true
			continue
		}
		if isASCIIWhitespace(b) {
			clean = false
			break
		}
		prevSpace = false
	}
	if clean {
		return s
	}

	var out strings.Builder
	out.Grow(len(s))
	inSpace := false
	for i := range len(s) {
		b := s[i]
		if isASCIIWhitespace(b) {
			if !inSpace {
				out.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		out.WriteByte(b)
	}
	return out.String()
}

// appendMerged appends r to dst, coalescing adjacent compatible RunText/RunCode spans.
func appendMerged(dst []Run, r Run) []Run {
	if last := len(dst) - 1; last >= 0 {
		prev := &dst[last]
		if r.Kind == RunText && prev.Kind == RunText && prev.Style == r.Style {
			if strings.HasSuffix(prev.Text, " ") && strings.HasPrefix(r.Text, " ") {
				prev.Text += r.Text[1:]
			} else {
				prev.Text += r.Text
			}
			return dst
		}
		if r.Kind == RunCode && prev.Kind == RunCode {
			prev.Text += r.Text
			return dst
		}
	}
	return append(dst, r)
}

// Normalize sanitizes runs, hoists leading/trailing spaces out of styled text spans,
// merges adjacent identical runs, collapses duplicate spaces, and trims edges/breaks.
func Normalize(runs []Run) []Run {
	// Stage 1: sanitize and merge identical adjacent runs.
	stage1 := make([]Run, 0, len(runs))
	for _, r := range runs {
		switch r.Kind {
		case RunBreak:
		case RunCode:
			r.Style = 0
			r.Text = lineBreakRepl.Replace(r.Text)
			if r.Text == "" {
				continue
			}
		case RunText:
			r.Text = collapseSpaces(r.Text)
			if r.Text == "" {
				continue
			}
			if r.Text == " " {
				r.Style = 0
			}
		case RunImage:
			if r.Src == "" {
				continue
			}
		case RunNote:
			if r.Note == "" {
				continue
			}
		case RunLink:
			r.URL = strings.TrimSpace(r.URL)
			if r.URL == "" {
				continue
			}
			r.Text = collapseSpaces(r.Text)
			if strings.TrimSpace(r.Text) == "" {
				r.Text = r.URL
			}
		}
		stage1 = appendMerged(stage1, r)
	}

	// Stage 2: hoist leading/trailing spaces out of styled RunText and RunLink spans, then
	// Stage 3: re-merge adjacent identical runs so hoisted spaces deduplicate cleanly.
	out := make([]Run, 0, len(stage1))
	for _, r := range stage1 {
		if (r.Kind == RunText && r.Style != 0) || r.Kind == RunLink {
			leadSpace := strings.HasPrefix(r.Text, " ")
			if leadSpace {
				r.Text = r.Text[1:]
			}
			trailSpace := strings.HasSuffix(r.Text, " ")
			if trailSpace {
				r.Text = r.Text[:len(r.Text)-1]
			}
			if leadSpace {
				out = appendMerged(out, Run{Kind: RunText, Text: " "})
			}
			if r.Text != "" {
				out = appendMerged(out, r)
			}
			if trailSpace {
				out = appendMerged(out, Run{Kind: RunText, Text: " "})
			}
			continue
		}
		out = appendMerged(out, r)
	}

	isEdgeBlank := func(r Run) bool {
		return r.Kind == RunBreak || (r.Kind == RunText && strings.TrimSpace(r.Text) == "")
	}
	for len(out) > 0 && isEdgeBlank(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && isEdgeBlank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		if out[0].Kind == RunText {
			out[0].Text = strings.TrimLeftFunc(out[0].Text, unicode.IsSpace)
		}
		if out[len(out)-1].Kind == RunText {
			out[len(out)-1].Text = strings.TrimRightFunc(out[len(out)-1].Text, unicode.IsSpace)
		}
	}

	for i := range out {
		if out[i].Kind != RunBreak {
			continue
		}
		if i > 0 && out[i-1].Kind == RunText {
			out[i-1].Text = strings.TrimRight(out[i-1].Text, " ")
		}
		if i+1 < len(out) && out[i+1].Kind == RunText {
			out[i+1].Text = strings.TrimLeft(out[i+1].Text, " ")
		}
	}
	return out
}
