// render.go: Converts parsed Markdown blocks and runs into XHTML chapters and inline markup.
package pack

import (
	"encoding/xml"
	"epumb/internal/epub"
	"epumb/internal/markdown"
	"fmt"
	"path"
	"slices"
	"strings"
)

// ============================================================================
// Packer State & Inline XHTML
// ============================================================================

// escapeXML escapes text for safe inclusion inside XHTML/XML elements and attributes.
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

// packer converts a parsed Markdown document into XHTML chapters while tracking
// referenced images, footnotes, and warnings.
type packer struct {
	doc       markdown.Doc
	images    []string          // source image paths in first-seen order
	names     map[string]string // source path -> EPUB path (images/name)
	usedNames map[string]bool
	noteNum   map[string]int // stable numeric IDs for XML footnote anchors
	refSeen   map[string]bool
}

func newPacker(doc markdown.Doc) *packer {
	return &packer{
		doc:       doc,
		names:     map[string]string{},
		usedNames: map[string]bool{},
		noteNum:   map[string]int{},
		refSeen:   map[string]bool{},
	}
}

func (p *packer) warn(format string, args ...any) {
	p.doc.Warn = append(p.doc.Warn, fmt.Sprintf(format, args...))
}

func (p *packer) registerImage(src string) string {
	src = path.Clean(strings.ReplaceAll(src, "\\", "/"))
	if existing, ok := p.names[src]; ok {
		return existing
	}
	ext := path.Ext(src)
	outExt := strings.ToLower(ext)
	if epub.IsTIFFExt(outExt) {
		outExt = ".png"
	}
	stem := strings.TrimSuffix(path.Base(src), ext)
	outName := "images/" + epub.UniqueName(p.usedNames, stem, outExt)
	p.names[src] = outName
	p.images = append(p.images, src)
	return outName
}

func (p *packer) imgTag(src, alt string) string {
	return fmt.Sprintf(`<img src="../%s" alt="%s"/>`, escapeXML(p.registerImage(src)), escapeXML(alt))
}

func (p *packer) noteIndex(id string) int {
	if p.noteNum[id] == 0 {
		p.noteNum[id] = len(p.noteNum) + 1
	}
	return p.noteNum[id]
}

// inlineXHTML renders Runs into XHTML inline markup and tracks footnotes referenced by chapter ch.
func (p *packer) inlineXHTML(runs []markdown.Run, ch *chapter) string {
	var b strings.Builder
	for _, r := range runs {
		switch r.Kind {
		case markdown.RunImage:
			b.WriteString(p.imgTag(r.Src, r.Alt))

		case markdown.RunNote:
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
			fmt.Fprintf(&b, `<sup><a epub:type="noteref" role="doc-noteref"%s href="#fn%d">%s</a></sup>`, refIDAttr, num, escapeXML(r.Note))

		case markdown.RunBreak:
			b.WriteString("<br/>")

		case markdown.RunCode:
			b.WriteString("<code>")
			xml.EscapeText(&b, []byte(r.Text))
			b.WriteString("</code>")

		case markdown.RunLink:
			tags := [...]struct {
				on  bool
				tag string
			}{
				{r.Style.Has(markdown.StyleSup), "sup"},
				{r.Style.Has(markdown.StyleSub), "sub"},
				{r.Style.Has(markdown.StyleUnderline), "u"},
				{r.Style.Has(markdown.StyleStrike), "s"},
				{r.Style.Has(markdown.StyleBold), "strong"},
				{r.Style.Has(markdown.StyleItalic), "em"},
			}
			for _, t := range tags {
				if t.on {
					b.WriteString("<")
					b.WriteString(t.tag)
					b.WriteString(">")
				}
			}
			fmt.Fprintf(&b, `<a href="%s">%s</a>`, escapeXML(r.URL), escapeXML(r.Text))
			for i := len(tags) - 1; i >= 0; i-- {
				if tags[i].on {
					b.WriteString("</")
					b.WriteString(tags[i].tag)
					b.WriteString(">")
				}
			}

		default:
			tags := [...]struct {
				on  bool
				tag string
			}{
				{r.Style.Has(markdown.StyleSup), "sup"},
				{r.Style.Has(markdown.StyleSub), "sub"},
				{r.Style.Has(markdown.StyleUnderline), "u"},
				{r.Style.Has(markdown.StyleStrike), "s"},
				{r.Style.Has(markdown.StyleBold), "strong"},
				{r.Style.Has(markdown.StyleItalic), "em"},
			}
			for _, t := range tags {
				if t.on {
					b.WriteString("<")
					b.WriteString(t.tag)
					b.WriteString(">")
				}
			}
			xml.EscapeText(&b, []byte(r.Text))
			for i := len(tags) - 1; i >= 0; i-- {
				if tags[i].on {
					b.WriteString("</")
					b.WriteString(tags[i].tag)
					b.WriteString(">")
				}
			}
		}
	}
	return b.String()
}

// ============================================================================
// Chapter Splitting & Block Rendering
// ============================================================================

// chapters splits document blocks into separate XHTML chapter files at #, ##, and --- boundaries.
func (p *packer) chapters() []*chapter {
	var result []*chapter
	var cur *chapter
	currentWrap := ""
	var listStack []string // active nested list tags ("ul" or "ol"); each level holds an open <li>

	closeListsTo := func(target int) {
		for len(listStack) > target {
			top := listStack[len(listStack)-1]
			listStack = listStack[:len(listStack)-1]
			cur.body.WriteString("</li>\n</")
			cur.body.WriteString(top)
			cur.body.WriteString(">\n")
		}
	}
	closeContainers := func() {
		closeListsTo(0)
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

		if block.Wrap != currentWrap {
			closeContainers()
			currentWrap = block.Wrap
			if currentWrap != "" {
				fmt.Fprintf(&cur.body, "<div class=\"%s\">\n", currentWrap)
			}
		}

		if block.Kind != markdown.KindListItem {
			closeListsTo(0)
			p.writeBlock(cur, block)
			continue
		}

		wantList := "ul"
		if block.Ordered {
			wantList = "ol"
		}
		depth := min(block.ListDepth, len(listStack))
		if depth < len(listStack) {
			closeListsTo(depth + 1)
			if listStack[depth] != wantList || (wantList == "ol" && block.ListStart > 1) {
				closeListsTo(depth)
			}
		}
		if depth == len(listStack) {
			if len(listStack) > 0 {
				cur.body.WriteByte('\n')
			}
			if wantList == "ol" && block.ListStart > 1 {
				fmt.Fprintf(&cur.body, "<ol start=\"%d\">\n", block.ListStart)
			} else {
				fmt.Fprintf(&cur.body, "<%s>\n", wantList)
			}
			listStack = append(listStack, wantList)
			fmt.Fprintf(&cur.body, "<li>%s", p.inlineXHTML(block.Runs, cur))
		} else {
			fmt.Fprintf(&cur.body, "</li>\n<li>%s", p.inlineXHTML(block.Runs, cur))
		}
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
				"<aside epub:type=\"footnote\" role=\"doc-footnote\" class=\"footnote\" id=\"fn%d\"><p><a href=\"#ref%d\">%s</a>. %s</p></aside>\n",
				num, num, escapeXML(id), p.inlineXHTML(p.doc.Notes[id], ch))
		}
	}
	var unused []string
	for id := range p.doc.Notes {
		if p.noteNum[id] == 0 {
			unused = append(unused, id)
		}
	}
	slices.Sort(unused)
	for _, id := range unused {
		p.warn("unused footnote skipped: [^%s]", id)
	}
	return result
}

// writeBlock serializes a single non-list Markdown block into XHTML inside chapter ch.
func (p *packer) writeBlock(ch *chapter, block markdown.Block) {
	switch block.Kind {
	case markdown.KindHeading:
		if block.Level <= 2 && ch.title == "" {
			ch.title, ch.level = markdown.PlainText(block.Runs), block.Level
		}
		if block.Level == 1 {
			fmt.Fprintf(&ch.body, "<h1 epub:type=\"part\">%s</h1>\n", p.inlineXHTML(block.Runs, ch))
		} else {
			fmt.Fprintf(&ch.body, "<h%d>%s</h%d>\n", block.Level, p.inlineXHTML(block.Runs, ch), block.Level)
		}

	case markdown.KindParagraph:
		fmt.Fprintf(&ch.body, "<p>%s</p>\n", p.inlineXHTML(block.Runs, ch))

	case markdown.KindCode:
		fmt.Fprintf(&ch.body, "<pre><code>%s</code></pre>\n", strings.ReplaceAll(escapeXML(block.Code), "&#xA;", "\n"))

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
				ch.body.WriteString("<")
				ch.body.WriteString(tag)
				ch.body.WriteString(">")
				ch.body.WriteString(p.inlineXHTML(cell, ch))
				ch.body.WriteString("</")
				ch.body.WriteString(tag)
				ch.body.WriteString(">")
			}
			ch.body.WriteString("</tr>\n")
		}
		ch.body.WriteString("</table>\n")
	}
}

// wrapXHTMLPage wraps body markup in a complete EPUB 3 XHTML document shell.
func wrapXHTMLPage(lang, dir, title, body string) string {
	dirAttr := ""
	if dir != "" {
		dirAttr = ` dir="` + dir + `"`
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%[1]s" lang="%[1]s"%[2]s>
<head><title>%[3]s</title><link rel="stylesheet" type="text/css" href="../styles/style.css"/></head>
<body>
%[4]s</body>
</html>
`, escapeXML(lang), dirAttr, escapeXML(title), body)
}
