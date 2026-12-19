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
	st := s.computeWithAncestors(style{size: 1}, anc, "p", nil, "")
	if !st.italic || !st.inset {
		t.Errorf(".epigraph p failed: italic=%v inset=%v", st.italic, st.inset)
	}

	direct := []ancestor{{tag: "div", classes: []string{"box"}}}
	if !s.computeWithAncestors(style{size: 1}, direct, "p", nil, "").bold {
		t.Error("div.box > p should match direct child")
	}

	indirect := []ancestor{{tag: "div", classes: []string{"box"}}, {tag: "blockquote"}}
	if s.computeWithAncestors(style{size: 1}, indirect, "p", nil, "").bold {
		t.Error("div.box > p must not match non-direct grandchild")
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
