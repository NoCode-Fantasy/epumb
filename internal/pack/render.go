// render.go: Converts parsed Markdown blocks and runs into XHTML chapters and inline markup.
package pack

import (
	"encoding/xml"
	"epubmd/internal/epub"
	"epubmd/internal/markdown"
	"fmt"
	"path"
	"slices"
	"strings"
)

func escapeXML(s string) string {
	var builder strings.Builder
	xml.EscapeText(&builder, []byte(s))
	return builder.String()
}

type chapter struct {
	file  string
	title string
	level int
	body  strings.Builder
	notes []string
}

// Packer converts a parsed Markdown document into XHTML chapters while tracking
// referenced images, footnotes, and warnings.
type Packer struct {
	doc       markdown.Doc
	images    []string          // source image paths in first-seen order
	names     map[string]string // source path -> EPUB path (images/name)
	usedNames map[string]bool
	noteNum   map[string]int // stable numeric IDs for XML footnote anchors
	refSeen   map[string]bool
}

// NewPacker creates a Packer for the given parsed Markdown document.
func NewPacker(doc markdown.Doc) *Packer {
	return &Packer{
		doc:       doc,
		names:     map[string]string{},
		usedNames: map[string]bool{},
		noteNum:   map[string]int{},
		refSeen:   map[string]bool{},
	}
}

func (p *Packer) warn(format string, args ...any) {
	p.doc.Warn = append(p.doc.Warn, fmt.Sprintf(format, args...))
}

// registerImage assigns a unique EPUB path under images/ for a source image path.
func (p *Packer) registerImage(src string) string {
	if existing, ok := p.names[src]; ok {
		return existing
	}

	ext := path.Ext(src)
	stem := strings.TrimSuffix(path.Base(src), ext)
	outName := "images/" + epub.UniqueName(p.usedNames, stem, strings.ToLower(ext))

	p.names[src] = outName
	p.images = append(p.images, src)
	return outName
}

func (p *Packer) imgTag(src string) string {
	return fmt.Sprintf(`<img src="../%s" alt=""/>`, escapeXML(p.registerImage(src)))
}

func (p *Packer) noteIndex(id string) int {
	if p.noteNum[id] == 0 {
		p.noteNum[id] = len(p.noteNum) + 1
	}
	return p.noteNum[id]
}

// inlineXHTML renders Runs into XHTML inline markup and tracks footnotes referenced by chapter ch.
func (p *Packer) inlineXHTML(runs []markdown.Run, ch *chapter) string {
	var builder strings.Builder

	for _, run := range runs {
		switch {
		case run.Img != "":
			builder.WriteString(p.imgTag(run.Img))

		case run.Note != "":
			if _, ok := p.doc.Notes[run.Note]; !ok {
				p.warn("undefined footnote: [^%s]", run.Note)
				continue
			}

			num := p.noteIndex(run.Note)
			if !slices.Contains(ch.notes, run.Note) {
				ch.notes = append(ch.notes, run.Note)
			}

			// Assign backlink id="refN" only on the first reference to this note in the chapter.
			refIDAttr := ""
			seenKey := ch.file + "/" + run.Note
			if !p.refSeen[seenKey] {
				p.refSeen[seenKey] = true
				refIDAttr = fmt.Sprintf(` id="ref%d"`, num)
			}
			fmt.Fprintf(&builder, `<sup><a epub:type="noteref"%s href="#fn%d">%s</a></sup>`, refIDAttr, num, escapeXML(run.Note))

		case run.Text == "\n":
			builder.WriteString("<br/>")

		default:
			if run.Sup {
				builder.WriteString("<sup>")
			}
			if run.Sub {
				builder.WriteString("<sub>")
			}
			if run.U {
				builder.WriteString("<u>")
			}
			if run.B {
				builder.WriteString("<strong>")
			}
			if run.I {
				builder.WriteString("<em>")
			}

			xml.EscapeText(&builder, []byte(run.Text))

			if run.I {
				builder.WriteString("</em>")
			}
			if run.B {
				builder.WriteString("</strong>")
			}
			if run.U {
				builder.WriteString("</u>")
			}
			if run.Sub {
				builder.WriteString("</sub>")
			}
			if run.Sup {
				builder.WriteString("</sup>")
			}
		}
	}

	return builder.String()
}

// Chapters splits document blocks into separate XHTML chapter files at #, ##, and --- boundaries.
func (p *Packer) Chapters() []*chapter {
	var result []*chapter
	var cur *chapter
	currentWrap := ""
	inList := false

	closeList := func() {
		if inList {
			cur.body.WriteString("</ul>\n")
			inList = false
		}
	}

	closeContainers := func() {
		closeList()
		if currentWrap != "" {
			cur.body.WriteString("</div>\n")
			currentWrap = ""
		}
	}

	startChapter := func() {
		if cur != nil {
			closeContainers()
			// Reuse an empty chapter buffer instead of creating an empty XHTML file.
			if cur.body.Len() == 0 {
				return
			}
		}
		cur = &chapter{file: fmt.Sprintf("ch%03d.xhtml", len(result)+1)}
		result = append(result, cur)
	}

	for _, block := range p.doc.Blocks {
		if cur == nil || block.Kind == markdown.KindPage || (block.Kind == markdown.KindHeading && block.Level <= 2) {
			startChapter()
			if block.Kind == markdown.KindPage {
				continue
			}
		}

		if block.Wrap != "" && !markdown.ValidWraps[block.Wrap] {
			p.warn("unknown block type ::: %s (treated as plain text)", block.Wrap)
			block.Wrap = ""
		}

		if block.Kind != markdown.KindListItem || block.Wrap != currentWrap {
			closeList()
		}
		if block.Wrap != currentWrap {
			closeContainers()
			currentWrap = block.Wrap
			if currentWrap != "" {
				fmt.Fprintf(&cur.body, "<div class=\"%s\">\n", currentWrap)
			}
		}

		p.writeBlock(cur, block, &inList)
	}

	if cur != nil {
		closeContainers()
		if cur.body.Len() == 0 {
			result = result[:len(result)-1]
		}
	}

	// Append footnote definitions referenced in each chapter (index loop because notes can reference other notes).
	for _, ch := range result {
		for i := 0; i < len(ch.notes); i++ {
			id := ch.notes[i]
			num := p.noteIndex(id)
			noteBody := p.inlineXHTML(p.doc.Notes[id], ch)
			fmt.Fprintf(&ch.body,
				"<aside epub:type=\"footnote\" class=\"footnote\" id=\"fn%d\"><p><a href=\"#ref%d\">%s</a>. %s</p></aside>\n",
				num, num, escapeXML(id), noteBody)
		}
	}

	for id := range p.doc.Notes {
		if p.noteNum[id] == 0 {
			p.warn("unused footnote skipped: [^%s]", id)
		}
	}

	return result
}

func (p *Packer) writeBlock(ch *chapter, block markdown.Block, inList *bool) {
	switch block.Kind {
	case markdown.KindHeading:
		if block.Level <= 2 && ch.title == "" {
			ch.title = markdown.PlainText(block.Runs)
			ch.level = block.Level
		}
		fmt.Fprintf(&ch.body, "<h%d>%s</h%d>\n", block.Level, p.inlineXHTML(block.Runs, ch), block.Level)

	case markdown.KindParagraph:
		fmt.Fprintf(&ch.body, "<p>%s</p>\n", p.inlineXHTML(block.Runs, ch))

	case markdown.KindListItem:
		if !*inList {
			ch.body.WriteString("<ul>\n")
			*inList = true
		}
		fmt.Fprintf(&ch.body, "<li>%s</li>\n", p.inlineXHTML(block.Runs, ch))

	case markdown.KindBreak:
		ch.body.WriteString("<p class=\"break\">* * *</p>\n")

	case markdown.KindImage:
		fmt.Fprintf(&ch.body, "<p class=\"img\">%s</p>\n", p.imgTag(block.Src))

	case markdown.KindTable:
		ch.body.WriteString("<table>\n")
		for rowIdx, row := range block.Rows {
			ch.body.WriteString("<tr>")
			cellTag := "td"
			if block.Header && rowIdx == 0 {
				cellTag = "th"
			}
			for _, cellRuns := range row {
				ch.body.WriteString("<" + cellTag + ">")
				ch.body.WriteString(p.inlineXHTML(cellRuns, ch))
				ch.body.WriteString("</" + cellTag + ">")
			}
			ch.body.WriteString("</tr>\n")
		}
		ch.body.WriteString("</table>\n")
	}
}

func wrapXHTMLPage(lang, title, body string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%[1]s" lang="%[1]s">
<head><title>%[2]s</title><link rel="stylesheet" type="text/css" href="../styles/style.css"/></head>
<body>
%[3]s</body>
</html>
`, escapeXML(lang), escapeXML(title), body)
}
