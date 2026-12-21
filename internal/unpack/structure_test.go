package unpack

import (
	"epubmd/internal/markdown"
	"slices"
	"strings"
	"testing"
)

func TestBackMatter(t *testing.T) {
	doc := markdown.ParseMD("## Map\n\n# Part\n\n## 1\n\n## Epilogue\n\n## Index\n")
	promoteBackMatter(doc.Blocks, "en")

	var levels []int
	for _, block := range doc.Blocks {
		levels = append(levels, block.Level)
	}
	want := []int{2, 1, 2, 1, 1}
	if !slices.Equal(levels, want) {
		t.Errorf("heading levels %v, expected %v", levels, want)
	}
}

func TestClassTokenMatchingNoFalsePositives(t *testing.T) {
	// Bug #3 regression: substring matching previously turned class="departure" into a Part (#)
	// and class="newsletter-body" into ::: quote.
	got, _ := unpackBody(t, `
<h2 class="departure">The Departure</h2><p>One.</p>
<h2 class="apartment">Apartment Four</h2><p>Two.</p>
<h2 class="partial">Partial Eclipse</h2><p>Three.</p>
<h2 class="part-title">Book One</h2><p>Four.</p>
<h2 class="part1">Book Two</h2><p>Five.</p>
<h2 class="Kısım">Üçüncü Kısım</h2><p>Six.</p>
<p class="newsletter-body">Weekly update text.</p>
<p class="unquoted">Normal prose.</p>
<p class="quote-box">Quoted text.</p>
<p class="letter-body">Dear friend,</p>
<p class="epigraph-text">An epigraph.</p>
`, nil)

	for _, want := range []string{
		"## The Departure\n",
		"## Apartment Four\n",
		"## Partial Eclipse\n",
		"# Book One\n",
		"# Book Two\n",
		"# Üçüncü Kısım\n",
		"::: quote\n\nQuoted text.\n\nDear friend,\n\n:::",
		"::: epigraph\n\nAn epigraph.\n\n:::",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{
		"\n# The Departure\n",
		"\n# Apartment Four\n",
		"\n# Partial Eclipse\n",
	} {
		if strings.Contains(got, bad) {
			t.Errorf("unexpected false-positive Part heading %q in:\n%s", bad, got)
		}
	}
	if strings.Contains(got, "::: quote\n\nWeekly update text.") || strings.Contains(got, "::: quote\n\nNormal prose.") {
		t.Errorf("newsletter-body/unquoted should not be wrapped in ::: quote:\n%s", got)
	}
}

func TestHeadingInlineFormattingPreserved(t *testing.T) {
	// Bug #4 regression: bold/italic/code/sup in headings preserved, while heading CSS default bold/italic ignored.
	got, _ := unpackBody(t, `<style>h2 { font-weight: bold; font-style: italic }</style>
<h2>The <em>Odyssey</em> and <strong>Iliad</strong> with <code>x</code><sup>2</sup></h2>
<p>First body paragraph.</p>
<h2>Plain Chapter</h2>
<p>Second body paragraph.</p>`, nil)

	if !strings.Contains(got, "## The _Odyssey_ and **Iliad** with `x`<sup>2</sup>\n") {
		t.Errorf("heading inline styles were lost:\n%s", got)
	}
	if !strings.Contains(got, "## Plain Chapter\n") {
		t.Errorf("CSS default bold/italic should not wrap plain heading:\n%s", got)
	}

	// Uniform CSS bold on a promoted <p> heading candidate is stripped; partial bold is kept.
	promoted, _ := unpackBody(t, `<style>p.big { font-size: 1.6em; font-weight: bold }</style>
<p class="big">Promoted Title</p>
<p>Body text.</p>`, nil)
	if !strings.Contains(promoted, "## Promoted Title\n") {
		t.Errorf("uniform CSS bold on promoted <p> heading should be stripped:\n%s", promoted)
	}
	partial, _ := unpackBody(t, `<style>p.big { font-size: 1.6em }</style>
<p class="big">Promoted <strong>Bold</strong> <em>Title</em></p>
<p>Body text.</p>`, nil)
	if !strings.Contains(partial, "## Promoted **Bold** _Title_\n") {
		t.Errorf("partial inline styles on promoted <p> heading should be preserved:\n%s", partial)
	}

	tblImg := []markdown.Block{{
		Kind: markdown.KindTable,
		Rows: [][][]markdown.Run{{{{Kind: markdown.RunImage, Src: "images/x.png"}}}},
	}}
	if !hasAnyImage(tblImg) {
		t.Error("hasAnyImage should detect images inside table cells")
	}
}
