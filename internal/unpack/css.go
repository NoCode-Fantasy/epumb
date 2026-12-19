// css.go: Extracts semantic styling rules from CSS (italic, bold, underline, code, alignment, size).
package unpack

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type declarations map[string]string

// ancestor records an enclosing HTML element's tag and classes for descendant CSS selector matching.
type ancestor struct {
	tag     string
	classes []string
}

type selPart struct {
	tag, class  string
	directChild bool // true when preceded by '>' combinator
}

type descRule struct {
	parts []selPart
	spec  int
	decls declarations
}

// sheet stores CSS rules for simple and descendant/child tag/class selectors and tracks all known classes.
type sheet struct {
	rules     map[string]declarations // single-element selectors: "p", ".x", "p.x"
	descRules []descRule              // multi-element selectors: ".epigraph p", "div.quote > p"
	classes   map[string]bool         // every class name seen anywhere in CSS
}

// newSheet creates an empty CSS stylesheet ready to parse rules.
func newSheet() *sheet {
	return &sheet{rules: map[string]declarations{}, classes: map[string]bool{}}
}

var (
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	atRuleRe  = regexp.MustCompile(`(?s)@(media|supports)[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}|@font-face\s*\{[^}]*\}|@(import|charset|namespace)[^;]*;`)
	ruleRe    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	simpleRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?(\.[\w-]+)?$`)
	classRe   = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
)

func parseDeclarations(raw string) declarations {
	res := declarations{}
	for part := range strings.SplitSeq(raw, ";") {
		if prop, val, ok := strings.Cut(part, ":"); ok {
			if bang := strings.IndexByte(val, '!'); bang >= 0 { // drop "!important"
				val = val[:bang]
			}
			res[strings.ToLower(strings.TrimSpace(prop))] = strings.ToLower(strings.TrimSpace(val))
		}
	}
	return res
}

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
		m := simpleRe.FindStringSubmatch(tok)
		if tok == "" || m == nil {
			return nil, 0, false
		}
		tag := strings.ToLower(m[1])
		cls := strings.TrimPrefix(m[2], ".")
		if tag != "" {
			spec++
		}
		if cls != "" {
			spec += 10
		}
		parts = append(parts, selPart{tag: tag, class: cls, directChild: direct})
		direct = false
	}
	return parts, spec, len(parts) > 0 && !direct
}

// add parses raw CSS text and merges simple and descendant/child selectors into the stylesheet.
func (s *sheet) add(css string) {
	cleaned := atRuleRe.ReplaceAllString(commentRe.ReplaceAllString(css, ""), "")
	for _, match := range ruleRe.FindAllStringSubmatch(cleaned, -1) {
		decls := parseDeclarations(match[2])
		for sel := range strings.SplitSeq(match[1], ",") {
			sel = strings.TrimSpace(sel)
			for _, clsMatch := range classRe.FindAllStringSubmatch(sel, -1) {
				s.classes[clsMatch[1]] = true
			}
			parts, spec, ok := parseSelectorChain(sel)
			if !ok {
				continue
			}
			if len(parts) == 1 {
				key := parts[0].tag
				if parts[0].class != "" {
					key += "." + parts[0].class
				}
				if s.rules[key] == nil {
					s.rules[key] = declarations{}
				}
				maps.Copy(s.rules[key], decls)
			} else {
				s.descRules = append(s.descRules, descRule{parts: parts, spec: spec, decls: maps.Clone(decls)})
			}
		}
	}
}

func matchesPart(p selPart, tag string, classes []string) bool {
	return (p.tag == "" || p.tag == tag) && (p.class == "" || slices.Contains(classes, p.class))
}

func matchesChain(parts []selPart, ancestors []ancestor, tag string, classes []string) bool {
	last := parts[len(parts)-1]
	if !matchesPart(last, tag, classes) {
		return false
	}
	ancIdx := len(ancestors) - 1
	direct := last.directChild
	for pIdx := len(parts) - 2; pIdx >= 0; pIdx-- {
		if ancIdx < 0 {
			return false
		}
		if direct {
			if !matchesPart(parts[pIdx], ancestors[ancIdx].tag, ancestors[ancIdx].classes) {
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
			if matchesPart(parts[pIdx], a.tag, a.classes) {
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

// style represents the computed formatting of an element.
type style struct {
	italic, bold, underline, code bool
	align                         string
	size                          float64
	float, inset, hidden          bool // non-inherited element properties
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
			if err != nil {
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

func hasInsetMargins(merged declarations) bool {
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
	return parseLength(left) >= 0.9 && parseLength(right) >= 0.9
}

// compute resolves style without ancestor context.
func (s *sheet) compute(parent style, tag string, classes []string, inlineCSS string) style {
	return s.computeWithAncestors(parent, nil, tag, classes, inlineCSS)
}

// computeWithAncestors resolves an element's style combining inherited parent styles, HTML tag defaults,
// simple and descendant/child stylesheet rules, and inline style attributes.
func (s *sheet) computeWithAncestors(parent style, ancestors []ancestor, tag string, classes []string, inlineCSS string) style {
	st := parent
	st.float, st.inset, st.hidden = false, false, false

	switch tag {
	case "i", "em", "cite", "dfn":
		st.italic = true
	case "b", "strong":
		st.bold = true
	case "u", "ins":
		st.underline = true
	case "code", "tt", "kbd", "samp":
		st.code = true
	}

	type matched struct {
		spec  int
		order int
		decls declarations
	}
	var matches []matched
	add := func(spec int, d declarations) {
		if len(d) > 0 {
			matches = append(matches, matched{spec: spec, order: len(matches), decls: d})
		}
	}

	add(1, s.rules[tag])
	for _, cls := range classes {
		add(10, s.rules["."+cls])
	}
	for _, cls := range classes {
		add(11, s.rules[tag+"."+cls])
	}
	if len(ancestors) > 0 {
		for _, dr := range s.descRules {
			if matchesChain(dr.parts, ancestors, tag, classes) {
				add(dr.spec, dr.decls)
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
		} else if strings.Contains(decor, "none") {
			st.underline = false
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

	st.float = merged["float"] == "left" || merged["float"] == "right"
	st.hidden = merged["display"] == "none"
	st.inset = tag != "body" && hasInsetMargins(merged)

	if st.float {
		st.italic, st.bold, st.size = parent.italic, parent.bold, parent.size
	}
	return st
}
