// toc.go: EPUB 3 HTML nav, EPUB 2 NCX, and OPF package manifest/spine generation.
package pack

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type tocEntry struct {
	title, href string
	level       int // 1: part; subsequent level-2 entries nest beneath it
}

// buildTOCEntries creates the flat TOC list starting with the book title followed by titled chapters.
func buildTOCEntries(title, firstPageHref string, chapters []*chapter) []tocEntry {
	entries := []tocEntry{{title: title, href: firstPageHref}}
	for _, ch := range chapters {
		if ch.title != "" {
			entries = append(entries, tocEntry{title: ch.title, href: ch.file, level: ch.level})
		}
	}
	return entries
}

// buildTOCTree formats flat TOC entries into nested HTML <ol> or NCX <navPoint> markup.
func buildTOCTree(entries []tocEntry, renderItem func(tocEntry) (open, close string), listTags [2]string) string {
	var builder strings.Builder
	pendingClose := ""
	inNestedList := false

	closePart := func() {
		if inNestedList {
			builder.WriteString(listTags[1])
			inNestedList = false
		}
		builder.WriteString(pendingClose)
		pendingClose = ""
	}

	for _, entry := range entries {
		open, closeTag := renderItem(entry)
		switch {
		case entry.level == 1:
			closePart()
			builder.WriteString(open)
			pendingClose = closeTag

		case pendingClose != "" && entry.level > 1:
			if !inNestedList {
				builder.WriteString(listTags[0])
				inNestedList = true
			}
			builder.WriteString(open)
			builder.WriteString(closeTag)

		default:
			closePart()
			builder.WriteString(open)
			builder.WriteString(closeTag)
		}
	}

	closePart()
	return builder.String()
}

// renderNavXHTML generates the EPUB 3 <nav epub:type="toc"> markup.
func renderNavXHTML(tocHeading string, entries []tocEntry) string {
	items := buildTOCTree(entries, func(e tocEntry) (string, string) {
		return fmt.Sprintf("<li><a href=\"%s\">%s</a>", e.href, escapeXML(e.title)), "</li>\n"
	}, [2]string{"\n<ol>\n", "</ol>\n"})

	return "<nav epub:type=\"toc\" id=\"toc\">\n<h2>" + tocHeading + "</h2>\n<ol>\n" + items + "</ol>\n</nav>\n"
}

// renderNCX generates the EPUB 2 toc.ncx XML for legacy reader compatibility.
func renderNCX(bookID, title string, entries []tocEntry) string {
	navID := 0
	playOrder := 0
	playOrderByHref := map[string]int{}

	navPoints := buildTOCTree(entries, func(e tocEntry) (string, string) {
		navID++
		// Entries targeting the same file must share the same playOrder.
		if playOrderByHref[e.href] == 0 {
			playOrder++
			playOrderByHref[e.href] = playOrder
		}
		openTag := fmt.Sprintf("<navPoint id=\"n%d\" playOrder=\"%d\"><navLabel><text>%s</text></navLabel><content src=\"text/%s\"/>\n",
			navID, playOrderByHref[e.href], escapeXML(e.title), e.href)
		return openTag, "</navPoint>\n"
	}, [2]string{"", ""})

	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="%s"/></head><docTitle><text>%s</text></docTitle>
<navMap>
%s</navMap></ncx>`, escapeXML(bookID), escapeXML(title), navPoints)
}

// modifiedTimestamp returns an ISO-8601 UTC timestamp, honoring SOURCE_DATE_EPOCH for reproducible builds.
func modifiedTimestamp() string {
	t := time.Now()
	if epochStr := os.Getenv("SOURCE_DATE_EPOCH"); epochStr != "" {
		if sec, err := strconv.ParseInt(epochStr, 10, 64); err == nil {
			t = time.Unix(sec, 0)
		}
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// opfBuilder accumulates OPF manifest items and spine references while writing XHTML files.
type opfBuilder struct {
	writer   *epubWriter
	lang     string
	manifest strings.Builder
	spine    strings.Builder
}

func (b *opfBuilder) addManifestItem(id, href, mediaType, props string) {
	propsAttr := ""
	if props != "" {
		propsAttr = ` properties="` + props + `"`
	}
	fmt.Fprintf(&b.manifest, "<item id=\"%s\" href=\"%s\" media-type=\"%s\"%s/>\n",
		id, escapeXML(href), mediaType, propsAttr)
}

func (b *opfBuilder) addXHTMLToSpine(id, filename, body, pageTitle, props string) {
	b.writer.writeText("OEBPS/text/"+filename, wrapXHTMLPage(b.lang, pageTitle, body))
	b.addManifestItem(id, "text/"+filename, "application/xhtml+xml", props)
	fmt.Fprintf(&b.spine, "<itemref idref=\"%s\"/>\n", id)
}

func (b *opfBuilder) renderOPF(bookID, title string, meta map[string]string, coverImgID string) string {
	var extraMeta strings.Builder
	for _, field := range [][2]string{{"author", "dc:creator"}, {"publisher", "dc:publisher"}} {
		if val := meta[field[0]]; val != "" {
			fmt.Fprintf(&extraMeta, "<%s>%s</%s>\n", field[1], escapeXML(val), field[1])
		}
	}
	for _, calibreKey := range []string{"series", "series_index"} {
		if val := meta[calibreKey]; val != "" {
			fmt.Fprintf(&extraMeta, "<meta name=\"calibre:%s\" content=\"%s\"/>\n", calibreKey, escapeXML(val))
		}
	}
	if coverImgID != "" {
		fmt.Fprintf(&extraMeta, "<meta name=\"cover\" content=\"%s\"/>\n", coverImgID)
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="uid">%s</dc:identifier>
<dc:title>%s</dc:title>
<dc:language>%s</dc:language>
<meta property="dcterms:modified">%s</meta>
%s</metadata>
<manifest>
%s</manifest>
<spine toc="ncx">
%s</spine>
</package>
`, escapeXML(bookID), escapeXML(title), escapeXML(b.lang), modifiedTimestamp(),
		extraMeta.String(), b.manifest.String(), b.spine.String())
}
