package markdown

import (
	"slices"
	"strings"
	"testing"
)

const sampleMarkdown = `## One[^1]

Text and _italic_ **_bold italic_** word, 5 \* 3 and a\_b.\
\- after a line break is not a list

::: epigraph

Quote.

:::

\- dashed dialogue

- item
- two

1. first
2. second

| a | b |

` + "```\nfunc main() {\n\tprintln(\"hi\")\n}\n```" + `

* * *

---

### Subheading with _italic_, **bold**, ` + "`code`" + `, and <sup>2</sup>

End<sup>2</sup><sub>3</sub><u>u</u>.

`

func TestMarkdownRoundTrip(t *testing.T) {
	doc := ParseMD(sampleMarkdown)
	if len(doc.Warn) != 0 {
		t.Fatal(doc.Warn)
	}

	var firstOut, secondOut strings.Builder
	WriteBlocks(&firstOut, doc.Blocks)
	reparsed := ParseMD(firstOut.String())
	if len(reparsed.Warn) != 0 {
		t.Fatalf("warnings on reparse: %v\n%s", reparsed.Warn, firstOut.String())
	}
	WriteBlocks(&secondOut, reparsed.Blocks)

	if firstOut.String() != secondOut.String() {
		t.Errorf("round-trip unstable:\n%s\n---\n%s", firstOut.String(), secondOut.String())
	}

	expectedSnippets := []string{
		"## One[^1]",
		"### Subheading with _italic_, **bold**, `code`, and <sup>2</sup>",
		"a\\_b.\\\n\\- after",
		"\\- dashed",
		"::: epigraph",
		"- item\n- two\n",
		"1. first\n2. second\n",
		"End<sup>2</sup><sub>3</sub><u>u</u>.",
	}
	for _, want := range expectedSnippets {
		if !strings.Contains(firstOut.String(), want) {
			t.Errorf("missing %q in:\n%s", want, firstOut.String())
		}
	}
}

func TestParseWarnings(t *testing.T) {
	doc := ParseMD("_unclosed\n\n::: quote\n\nx\n")
	if len(doc.Warn) != 2 {
		t.Errorf("expected 2 warnings, got: %v", doc.Warn)
	}
	doc2 := ParseMD(":::\n\n```\nunclosed\n")
	if len(doc2.Warn) != 2 {
		t.Errorf("expected 2 warnings (stray ::: and unclosed code), got: %v", doc2.Warn)
	}
	doc3 := ParseMD("`unclosed code\n")
	if len(doc3.Warn) != 1 {
		t.Errorf("expected 1 warning for unclosed backtick, got: %v", doc3.Warn)
	}
}

func TestMultilineInlineCodeNeverCorrupted(t *testing.T) {
	// Bug #2 regression: inline <code> containing newlines (before - item, # heading, 1. item, ---)
	// must collapse line breaks cleanly and never receive stray backslashes.
	for _, raw := range []string{
		"foo\n- bar",
		"foo\n# bar",
		"foo\n1. bar",
		"foo\r\n---\r\nbar",
		"foo\n\nbar",
	} {
		runs := Normalize([]Run{
			{Kind: RunText, Text: "see "},
			{Kind: RunCode, Text: raw},
			{Kind: RunText, Text: " here"},
		})
		md := InlineMD(runs)
		if strings.Contains(md, `\`) {
			t.Errorf("InlineMD(%q) introduced stray backslash: %q", raw, md)
		}
		if strings.Contains(md, "\n") {
			t.Errorf("InlineMD(%q) retained newline inside inline code: %q", raw, md)
		}
		doc := ParseMD(md + "\n")
		if len(doc.Warn) != 0 || len(doc.Blocks) != 1 {
			t.Fatalf("reparse(%q) failed: warn=%v blocks=%+v", md, doc.Warn, doc.Blocks)
		}
		if !slices.Equal(doc.Blocks[0].Runs, runs) {
			t.Errorf("round-trip mismatch for %q:\ngot  %+v\nwant %+v", raw, doc.Blocks[0].Runs, runs)
		}
	}
}

func TestHeadingInlineFormattingRoundTrip(t *testing.T) {
	// Bug #4 regression: bold, italic, underline, sup, sub, inline code, notes, and line breaks in headings.
	blocks := []Block{{
		Kind:  KindHeading,
		Level: 2,
		Runs: Normalize([]Run{
			{Kind: RunText, Text: "The "},
			{Kind: RunText, Style: StyleItalic, Text: "Odyssey"},
			{Kind: RunText, Text: " and "},
			{Kind: RunText, Style: StyleBold, Text: "Iliad"},
			{Kind: RunBreak},
			{Kind: RunText, Style: StyleUnderline, Text: "Part"},
			{Kind: RunText, Text: " "},
			{Kind: RunCode, Text: "main()"},
			{Kind: RunText, Style: StyleSup, Text: "2"},
			{Kind: RunNote, Note: "1"},
		}),
	}}

	var out strings.Builder
	WriteBlocks(&out, blocks)
	got := out.String()
	want := "## The _Odyssey_ and **Iliad** <u>Part</u> `main()`<sup>2</sup>[^1]\n\n"
	if got != want {
		t.Errorf("heading markdown = %q, want %q", got, want)
	}

	reparsed := ParseMD(got)
	if len(reparsed.Warn) != 0 || len(reparsed.Blocks) != 1 {
		t.Fatalf("reparse failed: warn=%v blocks=%+v", reparsed.Warn, reparsed.Blocks)
	}
	var out2 strings.Builder
	WriteBlocks(&out2, reparsed.Blocks)
	if out2.String() != got {
		t.Errorf("heading round-trip unstable:\n%q\nvs\n%q", out2.String(), got)
	}
}

func TestParagraphStartingWithTripleBacktickCodeSpan(t *testing.T) {
	// Hidden bug regression: a paragraph starting with ```a `` b``` must NOT be misparsed as a fenced code block.
	src := "```a `` b``` is inline code.\n"
	doc := ParseMD(src)
	if len(doc.Warn) != 0 || len(doc.Blocks) != 1 {
		t.Fatalf("unexpected parse: warn=%v blocks=%+v", doc.Warn, doc.Blocks)
	}
	if doc.Blocks[0].Kind != KindParagraph {
		t.Fatalf("expected paragraph, got %q: %+v", doc.Blocks[0].Kind, doc.Blocks[0])
	}
	wantRuns := []Run{
		{Kind: RunCode, Text: "a `` b"},
		{Kind: RunText, Text: " is inline code."},
	}
	if !slices.Equal(doc.Blocks[0].Runs, wantRuns) {
		t.Errorf("runs = %+v, want %+v", doc.Blocks[0].Runs, wantRuns)
	}

	// Verify after a hard break as well: guardBlockStart must NOT prepend \ to ```.
	withBreak := Normalize([]Run{
		{Kind: RunText, Text: "line1"},
		{Kind: RunBreak},
		{Kind: RunCode, Text: "a `` b"},
		{Kind: RunText, Text: " after"},
	})
	md := InlineMD(withBreak)
	if strings.Contains(md, "\\```") {
		t.Errorf("guardBlockStart must not escape inline code span: %q", md)
	}
	reparsed := ParseMD(md + "\n")
	if len(reparsed.Warn) != 0 || len(reparsed.Blocks) != 1 || !slices.Equal(reparsed.Blocks[0].Runs, withBreak) {
		t.Errorf("round-trip after break failed:\nmd=%q\ngot=%+v\nwant=%+v", md, reparsed.Blocks, withBreak)
	}
}

func TestSeparateTablesDoNotMerge(t *testing.T) {
	src := "| a | b |\n| --- | --- |\n| 1 | 2 |\n\n| c | d |\n\n::: center\n\n| e | f |\n\n:::\n\n| g | h |\n"
	doc := ParseMD(src)
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}
	if len(doc.Blocks) != 4 {
		t.Fatalf("expected 4 separate tables, got %d: %+v", len(doc.Blocks), doc.Blocks)
	}
	for i, b := range doc.Blocks {
		if b.Kind != KindTable {
			t.Errorf("block %d kind = %q, want table", i, b.Kind)
		}
	}
	if len(doc.Blocks[0].Rows) != 2 || !doc.Blocks[0].Header {
		t.Errorf("table 0 unexpected rows/header: %+v", doc.Blocks[0])
	}
	if len(doc.Blocks[1].Rows) != 1 || doc.Blocks[1].Header {
		t.Errorf("table 1 unexpected rows/header: %+v", doc.Blocks[1])
	}

	var first, second strings.Builder
	WriteBlocks(&first, doc.Blocks)
	reparsed := ParseMD(first.String())
	if len(reparsed.Blocks) != 4 {
		t.Fatalf("round-trip merged tables: got %d blocks:\n%s", len(reparsed.Blocks), first.String())
	}
	WriteBlocks(&second, reparsed.Blocks)
	if first.String() != second.String() {
		t.Errorf("table round-trip unstable:\n%s\n---\n%s", first.String(), second.String())
	}
}

func TestTableCodeSpanWithPipeRoundTrip(t *testing.T) {
	blocks := []Block{{
		Kind:   KindTable,
		Header: true,
		Rows: [][][]Run{
			{{{Kind: RunText, Text: "Syntax"}}, {{Kind: RunText, Text: "Meaning"}}},
			{{{Kind: RunCode, Text: "a | b"}}, {{Kind: RunText, Text: "bitwise a | b"}}},
			{{{Kind: RunCode, Text: "x `|` y"}}, {{Kind: RunText, Text: "nested ticks"}}},
			{{{Kind: RunText, Text: ""}}, {{Kind: RunText, Text: "empty left"}}},
		},
	}}

	var out strings.Builder
	WriteBlocks(&out, blocks)
	gotMD := out.String()
	if !strings.Contains(gotMD, "| `a | b` | bitwise a \\| b |") {
		t.Errorf("unexpected table markdown:\n%s", gotMD)
	}

	reparsed := ParseMD(gotMD)
	if len(reparsed.Warn) != 0 || len(reparsed.Blocks) != 1 || len(reparsed.Blocks[0].Rows) != 4 {
		t.Fatalf("unexpected reparse: warn=%v blocks=%+v", reparsed.Warn, reparsed.Blocks)
	}
	cell := reparsed.Blocks[0].Rows[1][0]
	if !slices.Equal(cell, []Run{{Kind: RunCode, Text: "a | b"}}) {
		t.Errorf("code cell corrupted on round-trip: %+v", cell)
	}
	nested := reparsed.Blocks[0].Rows[2][0]
	if !slices.Equal(nested, []Run{{Kind: RunCode, Text: "x `|` y"}}) {
		t.Errorf("nested backtick code cell corrupted: %+v", nested)
	}
}

func TestIntrawordUnderscoresAndInlineItalic(t *testing.T) {
	// Human-typed snake_case and double underscores stay plain text without warnings.
	doc := ParseMD("Use snake_case_var, foo__bar, Türkçe_değişken, and _foo_bar_.\n")
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}
	want := []Run{
		{Kind: RunText, Text: "Use snake_case_var, foo__bar, Türkçe_değişken, and "},
		{Kind: RunText, Style: StyleItalic, Text: "foo_bar"},
		{Kind: RunText, Text: "."},
	}
	if !slices.Equal(doc.Blocks[0].Runs, want) {
		t.Errorf("runs = %+v, want %+v", doc.Blocks[0].Runs, want)
	}

	// Intraword italic uses * so it round-trips cleanly alongside intraword _.
	inRuns := []Run{
		{Kind: RunText, Text: "un"},
		{Kind: RunText, Style: StyleItalic, Text: "believ"},
		{Kind: RunText, Text: "able and Kitab"},
		{Kind: RunText, Style: StyleItalic, Text: "ı"},
		{Kind: RunText, Text: " "},
		{Kind: RunText, Style: StyleItalic, Text: "normal"},
	}
	md := InlineMD(inRuns)
	if md != "un*believ*able and Kitab*ı* _normal_" {
		t.Errorf("InlineMD = %q", md)
	}
	parsed, unbalanced := ParseInline(md)
	if unbalanced {
		t.Fatalf("unexpected unbalanced marker in %q", md)
	}
	if !slices.Equal(Normalize(parsed), inRuns) {
		t.Errorf("round-trip runs = %+v, want %+v", parsed, inRuns)
	}
}

func TestNestedBacktickCodeSpanAndCodeBlockFence(t *testing.T) {
	runs, unbalanced := ParseInline("see ``a ``` b`` end")
	if unbalanced {
		t.Fatal("expected balanced multi-backtick code span")
	}
	want := []Run{{Kind: RunText, Text: "see "}, {Kind: RunCode, Text: "a ``` b"}, {Kind: RunText, Text: " end"}}
	if !slices.Equal(runs, want) {
		t.Errorf("runs = %+v, want %+v", runs, want)
	}

	// Code block containing ``` must use a 4-backtick fence and round-trip verbatim.
	blocks := []Block{{Kind: KindCode, Code: "before\n```\ninside\n```\nafter"}}
	var out strings.Builder
	WriteBlocks(&out, blocks)
	if !strings.HasPrefix(out.String(), "````\n") {
		t.Fatalf("expected 4-backtick fence, got:\n%s", out.String())
	}
	reparsed := ParseMD(out.String())
	if len(reparsed.Warn) != 0 || len(reparsed.Blocks) != 1 || reparsed.Blocks[0].Code != blocks[0].Code {
		t.Errorf("fenced code round-trip failed: warn=%v blocks=%+v", reparsed.Warn, reparsed.Blocks)
	}
}

func TestNormalizeMergingAndTrimming(t *testing.T) {
	in := []Run{
		{Kind: RunBreak},
		{Kind: RunText, Text: "   hello   "},
		{Kind: RunText, Text: "   world "},
		{Kind: RunBreak},
		{Kind: RunText, Text: "  next  "},
		{Kind: RunCode, Text: "a"},
		{Kind: RunCode, Text: "b"},
		{Kind: RunImage, Src: ""},
		{Kind: RunNote, Note: ""},
		{Kind: RunBreak},
	}
	got := Normalize(in)
	want := []Run{
		{Kind: RunText, Text: "hello world"},
		{Kind: RunBreak},
		{Kind: RunText, Text: "next "},
		{Kind: RunCode, Text: "ab"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Normalize:\ngot  %+v\nwant %+v", got, want)
	}
}

func TestAllStyleFlagsCombinationAndEscaping(t *testing.T) {
	all := StyleItalic | StyleBold | StyleUnderline | StyleSup | StyleSub | StyleStrike
	in := []Run{{Kind: RunText, Style: all, Text: `a*b_c~~d` + "`" + `e\f<g[^1]![h][x](y)`}}
	md := InlineMD(in)
	parsed, unbalanced := ParseInline(md)
	if unbalanced {
		t.Fatalf("unbalanced marker in %q", md)
	}
	if !slices.Equal(Normalize(parsed), in) {
		t.Errorf("style+escape round-trip failed:\nmd=%q\ngot=%+v\nwant=%+v", md, parsed, in)
	}
}

func TestStandaloneCRLineEndingsNormalized(t *testing.T) {
	src := "---\rtitle: Old Mac\rlanguage: en\r---\r\r## One\r\rPara 1.\r\rPara 2.\r"
	doc := ParseMD(src)
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}
	if doc.Meta.Get("title") != "Old Mac" || len(doc.Blocks) != 3 {
		t.Fatalf("unexpected parse: meta=%+v blocks=%+v", doc.Meta, doc.Blocks)
	}
	if PlainText(doc.Blocks[1].Runs) != "Para 1." || PlainText(doc.Blocks[2].Runs) != "Para 2." {
		t.Errorf("unexpected paragraphs: %+v", doc.Blocks)
	}
}

func TestEscapeAltRoundTripAndNoteContinuationsAndFenceWarnings(t *testing.T) {
	rawAlt := "Fig [1]\\a\nb]"
	imgMD := InlineMD([]Run{{Kind: RunImage, Src: "images/a.png", Alt: rawAlt}})
	parsed, unbalanced := ParseInline(imgMD)
	if unbalanced || len(parsed) != 1 || parsed[0].Alt != "Fig [1]\\a b]" {
		t.Errorf("alt round-trip failed: md=%q parsed=%+v unbalanced=%v", imgMD, parsed, unbalanced)
	}

	// Indented multi-paragraph footnote followed by block syntax terminates cleanly.
	doc := ParseMD("[^1]: First line.\n\n  Second paragraph.\n# Heading\n\n```\nunclosed code\n")
	wantNote := []Run{
		{Kind: RunText, Text: "First line."},
		{Kind: RunBreak},
		{Kind: RunText, Text: "Second paragraph."},
	}
	if !slices.Equal(doc.Notes["1"], wantNote) {
		t.Errorf("multi-paragraph footnote = %+v, want %+v", doc.Notes["1"], wantNote)
	}
	if len(doc.Blocks) != 2 || doc.Blocks[0].Kind != KindHeading || doc.Blocks[1].Kind != KindCode {
		t.Errorf("unexpected blocks after footnote: %+v", doc.Blocks)
	}
	warnText := strings.Join(doc.Warn, "\n")
	if !strings.Contains(warnText, "unclosed ``` code block") {
		t.Errorf("expected unclosed code fence warning, got %v", doc.Warn)
	}

	wrapDoc := ParseMD("::: quote\n\nUnclosed.\n\n:::\n:::\n")
	wrapWarn := strings.Join(wrapDoc.Warn, "\n")
	if !strings.Contains(wrapWarn, "unexpected closing :::") {
		t.Errorf("expected unexpected closing ::: warning, got %v", wrapDoc.Warn)
	}
}

func TestLinksStrikeQuoteListsAndHandEditWarnings(t *testing.T) {
	src := `#### Deep Heading

> Quoted line 1
> Quoted line 2

* Star one
  5. Nested start five
  6. Nested six
* Star two

See [Wiki](https://en.wikipedia.org/wiki/Foo_(bar)) and ~~strike~~ <s>s</s> <del>d</del>.
`
	doc := ParseMD(src)
	warnText := strings.Join(doc.Warn, "\n")
	if !strings.Contains(warnText, "heading level 4 is not supported") {
		t.Errorf("expected #### warning, got %v", doc.Warn)
	}
	if doc.Blocks[0].Kind != KindHeading || doc.Blocks[0].Level != 3 {
		t.Errorf("expected #### clamped to ###, got %+v", doc.Blocks[0])
	}
	if doc.Blocks[1].Kind != KindParagraph || doc.Blocks[1].Wrap != WrapQuote {
		t.Errorf("expected > quote block, got %+v", doc.Blocks[1])
	}
	if doc.Blocks[3].Kind != KindListItem || !doc.Blocks[3].Ordered || doc.Blocks[3].ListStart != 5 || doc.Blocks[3].ListDepth != 1 {
		t.Errorf("expected nested ordered list item starting at 5, got %+v", doc.Blocks[3])
	}

	var out strings.Builder
	WriteBlocks(&out, doc.Blocks)
	for _, want := range []string{
		"### Deep Heading",
		"::: quote\n\nQuoted line 1 Quoted line 2\n\n:::",
		"- Star one\n  5. Nested start five\n  6. Nested six\n- Star two",
		"[Wiki](https://en.wikipedia.org/wiki/Foo_(bar))",
		"~~strike~~ ~~s~~ ~~d~~",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}

	warnDoc := ParseMD("[bad](relative.html) and <span>html</span>\n")
	w := strings.Join(warnDoc.Warn, "\n")
	if !strings.Contains(w, "unsupported link URL") || !strings.Contains(w, "unsupported HTML tag <span>") {
		t.Errorf("expected warnings for unsupported link and HTML tag, got %v", warnDoc.Warn)
	}
}

func TestCommentsAndPlusParenLists(t *testing.T) {
	src := `<!-- top note -->

Before <!-- inline --> after and ` + "`<!-- inline code -->`" + `.

<!--
multi-line
note
--> Bu cümle kitabın parçası.

` + "```html\n<!-- kept in code -->\n```" + `

+ Plus one
  3) Nested paren three
  4) Nested paren four
+ Plus two

\+ literal plus

3\) literal paren

\<!-- literal escaped comment -->
`
	doc := ParseMD(src)
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}

	var out strings.Builder
	WriteBlocks(&out, doc.Blocks)
	got := out.String()
	for _, want := range []string{
		"Before after and `<!-- inline code -->`.",
		"Bu cümle kitabın parçası.",
		"<!-- kept in code -->",
		"- Plus one\n  3. Nested paren three\n  4. Nested paren four\n- Plus two",
		`\+ literal plus`,
		`3\) literal paren`,
		`\<!-- literal escaped comment -->`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"top note", "inline -->", "multi-line"} {
		if strings.Contains(got, bad) {
			t.Errorf("comment text %q leaked into output:\n%s", bad, got)
		}
	}

	// Unclosed comment warns without swallowing remaining text or chapters.
	unclosedInline := ParseMD("Hello <!-- unclosed")
	if len(unclosedInline.Warn) == 0 || !strings.Contains(unclosedInline.Warn[0], "unclosed <!-- comment") ||
		PlainText(unclosedInline.Blocks[0].Runs) != "Hello <!-- unclosed" {
		t.Errorf("unexpected unclosed inline comment parse: warn=%v blocks=%+v", unclosedInline.Warn, unclosedInline.Blocks)
	}
	unclosedBlock := ParseMD("<!-- unclosed block\n\n## Chapter 2\n\nKept text.\n")
	if len(unclosedBlock.Warn) == 0 || !strings.Contains(unclosedBlock.Warn[0], "unclosed <!-- comment") ||
		len(unclosedBlock.Blocks) != 3 || PlainText(unclosedBlock.Blocks[2].Runs) != "Kept text." {
		t.Errorf("unexpected unclosed block comment parse: warn=%v blocks=%+v", unclosedBlock.Warn, unclosedBlock.Blocks)
	}
}

func TestBlockRunLists(t *testing.T) {
	b := Block{
		Runs: []Run{{Kind: RunText, Text: "lead"}},
		Rows: [][][]Run{
			{{{Kind: RunText, Text: "r0c0"}}, {{Kind: RunText, Text: "r0c1"}}},
			{{{Kind: RunText, Text: "r1c0"}}, {{Kind: RunText, Text: "r1c1"}}},
		},
	}

	var got []string
	for runs := range b.RunLists() {
		got = append(got, PlainText(runs))
	}
	want := []string{"lead", "r0c0", "r0c1", "r1c0", "r1c1"}
	if len(got) != len(want) {
		t.Fatalf("got %d lists %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	count := 0
	for range b.RunLists() {
		count++
		break
	}
	if count != 1 {
		t.Fatalf("early break yielded %d times, want 1", count)
	}
}

func FuzzParseMD(f *testing.F) {
	f.Add(sampleMarkdown)
	f.Add("---\n:::\n[^a]: [^a]\n# [^a]\n| _ |\n")
	f.Add("```a `` b``` _x_ **y** `z\n- q`\n")
	f.Add("</sub>\n<u></u>\n")
	f.Add("*0 * *0*")
	f.Add("---\n0:\"\\n\"\n---")
	f.Add("|\n|----______")
	f.Add("> quote\n\n* item\n  5. nested\n\n[link](https://example.com) ~~strike~~ #### deep\n")
	f.Add("~~~  ~~")
	f.Add("\\~~~0~~")
	f.Add("~~\\\\\\~~~")
	f.Add("[ \\\\\\](http://0)")
	f.Add("\\[ _a_](http://0)")
	f.Add("\\[ [^1](http://0)")
	f.Add("*0[0](http://0)0*")
	f.Add("*0[1](http://0)2*y")
	f.Add("*\\![a](http://0)*")
	f.Add("[ ^0](http://\xd9])")
	f.Add("*[ ^0](http://0)*")
	f.Add("<!-- comment -->\n\n<!--\nmulti\n-->\n\n+ item\n  3) nested\n")
	f.Add("<!--\nnot\n--> trailing text\n")
	f.Fuzz(func(t *testing.T, s string) {
		doc := ParseMD(s)
		var out1, out2 strings.Builder
		WriteFrontmatter(&out1, doc.Meta)
		WriteBlocks(&out1, doc.Blocks)
		doc2 := ParseMD(out1.String())
		WriteFrontmatter(&out2, doc2.Meta)
		WriteBlocks(&out2, doc2.Blocks)
		if out1.String() != out2.String() {
			// Only assert stability when input had no warnings (valid markdown).
			if len(doc.Warn) == 0 && len(doc2.Warn) == 0 {
				t.Errorf("unstable round-trip for %q:\n1: %q\n2: %q", s, out1.String(), out2.String())
			}
		}
	})
}
