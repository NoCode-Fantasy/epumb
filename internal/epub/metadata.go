// metadata.go: Extracts Dublin Core, EPUB 3, and Calibre metadata from OPF <metadata>.
package epub

import (
	"encoding/xml"
	"io"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// ============================================================================
// OPF Schema & Field Tables
// ============================================================================

type opfElem struct {
	XMLName xml.Name
	ID      string `xml:"id,attr"`
	Event   string `xml:"event,attr"`
	Name    string `xml:"name,attr"`
	Content string `xml:"content,attr"`
	Prop    string `xml:"property,attr"`
	Refines string `xml:"refines,attr"`
	Value   string `xml:",chardata"`
}

type opfMetadata struct {
	Elems []opfElem `xml:",any"`
}

var dcFieldMap = map[string]string{
	"creator": "author", "contributor": "contributor", "language": "language",
	"publisher": "publisher", "subject": "tags", "rights": "rights",
	"source": "source", "type": "type", "format": "format",
	"relation": "relation", "coverage": "coverage",
}

var ignoredMetaNames = map[string]bool{
	"cover": true, "dcterms:modified": true, "calibre:series": true, "calibre:series_index": true,
	"calibre:timestamp": true, "calibre:author_link_map": true, "belongs-to-collection": true,
	"collection-type": true, "group-position": true, "fixed-layout": true, "orientation-lock": true,
	"original-resolution": true, "regionmagnification": true, "zero-gutter": true, "zero-margin": true,
	"book-type": true, "primary-writing-mode": true, "sigil version": true, "generator": true,
}

// isIgnoredMetaKey reports whether a publisher meta key is layout noise or handled explicitly.
func isIgnoredMetaKey(key string) bool {
	k := strings.ToLower(key)
	return ignoredMetaNames[k] || strings.HasPrefix(k, "rendition:") || strings.HasPrefix(k, "ibooks:")
}

// isValidMetaKey ensures OPF meta keys cannot inject YAML delimiters or syntax into frontmatter.
func isValidMetaKey(key string) bool {
	if key == "" || key == "---" || strings.HasPrefix(key, "-") || strings.HasPrefix(key, "#") ||
		strings.HasPrefix(key, ":") || strings.HasSuffix(key, ":") {
		return false
	}
	for i := range len(key) {
		ch := key[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '.' || ch == '-' || ch == '_' || ch == ':' {
			continue
		}
		return false
	}
	return true
}

// ============================================================================
// Metadata Extraction
// ============================================================================

// extractMetadata populates b.Meta from the OPF <metadata> block and returns the EPUB 2 cover item ID if present.
func (b *Book) extractMetadata(meta opfMetadata, uniqueIDAttr string) (coverItemID string) {
	refines := map[string]map[string]string{}
	for _, e := range meta.Elems {
		if e.XMLName.Local == "meta" && e.Refines != "" && e.Prop != "" {
			id := strings.TrimPrefix(strings.TrimSpace(e.Refines), "#")
			if val := strings.TrimSpace(e.Value); id != "" && val != "" {
				if refines[id] == nil {
					refines[id] = map[string]string{}
				}
				refines[id][e.Prop] = val
			}
		}
	}

	addUnique := func(key, val string) {
		if val = strings.TrimSpace(val); val != "" && !slices.Contains(b.Meta[key], val) {
			b.Meta[key] = append(b.Meta[key], val)
		}
	}

	var mainTitle, pubDate, fallbackDate, primaryID, epub3Series, epub3SeriesIdx string
	var allIDs, descParts []string

	for _, e := range meta.Elems {
		tag := strings.TrimPrefix(strings.ToLower(e.XMLName.Local), "dc:")
		val := strings.TrimSpace(e.Value)

		switch tag {
		case "title":
			if val == "" {
				continue
			}
			if refines[e.ID]["title-type"] == "subtitle" {
				addUnique("subtitle", val)
			} else if mainTitle == "" {
				mainTitle = val
			}

		case "date":
			if val == "" {
				continue
			}
			if fallbackDate == "" {
				fallbackDate = val
			}
			ev := strings.ToLower(strings.TrimSpace(e.Event))
			if pubDate == "" && (ev == "" || ev == "publication") {
				pubDate = val
			}

		case "identifier":
			if val == "" {
				continue
			}
			if uniqueIDAttr != "" && e.ID == uniqueIDAttr && primaryID == "" {
				primaryID = val
			}
			allIDs = append(allIDs, val)

		case "description":
			if cleaned := cleanDescription(e.Value); cleaned != "" {
				descParts = append(descParts, cleaned)
			}

		case "meta":
			if e.Refines != "" {
				continue
			}
			if e.Name != "" {
				name := strings.TrimSpace(e.Name)
				c := strings.TrimSpace(e.Content)
				switch name {
				case "cover":
					coverItemID = c
				case "calibre:series":
					addUnique("series", c)
				case "calibre:series_index":
					addUnique("series_index", c)
				default:
					if isValidMetaKey(name) && !isIgnoredMetaKey(name) {
						addUnique(name, c)
					}
				}
			} else if e.Prop != "" {
				prop := strings.TrimSpace(e.Prop)
				if prop == "belongs-to-collection" && val != "" {
					ct := strings.ToLower(refines[e.ID]["collection-type"])
					if epub3Series == "" && (ct == "" || ct == "series") {
						epub3Series, epub3SeriesIdx = val, refines[e.ID]["group-position"]
					}
				} else if isValidMetaKey(prop) && !isIgnoredMetaKey(prop) {
					addUnique(prop, val)
				}
			}

		default:
			if mapped := dcFieldMap[tag]; mapped != "" {
				addUnique(mapped, val)
			}
		}
	}

	addUnique("title", mainTitle)
	if pubDate != "" {
		addUnique("date", pubDate)
	} else {
		addUnique("date", fallbackDate)
	}

	for _, id := range allIDs {
		if primaryID == "" {
			primaryID = id
		} else if id != primaryID {
			addUnique("identifiers", id)
		}
	}
	addUnique("identifier", primaryID)

	if len(descParts) > 0 {
		addUnique("description", strings.Join(descParts, "\n\n"))
	}
	if len(b.Meta["series"]) == 0 && epub3Series != "" {
		addUnique("series", epub3Series)
	}
	if len(b.Meta["series_index"]) == 0 && epub3SeriesIdx != "" {
		addUnique("series_index", epub3SeriesIdx)
	}
	return coverItemID
}

// ============================================================================
// HTML Description Cleanup
// ============================================================================

// cleanDescription converts HTML-formatted <dc:description> text into clean plain-text paragraphs.
func cleanDescription(raw string) string {
	raw = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(raw))
	if raw == "" || !strings.Contains(raw, "<") {
		return collapseBlankLines(raw)
	}

	tok := html.NewTokenizer(strings.NewReader(raw))
	var out strings.Builder
	sawTag := false
	for {
		tt := tok.Next()
		if tt == html.ErrorToken {
			if tok.Err() == io.EOF && sawTag {
				return collapseBlankLines(out.String())
			}
			return collapseBlankLines(raw)
		}
		switch tt {
		case html.TextToken:
			out.Write(tok.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			sawTag = true
			name, _ := tok.TagName()
			switch strings.ToLower(string(name)) {
			case "br":
				out.WriteByte('\n')
			case "p", "div", "li", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6":
				out.WriteString("\n\n")
			}
		}
	}
}

// collapseBlankLines trims each line and collapses consecutive blank lines to a single blank line.
func collapseBlankLines(s string) string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
		} else {
			out = append(out, t)
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}
