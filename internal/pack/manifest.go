// manifest.go: Generates OPF package metadata/manifest/spine and EPUB 3 / NCX navigation documents.
package pack

import (
	"epubmd/internal/markdown"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Localized Navigation Labels
// ============================================================================

type tocEntry struct {
	title, href string
	level       int // 1: part; subsequent level-2 entries nest beneath it
}

type langLabels struct {
	toc, cover, start string
}

var navLabelsByLang = map[string]langLabels{
	"en": {"Contents", "Cover", "Start"},
	"tr": {"İçindekiler", "Kapak", "Başlangıç"},
	"de": {"Inhalt", "Umschlag", "Beginn"},
	"fr": {"Sommaire", "Couverture", "Début"},
	"es": {"Índice", "Portada", "Inicio"},
	"it": {"Indice", "Copertina", "Inizio"},
	"pt": {"Sumário", "Capa", "Início"},
	"nl": {"Inhoud", "Omslag", "Begin"},
	"pl": {"Spis treści", "Okładka", "Początek"},
	"ru": {"Содержание", "Обложка", "Начало"},
	"ar": {"الفهرس", "الغلاف", "البداية"},
	"he": {"תוכן עניינים", "כריכה", "התחלה"},
	"fa": {"فهرست مطالب", "جلد", "شروع"},
	"ur": {"فہرست", "سرورق", "آغاز"},
}

// labelsForLang returns localized TOC/landmark labels for the primary language subtag (default: English).
func labelsForLang(lang string) langLabels {
	primary, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(lang)), "-")
	if labels, ok := navLabelsByLang[primary]; ok {
		return labels
	}
	return navLabelsByLang["en"]
}

// ============================================================================
// EPUB 3 Nav & NCX Generation
// ============================================================================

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

// renderNavXHTML generates the EPUB 3 <nav epub:type="toc"> and <nav epub:type="landmarks"> markup.
func renderNavXHTML(labels langLabels, entries []tocEntry, hasCover bool, firstChapterHref string) string {
	items := buildTOCTree(entries, func(e tocEntry) (string, string) {
		return fmt.Sprintf("<li><a href=\"%s\">%s</a>", e.href, escapeXML(e.title)), "</li>\n"
	}, [2]string{"\n<ol>\n", "</ol>\n"})

	var landmarks strings.Builder
	landmarks.WriteString("<nav epub:type=\"landmarks\" id=\"landmarks\" hidden=\"\">\n<ol>\n")
	if hasCover {
		fmt.Fprintf(&landmarks, "<li><a epub:type=\"cover\" href=\"cover.xhtml\">%s</a></li>\n", escapeXML(labels.cover))
	}
	fmt.Fprintf(&landmarks, "<li><a epub:type=\"toc\" href=\"toc.xhtml\">%s</a></li>\n", escapeXML(labels.toc))
	fmt.Fprintf(&landmarks, "<li><a epub:type=\"bodymatter\" href=\"%s\">%s</a></li>\n", escapeXML(firstChapterHref), escapeXML(labels.start))
	landmarks.WriteString("</ol>\n</nav>\n")

	return "<nav epub:type=\"toc\" role=\"doc-toc\" id=\"toc\">\n<h2>" + escapeXML(labels.toc) + "</h2>\n<ol>\n" + items + "</ol>\n</nav>\n" + landmarks.String()
}

// tocDepth returns 2 when any level-2 entry is nested beneath a level-1 part, otherwise 1.
func tocDepth(entries []tocEntry) int {
	inPart := false
	for _, entry := range entries {
		switch {
		case entry.level == 1:
			inPart = true
		case inPart && entry.level > 1:
			return 2
		default:
			inPart = false
		}
	}
	return 1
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
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1"><head><meta name="dtb:uid" content="%s"/><meta name="dtb:depth" content="%d"/><meta name="dtb:totalPageCount" content="0"/><meta name="dtb:maxPageNumber" content="0"/></head><docTitle><text>%s</text></docTitle>
<navMap>
%s</navMap></ncx>`, escapeXML(bookID), tocDepth(entries), escapeXML(title), navPoints)
}

// ============================================================================
// OPF Package Builder
// ============================================================================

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
	dir      string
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
	b.writer.writeText("OEBPS/text/"+filename, wrapXHTMLPage(b.lang, b.dir, pageTitle, body))
	b.addManifestItem(id, "text/"+filename, "application/xhtml+xml", props)
	fmt.Fprintf(&b.spine, "<itemref idref=\"%s\"/>\n", id)
}

// standardMetaKeys lists frontmatter keys emitted explicitly as Dublin Core / EPUB 3 elements.
var standardMetaKeys = map[string]bool{
	"title": true, "subtitle": true, "author": true, "contributor": true,
	"language": true, "direction": true, "series": true, "series_index": true,
	"publisher": true, "date": true, "identifier": true, "identifiers": true,
	"tags": true, "subject": true, "description": true, "rights": true,
	"source": true, "type": true, "format": true, "relation": true,
	"coverage": true, "cover": true, "dcterms:modified": true,
}

// isEPUB3PropertyKey reports whether key uses a known EPUB 3 <meta property="..."> vocabulary prefix.
func isEPUB3PropertyKey(key string) bool {
	if strings.ContainsAny(key, " \t\r\n") {
		return false
	}
	for _, prefix := range []string{"dcterms:", "schema:", "a11y:", "marc:", "media:", "onix:"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func (b *opfBuilder) renderOPF(bookID, title string, meta markdown.Meta, coverImgID string) string {
	var extraMeta strings.Builder

	if subtitle := meta.Get("subtitle"); subtitle != "" {
		fmt.Fprintf(&extraMeta, "<dc:title id=\"subtitle\">%s</dc:title>\n", escapeXML(subtitle))
		extraMeta.WriteString("<meta refines=\"#subtitle\" property=\"title-type\">subtitle</meta>\n")
	}

	// Emit any additional languages beyond the primary <dc:language>.
	if langs := meta.Values("language"); len(langs) > 1 {
		for _, extraLang := range langs[1:] {
			fmt.Fprintf(&extraMeta, "<dc:language>%s</dc:language>\n", escapeXML(extraLang))
		}
	}

	for _, d := range meta.Values("date") {
		if d != "" {
			fmt.Fprintf(&extraMeta, "<dc:date>%s</dc:date>\n", escapeXML(d))
			break
		}
	}

	// Standard Dublin Core fields (multi-value aware).
	for _, field := range [][2]string{
		{"author", "dc:creator"},
		{"contributor", "dc:contributor"},
		{"publisher", "dc:publisher"},
		{"tags", "dc:subject"},
		{"subject", "dc:subject"},
		{"description", "dc:description"},
		{"rights", "dc:rights"},
		{"source", "dc:source"},
		{"type", "dc:type"},
		{"format", "dc:format"},
		{"relation", "dc:relation"},
		{"coverage", "dc:coverage"},
	} {
		for _, val := range meta.Values(field[0]) {
			if val != "" {
				fmt.Fprintf(&extraMeta, "<%s>%s</%s>\n", field[1], escapeXML(val), field[1])
			}
		}
	}

	for _, extraID := range meta.Values("identifiers") {
		if extraID != "" && extraID != bookID {
			fmt.Fprintf(&extraMeta, "<dc:identifier>%s</dc:identifier>\n", escapeXML(extraID))
		}
	}

	// Series metadata: emit both EPUB 3 belongs-to-collection and Calibre compatibility tags.
	series := meta.Get("series")
	seriesIndex := meta.Get("series_index")
	if series != "" {
		fmt.Fprintf(&extraMeta, "<meta property=\"belongs-to-collection\" id=\"collection\">%s</meta>\n", escapeXML(series))
		extraMeta.WriteString("<meta refines=\"#collection\" property=\"collection-type\">series</meta>\n")
		if seriesIndex != "" {
			fmt.Fprintf(&extraMeta, "<meta refines=\"#collection\" property=\"group-position\">%s</meta>\n", escapeXML(seriesIndex))
		}
		fmt.Fprintf(&extraMeta, "<meta name=\"calibre:series\" content=\"%s\"/>\n", escapeXML(series))
	}
	if seriesIndex != "" {
		fmt.Fprintf(&extraMeta, "<meta name=\"calibre:series_index\" content=\"%s\"/>\n", escapeXML(seriesIndex))
	}

	if coverImgID != "" {
		fmt.Fprintf(&extraMeta, "<meta name=\"cover\" content=\"%s\"/>\n", coverImgID)
	}

	// Emit remaining custom/extra metadata keys in sorted order for reproducible output.
	var customKeys []string
	for key := range meta {
		if !standardMetaKeys[key] && len(meta[key]) > 0 {
			customKeys = append(customKeys, key)
		}
	}
	sort.Strings(customKeys)
	for _, key := range customKeys {
		for _, val := range meta[key] {
			if val == "" {
				continue
			}
			if isEPUB3PropertyKey(key) {
				fmt.Fprintf(&extraMeta, "<meta property=\"%s\">%s</meta>\n", escapeXML(key), escapeXML(val))
			} else {
				fmt.Fprintf(&extraMeta, "<meta name=\"%s\" content=\"%s\"/>\n", escapeXML(key), escapeXML(val))
			}
		}
	}

	spineAttrs := `toc="ncx"`
	if b.dir != "" {
		spineAttrs += ` page-progression-direction="` + b.dir + `"`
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
<spine %s>
%s</spine>
</package>
`, escapeXML(bookID), escapeXML(title), escapeXML(b.lang), modifiedTimestamp(),
		extraMeta.String(), b.manifest.String(), spineAttrs, b.spine.String())
}
