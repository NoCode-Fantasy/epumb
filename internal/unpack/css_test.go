package unpack

import "testing"

func TestInsetMarginShorthand(t *testing.T) {
	s := newSheet()
	s.add(`
		.one   { margin: 2em }
		.two   { margin: 0 2em }
		.three { margin: 0 2em 1em }
		.four  { margin: 0 2em 0 2em }
		.left  { margin: 0 2em 0 0 }
		.none  { margin: 1em auto }`)

	cases := map[string]bool{"one": true, "two": true, "three": true, "four": true, "left": false, "none": false}
	for class, want := range cases {
		if got := s.compute(style{size: 1}, "p", []string{class}, "").inset; got != want {
			t.Errorf(".%s: inset = %v, want %v", class, got, want)
		}
	}
}

func TestParseLengthUnitsAndKeywords(t *testing.T) {
	cases := map[string]float64{
		"1.5em": 1.5, "1.5rem": 1.5, "150%": 1.5, "24px": 1.5, "18pt": 1.5,
		"x-large": 1.5, "xx-large": 2.0, "small": 0.89, "auto": 0,
	}
	for in, want := range cases {
		if got := parseLength(in); got != want {
			t.Errorf("parseLength(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDescendantAndChildSelectors(t *testing.T) {
	s := newSheet()
	s.add(`
		.epigraph p { font-style: italic; margin: 1em 2em }
		div.box > p { font-weight: bold }
	`)

	anc := []ancestor{{tag: "body"}, {tag: "div", classes: []string{"epigraph"}}}
	st := s.computeWithAncestors(style{size: 1}, anc, "p", "", nil, "")
	if !st.italic || !st.inset {
		t.Errorf(".epigraph p failed: italic=%v inset=%v", st.italic, st.inset)
	}

	direct := []ancestor{{tag: "div", classes: []string{"box"}}}
	if !s.computeWithAncestors(style{size: 1}, direct, "p", "", nil, "").bold {
		t.Error("div.box > p should match direct child")
	}

	indirect := []ancestor{{tag: "div", classes: []string{"box"}}, {tag: "blockquote"}}
	if s.computeWithAncestors(style{size: 1}, indirect, "p", "", nil, "").bold {
		t.Error("div.box > p must not match non-direct grandchild")
	}
}

func TestCSSRuleOrderCompoundIDMediaAndFontShorthand(t *testing.T) {
	s := newSheet()
	s.add(`
		@page { @bottom-center { content: "1"; } margin: 2cm; }
		@font-face { font-family: "X"; src: url("x.otf"); }
		.a { font-style: italic }
		.b { font-style: normal }
		.a.c { font-weight: bold }
		#hero { text-align: center }
		div#wrap > p.k { text-decoration: underline }
		@media screen { .scr { font-weight: bold } }
		@media amzn-kf8 { .kf { font-style: italic } }
		@media print { .prt { display: none } }
		@media (prefers-color-scheme: dark) { .drk { display: none } }
		.sh { font: italic bold 1.5em/1.2 "JetBrains Mono", monospace }
		.sh-ovr { font: italic bold 1.5em/1.2 serif; font-weight: normal }
	`)

	// Rule order wins over HTML class attribute order ("b a").
	if s.compute(style{size: 1}, "p", []string{"b", "a"}, "").italic {
		t.Error(".b declared after .a must win regardless of HTML class order")
	}
	if !s.compute(style{size: 1}, "p", []string{"a", "c"}, "").bold {
		t.Error("compound selector .a.c should match")
	}
	if s.compute(style{size: 1}, "p", []string{"a"}, "").bold {
		t.Error("compound selector .a.c must not match .a alone")
	}
	if got := s.computeWithAncestors(style{size: 1}, nil, "p", "hero", nil, "").align; got != "center" {
		t.Errorf("#hero align = %q, want center", got)
	}
	if !s.computeWithAncestors(style{size: 1}, []ancestor{{tag: "div", id: "wrap"}}, "p", "", []string{"k"}, "").underline {
		t.Error("div#wrap > p.k should match")
	}
	if !s.compute(style{size: 1}, "p", []string{"scr"}, "").bold {
		t.Error("@media screen should be unwrapped")
	}
	if !s.compute(style{size: 1}, "p", []string{"kf"}, "").italic {
		t.Error("@media amzn-kf8 should be unwrapped")
	}
	if s.compute(style{size: 1}, "p", []string{"prt"}, "").hidden {
		t.Error("@media print must be ignored")
	}
	if s.compute(style{size: 1}, "p", []string{"drk"}, "").hidden {
		t.Error("@media (prefers-color-scheme: dark) must be ignored")
	}
	sh := s.compute(style{size: 1}, "span", []string{"sh"}, "")
	if !sh.italic || !sh.bold || sh.size != 1.5 || !sh.code {
		t.Errorf("font shorthand failed: %+v", sh)
	}
	shOvr := s.compute(style{size: 1}, "span", []string{"sh-ovr"}, "")
	if !shOvr.italic || shOvr.bold {
		t.Errorf("longhand override after font shorthand failed: %+v", shOvr)
	}

	s.add(`.fam-name { font: 1em/1.2 "Italic Serif", serif }`)
	if s.compute(style{size: 1}, "span", []string{"fam-name"}, "").italic {
		t.Error("quoted family name containing 'Italic' must not set font-style: italic")
	}
	if parseLength("NaNem") != 0 || parseLength("Infem") != 0 {
		t.Error("parseLength must reject NaN and Inf")
	}
}

func TestImportantFlagIsIgnoredNotBreaking(t *testing.T) {
	s := newSheet()
	s.add(`.h { display: none !important } .b { font-weight: 700 ! important } .i { font-style: italic!important }`)

	if !s.compute(style{size: 1}, "p", []string{"h"}, "").hidden {
		t.Error("display: none !important should hide the element")
	}
	if !s.compute(style{size: 1}, "p", []string{"b"}, "").bold {
		t.Error("font-weight: 700 !important should be bold")
	}
	if !s.compute(style{size: 1}, "p", []string{"i"}, "").italic {
		t.Error("font-style: italic!important should be italic")
	}
}

func TestTextDecorationResetAndLine(t *testing.T) {
	s := newSheet()
	s.add(`
		.plain { text-decoration: none }
		.ul    { text-decoration-line: underline }
	`)
	parentUL := style{size: 1, underline: true}
	if s.compute(parentUL, "span", []string{"plain"}, "").underline {
		t.Error("text-decoration: none should reset inherited underline")
	}
	if !s.compute(style{size: 1}, "span", []string{"ul"}, "").underline {
		t.Error("text-decoration-line: underline should enable underline")
	}
	if s.compute(style{size: 1}, "a", []string{"ul"}, "").underline {
		t.Error("<a> underline should not be converted to <u>")
	}
}
