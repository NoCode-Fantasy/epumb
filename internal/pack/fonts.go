// fonts.go: Base stylesheet, font discovery, variant matching, and @font-face CSS generation.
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
td { border: 1px solid; padding: 0.2em 0.5em; }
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

// fontCSS picks one font file per weight/style slot and generates @font-face rules for them.
// It returns the CSS and the files that are actually used; unused files are not packaged.
func (p *Packer) fontCSS(fontFiles []string) (css string, used []string) {
	type variant struct{ weight, style string }

	variants := make([]variant, len(fontFiles))
	best := map[variant]int{} // slot -> index into fontFiles of the preferred file
	bestRank := map[variant]int{}

	for i, filename := range fontFiles {
		weight, style, rank := fontVariant(filename)
		v := variant{weight, style}
		variants[i] = v
		if _, taken := best[v]; !taken || rank < bestRank[v] {
			best[v], bestRank[v] = i, rank
		}
	}

	var builder strings.Builder
	for i, filename := range fontFiles {
		v := variants[i]
		if best[v] != i {
			p.warn("fonts/%s skipped: another font with the same weight/style is preferred (fonts/%s)", filename, fontFiles[best[v]])
			continue
		}
		used = append(used, filename)
		fmt.Fprintf(&builder,
			"@font-face { font-family: \"book\"; font-weight: %s; font-style: %s; src: url(\"../fonts/%s\"); }\n",
			v.weight, v.style, filename)
	}

	if builder.Len() > 0 {
		builder.WriteString("body { font-family: \"book\", serif; }\n")
	}
	return builder.String(), used
}
