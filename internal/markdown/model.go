// model.go: Intermediate document model (Doc, Block, Run) and run normalization helpers.
package markdown

import (
	"regexp"
	"strings"
)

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

// Run represents a styled inline text span, line break, inline image, or footnote reference.
type Run struct {
	Text                    string
	I, B, U, Sup, Sub, Code bool
	Img, Alt, Note          string
}

// Block represents a document-level Markdown element.
type Block struct {
	Kind    BlockKind
	Level   int       // heading level (1-3) for KindHeading
	Wrap    string    // optional container: "", epigraph, quote, center, right
	Ordered bool      // true for numbered (<ol>) KindListItem blocks
	Runs    []Run     // inline content (or single raw text run for KindCode)
	Src     string    // image path for KindImage
	Alt     string    // image alt text for KindImage
	Rows    [][][]Run // cell runs [row][col] for KindTable
	Header  bool      // true when Rows[0] is a header row (<th>)
	Size    float64   // used only during unpack: font size in em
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
		if r.Text == "\n" {
			b.WriteByte(' ')
		} else {
			b.WriteString(r.Text)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func sameStyle(a, b Run) bool {
	return a.I == b.I && a.B == b.B && a.U == b.U && a.Sup == b.Sup && a.Sub == b.Sub && a.Code == b.Code &&
		a.Img == "" && b.Img == "" && a.Note == "" && b.Note == "" && a.Text != "\n" && b.Text != "\n"
}

var spaceRe = regexp.MustCompile(`[ \t\r\n\f]+`)

// Normalize merges adjacent runs with identical styles, collapses whitespace, and trims edges.
func Normalize(runs []Run) []Run {
	out := make([]Run, 0, len(runs))
	for _, r := range runs {
		if r.Text != "\n" {
			if !r.Code {
				r.Text = spaceRe.ReplaceAllString(r.Text, " ")
			}
			if r.Text == "" && r.Img == "" && r.Note == "" {
				continue
			}
		}
		if last := len(out) - 1; last >= 0 && sameStyle(out[last], r) {
			if !r.Code && strings.HasSuffix(out[last].Text, " ") && strings.HasPrefix(r.Text, " ") {
				out[last].Text += r.Text[1:]
			} else {
				out[last].Text += r.Text
			}
			continue
		}
		out = append(out, r)
	}

	isBlank := func(r Run) bool { return !r.Code && r.Img == "" && r.Note == "" && strings.TrimSpace(r.Text) == "" }
	for len(out) > 0 && isBlank(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && isBlank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		if !out[0].Code {
			out[0].Text = strings.TrimLeft(out[0].Text, " ")
		}
		if !out[len(out)-1].Code {
			out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " ")
		}
	}

	for i := range out {
		if out[i].Text != "\n" {
			continue
		}
		if i > 0 && out[i-1].Text != "\n" && !out[i-1].Code {
			out[i-1].Text = strings.TrimRight(out[i-1].Text, " ")
		}
		if i+1 < len(out) && out[i+1].Text != "\n" && !out[i+1].Code {
			out[i+1].Text = strings.TrimLeft(out[i+1].Text, " ")
		}
	}
	return out
}
