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
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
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

func (p *Packer) imgTag(src, alt string) string {
	return fmt.Sprintf(`<img src="../%s" alt="%s"/>`, escapeXML(p.registerImage(src)), escapeXML(alt))
}

func (p *Packer) noteIndex(id string) int {
	if p.noteNum[id] == 0 {
		p.noteNum[id] = len(p.noteNum) + 1
	}
	return p.noteNum[id]
}

// inlineXHTML renders Runs into XHTML inline markup and tracks footnotes referenced by chapter ch.
func (p *Packer) inlineXHTML(runs []markdown.Run, ch *chapter) string {
	var b strings.Builder
	for _, r := range runs {
		switch {
		case r.Img != "":
			b.WriteString(p.imgTag(r.Img, r.Alt))

		case r.Note != "":
			if _, ok := p.doc.Notes[r.Note]; !ok {
				p.warn("undefined footnote: [^%s]", r.Note)
				continue
			}
			num := p.noteIndex(r.Note)
			if !slices.Contains(ch.notes, r.Note) {
				ch.notes = append(ch.notes, r.Note)
			}
			refIDAttr := ""
			if key := ch.file + "/" + r.Note; !p.refSeen[key] {
				p.refSeen[key] = true
				refIDAttr = fmt.Sprintf(` id="ref%d"`, num)
			}
			fmt.Fprintf(&b, `<sup><a epub:type="noteref"%s href="#fn%d">%s</a></sup>`, refIDAttr, num, escapeXML(r.Note))

		case r.Text == "\n":
			b.WriteString("<br/>")

		case r.Code:
			b.WriteString("<code>")
			xml.EscapeText(&b, []byte(r.Text))
			b.WriteString("</code>")

		default:
			tags := [...]struct {
				on  bool
				tag string
			}{
				{r.Sup, "sup"},
				{r.Sub, "sub"},
				{r.U, "u"},
				{r.B, "strong"},
				{r.I, "em"},
			}
			for _, t := range tags {
				if t.on {
					b.WriteString("<" + t.tag + ">")
				}
			}
			xml.EscapeText(&b, []byte(r.Text))
			for i := len(tags) - 1; i >= 0; i-- {
				if tags[i].on {
					b.WriteString("</" + tags[i].tag + ">")
				}
			}
		}
	}
	return b.String()
}

// Chapters splits document blocks into separate XHTML chapter files at #, ##, and --- boundaries.
func (p *Packer) Chapters() []*chapter {
	var result []*chapter
	var cur *chapter
	currentWrap := ""
	listTag := "" // "", "ul", or "ol"

	closeList := func() {
		if listTag != "" {
			cur.body.WriteString("</" + listTag + ">\n")
			listTag = ""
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

		wantList := ""
		if block.Kind == markdown.KindListItem {
			if block.Ordered {
				wantList = "ol"
			} else {
				wantList = "ul"
			}
		}
		if wantList != listTag || block.Wrap != currentWrap {
			closeList()
		}
		if block.Wrap != currentWrap {
			closeContainers()
			currentWrap = block.Wrap
			if currentWrap != "" {
				fmt.Fprintf(&cur.body, "<div class=\"%s\">\n", currentWrap)
			}
		}

		p.writeBlock(cur, block, wantList, &listTag)
	}

	if cur != nil {
		closeContainers()
		if cur.body.Len() == 0 {
			result = result[:len(result)-1]
		}
	}

	for _, ch := range result {
		for i := 0; i < len(ch.notes); i++ {
			id := ch.notes[i]
			num := p.noteIndex(id)
			fmt.Fprintf(&ch.body,
				"<aside epub:type=\"footnote\" class=\"footnote\" id=\"fn%d\"><p><a href=\"#ref%d\">%s</a>. %s</p></aside>\n",
				num, num, escapeXML(id), p.inlineXHTML(p.doc.Notes[id], ch))
		}
	}
	for id := range p.doc.Notes {
		if p.noteNum[id] == 0 {
			p.warn("unused footnote skipped: [^%s]", id)
		}
	}
	return result
}

func (p *Packer) writeBlock(ch *chapter, block markdown.Block, wantList string, listTag *string) {
	switch block.Kind {
	case markdown.KindHeading:
		if block.Level <= 2 && ch.title == "" {
			ch.title, ch.level = markdown.PlainText(block.Runs), block.Level
		}
		fmt.Fprintf(&ch.body, "<h%d>%s</h%d>\n", block.Level, p.inlineXHTML(block.Runs, ch), block.Level)

	case markdown.KindParagraph:
		fmt.Fprintf(&ch.body, "<p>%s</p>\n", p.inlineXHTML(block.Runs, ch))

	case markdown.KindListItem:
		if *listTag == "" {
			ch.body.WriteString("<" + wantList + ">\n")
			*listTag = wantList
		}
		fmt.Fprintf(&ch.body, "<li>%s</li>\n", p.inlineXHTML(block.Runs, ch))

	case markdown.KindCode:
		code := ""
		if len(block.Runs) > 0 {
			code = block.Runs[0].Text
		}
		fmt.Fprintf(&ch.body, "<pre><code>%s</code></pre>\n", strings.ReplaceAll(escapeXML(code), "&#xA;", "\n"))

	case markdown.KindBreak:
		ch.body.WriteString("<p class=\"break\">* * *</p>\n")

	case markdown.KindImage:
		fmt.Fprintf(&ch.body, "<p class=\"img\">%s</p>\n", p.imgTag(block.Src, block.Alt))

	case markdown.KindTable:
		ch.body.WriteString("<table>\n")
		for rowIdx, row := range block.Rows {
			ch.body.WriteString("<tr>")
			tag := "td"
			if block.Header && rowIdx == 0 {
				tag = "th"
			}
			for _, cell := range row {
				ch.body.WriteString("<" + tag + ">" + p.inlineXHTML(cell, ch) + "</" + tag + ">")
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
