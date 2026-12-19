package pack

import "testing"

func TestFontVariantItalicDetection(t *testing.T) {
	cases := map[string]string{
		"Merit.ttf": "normal", "Spirit.otf": "normal", "Fruit.ttf": "normal", "MERIT.ttf": "normal",
		"Book-Regular.ttf": "normal",
		"Book-Italic.ttf":  "italic", "Book-It.otf": "italic", "Book_it.otf": "italic",
		"X-BoldIt.otf": "italic", "X-LightIt.otf": "italic", "X-boldit.otf": "italic",
		"Book-Oblique.ttf": "italic",
	}
	for name, want := range cases {
		if _, got, _ := fontVariant(name); got != want {
			t.Errorf("fontVariant(%q) style = %s, want %s", name, got, want)
		}
	}
}
