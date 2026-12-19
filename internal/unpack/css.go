// css.go: Extracts semantic styling rules from CSS (italic, bold, underline, alignment, size).
package unpack

import (
	"maps"
	"regexp"
	"strconv"
	"strings"
)

type declarations map[string]string

// Sheet stores flattened CSS rules for simple tag/class selectors and tracks all known classes.
type Sheet struct {
	rules   map[string]declarations // keys like "p", ".x", "p.x"
	classes map[string]bool         // every class name seen anywhere in CSS
}

// NewSheet creates an empty CSS stylesheet ready to parse rules.
func NewSheet() *Sheet {
	return &Sheet{
		rules:   map[string]declarations{},
		classes: map[string]bool{},
	}
}

var (
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	atRuleRe  = regexp.MustCompile(`(?s)@(media|supports)[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}|@font-face\s*\{[^}]*\}|@(import|charset|namespace)[^;]*;`)
	ruleRe    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	simpleRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?(\.[\w-]+)?$`)
	classRe   = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
)

func parseDeclarations(raw string) declarations {
	result := declarations{}
	for part := range strings.SplitSeq(raw, ";") {
		prop, val, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		result[strings.ToLower(strings.TrimSpace(prop))] = strings.ToLower(strings.TrimSpace(val))
	}
	return result
}

// Add parses raw CSS text and merges simple selectors into the stylesheet.
func (s *Sheet) Add(css string) {
	// Strip comments and @-rules before matching simple selector blocks.
	cleaned := atRuleRe.ReplaceAllString(commentRe.ReplaceAllString(css, ""), "")

	for _, match := range ruleRe.FindAllStringSubmatch(cleaned, -1) {
		decls := parseDeclarations(match[2])

		for selector := range strings.SplitSeq(match[1], ",") {
			selector = strings.TrimSpace(selector)

			// Record all class names even in complex selectors so we don't flag them as "unknown".
			for _, clsMatch := range classRe.FindAllStringSubmatch(selector, -1) {
				s.classes[clsMatch[1]] = true
			}

			// Descendant/complex selectors (e.g. "div.x p") are intentionally ignored.
			if selector == "" || !simpleRe.MatchString(selector) {
				continue
			}

			if s.rules[selector] == nil {
				s.rules[selector] = declarations{}
			}
			maps.Copy(s.rules[selector], decls)
		}
	}
}

// Style represents the computed formatting of an element.
// Italic, Bold, Underline, Align, and Size are inherited; Float, Inset, and Hidden are not.
type Style struct {
	Italic, Bold, Underline bool
	Align                   string
	Size                    float64

	Float, Inset, Hidden bool // non-inherited element properties
}

// parseLength converts CSS lengths into an approximate em multiplier.
func parseLength(val string) float64 {
	for _, unit := range []string{"rem", "em", "%", "px", "pt"} {
		numStr, ok := strings.CutSuffix(val, unit)
		if !ok {
			continue
		}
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
			return num / 12 // 12pt == 16px == 1em
		default:
			return num
		}
	}
	return 0
}

// hasInsetMargins reports whether both left and right margins are at least 0.9em.
func hasInsetMargins(merged declarations) bool {
	leftMargin := merged["margin-left"]
	rightMargin := merged["margin-right"]
	if fields := strings.Fields(merged["margin"]); len(fields) > 0 {
		// CSS shorthand: 1 value = all sides; 2-3 values = vertical, horizontal[, bottom];
		// 4 values = top, right, bottom, left.
		horizontal := fields[min(1, len(fields)-1)]
		if leftMargin == "" {
			leftMargin = horizontal
			if len(fields) == 4 {
				leftMargin = fields[3]
			}
		}
		if rightMargin == "" {
			rightMargin = horizontal
		}
	}
	return parseLength(leftMargin) >= 0.9 && parseLength(rightMargin) >= 0.9
}

// Compute resolves an element's style by combining inherited parent styles, HTML tag defaults,
// matching stylesheet rules (tag -> .class -> tag.class), and inline style attributes.
func (s *Sheet) Compute(parent Style, tag string, classes []string, inlineCSS string) Style {
	style := parent
	style.Float = false
	style.Inset = false
	style.Hidden = false

	switch tag {
	case "i", "em", "cite", "dfn":
		style.Italic = true
	case "b", "strong":
		style.Bold = true
	case "u", "ins":
		style.Underline = true
	}

	// Merge declarations in increasing specificity order.
	merged := declarations{}
	maps.Copy(merged, s.rules[tag])
	for _, cls := range classes {
		maps.Copy(merged, s.rules["."+cls])
	}
	for _, cls := range classes {
		maps.Copy(merged, s.rules[tag+"."+cls])
	}
	maps.Copy(merged, parseDeclarations(inlineCSS))

	if val := merged["font-style"]; val != "" {
		style.Italic = strings.Contains(val, "italic") || strings.Contains(val, "oblique")
	}
	if val := merged["font-weight"]; val != "" {
		weightNum, _ := strconv.Atoi(val)
		style.Bold = val == "bold" || val == "bolder" || weightNum >= 600
	}
	if strings.Contains(merged["text-decoration"], "underline") && tag != "a" {
		style.Underline = true
	}
	if val := merged["text-align"]; val != "" {
		style.Align = val
	}
	if val := merged["font-size"]; val != "" {
		if emSize := parseLength(val); emSize > 0 {
			style.Size = emSize // approximate: nested relative units are not multiplied
		}
	}

	style.Float = merged["float"] == "left" || merged["float"] == "right"
	style.Hidden = merged["display"] == "none"
	style.Inset = tag != "body" && hasInsetMargins(merged)

	// Floated elements are typically drop caps; preserve surrounding text formatting instead.
	if style.Float {
		style.Italic = parent.Italic
		style.Bold = parent.Bold
		style.Size = parent.Size
	}

	return style
}
