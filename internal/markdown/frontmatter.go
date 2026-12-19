// frontmatter.go: Frontmatter metadata container (Meta), YAML serializer, and parser.
package markdown

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Meta stores frontmatter metadata as key -> one or more values.
type Meta map[string][]string

// Get returns the first value for key, or "" if absent.
func (m Meta) Get(key string) string {
	if vals := m[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// Values returns all values recorded for key.
func (m Meta) Values(key string) []string {
	return m[key]
}

// Set replaces key with a single value (or deletes key if val is empty).
func (m Meta) Set(key, val string) {
	if val == "" {
		delete(m, key)
		return
	}
	m[key] = []string{val}
}

// Add appends val to key if val is non-empty.
func (m Meta) Add(key, val string) {
	if val == "" {
		return
	}
	m[key] = append(m[key], val)
}

// Clone returns a deep copy of the metadata map.
func (m Meta) Clone() Meta {
	out := make(Meta, len(m))
	for k, vals := range m {
		out[k] = slices.Clone(vals)
	}
	return out
}

// MetaKeys defines the canonical order of standard frontmatter metadata fields.
var MetaKeys = []string{
	"title",
	"subtitle",
	"author",
	"contributor",
	"language",
	"series",
	"series_index",
	"publisher",
	"date",
	"identifier",
	"identifiers",
	"rights",
	"source",
	"type",
	"format",
	"relation",
	"coverage",
	"tags",
	"description",
	"cover",
}

// listMetaKeys are always serialized as YAML lists even when they hold a single value.
var listMetaKeys = map[string]bool{
	"tags":        true,
	"identifiers": true,
}

// Quote wraps a single-line frontmatter value in double quotes if it contains special YAML characters.
func Quote(s string) string {
	if s == "" {
		return `""`
	}
	needsQuote := strings.ContainsAny(s, ":#\"\n\r") ||
		strings.ContainsRune("-[{>|'*&!%@` \t", rune(s[0])) ||
		s[len(s)-1] == ' ' || s[len(s)-1] == '\t'
	if needsQuote {
		return strconv.Quote(s)
	}
	return s
}

// Unquote removes surrounding double or single quotes from a frontmatter value.
func Unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' {
		if unquoted, err := strconv.Unquote(s); err == nil {
			return unquoted
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

// WriteFrontmatter serializes meta into a YAML frontmatter block delimited by "---".
func WriteFrontmatter(builder *strings.Builder, meta Meta) {
	builder.WriteString("---\n")

	written := make(map[string]bool, len(meta))
	writeEntry := func(key string) {
		vals := meta[key]
		if len(vals) == 0 {
			return
		}
		written[key] = true

		if len(vals) > 1 || listMetaKeys[key] {
			fmt.Fprintf(builder, "%s:\n", key)
			for _, v := range vals {
				fmt.Fprintf(builder, "  - %s\n", Quote(v))
			}
			return
		}

		val := vals[0]
		if strings.Contains(val, "\n") {
			fmt.Fprintf(builder, "%s: |\n", key)
			for line := range strings.SplitSeq(val, "\n") {
				if line == "" {
					builder.WriteByte('\n')
				} else {
					builder.WriteString("  ")
					builder.WriteString(line)
					builder.WriteByte('\n')
				}
			}
			return
		}

		fmt.Fprintf(builder, "%s: %s\n", key, Quote(val))
	}

	for _, key := range MetaKeys {
		writeEntry(key)
	}

	var extraKeys []string
	for key := range meta {
		if !written[key] && len(meta[key]) > 0 {
			extraKeys = append(extraKeys, key)
		}
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		writeEntry(key)
	}

	builder.WriteString("---\n\n")
}

// splitMetaLine splits a YAML frontmatter key/value line.
// It prefers ": " or a trailing ":" so keys containing colons (e.g. "calibre:rating: 10") stay intact.
func splitMetaLine(line string) (key, val string, ok bool) {
	if idx := strings.Index(line, ": "); idx >= 0 {
		return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+2:]), true
	}
	if trimmed := strings.TrimRight(line, " \t"); strings.HasSuffix(trimmed, ":") {
		return strings.TrimSpace(trimmed[:len(trimmed)-1]), "", true
	}
	if k, v, found := strings.Cut(line, ":"); found {
		return strings.TrimSpace(k), strings.TrimSpace(v), true
	}
	return "", "", false
}

// parseFrontmatter reads a leading "--- ... ---" YAML-subset frontmatter block.
// It returns the parsed Meta and the line index immediately after the closing "---".
func parseFrontmatter(lines []string) (Meta, int) {
	meta := Meta{}
	if len(lines) == 0 || lines[0] != "---" {
		return meta, 0
	}

	i := 1
	for i < len(lines) && lines[i] != "---" {
		rawLine := lines[i]
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			i++
			continue
		}

		key, val, ok := splitMetaLine(rawLine)
		if !ok || key == "" {
			i++
			continue
		}
		i++

		switch {
		case val == "|" || val == "|-" || val == ">" || val == ">-":
			blockVal, next := parseBlockScalar(lines, i, strings.HasPrefix(val, ">"))
			meta.Add(key, blockVal)
			i = next

		case val == "":
			// Block list items: lines indented (or unindented) starting with "- ".
			for i < len(lines) && lines[i] != "---" {
				itemLine := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(itemLine, "- ") {
					break
				}
				meta.Add(key, Unquote(strings.TrimSpace(itemLine[2:])))
				i++
			}

		case strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]"):
			for _, item := range parseInlineList(val[1 : len(val)-1]) {
				meta.Add(key, item)
			}

		default:
			meta.Add(key, Unquote(val))
		}
	}

	return meta, i + 1
}

// parseBlockScalar reads an indented YAML literal (|) or folded (>) multiline block.
func parseBlockScalar(lines []string, start int, folded bool) (string, int) {
	var rawLines []string
	indent := -1
	i := start

	for i < len(lines) && lines[i] != "---" {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			rawLines = append(rawLines, "")
			i++
			continue
		}
		leading := len(line) - len(strings.TrimLeft(line, " \t"))
		if leading == 0 {
			break
		}
		if indent < 0 {
			indent = leading
		}
		strip := min(leading, indent)
		rawLines = append(rawLines, line[strip:])
		i++
	}

	for len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	if len(rawLines) == 0 {
		return "", i
	}
	if !folded {
		return strings.Join(rawLines, "\n"), i
	}

	// Folded scalar (>): join adjacent non-empty lines with spaces, preserve blank lines as paragraph breaks.
	var out strings.Builder
	for idx, line := range rawLines {
		if idx > 0 {
			if line == "" || rawLines[idx-1] == "" {
				out.WriteByte('\n')
			} else {
				out.WriteByte(' ')
			}
		}
		out.WriteString(line)
	}
	return out.String(), i
}

// parseInlineList parses comma-separated items inside a YAML flow sequence "[a, \"b, c\"]".
func parseInlineList(inner string) []string {
	var items []string
	var cur strings.Builder
	var quote byte
	escaped := false

	flush := func() {
		if token := strings.TrimSpace(cur.String()); token != "" {
			items = append(items, Unquote(token))
		}
		cur.Reset()
	}

	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if quote == '"' && ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return items
}
