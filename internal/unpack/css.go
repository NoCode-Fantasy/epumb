// css.go: Extracts semantic styling rules from CSS (italic, bold, underline, code, alignment, size).
package unpack

import (
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ============================================================================
// Stylesheet Types
// ============================================================================

type declarations map[string]string

// ancestor records an enclosing HTML element's tag, id, and classes for descendant CSS selector matching.
type ancestor struct {
	tag     string
	id      string
	classes []string
}

type selPart struct {
	tag         string
	id          string
	classes     []string
	directChild bool // true when preceded by '>' combinator
}

type simpleRule struct {
	part  selPart
	spec  int
	order int
	decls declarations
}

type descRule struct {
	parts []selPart
	spec  int
	order int
	decls declarations
}

// sheet stores CSS rules for simple, compound, ID, and descendant/child selectors while preserving source order.
type sheet struct {
	byKey     map[string][]simpleRule // keyed by "#id", ".firstClass", or "tag"
	descRules []descRule              // multi-element selectors: ".epigraph p", "div.quote > p"
	classes   map[string]bool         // every class name seen anywhere in CSS
	nextOrder int
}

// newSheet creates an empty CSS stylesheet ready to parse rules.
func newSheet() *sheet {
	return &sheet{byKey: map[string][]simpleRule{}, classes: map[string]bool{}}
}

var (
	ruleRe       = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	simplePartRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?((?:[.#][A-Za-z_][\w-]*)*)$`)
	identTokenRe = regexp.MustCompile(`([.#])([A-Za-z_][\w-]*)`)
	classRe      = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
)

// ============================================================================
// CSS Preprocessing
// ============================================================================

// skipCSSString advances past a single- or double-quoted CSS string starting at s[i],
// respecting backslash escapes.
func skipCSSString(s string, i int) int {
	quote := s[i]
	for i++; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == quote {
			return i + 1
		}
	}
	return len(s)
}

func stripCSSComments(css string) string {
	var b strings.Builder
	b.Grow(len(css))
	for i := 0; i < len(css); {
		if css[i] == '"' || css[i] == '\'' {
			end := skipCSSString(css, i)
			b.WriteString(css[i:end])
			i = end
			continue
		}
		if css[i] == '/' && i+1 < len(css) && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(css[i])
		i++
	}
	return b.String()
}

func findMatchingBrace(s string, open int) int {
	depth := 0
	for i := open; i < len(s); {
		ch := s[i]
		if ch == '"' || ch == '\'' {
			i = skipCSSString(s, i)
			continue
		}
		switch ch {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

// shouldUnwrapAtRule reports whether an @supports or @media block applies to screen e-readers.
func shouldUnwrapAtRule(header string) bool {
	h := strings.ToLower(strings.TrimSpace(header))
	if strings.HasPrefix(h, "@supports") {
		return true
	}
	if !strings.HasPrefix(h, "@media") {
		return false
	}
	query := strings.TrimSpace(h[len("@media"):])
	if query == "" {
		return true
	}
	if strings.Contains(query, "prefers-color-scheme") {
		return false
	}
	// If any comma-separated branch explicitly targets screen/all/kf8, unwrap.
	for branch := range strings.SplitSeq(query, ",") {
		br := strings.TrimSpace(branch)
		if br == "" {
			continue
		}
		excluded := false
		for _, tok := range []string{"print", "speech", "aural", "braille", "tty", "projection", "amzn-mobi"} {
			if strings.Contains(br, tok) {
				excluded = true
				break
			}
		}
		if !excluded {
			return true
		}
	}
	return false
}

// preprocessCSS strips comments, skips non-style at-rules (@font-face, @page, @keyframes, @import, ...),
// and unwraps applicable @media / @supports blocks so inner rules are preserved.
func preprocessCSS(css string) string {
	s := stripCSSComments(css)
	var out strings.Builder
	out.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] != '@' {
			out.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) {
			if s[j] == '"' || s[j] == '\'' {
				j = skipCSSString(s, j)
				continue
			}
			if s[j] == '{' || s[j] == ';' {
				break
			}
			j++
		}
		if j >= len(s) {
			break
		}
		if s[j] == ';' {
			i = j + 1
			continue
		}
		header := s[i:j]
		closeIdx := findMatchingBrace(s, j)
		if closeIdx < 0 {
			break
		}
		if shouldUnwrapAtRule(header) {
			out.WriteString(preprocessCSS(s[j+1 : closeIdx]))
			out.WriteByte('\n')
		}
		i = closeIdx + 1
	}
	return out.String()
}

// ============================================================================
// Selector & Declaration Parsing
// ============================================================================

// parseFontShorthand extracts style, weight, size, and monospace family from a CSS font shorthand value.
func parseFontShorthand(val string, res declarations) {
	// Parse style/weight before the size token and family keywords only after it,
	// so quoted family names like "Italic Serif" do not set font-style: italic.
	sizeEnd := -1
	offset := 0
	for _, tok := range strings.Fields(val) {
		idx := strings.Index(val[offset:], tok)
		tokStart := offset + idx
		offset = tokStart + len(tok)

		cleanTok := strings.TrimRight(tok, ",")
		if cleanTok == "italic" || cleanTok == "oblique" {
			res["font-style"] = cleanTok
			continue
		}
		if cleanTok == "bold" || cleanTok == "bolder" {
			res["font-weight"] = cleanTok
			continue
		}
		if w, err := strconv.Atoi(cleanTok); err == nil && w >= 100 && w <= 900 && w%100 == 0 {
			res["font-weight"] = cleanTok
			continue
		}
		sizeTok, _, _ := strings.Cut(cleanTok, "/")
		if parseLength(sizeTok) > 0 {
			res["font-size"] = sizeTok
			sizeEnd = offset
			break
		}
	}
	if sizeEnd >= 0 && strings.Contains(val[sizeEnd:], "monospace") {
		res["font-family"] = "monospace"
	}
}

func parseDeclarations(raw string) declarations {
	res := declarations{}
	for part := range strings.SplitSeq(raw, ";") {
		if prop, val, ok := strings.Cut(part, ":"); ok {
			if bang := strings.IndexByte(val, '!'); bang >= 0 { // drop "!important"
				val = val[:bang]
			}
			p := strings.ToLower(strings.TrimSpace(prop))
			v := strings.ToLower(strings.TrimSpace(val))
			if p == "font" {
				parseFontShorthand(v, res)
				continue
			}
			res[p] = v
		}
	}
	return res
}

// parseSelectorChain parses a descendant/child chain of simple/compound selectors and returns its specificity.
func parseSelectorChain(sel string) ([]selPart, int, bool) {
	tokens := strings.Fields(strings.ReplaceAll(sel, ">", " > "))
	var parts []selPart
	spec := 0
	direct := false

	for _, tok := range tokens {
		if tok == ">" {
			direct = true
			continue
		}
		m := simplePartRe.FindStringSubmatch(tok)
		if tok == "" || m == nil {
			return nil, 0, false
		}
		tag := strings.ToLower(m[1])
		var id string
		var classes []string
		for _, sub := range identTokenRe.FindAllStringSubmatch(m[2], -1) {
			if sub[1] == "#" {
				if id != "" {
					return nil, 0, false
				}
				id = sub[2]
				spec += 100
			} else {
				classes = append(classes, sub[2])
				spec += 10
			}
		}
		if tag == "" && id == "" && len(classes) == 0 {
			return nil, 0, false
		}
		if tag != "" {
			spec++
		}
		parts = append(parts, selPart{tag: tag, id: id, classes: classes, directChild: direct})
		direct = false
	}
	return parts, spec, len(parts) > 0 && !direct
}

// ruleLookupKey chooses the most selective map key (#id, .firstClass, or tag) for indexing simple rules.
func ruleLookupKey(p selPart) string {
	if p.id != "" {
		return "#" + p.id
	}
	if len(p.classes) > 0 {
		return "." + p.classes[0]
	}
	return p.tag
}

// add parses raw CSS text and merges simple, compound, ID, and descendant/child selectors into the stylesheet.
func (s *sheet) add(css string) {
	cleaned := preprocessCSS(css)
	for _, match := range ruleRe.FindAllStringSubmatch(cleaned, -1) {
		decls := parseDeclarations(match[2])
		if len(decls) == 0 {
			continue
		}
		for sel := range strings.SplitSeq(match[1], ",") {
			sel = strings.TrimSpace(sel)
			for _, clsMatch := range classRe.FindAllStringSubmatch(sel, -1) {
				s.classes[clsMatch[1]] = true
			}
			parts, spec, ok := parseSelectorChain(sel)
			if !ok {
				continue
			}
			order := s.nextOrder
			s.nextOrder++
			if len(parts) == 1 {
				key := ruleLookupKey(parts[0])
				s.byKey[key] = append(s.byKey[key], simpleRule{
					part:  parts[0],
					spec:  spec,
					order: order,
					decls: maps.Clone(decls),
				})
			} else {
				s.descRules = append(s.descRules, descRule{
					parts: parts,
					spec:  spec,
					order: order,
					decls: maps.Clone(decls),
				})
			}
		}
	}
}

func matchesPart(p selPart, tag, id string, classes []string) bool {
	if p.tag != "" && p.tag != tag {
		return false
	}
	if p.id != "" && p.id != id {
		return false
	}
	for _, cls := range p.classes {
		if !slices.Contains(classes, cls) {
			return false
		}
	}
	return true
}

func matchesChain(parts []selPart, ancestors []ancestor, tag, id string, classes []string) bool {
	last := parts[len(parts)-1]
	if !matchesPart(last, tag, id, classes) {
		return false
	}
	ancIdx := len(ancestors) - 1
	direct := last.directChild
	for pIdx := len(parts) - 2; pIdx >= 0; pIdx-- {
		if ancIdx < 0 {
			return false
		}
		if direct {
			a := ancestors[ancIdx]
			if !matchesPart(parts[pIdx], a.tag, a.id, a.classes) {
				return false
			}
			direct = parts[pIdx].directChild
			ancIdx--
			continue
		}
		found := false
		for ancIdx >= 0 {
			a := ancestors[ancIdx]
			ancIdx--
			if matchesPart(parts[pIdx], a.tag, a.id, a.classes) {
				found = true
				direct = parts[pIdx].directChild
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ============================================================================
// Style Computation
// ============================================================================

// style represents the computed formatting of an element.
type style struct {
	italic, bold, underline, strike, code bool
	align                                 string
	size, indent, topMargin               float64
	float, inset, hidden, noIndent        bool // non-inherited element properties
}

var fontSizeKeywords = map[string]float64{
	"xx-small": 0.6, "x-small": 0.75, "small": 0.89, "medium": 1.0,
	"large": 1.2, "x-large": 1.5, "xx-large": 2.0, "xxx-large": 3.0,
	"smaller": 0.85, "larger": 1.2,
}

func parseLength(val string) float64 {
	if kw, ok := fontSizeKeywords[val]; ok {
		return kw
	}
	for _, unit := range []string{"rem", "em", "%", "px", "pt"} {
		if numStr, ok := strings.CutSuffix(val, unit); ok {
			num, err := strconv.ParseFloat(numStr, 64)
			if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
				return 0
			}
			switch unit {
			case "%":
				return num / 100
			case "px":
				return num / 16
			case "pt":
				return num / 12
			default:
				return num
			}
		}
	}
	return 0
}

func topMargin(merged declarations) float64 {
	top := merged["margin-top"]
	if top == "" {
		if f := strings.Fields(merged["margin"]); len(f) > 0 {
			top = f[0]
		}
	}
	return parseLength(top)
}

func horizontalMargins(merged declarations) (float64, float64) {
	left, right := merged["margin-left"], merged["margin-right"]
	if f := strings.Fields(merged["margin"]); len(f) > 0 {
		horiz := f[min(1, len(f)-1)]
		if left == "" {
			left = horiz
			if len(f) == 4 {
				left = f[3]
			}
		}
		if right == "" {
			right = horiz
		}
	}
	return parseLength(left), parseLength(right)
}

// hasInsetMargins reports whether both horizontal margins are at least ~0.9em (e.g. blockquotes/epigraphs).
func hasInsetMargins(merged declarations) bool {
	left, right := horizontalMargins(merged)
	return left >= 0.9 && right >= 0.9
}

// compute resolves style without ancestor or id context.
func (s *sheet) compute(parent style, tag string, classes []string, inlineCSS string) style {
	return s.computeWithAncestors(parent, nil, tag, "", classes, inlineCSS)
}

// computeWithAncestors resolves an element's style combining inherited parent styles, HTML tag defaults,
// simple, compound, ID, and descendant/child stylesheet rules, and inline style attributes.
func (s *sheet) computeWithAncestors(parent style, ancestors []ancestor, tag, id string, classes []string, inlineCSS string) style {
	st := parent
	st.float, st.inset, st.hidden, st.noIndent, st.topMargin = false, false, false, false, 0

	switch tag {
	case "i", "em", "cite", "dfn":
		st.italic = true
	case "b", "strong":
		st.bold = true
	case "u", "ins":
		st.underline = true
	case "s", "del", "strike":
		st.strike = true
	case "code", "tt", "kbd", "samp":
		st.code = true
	}

	type matched struct {
		spec  int
		order int
		decls declarations
	}
	var matches []matched
	checkSimple := func(list []simpleRule) {
		for _, r := range list {
			if matchesPart(r.part, tag, id, classes) {
				matches = append(matches, matched{spec: r.spec, order: r.order, decls: r.decls})
			}
		}
	}

	checkSimple(s.byKey[tag])
	if id != "" {
		checkSimple(s.byKey["#"+id])
	}
	for _, cls := range classes {
		checkSimple(s.byKey["."+cls])
	}
	if len(ancestors) > 0 {
		for _, dr := range s.descRules {
			if matchesChain(dr.parts, ancestors, tag, id, classes) {
				matches = append(matches, matched{spec: dr.spec, order: dr.order, decls: dr.decls})
			}
		}
	}

	slices.SortFunc(matches, func(a, b matched) int {
		if a.spec != b.spec {
			return a.spec - b.spec
		}
		return a.order - b.order
	})

	merged := declarations{}
	for _, m := range matches {
		maps.Copy(merged, m.decls)
	}
	maps.Copy(merged, parseDeclarations(inlineCSS))

	if val := merged["font-style"]; val != "" {
		st.italic = strings.Contains(val, "italic") || strings.Contains(val, "oblique")
	}
	if val := merged["font-weight"]; val != "" {
		w, _ := strconv.Atoi(val)
		st.bold = val == "bold" || val == "bolder" || w >= 600
	}
	decor := strings.TrimSpace(merged["text-decoration"] + " " + merged["text-decoration-line"])
	if decor != "" {
		if tag != "a" && strings.Contains(decor, "underline") {
			st.underline = true
		}
		if strings.Contains(decor, "line-through") {
			st.strike = true
		}
		if strings.Contains(decor, "none") {
			st.underline = false
			st.strike = false
		}
	}
	if val := merged["font-family"]; val != "" && tag != "pre" && tag != "body" {
		st.code = strings.Contains(val, "monospace")
	}
	if val := merged["text-align"]; val != "" {
		st.align = val
	}
	if val := merged["font-size"]; val != "" {
		if emSize := parseLength(val); emSize > 0 {
			st.size = emSize
		}
	}
	if val := merged["text-indent"]; val != "" && val != "inherit" {
		st.indent = parseLength(val)
		left, _ := horizontalMargins(merged)
		st.noIndent = st.indent == 0 && left == 0
	}
	st.topMargin = topMargin(merged)

	st.float = merged["float"] == "left" || merged["float"] == "right"
	st.hidden = merged["display"] == "none"
	st.inset = tag != "body" && hasInsetMargins(merged)

	if st.float {
		st.italic, st.bold, st.size = parent.italic, parent.bold, parent.size
	}
	return st
}
