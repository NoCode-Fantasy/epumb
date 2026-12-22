// fonts.go: Base stylesheet, font discovery, family/variant matching, and @font-face CSS generation.
package pack

import (
	"epubmd/internal/epub"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// ============================================================================
// Base Stylesheet & Font Discovery
// ============================================================================

const baseCSS = `body { margin: 0 0.6em; }
p { margin: 0; text-indent: 1.3em; }
h1, h2, h3 { text-align: center; text-indent: 0; page-break-after: avoid; }
h1 { margin: 3em 0 2em; }
h2 { margin: 2em 0 1.5em; }
h1 + p, h2 + p, h3 + p, .break + p, .img + p, div + p, pre + p, li p { text-indent: 0; }
.break { text-align: center; text-indent: 0; margin: 1.2em 0; }
.img { text-align: center; text-indent: 0; margin: 0.8em 0; }
img { max-width: 100%; max-height: 100%; }
.epigraph, .quote { margin: 1em 2em; }
.epigraph { font-style: italic; }
.center, .right { margin: 1em 0; }
.center, .center p { text-align: center; text-indent: 0; }
.right, .right p { text-align: right; text-indent: 0; }
pre { margin: 1em 0; white-space: pre-wrap; font-family: monospace; font-size: 0.9em; }
code { font-family: monospace; }
table { margin: 1em auto; border-collapse: collapse; }
td, th { border: 1px solid; padding: 0.2em 0.5em; }
.cover { text-align: center; margin: 0; }
nav ol { list-style: none; }
.footnote { font-size: 0.85em; margin-top: 1em; }
`

var (
	lighterWeights = []string{
		"thin", "hairline", "extralight", "ultralight", "light", "medium",
		"semibold", "demibold", "extrabold", "ultrabold", "black", "heavy",
	}
	styleSuffixes = []string{
		"bolditalic", "boldoblique", "boldit", "semibold", "demibold", "extrabold", "ultrabold",
		"extralight", "ultralight", "hairline", "regular", "normal", "roman", "italic", "oblique",
		"medium", "light", "thin", "heavy", "black", "bold",
	}
	nonBodyHints = []string{"mono", "code", "courier", "consolas", "display", "decor", "ornament", "symbol", "emoji", "icon"}
)

// discoverFonts lists supported font files under fonts/ and rejects filenames with unsafe characters.
func discoverFonts(inputFS fs.FS) ([]string, error) {
	info, err := fs.Stat(inputFS, "fonts")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("could not access fonts directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("fonts exists but is not a directory")
	}
	entries, err := fs.ReadDir(inputFS, "fonts")
	if err != nil {
		return nil, fmt.Errorf("could not read fonts directory: %w", err)
	}
	var out []string
	for _, e := range entries {
		ext := path.Ext(e.Name())
		if e.IsDir() || epub.FontTypes[strings.ToLower(ext)] == "" {
			continue
		}
		if epub.SafeName(strings.TrimSuffix(e.Name(), ext))+ext != e.Name() {
			return nil, fmt.Errorf("font filename contains spaces or special characters: %s", e.Name())
		}
		out = append(out, e.Name())
	}
	return out, nil
}

// ============================================================================
// Font Family & Variant Matching
// ============================================================================

// fontFamily strips trailing style/weight suffixes to group font files by family stem.
func fontFamily(filename string) string {
	stem := strings.TrimRight(strings.ToLower(strings.TrimSuffix(filename, path.Ext(filename))), "-_")
	for changed := true; changed; {
		changed = false
		if strings.HasSuffix(stem, "-it") || strings.HasSuffix(stem, "_it") {
			if next := strings.TrimRight(stem[:len(stem)-3], "-_"); next != "" {
				stem, changed = next, true
				continue
			}
		}
		for _, suf := range styleSuffixes {
			if strings.HasSuffix(stem, suf) {
				if next := strings.TrimRight(stem[:len(stem)-len(suf)], "-_"); next != "" {
					stem, changed = next, true
					break
				}
			}
		}
	}
	return stem
}

// hasItalicAbbrev reports whether a font name ends in an "It" abbreviation of "Italic":
// "-It" / "_It", camelCase "BoldIt", or a weight word followed by "it" ("boldit").
// A bare trailing "it" is not enough: Merit, Spirit and Fruit are not italic fonts.
func hasItalicAbbrev(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "-it") || strings.HasSuffix(lower, "_it") {
		return true
	}
	if n := len(name); n > 2 && strings.HasSuffix(name, "It") && (name[n-3] < 'A' || name[n-3] > 'Z') {
		return true
	}
	for _, w := range append([]string{"bold", "regular", "book"}, lighterWeights...) {
		if strings.HasSuffix(lower, w+"it") {
			return true
		}
	}
	return false
}

// fontVariant infers CSS font-weight, font-style, and preference rank (0=regular/bold, 1=other weights).
func fontVariant(filename string) (weight, style string, rank int) {
	base := strings.TrimSuffix(filename, path.Ext(filename))
	stem := strings.ToLower(base)
	weight, style = "normal", "normal"
	if strings.Contains(stem, "bold") {
		weight = "bold"
	}
	if strings.Contains(stem, "italic") || strings.Contains(stem, "oblique") || hasItalicAbbrev(base) {
		style = "italic"
	}
	for _, w := range lighterWeights {
		if strings.Contains(stem, w) {
			return weight, style, 1
		}
	}
	return weight, style, 0
}

// fontCSS picks the primary body font family, selects one font file per weight/style slot, and returns @font-face CSS.
func (p *packer) fontCSS(fontFiles []string) (css string, used []string) {
	if len(fontFiles) == 0 {
		return "", nil
	}
	type slot struct{ weight, style string }
	fams := make([]string, len(fontFiles))
	slots := make([]slot, len(fontFiles))
	ranks := make([]int, len(fontFiles))

	famScore := map[string]int{}
	famSlots := map[string]map[slot]bool{}
	for i, name := range fontFiles {
		fam := fontFamily(name)
		w, s, r := fontVariant(name)
		fams[i], slots[i], ranks[i] = fam, slot{w, s}, r
		if famSlots[fam] == nil {
			famSlots[fam] = map[slot]bool{}
			famScore[fam] = 1000 - i // tie-break by first seen
			for _, h := range nonBodyHints {
				if strings.Contains(fam, h) {
					famScore[fam] -= 10000
					break
				}
			}
		}
		if !famSlots[fam][slots[i]] {
			famSlots[fam][slots[i]] = true
			famScore[fam] += 100
		}
		if w == "normal" && s == "normal" && r == 0 {
			famScore[fam] += 10
		}
	}

	chosen := fams[0]
	for _, fam := range fams[1:] {
		if famScore[fam] > famScore[chosen] {
			chosen = fam
		}
	}

	best := map[slot]int{}
	for i, sl := range slots {
		if fams[i] == chosen {
			if prev, ok := best[sl]; !ok || ranks[i] < ranks[prev] {
				best[sl] = i
			}
		}
	}

	var b strings.Builder
	for i, name := range fontFiles {
		if fams[i] != chosen {
			p.warn("fonts/%s skipped: belongs to secondary font family (using %q family for body text)", name, chosen)
			continue
		}
		if best[slots[i]] != i {
			p.warn("fonts/%s skipped: another font with the same weight/style is preferred (fonts/%s)", name, fontFiles[best[slots[i]]])
			continue
		}
		used = append(used, name)
		fmt.Fprintf(&b, "@font-face { font-family: \"book\"; font-weight: %s; font-style: %s; src: url(\"../fonts/%s\"); }\n",
			slots[i].weight, slots[i].style, name)
	}
	if b.Len() > 0 {
		b.WriteString("body { font-family: \"book\", serif; }\n")
	}
	return b.String(), used
}
