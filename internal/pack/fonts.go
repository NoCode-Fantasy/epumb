// fonts.go: Base stylesheet, font discovery, family/variant matching, and @font-face CSS generation.
package pack

import (
	"epubmd/internal/epub"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

const baseCSS = `body { margin: 0 0.6em; }
p { margin: 0; text-indent: 1.3em; }
h1, h2, h3 { text-align: center; text-indent: 0; page-break-after: avoid; }
h1 { margin: 3em 0 2em; }
h2 { margin: 2em 0 1.5em; }
h1 + p, h2 + p, h3 + p, .break + p, .img + p, div + p, li p { text-indent: 0; }
.break { text-align: center; text-indent: 0; margin: 1.2em 0; }
.img { text-align: center; text-indent: 0; margin: 0.8em 0; }
img { max-width: 100%; max-height: 100%; }
.epigraph, .quote { margin: 1em 2em; }
.epigraph { font-style: italic; }
.center, .right { margin: 1em 0; }
.center, .center p { text-align: center; text-indent: 0; }
.right, .right p { text-align: right; text-indent: 0; }
table { margin: 1em auto; border-collapse: collapse; }
td, th { border: 1px solid; padding: 0.2em 0.5em; }
.cover { text-align: center; margin: 0; }
nav ol { list-style: none; }
.footnote { font-size: 0.85em; margin-top: 1em; }
`

// lighterWeights are name fragments of weights other than Regular/Bold. They are still mapped
// onto the "normal"/"bold" slots (the book uses a single family), but lose against a plain
// Regular/Bold file competing for the same slot.
var lighterWeights = []string{
	"thin", "hairline", "extralight", "ultralight", "light", "medium",
	"semibold", "demibold", "extrabold", "ultrabold", "black", "heavy",
}

// styleSuffixes are stripped from the end of a font filename stem to infer its family prefix.
var styleSuffixes = []string{
	"bolditalic", "boldoblique", "boldit",
	"semibold", "demibold", "extrabold", "ultrabold", "extralight", "ultralight", "hairline",
	"regular", "normal", "roman", "italic", "oblique",
	"medium", "light", "thin", "heavy", "black", "bold",
}

var nonBodyFamilyHints = []string{
	"mono", "code", "courier", "consolas", "display", "decor", "ornament", "symbol", "emoji", "icon",
}

// discoverFonts lists supported font files under fonts/ and rejects filenames with unsafe characters.
func discoverFonts(inputFS fs.FS) ([]string, error) {
	dirEntries, err := fs.ReadDir(inputFS, "fonts")
	if err != nil {
		return nil, nil
	}

	var fontFiles []string
	for _, entry := range dirEntries {
		if entry.IsDir() {
			continue
		}
		ext := path.Ext(entry.Name())
		if epub.FontTypes[strings.ToLower(ext)] == "" {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ext)
		if epub.SafeName(stem)+ext != entry.Name() {
			return nil, fmt.Errorf("font filename contains spaces or special characters: %s", entry.Name())
		}
		fontFiles = append(fontFiles, entry.Name())
	}
	return fontFiles, nil
}

// fontFamily extracts a normalized family key from a font filename (e.g. "Literata-BoldIt.ttf" -> "literata").
func fontFamily(filename string) string {
	stem := strings.ToLower(strings.TrimSuffix(filename, path.Ext(filename)))
	stem = strings.TrimRight(stem, "-_")

	changed := true
	for changed {
		changed = false
		if strings.HasSuffix(stem, "-it") || strings.HasSuffix(stem, "_it") {
			if next := strings.TrimRight(stem[:len(stem)-3], "-_"); next != "" {
				stem = next
				changed = true
				continue
			}
		}
		for _, suffix := range styleSuffixes {
			if strings.HasSuffix(stem, suffix) {
				if next := strings.TrimRight(stem[:len(stem)-len(suffix)], "-_"); next != "" {
					stem = next
					changed = true
					break
				}
			}
		}
	}
	return stem
}

func isBodyFontFamily(family string) bool {
	for _, hint := range nonBodyFamilyHints {
		if strings.Contains(family, hint) {
			return false
		}
	}
	return true
}

// fontVariant infers the CSS weight and style of a font from its filename. rank orders files that
// compete for the same weight/style slot (lower wins): "Regular" beats "Light"/"Medium".
func fontVariant(filename string) (weight, style string, rank int) {
	stem := strings.ToLower(strings.TrimSuffix(filename, path.Ext(filename)))
	weight, style = "normal", "normal"

	if strings.Contains(stem, "bold") {
		weight = "bold"
	}
	if strings.Contains(stem, "italic") || strings.Contains(stem, "oblique") || strings.HasSuffix(stem, "it") {
		style = "italic"
	}
	for _, name := range lighterWeights {
		if strings.Contains(stem, name) {
			rank = 1
			break
		}
	}
	return weight, style, rank
}

// fontCSS selects the primary body font family (when multiple families exist in fonts/), picks one
// font file per weight/style slot within that family, and generates @font-face rules for them.
func (p *Packer) fontCSS(fontFiles []string) (css string, used []string) {
	if len(fontFiles) == 0 {
		return "", nil
	}

	type variant struct{ weight, style string }
	type parsedFont struct {
		family string
		slot   variant
		rank   int
	}
	type familyStats struct {
		slots          map[variant]bool
		hasTrueRegular bool
		isBody         bool
		firstIdx       int
	}

	parsed := make([]parsedFont, len(fontFiles))
	families := map[string]*familyStats{}

	for i, filename := range fontFiles {
		fam := fontFamily(filename)
		weight, style, rank := fontVariant(filename)
		slot := variant{weight, style}
		parsed[i] = parsedFont{family: fam, slot: slot, rank: rank}

		st := families[fam]
		if st == nil {
			st = &familyStats{
				slots:    map[variant]bool{},
				isBody:   isBodyFontFamily(fam),
				firstIdx: i,
			}
			families[fam] = st
		}
		st.slots[slot] = true
		if weight == "normal" && style == "normal" && rank == 0 {
			st.hasTrueRegular = true
		}
	}

	// Pick the best family for body text: prefer body-suitable families covering the most weight/style slots.
	chosenFamily := ""
	betterFamily := func(a, b string) bool {
		sa, sb := families[a], families[b]
		if sa.isBody != sb.isBody {
			return sa.isBody
		}
		if len(sa.slots) != len(sb.slots) {
			return len(sa.slots) > len(sb.slots)
		}
		if sa.hasTrueRegular != sb.hasTrueRegular {
			return sa.hasTrueRegular
		}
		return sa.firstIdx < sb.firstIdx
	}
	for fam := range families {
		if chosenFamily == "" || betterFamily(fam, chosenFamily) {
			chosenFamily = fam
		}
	}

	best := map[variant]int{}
	bestRank := map[variant]int{}
	for i, f := range parsed {
		if f.family != chosenFamily {
			continue
		}
		if _, taken := best[f.slot]; !taken || f.rank < bestRank[f.slot] {
			best[f.slot], bestRank[f.slot] = i, f.rank
		}
	}

	var builder strings.Builder
	for i, filename := range fontFiles {
		f := parsed[i]
		if f.family != chosenFamily {
			p.warn("fonts/%s skipped: belongs to secondary font family (using %q family for body text)", filename, chosenFamily)
			continue
		}
		if best[f.slot] != i {
			p.warn("fonts/%s skipped: another font with the same weight/style is preferred (fonts/%s)", filename, fontFiles[best[f.slot]])
			continue
		}
		used = append(used, filename)
		fmt.Fprintf(&builder,
			"@font-face { font-family: \"book\"; font-weight: %s; font-style: %s; src: url(\"../fonts/%s\"); }\n",
			f.slot.weight, f.slot.style, filename)
	}

	if builder.Len() > 0 {
		builder.WriteString("body { font-family: \"book\", serif; }\n")
	}
	return builder.String(), used
}
