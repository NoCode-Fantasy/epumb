package unpack

import (
	"epumb/internal/markdown"
	"os"
	"path/filepath"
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

func TestCalibreBoilerplateTOCPartsRaisedCapAndColspan(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "cal.epub")
	outDir := filepath.Join(dir, "out")
	longProse := strings.Repeat("Uzun bir bölüm metni burada devam ediyor. ", 20)

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
		"content.opf": `<package version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:title>Sissoylu Matem Bantları</dc:title><dc:creator>Brandon Sanderson</dc:creator>
<dc:publisher>Akılçelen Kitaplar</dc:publisher><dc:language>tr</dc:language></metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  <item id="css" href="s.css" media-type="text/css"/>
  <item id="s0" href="index_split_000.html" media-type="application/xhtml+xml"/>
  <item id="s1" href="index_split_001.html" media-type="application/xhtml+xml"/>
  <item id="s2" href="index_split_002.html" media-type="application/xhtml+xml"/>
  <item id="s3" href="index_split_003.html" media-type="application/xhtml+xml"/>
  <item id="s4" href="index_split_004.html" media-type="application/xhtml+xml"/>
  <item id="s5" href="index_split_005.html" media-type="application/xhtml+xml"/>
  <item id="s6" href="index_split_006.html" media-type="application/xhtml+xml"/>
  <item id="s7" href="index_split_007.html" media-type="application/xhtml+xml"/>
  <item id="logo" href="logo.png" media-type="image/png"/>
  <item id="map" href="map.png" media-type="image/png"/>
</manifest>
<spine toc="ncx">
  <itemref idref="s0"/><itemref idref="s1"/><itemref idref="s2"/><itemref idref="s3"/>
  <itemref idref="s4"/><itemref idref="s5"/><itemref idref="s6"/><itemref idref="s7"/>
</spine></package>`,
		"toc.ncx": `<ncx><navMap>
  <navPoint id="p1"><navLabel><text>BİRİNCİ BÖLÜM</text></navLabel><content src="index_split_003.html"/>
    <navPoint id="c1"><navLabel><text>1</text></navLabel><content src="index_split_004.html"/></navPoint>
  </navPoint>
  <navPoint id="ep"><navLabel><text>SONDEYİŞ</text></navLabel><content src="index_split_005.html"/></navPoint>
  <navPoint id="aa"><navLabel><text>ARS ARCANUM</text></navLabel><content src="index_split_006.html"/>
    <navPoint id="aa1"><navLabel><text>ÜÇ METAL SANATI</text></navLabel><content src="index_split_007.html"/></navPoint>
  </navPoint>
</navMap></ncx>`,
		"s.css":    `.big { font-size: 1.5em } .cap { font-size: 2.4em; font-weight: bold } .itcap { font-size: 2em; font-weight: bold; font-style: italic } .it { font-style: italic }`,
		"logo.png": makePNG(t, 100, 50),
		"map.png":  makePNG(t, 200, 200),
		"index_split_000.html": `<html><head><link rel="stylesheet" href="s.css"/></head><body>
<p>AKILÇELEN KİTAPLAR</p><p>Copyright © 2016 Dragonsteel</p><p>© Türkçe yayım hakları Akılçelen Kitaplar’ındır.</p><p>ISBN: 978-605-2382-97-4</p></body></html>`,
		"index_split_001.html": `<html><head><link rel="stylesheet" href="s.css"/></head><body>
<p><img src="logo.png" alt="Logo"/></p><p class="big">BRANDON SANDERSON</p><p>Çeviri: Eralp Ersoy</p><p>2. Baskı</p></body></html>`,
		"index_split_002.html": `<html><body><p><img src="map.png" alt="World Map"/></p></body></html>`,
		"index_split_003.html": `<html><body><h1>BİRİNCİ BÖLÜM</h1></body></html>`,
		"index_split_004.html": `<html><head><link rel="stylesheet" href="s.css"/></head><body><h2>1</h2>
<p><span class="cap">W</span><span>insting</span> ` + longProse + `</p>
<p><span class="cap">“B</span><span>ak,” dedi.</span></p>
<p><span class="itcap">S</span><span class="it">anırım öyle.</span></p></body></html>`,
		"index_split_005.html": `<html><body><h1>SONDEYİŞ</h1><p>` + longProse + `</p></body></html>`,
		"index_split_006.html": `<html><body><h1>ARS ARCANUM</h1><h2>TABLO</h2>
<table><tr><td colspan="2">METAL</td><td>GÜÇ</td></tr><tr><td>Simge</td><td>Demir</td><td>Çeker</td></tr></table>
<p>` + longProse + `</p></body></html>`,
		"index_split_007.html": `<html><body><h2>ÜÇ METAL SANATI</h2><p>Detaylar.</p></body></html>`,
	})

	report, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.RemovedPages) != 2 {
		t.Errorf("expected 2 removed pages (copyright + title page), got %v", report.RemovedPages)
	}
	removed := readTestFile(t, filepath.Join(outDir, "removed.md"))
	if !strings.Contains(removed, "ISBN: 978-605-2382-97-4") || !strings.Contains(removed, "Çeviri: Eralp Ersoy") {
		t.Errorf("expected künye and inner title page in removed.md:\n%s", removed)
	}

	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"![World Map](images/map.png)",
		"# BİRİNCİ BÖLÜM\n",
		"Winsting Uzun",
		"“Bak,” dedi.",
		"_Sanırım öyle._",
		"\n# SONDEYİŞ\n",
		"\n# ARS ARCANUM\n",
		"\n### TABLO\n",
		"| METAL |  | GÜÇ |",
		"\n## ÜÇ METAL SANATI\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in book.md:\n%s", want, got)
		}
	}
	if strings.Contains(got, "BRANDON SANDERSON") || strings.Contains(got, "ISBN:") {
		t.Errorf("boilerplate leaked into book.md:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(outDir, "images", "logo.png")); !os.IsNotExist(err) {
		t.Error("logo.png from removed inner title page should not be extracted")
	}
}

func TestShortH1ChapterNotPromotedToPart(t *testing.T) {
	got, _ := unpackBody(t, `<h1>Short Chapter</h1><p>Only a few words here.</p>`, nil)
	if !strings.Contains(got, "## Short Chapter\n\nOnly a few words here.") {
		t.Errorf("short h1 chapter with body text should be ##, got:\n%s", got)
	}

	partOnly, _ := unpackBody(t, `<h1>Part One</h1><div class="epigraph"><p>Motto.</p></div>`, nil)
	if !strings.Contains(partOnly, "# Part One\n") {
		t.Errorf("heading-only h1 page (with epigraph) should stay #, got:\n%s", partOnly)
	}
}

func TestH3ChapterPromotedWhenInTOC(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "h3chap.epub")
	outDir := filepath.Join(dir, "out")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
		"content.opf": `<package version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>H3 Book</dc:title><dc:language>tr</dc:language></metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  <item id="p1" href="part.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c2" href="extra.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine toc="ncx"><itemref idref="p1"/><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
		"toc.ncx": `<ncx><navMap>
  <navPoint id="n1"><navLabel><text>1. KISIM</text></navLabel><content src="part.xhtml"/>
    <navPoint id="n2"><navLabel><text>BİRİNCİ BÖLÜM</text></navLabel><content src="ch1.xhtml"/></navPoint>
  </navPoint>
</navMap></ncx>`,
		"part.xhtml":  `<html><body><h2>1. KISIM</h2><p class="epigraph">Motto.</p></body></html>`,
		"ch1.xhtml":   `<html><body><h3>BİRİNCİ BÖLÜM</h3><p>Body.</p></body></html>`,
		"extra.xhtml": `<html><body><h3>Ara Not</h3><p>Unlisted section.</p></body></html>`,
	})
	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{"\n# 1. KISIM\n", "\n## BİRİNCİ BÖLÜM\n", "\n### Ara Not\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestInChapterNumberedHeadingsAndSplitPartTitles(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "locke.epub")
	outDir := filepath.Join(dir, "out")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
		"content.opf": `<package version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Locke</dc:title><dc:language>tr</dc:language></metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  <item id="p1" href="part.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="om" href="omni.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine toc="ncx"><itemref idref="p1"/><itemref idref="c1"/><itemref idref="om"/></spine></package>`,
		"toc.ncx": `<ncx><navMap>
  <navPoint id="n1"><navLabel><text>I. Kitap: Hırs</text></navLabel><content src="part.xhtml"/>
    <navPoint id="n2"><navLabel><text>Giriş: Çok Fazla Çalan Çocuk</text></navLabel><content src="ch1.xhtml"/></navPoint>
  </navPoint>
  <navPoint id="n3"><navLabel><text>Omni 1</text></navLabel><content src="omni.xhtml"/></navPoint>
</navMap></ncx>`,
		"part.xhtml": `<html><body><h1>I. KİTAP</h1><h1>HIRS</h1><div class="epigraph"><p>Epigraph.</p></div></body></html>`,
		"ch1.xhtml":  `<html><body><h1>GİRİŞ</h1><h1>ÇOK FAZLA ÇALAN ÇOCUK</h1><h1>1</h1><p>First.</p><h1>2</h1><p>Second.</p></body></html>`,
		"omni.xhtml": `<html><body><h2>Omni 1</h2><p>One.</p><h2>Omni 2</h2><p>Two.</p></body></html>`,
	})
	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"\n# I. Kitap: Hırs\n",
		"\n## Giriş: Çok Fazla Çalan Çocuk\n",
		"\n### 1\n",
		"\n### 2\n",
		"\n## Omni 1\n",
		"\n## Omni 2\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestCSSIndentSceneBreaks(t *testing.T) {
	got, _ := unpackBody(t, `<style>
.ind { text-indent: 1em; margin: 0 }
.noind { text-indent: 0; margin: 0 }
.spb { text-indent: 0; margin-top: 1.5em }
.epi { text-indent: 0; margin-top: 3em }
.sub { text-indent: 0; margin-left: 1em }
</style>
<h2>Chapter</h2>
<p class="epi">Chapter epigraph.</p>
<p class="spb">Opening paragraph.</p>
<p class="ind">First indented.</p>
<p class="ind">Second indented.</p>
<p class="noind">New scene after indented.</p>
<p class="noind">Second unindented (no break).</p>
<p class="spb">Consecutive spb break.</p>
<p class="spb">Another consecutive spb break.</p>
<p class="ind">Third indented.</p>
<p class="sub">Left-margined sub-item (no break).</p>
<p class="ind">Fourth indented.</p>
<blockquote><p class="ind">Quoted.</p></blockquote>
<p class="noind">After quote (no break).</p>
<p class="ind">Fifth indented.</p>
<p class="ind">Sixth indented.</p>
<p class="ind">Seventh indented.</p>
<p class="ind">Eighth indented.</p>
<p class="ind">Ninth indented.</p>
<p class="ind">Tenth indented.</p>
<p class="unknown">Unstyled class (no break).</p>
<h2>Appendix</h2>
<p class="spb">First entry.</p>
<p class="spb">Second entry.</p>
<p class="ind">Closing one.</p>
<p class="ind">Closing two.</p>`, nil)

	if count := strings.Count(got, "\n* * *\n"); count != 4 {
		t.Errorf("expected 4 CSS scene breaks, got %d:\n%s", count, got)
	}
	for _, want := range []string{
		"Chapter epigraph.\n\nOpening paragraph.",
		"Second indented.\n\n* * *\n\nNew scene after indented.\n\nSecond unindented (no break).\n\n* * *\n\nConsecutive spb break.\n\n* * *\n\nAnother consecutive spb break.",
		"First entry.\n\n* * *\n\nSecond entry.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	// Predominantly unindented section with an indented poem must not insert breaks.
	unindented, _ := unpackBody(t, `<style>
.ind { text-indent: 1em }
.plain { text-indent: 0 }
</style>
<h2>Prose</h2>
<p class="plain">One.</p>
<p class="ind">Poem 1.</p>
<p class="ind">Poem 2.</p>
<p class="plain">Back to prose.</p>
<p class="plain">Two.</p>
<p class="plain">Three.</p>`, nil)
	if strings.Contains(unindented, "* * *") {
		t.Errorf("predominantly unindented section should not get scene breaks:\n%s", unindented)
	}
}
