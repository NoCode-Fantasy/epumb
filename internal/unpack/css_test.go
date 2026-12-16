package unpack

import "testing"

func TestInsetMarginShorthand(t *testing.T) {
	sheet := &Sheet{rules: map[string]declarations{}, classes: map[string]bool{}}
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

func TestParseLengthUnits(t *testing.T) {
	cases := map[string]float64{"1.5em": 1.5, "1.5rem": 1.5, "150%": 1.5, "24px": 1.5, "18pt": 1.5, "auto": 0}
	for in, want := range cases {
		if got := parseLength(in); got != want {
			t.Errorf("parseLength(%q) = %v, want %v", in, got, want)
		}
	}
}
