// frontmatter.go: Frontmatter metadata container (Meta), YAML serializer, and parser.
package markdown

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// Meta Helpers
// ============================================================================

// Meta stores frontmatter metadata as key -> one or more values.
type Meta map[string][]string

func (m Meta) Get(key string) string {
	if vals := m[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func (m Meta) Values(key string) []string { return m[key] }

func (m Meta) Set(key, val string) {
	if val == "" {
		delete(m, key)
	} else {
		m[key] = []string{val}
	}
}

func (m Meta) Add(key, val string) {
	if val != "" {
		m[key] = append(m[key], val)
	}
}

func (m Meta) Clone() Meta {
	out := make(Meta, len(m))
	for k, vals := range m {
		out[k] = slices.Clone(vals)
	}
	return out
}

// MetaKeys defines the canonical order of standard frontmatter metadata fields.
var MetaKeys = []string{
	"title", "subtitle", "author", "contributor", "language", "direction", "series", "series_index",
	"publisher", "date", "identifier", "identifiers", "rights", "source", "type",
	"format", "relation", "coverage", "tags", "description", "cover",
}

var listMetaKeys = map[string]bool{"tags": true, "identifiers": true}

// Quote wraps a single-line frontmatter value in double quotes if it contains special YAML characters.
func Quote(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, ":#\"\n\r") || strings.ContainsRune("-[{>|'*&!%@` \t", rune(s[0])) ||
		strings.TrimSpace(s) != s {
		return strconv.Quote(s)
	}
	return s
}

// Unquote removes surrounding double or single quotes from a frontmatter value.
func Unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

// isSafeFrontmatterKey rejects keys that could corrupt YAML framing or inject syntax.
func isSafeFrontmatterKey(key string) bool {
	if key == "" || key == "---" || strings.HasPrefix(key, "-") || strings.HasPrefix(key, "#") ||
		strings.ContainsAny(key, " \t\r\n") || strings.Contains(key, ": ") || strings.HasSuffix(key, ":") ||
		strings.TrimSpace(key) != key {
		return false
	}
	return true
}

// canBlockScalar reports whether s round-trips losslessly through a YAML "|" block scalar.
func canBlockScalar(s string) bool {
	if !strings.Contains(s, "\n") || strings.Contains(s, "\r") || strings.HasSuffix(s, "\n") {
		return false
	}
	seen := false
	for line := range strings.SplitSeq(s, "\n") {
		if line == "" {
			continue
		}
		if strings.TrimSpace(line) == "" {
			return false
		}
		if !seen {
			seen = true
			if line[0] == ' ' || line[0] == '\t' {
				return false
			}
		}
	}
	return seen
}

// ============================================================================
// YAML Serialization
// ============================================================================

// WriteFrontmatter serializes meta into a YAML frontmatter block delimited by "---".
func WriteFrontmatter(b *strings.Builder, meta Meta) {
	b.WriteString("---\n")
	written := make(map[string]bool, len(meta))

	writeKey := func(key string) {
		vals := meta[key]
		if len(vals) == 0 {
			return
		}
		written[key] = true
		if len(vals) > 1 || listMetaKeys[key] {
			fmt.Fprintf(b, "%s:\n", key)
			for _, v := range vals {
				fmt.Fprintf(b, "  - %s\n", Quote(v))
			}
			return
		}
		if canBlockScalar(vals[0]) {
			fmt.Fprintf(b, "%s: |\n", key)
			for line := range strings.SplitSeq(vals[0], "\n") {
				if line != "" {
					b.WriteString("  ")
					b.WriteString(line)
				}
				b.WriteByte('\n')
			}
			return
		}
		fmt.Fprintf(b, "%s: %s\n", key, Quote(vals[0]))
	}

	for _, key := range MetaKeys {
		writeKey(key)
	}
	var extra []string
	for key := range meta {
		if !written[key] && len(meta[key]) > 0 && isSafeFrontmatterKey(key) {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for _, key := range extra {
		writeKey(key)
	}
	b.WriteString("---\n\n")
}

// ============================================================================
// YAML Parsing
// ============================================================================

// splitMetaLine splits a "key: value" or "key:" line while preserving colons inside keys (e.g. "a11y:certifiedBy").
func splitMetaLine(line string) (key, val string, ok bool) {
	if idx := strings.Index(line, ": "); idx >= 0 {
		return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx+2:]), true
	}
	if t := strings.TrimRight(line, " \t"); strings.HasSuffix(t, ":") {
		return strings.TrimSpace(t[:len(t)-1]), "", true
	}
	if k, v, found := strings.Cut(line, ":"); found {
		return strings.TrimSpace(k), strings.TrimSpace(v), true
	}
	return "", "", false
}

// parseFrontmatter reads the leading "---" block. It returns the next line index and whether the
// block was properly closed by a second "---".
func parseFrontmatter(lines []string) (meta Meta, next int, closed bool) {
	meta = Meta{}
	if len(lines) == 0 || lines[0] != "---" {
		return meta, 0, true
	}
	i := 1
	for i < len(lines) && lines[i] != "---" {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			i++
			continue
		}
		key, val, ok := splitMetaLine(lines[i])
		i++
		if !ok || key == "" {
			continue
		}
		switch {
		case val == "|" || val == "|-" || val == ">" || val == ">-":
			var block string
			block, i = parseBlockScalar(lines, i, val[0] == '>')
			meta.Add(key, block)
		case val == "":
			for i < len(lines) && lines[i] != "---" {
				if item, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "- "); ok {
					meta.Add(key, Unquote(strings.TrimSpace(item)))
					i++
				} else {
					break
				}
			}
		case strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]"):
			for _, item := range parseInlineList(val[1 : len(val)-1]) {
				meta.Add(key, item)
			}
		default:
			meta.Add(key, Unquote(val))
		}
	}
	return meta, i + 1, i < len(lines)
}

// parseBlockScalar reads an indented literal (|) or folded (>) YAML scalar starting at line i.
func parseBlockScalar(lines []string, i int, folded bool) (string, int) {
	var raw []string
	indent := -1
	for i < len(lines) && lines[i] != "---" {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			raw = append(raw, "")
			i++
			continue
		}
		lead := len(line) - len(strings.TrimLeft(line, " \t"))
		if lead == 0 {
			break
		}
		if indent < 0 {
			indent = lead
		}
		raw = append(raw, line[min(lead, indent):])
		i++
	}
	for len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	if !folded || len(raw) == 0 {
		return strings.Join(raw, "\n"), i
	}
	var out strings.Builder
	for idx, line := range raw {
		if idx > 0 {
			if line == "" || raw[idx-1] == "" {
				out.WriteByte('\n')
			} else {
				out.WriteByte(' ')
			}
		}
		out.WriteString(line)
	}
	return out.String(), i
}

// parseInlineList parses comma-separated items inside a YAML flow sequence "[...]".
func parseInlineList(inner string) []string {
	var items []string
	var cur strings.Builder
	var quote byte
	esc := false
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		switch {
		case esc:
			cur.WriteByte(ch)
			esc = false
		case quote == '"' && ch == '\\':
			cur.WriteByte(ch)
			esc = true
		case quote != 0:
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
			cur.WriteByte(ch)
		case ch == ',':
			if tok := strings.TrimSpace(cur.String()); tok != "" {
				items = append(items, Unquote(tok))
			}
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if tok := strings.TrimSpace(cur.String()); tok != "" {
		items = append(items, Unquote(tok))
	}
	return items
}
