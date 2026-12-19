package unpack

import "testing"

func TestInsetMarginShorthand(t *testing.T) {
	sheet := NewSheet()
	sheet.Add(`
		.one   { margin: 2em }
		.two   { margin: 0 2em }
		.three { margin: 0 2em 1em }
		.four  { margin: 0 2em 0 2em }
		.left  { margin: 0 2em 0 0 }
		.none  { margin: 1em auto }`)

	cases := map[string]bool{"one": true, "two": true, "three": true, "four": true, "left": false, "none": false}
	for class, want := range cases {
		if got := sheet.Compute(Style{Size: 1}, "p", []string{class}, "").Inset; got != want {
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
	sheet := NewSheet()
	sheet.Add(`
		.epigraph p { font-style: italic; margin: 1em 2em }
		div.box > p { font-weight: bold }
	`)

	anc := []Ancestor{{Tag: "body"}, {Tag: "div", Classes: []string{"epigraph"}}}
	st := sheet.ComputeWithAncestors(Style{Size: 1}, anc, "p", nil, "")
	if !st.Italic || !st.Inset {
		t.Errorf(".epigraph p failed: italic=%v inset=%v", st.Italic, st.Inset)
	}

	direct := []Ancestor{{Tag: "div", Classes: []string{"box"}}}
	if !sheet.ComputeWithAncestors(Style{Size: 1}, direct, "p", nil, "").Bold {
		t.Error("div.box > p should match direct child")
	}

	indirect := []Ancestor{{Tag: "div", Classes: []string{"box"}}, {Tag: "blockquote"}}
	if sheet.ComputeWithAncestors(Style{Size: 1}, indirect, "p", nil, "").Bold {
		t.Error("div.box > p must not match non-direct grandchild")
	}
}

func TestImportantFlagIsIgnoredNotBreaking(t *testing.T) {
	sheet := NewSheet()
	sheet.Add(`.h { display: none !important } .b { font-weight: 700 ! important } .i { font-style: italic!important }`)

	if !sheet.Compute(Style{Size: 1}, "p", []string{"h"}, "").Hidden {
		t.Error("display: none !important should hide the element")
	}
	if !sheet.Compute(Style{Size: 1}, "p", []string{"b"}, "").Bold {
		t.Error("font-weight: 700 !important should be bold")
	}
	if !sheet.Compute(Style{Size: 1}, "p", []string{"i"}, "").Italic {
		t.Error("font-style: italic!important should be italic")
	}
}
