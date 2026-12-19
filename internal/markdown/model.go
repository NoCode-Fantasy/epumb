// model.go: Intermediate document model (Doc, Block, Run) and run normalization helpers.
package markdown

import (
	"regexp"
	"strconv"
	"strings"
)

// BlockKind identifies the structural type of a document-level Markdown block.
type BlockKind string

const (
	KindHeading   BlockKind = "h"
	KindParagraph BlockKind = "p"
	KindListItem  BlockKind = "li"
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
	WrapEpigraph: true,
	WrapQuote:    true,
	WrapCenter:   true,
	WrapRight:    true,
}

// MetaKeys defines the canonical order of frontmatter metadata fields.
var MetaKeys = []string{
	"title", "author", "language", "series", "series_index", "publisher", "identifier",
}

// Run represents a styled inline text span, line break, inline image, or footnote reference.
type Run struct {
	Text              string
	I, B, U, Sup, Sub bool
	Img, Note         string
}

// Block represents a document-level Markdown element.
type Block struct {
	Kind  BlockKind
	Level int    // heading level (1-3) for KindHeading
	Wrap  string // optional container: "", epigraph, quote, center, right
	Runs  []Run
	Src   string     // image path for KindImage
	Rows  [][]string // cell matrix for KindTable

	Size float64 // used only during unpack: font size in em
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
	out := make([]Run, 0, len(runs))

	for _, run := range runs {
		if run.Text != "\n" {
			run.Text = spaceRe.ReplaceAllString(run.Text, " ")
			if run.Text == "" && run.Img == "" && run.Note == "" {
				continue
			}
		}

		if last := len(out) - 1; last >= 0 && sameStyle(out[last], run) {
			if strings.HasSuffix(out[last].Text, " ") && strings.HasPrefix(run.Text, " ") {
				out[last].Text += run.Text[1:]
			} else {
				out[last].Text += run.Text
			}
			continue
		}
		out = append(out, run)
	}

	isBlank := func(r Run) bool {
		return r.Img == "" && r.Note == "" && strings.TrimSpace(r.Text) == ""
	}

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

	// Trim spaces immediately adjacent to explicit "\n" line breaks.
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
