package unpack

import (
	"archive/zip"
	"epumb/internal/epub"
	"epumb/internal/markdown"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func writeTestZip(t *testing.T, zipPath string, files map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func unpackBody(t *testing.T, body string, extraFiles map[string]string) (bookMD string, images []string) {
	t.Helper()
	dir := t.TempDir()
	inPath := filepath.Join(dir, "b.epub")
	outDir := filepath.Join(dir, "out")

	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title><language>tr</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"O/a.html": `<html><body>` + body + `</body></html>`,
	}
	maps.Copy(files, extraFiles)
	writeTestZip(t, inPath, files)

	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(outDir, "images")); err == nil {
		for _, e := range entries {
			images = append(images, strings.ToLower(e.Name()))
		}
	}
	return readTestFile(t, filepath.Join(outDir, "book.md")), images
}

func TestIndexAndCrossRefLinksDoNotLoseText(t *testing.T) {
	// Bug #1 regression: numeric links in an index or same-chapter cross-reference must NOT
	// rip the target paragraph out of the chapter and turn it into a footnote.
	dir := t.TempDir()
	inPath := filepath.Join(dir, "nonfiction.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><title>History</title><language>en</language></metadata>
<manifest>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="idx" href="index.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="idx"/></spine></package>`,
		"O/ch1.xhtml": `<html><body>
<h2>Chapter One</h2>
<p id="p12">Important historical paragraph referenced by the index.</p>
<p>See earlier <a href="#p12">12</a> for details.</p>
<p id="p15">Alpha <a id="mid"/>beta paragraph referenced mid-sentence.</p>
<p>Jump to <a href="#mid">15</a>.</p>
<p><span id="pg9" epub:type="pagebreak"></span>Page nine starts here.</p>
<p>Page link <a href="#pg9">9</a>.</p>
<p>Real footnote<a epub:type="noteref" href="#fn1">1</a>.</p>
<aside id="fn1" epub:type="footnote"><p><a href="#r1">1</a> Genuine note text.</p></aside>
</body></html>`,
		"O/index.xhtml": `<html><body>
<h2>Index</h2>
<p>Athens, <a href="ch1.xhtml#p12">12</a></p>
<p>Beta, <a href="ch1.xhtml#p15">15</a></p>
</body></html>`,
	})

	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"Important historical paragraph referenced by the index.",
		"Alpha beta paragraph referenced mid-sentence.",
		"Page nine starts here.",
		"Real footnote[^1].",
		"[^1]: Genuine note text.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[^2]:") {
		t.Errorf("index/cross-ref links must not create spurious footnotes:\n%s", got)
	}
}

func TestPlainBodyIndexSectionDoesNotLoseText(t *testing.T) {
	// Even without filename "index.xhtml" or epub:type="index", plain body paragraphs with
	// numeric links pointing to plain body paragraphs (no aside, no backlink, no note token)
	// must NOT be converted into footnotes.
	got, _ := unpackBody(t, `<h2>Topic</h2>
<p id="p1">First vital fact.</p>
<p id="p2">Second vital fact.</p>
<p>References: <a href="#p1">1</a>, <a href="#p2">2</a></p>`, nil)

	for _, want := range []string{"First vital fact.", "Second vital fact."} {
		if !strings.Contains(got, want) {
			t.Errorf("text lost:\n%s", got)
		}
	}
	if strings.Contains(got, "[^1]:") {
		t.Errorf("unexpected footnote created:\n%s", got)
	}
}

func TestSeparateEndnotesFileExtracted(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "notes.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="2.0"><metadata><title>Endnotes</title><language>en</language></metadata>
<manifest>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="nt" href="notes.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="nt"/></spine></package>`,
		"O/ch1.xhtml": `<html><body><h2>One</h2><p>Claim one<a id="r1" href="notes.xhtml#n1">1</a> and two<a href="notes.xhtml#note2">2</a>.</p></body></html>`,
		"O/notes.xhtml": `<html><body><h2>Notes</h2>
<p id="n1"><a href="ch1.xhtml#r1">1</a> Note with backlink.</p>
<p id="note2">Note in notes file without backlink.</p>
</body></html>`,
	})

	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"Claim one[^1] and two[^2].",
		"[^1]: Note with backlink.",
		"[^2]: Note in notes file without backlink.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "## Notes") {
		t.Errorf("emptied endnotes file should not leave a dangling ## Notes heading:\n%s", got)
	}
}

func TestExtractNotesDoesNotMutateDOM(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "pure.epub")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf":                `<package><metadata><title>Pure</title><language>en</language></metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`,
		"O/c1.xhtml":             `<html><body><h2>One</h2><p>Text<a href="#n1">1</a></p><aside id="n1"><p><a href="#r1">1</a> Note body with <code>x\ny</code>.</p></aside></body></html>`,
	})

	book, err := epub.OpenBook(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()

	u := &unpacker{
		book:       book,
		sheets:     map[string]*sheet{},
		images:     map[string]string{},
		usedNames:  map[string]bool{},
		unknown:    map[string]*classStat{},
		noteRefs:   map[*html.Node]string{},
		noteBodies: map[*html.Node]bool{},
	}
	docs, err := u.parseSpine()
	if err != nil {
		t.Fatal(err)
	}
	u.findNotes(docs)
	if len(u.noteList) != 1 {
		t.Fatalf("expected 1 note, got %d", len(u.noteList))
	}
	before := textOf(u.noteList[0].node)
	notes1 := u.extractNotes()
	notes2 := u.extractNotes()
	after := textOf(u.noteList[0].node)

	if before != after {
		t.Errorf("extractNotes mutated DOM text: before=%q after=%q", before, after)
	}
	if len(notes1) != 1 || len(notes2) != 1 || notes1[0].text != notes2[0].text {
		t.Errorf("extractNotes not idempotent: %+v vs %+v", notes1, notes2)
	}
	_ = markdown.Doc{}
	_ = docs
}

func TestUnpackNoteMarkersAndImageWithFootnote(t *testing.T) {
	got, images := unpackBody(t, `<h2>Bir</h2>
<p>A<a href="#n1">1</a> B<a href="#n2">2</a> C<a href="#n3">3</a> D<a href="#n4">4</a> E<a href="#n5">5</a> F<a href="#n6">6</a>.</p>
<p><img src="pic.jpg" alt="Pic"/><a epub:type="noteref" href="#n7">7</a></p>
<aside id="n1"><p>1914 yılında olmuştu.</p></aside>
<aside id="n2"><p><sup><a href="#r2">2</a></sup> Sup backlink.</p></aside>
<aside id="n3"><p><a href="#r3">3</a> Plain backlink.</p></aside>
<aside id="n4"><p>2. Dünya Savaşı sırasında.</p></aside>
<aside id="n5"><p><a href="#r5">5.</a> Noktalı geri bağlantı.</p></aside>
<aside id="n6"><p><a href="#r6">6</a>. Dışarıda nokta.</p></aside>
<aside id="n7"><p>Image caption note.</p></aside>`,
		map[string]string{"O/pic.jpg": "jpgbytes"})

	if !slices.Equal(images, []string{"pic.jpg"}) {
		t.Errorf("expected pic.jpg extracted, got %v", images)
	}
	for _, want := range []string{
		"![Pic](images/pic.jpg)[^7]",
		"[^1]: 1914 yılında olmuştu.",
		"[^2]: Sup backlink.",
		"[^3]: Plain backlink.",
		"[^4]: 2. Dünya Savaşı sırasında.",
		"[^5]: Noktalı geri bağlantı.",
		"[^6]: Dışarıda nokta.",
		"[^7]: Image caption note.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestUnpackFootnoteImagesTablesAndCode(t *testing.T) {
	got, images := unpackBody(t, `<h2>Tarih</h2>
<p>A<a href="#n1">1</a> B<a href="#n2">2</a> C<a href="#n3">3</a>.</p>
<aside id="n1"><p>Bakınız:</p><p><img src="fig.jpg" alt="Şema"/></p></aside>
<aside id="n2"><table><tr><th>Yıl</th><th>Olay</th></tr><tr><td>1914</td><td>Başlangıç</td></tr></table></aside>
<aside id="n3"><pre>line1
line2</pre></aside>`,
		map[string]string{"O/fig.jpg": "jpgbytes"})

	if !slices.Equal(images, []string{"fig.jpg"}) {
		t.Errorf("expected fig.jpg extracted, got %v", images)
	}
	for _, want := range []string{
		"[^1]: Bakınız:\\\n  ![Şema](images/fig.jpg)",
		"[^2]: Yıl | Olay\\\n  1914 | Başlangıç",
		"[^3]: `line1`\\\n  `line2`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestSameFileUnrelatedLinkIsNotBacklink(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Topic</h2>
<p id="p12">As shown in <a href="#fig3">Figure 3</a>, this paragraph is body text.</p>
<p id="fig3">Figure 3 caption.</p>
<p>Compare with <a href="#p12">12</a> above.</p>`, nil)

	if !strings.Contains(got, "this paragraph is body text.") {
		t.Errorf("body paragraph p12 was lost:\n%s", got)
	}
	if strings.Contains(got, "[^1]:") {
		t.Errorf("unrelated link #fig3 must not make p12 look like a footnote:\n%s", got)
	}
}

func TestRemovedPageFootnotesAndImagesDropped(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "orphan_note.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><title>Book</title><language>en</language></metadata>
<manifest>
  <item id="cp" href="copyright.xhtml" media-type="application/xhtml+xml"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="img" href="only_removed.jpg" media-type="image/jpeg"/>
</manifest>
<spine><itemref idref="cp"/><itemref idref="c1"/></spine></package>`,
		"O/copyright.xhtml":  `<html><body><p>Copyright<a epub:type="noteref" href="#n1">1</a>.</p><aside id="n1" epub:type="footnote"><p>Removed note <img src="only_removed.jpg" alt="x"/></p></aside></body></html>`,
		"O/ch1.xhtml":        `<html><body><h2>Chapter 1</h2><p>Main prose<a epub:type="noteref" href="#n2">1</a>.</p><aside id="n2" epub:type="footnote"><p>Kept note.</p></aside></body></html>`,
		"O/only_removed.jpg": "jpgbytes",
	})

	report, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Footnotes != 1 {
		t.Errorf("expected 1 kept footnote, got %d", report.Footnotes)
	}
	if report.Images != 0 {
		t.Errorf("expected 0 images extracted, got %d", report.Images)
	}
	if _, err := os.Stat(filepath.Join(outDir, "images")); !os.IsNotExist(err) {
		t.Errorf("images/ should not exist for removed-page footnote image")
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	if strings.Contains(got, "Removed note") {
		t.Errorf("orphan footnote from removed.md leaked into book.md:\n%s", got)
	}
	if !strings.Contains(got, "Kept note.") {
		t.Errorf("kept footnote missing from book.md:\n%s", got)
	}
}

func TestFootnotePreservesLineBreaks(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Notes</h2>
<p>Line<a epub:type="noteref" href="#n1">1</a>.</p>
<aside id="n1" epub:type="footnote"><p>First line<br/>Second line</p></aside>`, nil)
	if !strings.Contains(got, "[^1]: First line\\\n  Second line") {
		t.Errorf("footnote <br/> should be preserved as hard break:\n%s", got)
	}
}

func TestCrossFileSymbolBacklinkFootnote(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "sym_note.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="3.0"><metadata><title>Book</title><language>en</language></metadata>
<manifest>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="en" href="appendix.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="en"/></spine></package>`,
		"O/ch1.xhtml":      `<html><body><h2>Chapter 1</h2><p>Body<a href="appendix.xhtml#x1">1</a>.</p></body></html>`,
		"O/appendix.xhtml": `<html><body><p id="x1"><a href="ch1.xhtml#top">↑</a> Symbol backlink note.</p></body></html>`,
	})

	if _, err := Unpack(inPath, outDir, Options{}); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	if !strings.Contains(got, "[^1]: Symbol backlink note.") {
		t.Errorf("expected cross-file symbol backlink footnote:\n%s", got)
	}
}

func TestCalibreIndexSplitFootnotesAndDLBacklink(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "calibre.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
		"content.opf": `<package version="2.0"><metadata><dc:title>Kitap</dc:title><dc:language>tr</dc:language></metadata>
<manifest>
  <item id="s1" href="index_split_001.html" media-type="application/xhtml+xml"/>
  <item id="s2" href="index_split_002.html" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="s1"/><itemref idref="s2"/></spine></package>`,
		"index_split_001.html": `<html><body><h2>1</h2><p>Vindication<sup class="calibre1"><a id="back_note_1" href="index_split_002.html#note_1" class="noteref">1</a></sup> tabancası.</p></body></html>`,
		"index_split_002.html": `<html><body><h1>Notes</h1><dl id="note_1" class="footnote"><dt>[<a href="index_split_001.html#back_note_1">←1</a>]</dt><dd><p>İngilizcede intikam. (çn)</p></dd></dl></body></html>`,
	})

	report, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Footnotes != 1 {
		t.Errorf("expected 1 footnote from index_split_* book, got %d", report.Footnotes)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{"Vindication[^1] tabancası.", "[^1]: İngilizcede intikam. (çn)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Notes") || strings.Contains(got, "←1") {
		t.Errorf("dangling Notes heading or [←1] backlink leaked into book.md:\n%s", got)
	}
}

func TestNestedFootnotesPreserved(t *testing.T) {
	got, _ := unpackBody(t, `<h2>Chapter</h2>
<p>Body text<sup><a epub:type="noteref" role="doc-noteref" id="ref1" href="#fn1">1</a></sup>.</p>
<aside epub:type="footnote" role="doc-footnote" id="fn1"><p><a href="#ref1">1</a>. Outer note<sup><a epub:type="noteref" role="doc-noteref" id="ref2" href="#fn2">2</a></sup>.</p></aside>
<aside epub:type="footnote" role="doc-footnote" id="fn2"><p><a href="#ref2">2</a>. Inner note.</p></aside>`, nil)

	for _, want := range []string{
		"Body text[^1].",
		"[^1]: Outer note[^2].",
		"[^2]: Inner note.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Inner note.\n\n[^1]") {
		t.Errorf("inner footnote leaked into chapter body:\n%s", got)
	}
}

func TestMarkerOnlySiblingFootnotesExtracted(t *testing.T) {
	// 1. Cross-file backlink-only <p> followed by sibling <p> prose (flat & div-wrapped).
	dir := t.TempDir()
	inPath := filepath.Join(dir, "sibling_notes.epub")
	outDir := filepath.Join(dir, "out")

	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package version="2.0"><metadata><dc:title>SibNotes</dc:title><dc:language>tr</dc:language></metadata>
<manifest>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="dn" href="Dipnot.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="dn"/></spine></package>`,
		"O/ch1.xhtml": `<html><body><h2>Bir</h2><p>İlk<a id="k1" href="Dipnot.xhtml#a1">1</a> ve tekrar<a href="Dipnot.xhtml#a1">1</a> ve ikinci<a id="k2" href="Dipnot.xhtml#a2">2</a>.</p></body></html>`,
		"O/Dipnot.xhtml": `<html><body>
<p><a id="a1" href="ch1.xhtml#k1"><sup>[←]</sup></a></p>
<p class="notlar"><b>1.&#160;</b>Birinci dipnot metni.</p>
<div class="dipnot1">
  <p><a id="a2" href="ch1.xhtml#k2"><sup>[←]</sup></a></p>
  <p class="dipnot"><b>2.</b>İkinci dipnot metni.</p>
</div>
</body></html>`,
	})

	report, err := Unpack(inPath, outDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Footnotes != 2 {
		t.Errorf("expected 2 footnotes, got %d", report.Footnotes)
	}
	got := readTestFile(t, filepath.Join(outDir, "book.md"))
	for _, want := range []string{
		"İlk[^1] ve tekrar[^1] ve ikinci[^2].",
		"[^1]: Birinci dipnot metni.",
		"[^2]: İkinci dipnot metni.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "[←]") || strings.Contains(got, "\n**1.**") {
		t.Errorf("marker stub or footnote prose leaked into body:\n%s", got)
	}

	// 2. Same-file ABBYY-style marker-only <p> followed by sibling <p> prose, and dangling marker-only <p> ignored.
	got2, _ := unpackBody(t, `<h2>Bölüm</h2>
<p>Metin<a id="fn1"></a><sup><a href="#bm1">1</a></sup> ve boş<a id="fn2"></a><sup><a href="#bm2">2</a></sup>.</p>
<p><a id="bm1"><sup><a href="#fn1">1</a></sup></a></p>
<p><span>Aynı dosya dipnotu.</span></p>
<p><a id="bm2"><sup><a href="#fn2">2</a></sup></a></p>`, nil)

	if !strings.Contains(got2, "[^1]: Aynı dosya dipnotu.") {
		t.Errorf("missing same-file sibling footnote:\n%s", got2)
	}
	if strings.Contains(got2, "[^2]:") {
		t.Errorf("marker-only footnote without sibling prose must not emit stub:\n%s", got2)
	}
}
