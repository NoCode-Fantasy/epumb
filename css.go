// css.go: CSS'ten yalnız anlam taşıyan bilgiyi çıkarır (italik, kalın, hizalama...).
package main

import (
	"regexp"
	"strconv"
	"strings"
)

type decls map[string]string

type Sheet struct {
	rules   map[string]decls // "p", ".x", "p.x"
	classes map[string]bool  // CSS'te herhangi bir yerde geçen sınıflar
}

var (
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	atRe      = regexp.MustCompile(`(?s)@(media|supports)[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}|@font-face\s*\{[^}]*\}|@(import|charset|namespace)[^;]*;`)
	ruleRe    = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)
	simpleRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?(\.[\w-]+)?$`)
	classRe   = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
)

func parseDecls(s string) decls {
	d := decls{}
	for _, part := range strings.Split(s, ";") {
		if k, v, ok := strings.Cut(part, ":"); ok {
			d[strings.ToLower(strings.TrimSpace(k))] = strings.ToLower(strings.TrimSpace(v))
		}
	}
	return d
}

func (s *Sheet) Add(css string) {
	css = atRe.ReplaceAllString(commentRe.ReplaceAllString(css, ""), "")
	for _, m := range ruleRe.FindAllStringSubmatch(css, -1) {
		d := parseDecls(m[2])
		for _, sel := range strings.Split(m[1], ",") {
			sel = strings.TrimSpace(sel)
			for _, c := range classRe.FindAllStringSubmatch(sel, -1) {
				s.classes[c[1]] = true
			}
			// Torun seçicileri ("div.x p") bilerek atlanır.
			if sel == "" || !simpleRe.MatchString(sel) {
				continue
			}
			if s.rules[sel] == nil {
				s.rules[sel] = decls{}
			}
			for k, v := range d {
				s.rules[sel][k] = v
			}
		}
	}
}

// Style, bir elemanın hesaplanmış biçimi. italic/bold/align kalıtılır.
type Style struct {
	Italic, Bold, Underline bool
	Align                   string
	Size                    float64

	Float, Inset, Hidden bool // kalıtılmaz
}

func length(v string) float64 {
	for _, u := range []string{"rem", "em", "%", "px", "pt"} {
		if n, ok := strings.CutSuffix(v, u); ok {
			f, err := strconv.ParseFloat(n, 64)
			if err != nil {
				return 0
			}
			switch u {
			case "%":
				return f / 100
			case "px", "pt":
				return f / 16
			}
			return f
		}
	}
	return 0
}

func (s *Sheet) Compute(parent Style, tag string, classes []string, inline string) Style {
	st := parent
	st.Float, st.Inset, st.Hidden = false, false, false
	switch tag {
	case "i", "em", "cite", "dfn":
		st.Italic = true
	case "b", "strong":
		st.Bold = true
	case "u", "ins":
		st.Underline = true
	}
	d := decls{}
	merge := func(x decls) {
		for k, v := range x {
			d[k] = v
		}
	}
	merge(s.rules[tag])
	for _, c := range classes {
		merge(s.rules["."+c])
	}
	for _, c := range classes {
		merge(s.rules[tag+"."+c])
	}
	merge(parseDecls(inline))
	if v := d["font-style"]; v != "" {
		st.Italic = strings.Contains(v, "italic") || strings.Contains(v, "oblique")
	}
	if v := d["font-weight"]; v != "" {
		n, _ := strconv.Atoi(v)
		st.Bold = v == "bold" || v == "bolder" || n >= 600
	}
	if strings.Contains(d["text-decoration"], "underline") && tag != "a" {
		st.Underline = true
	}
	if v := d["text-align"]; v != "" {
		st.Align = v
	}
	if v := d["font-size"]; v != "" {
		if f := length(v); f > 0 {
			st.Size = f // yaklaşık: iç içe oranlar çarpılmaz
		}
	}
	st.Float = d["float"] == "left" || d["float"] == "right"
	st.Hidden = d["display"] == "none"
	left, right := d["margin-left"], d["margin-right"]
	if f := strings.Fields(d["margin"]); len(f) >= 2 {
		if left == "" {
			left = f[len(f)-1]
			if len(f) < 4 {
				left = f[1]
			}
		}
		if right == "" {
			right = f[1]
		}
	}
	st.Inset = tag != "body" && length(left) >= 0.9 && length(right) >= 0.9
	if st.Float { // drop cap: biçimi anlam taşımaz
		st.Italic, st.Bold, st.Size = parent.Italic, parent.Bold, parent.Size
	}
	return st
}
