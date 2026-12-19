// metadata.go: Extracts Dublin Core, EPUB 3, and Calibre metadata from OPF <metadata>.
package epub

import (
	"io"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

type dcElement struct {
	ID     string `xml:"id,attr"`
	Role   string `xml:"role,attr"`
	Event  string `xml:"event,attr"`
	Scheme string `xml:"scheme,attr"`
	Value  string `xml:",chardata"`
}

type opfMetaTag struct {
	ID       string `xml:"id,attr"`
	Name     string `xml:"name,attr"`
	Content  string `xml:"content,attr"`
	Property string `xml:"property,attr"`
	Refines  string `xml:"refines,attr"`
	Value    string `xml:",chardata"`
}

type opfMetadata struct {
	Title       []dcElement  `xml:"title"`
	Creator     []dcElement  `xml:"creator"`
	Contributor []dcElement  `xml:"contributor"`
	Language    []dcElement  `xml:"language"`
	Publisher   []dcElement  `xml:"publisher"`
	Date        []dcElement  `xml:"date"`
	ID          []dcElement  `xml:"identifier"`
	Subject     []dcElement  `xml:"subject"`
	Description []dcElement  `xml:"description"`
	Rights      []dcElement  `xml:"rights"`
	Source      []dcElement  `xml:"source"`
	Type        []dcElement  `xml:"type"`
	Format      []dcElement  `xml:"format"`
	Relation    []dcElement  `xml:"relation"`
	Coverage    []dcElement  `xml:"coverage"`
	Metas       []opfMetaTag `xml:"meta"`
}

// ignoredMetaNames lists build/layout/internal OPF <meta> keys that should not be carried
// into a rebuilt reflowable EPUB 3.
var ignoredMetaNames = map[string]bool{
	"cover":                   true,
	"dcterms:modified":        true,
	"calibre:series":          true,
	"calibre:series_index":    true,
	"calibre:timestamp":       true,
	"calibre:author_link_map": true,
	"belongs-to-collection":   true,
	"collection-type":         true,
	"group-position":          true,
	"fixed-layout":            true,
	"orientation-lock":        true,
	"original-resolution":     true,
	"regionmagnification":     true,
	"zero-gutter":             true,
	"zero-margin":             true,
	"book-type":               true,
	"primary-writing-mode":    true,
	"sigil version":           true,
	"generator":               true,
}

func isIgnoredMetaKey(key string) bool {
	lower := strings.ToLower(key)
	if ignoredMetaNames[lower] {
		return true
	}
	return strings.HasPrefix(lower, "rendition:") || strings.HasPrefix(lower, "ibooks:")
}

// extractMetadata populates b.Meta from the OPF <metadata> block and returns the EPUB 2 cover item ID if present.
func (b *Book) extractMetadata(meta opfMetadata, uniqueIDAttr string) (coverItemID string) {
	// Index EPUB 3 refines relationships: targetID -> property -> value.
	refines := map[string]map[string]string{}
	for _, m := range meta.Metas {
		if m.Refines == "" || m.Property == "" {
			continue
		}
		targetID := strings.TrimPrefix(strings.TrimSpace(m.Refines), "#")
		val := strings.TrimSpace(m.Value)
		if targetID == "" || val == "" {
			continue
		}
		if refines[targetID] == nil {
			refines[targetID] = map[string]string{}
		}
		refines[targetID][m.Property] = val
	}

	addUnique := func(key, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		if !slices.Contains(b.Meta[key], val) {
			b.Meta[key] = append(b.Meta[key], val)
		}
	}

	// Titles: distinguish EPUB 3 main title and subtitle when title-type refines are present.
	var mainTitle string
	for _, t := range meta.Title {
		val := strings.TrimSpace(t.Value)
		if val == "" {
			continue
		}
		switch refines[t.ID]["title-type"] {
		case "subtitle":
			addUnique("subtitle", val)
		case "main":
			if mainTitle == "" {
				mainTitle = val
			}
		default:
			if mainTitle == "" {
				mainTitle = val
			}
		}
	}
	addUnique("title", mainTitle)

	// Multi-valued Dublin Core elements.
	for _, pair := range []struct {
		key   string
		elems []dcElement
	}{
		{"author", meta.Creator},
		{"contributor", meta.Contributor},
		{"language", meta.Language},
		{"publisher", meta.Publisher},
		{"tags", meta.Subject},
		{"rights", meta.Rights},
		{"source", meta.Source},
		{"type", meta.Type},
		{"format", meta.Format},
		{"relation", meta.Relation},
		{"coverage", meta.Coverage},
	} {
		for _, e := range pair.elems {
			addUnique(pair.key, e.Value)
		}
	}

	// Date: prefer publication date (or unqualified date) over modification/creation dates.
	var pubDate, fallbackDate string
	for _, d := range meta.Date {
		val := strings.TrimSpace(d.Value)
		if val == "" {
			continue
		}
		if fallbackDate == "" {
			fallbackDate = val
		}
		event := strings.ToLower(strings.TrimSpace(d.Event))
		if pubDate == "" && (event == "" || event == "publication") {
			pubDate = val
		}
	}
	if pubDate != "" {
		addUnique("date", pubDate)
	} else {
		addUnique("date", fallbackDate)
	}

	// Identifiers: pick the package's unique-identifier as primary, preserve all others in "identifiers".
	var primaryID string
	if uniqueIDAttr != "" {
		for _, id := range meta.ID {
			if id.ID == uniqueIDAttr {
				primaryID = strings.TrimSpace(id.Value)
				break
			}
		}
	}
	for _, id := range meta.ID {
		val := strings.TrimSpace(id.Value)
		if val == "" {
			continue
		}
		if primaryID == "" {
			primaryID = val
			continue
		}
		if val != primaryID {
			addUnique("identifiers", val)
		}
	}
	addUnique("identifier", primaryID)

	// Description: clean embedded HTML markup if present, preserving paragraph breaks.
	var descParts []string
	for _, d := range meta.Description {
		if cleaned := cleanDescription(d.Value); cleaned != "" {
			descParts = append(descParts, cleaned)
		}
	}
	if len(descParts) > 0 {
		addUnique("description", strings.Join(descParts, "\n\n"))
	}

	// Process EPUB 2 <meta name="..." content="..."/> and EPUB 3 <meta property="...">value</meta>.
	var epub3Series, epub3SeriesIdx string
	for _, m := range meta.Metas {
		// Refines tags are tied to old XML element IDs and have already been resolved above.
		if m.Refines != "" {
			continue
		}

		// EPUB 2 style: name + content.
		if m.Name != "" {
			val := strings.TrimSpace(m.Content)
			switch m.Name {
			case "cover":
				coverItemID = val
			case "calibre:series":
				addUnique("series", val)
			case "calibre:series_index":
				addUnique("series_index", val)
			default:
				if !isIgnoredMetaKey(m.Name) {
					addUnique(m.Name, val)
				}
			}
			continue
		}

		// EPUB 3 style: property + text content.
		if m.Property != "" {
			val := strings.TrimSpace(m.Value)
			if m.Property == "belongs-to-collection" && val != "" {
				colType := strings.ToLower(refines[m.ID]["collection-type"])
				if epub3Series == "" && (colType == "" || colType == "series") {
					epub3Series = val
					epub3SeriesIdx = refines[m.ID]["group-position"]
				}
				continue
			}
			if !isIgnoredMetaKey(m.Property) {
				addUnique(m.Property, val)
			}
		}
	}

	if len(b.Meta["series"]) == 0 && epub3Series != "" {
		addUnique("series", epub3Series)
	}
	if len(b.Meta["series_index"]) == 0 && epub3SeriesIdx != "" {
		addUnique("series_index", epub3SeriesIdx)
	}

	return coverItemID
}

// cleanDescription converts HTML-formatted <dc:description> text into clean plain-text paragraphs.
// Plain text without HTML tags is preserved with normalized newlines.
func cleanDescription(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "<") {
		return normalizeBlankLines(raw)
	}

	tokenizer := html.NewTokenizer(strings.NewReader(raw))
	var out strings.Builder
	sawTag := false

	for {
		tokType := tokenizer.Next()
		if tokType == html.ErrorToken {
			if tokenizer.Err() == io.EOF {
				break
			}
			return normalizeBlankLines(raw)
		}

		switch tokType {
		case html.TextToken:
			out.WriteString(string(tokenizer.Text()))
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			sawTag = true
			nameBytes, _ := tokenizer.TagName()
			tag := strings.ToLower(string(nameBytes))
			switch tag {
			case "br":
				out.WriteByte('\n')
			case "p", "div", "li", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6":
				out.WriteString("\n\n")
			}
		}
	}

	if !sawTag {
		return normalizeBlankLines(raw)
	}
	return normalizeBlankLines(out.String())
}

// normalizeBlankLines trims per-line whitespace and collapses runs of 2+ blank lines into a single blank line.
func normalizeBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	blankRun := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(out) > 0 && blankRun == 0 {
				out = append(out, "")
			}
			blankRun++
			continue
		}
		blankRun = 0
		out = append(out, trimmed)
	}

	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
