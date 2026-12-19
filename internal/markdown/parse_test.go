package markdown

import (
	"slices"
	"strings"
	"testing"
)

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
			{{{Text: "Syntax"}}, {{Text: "Meaning"}}},
			{{{Text: "a | b", Code: true}}, {{Text: "bitwise a | b"}}},
			{{{Text: "x `|` y", Code: true}}, {{Text: "nested ticks"}}},
		},
	}}

	var out strings.Builder
	WriteBlocks(&out, blocks)
	gotMD := out.String()
	if !strings.Contains(gotMD, "| `a | b` | bitwise a \\| b |") {
		t.Errorf("unexpected table markdown:\n%s", gotMD)
	}

	reparsed := ParseMD(gotMD)
	if len(reparsed.Warn) != 0 || len(reparsed.Blocks) != 1 || len(reparsed.Blocks[0].Rows) != 3 {
		t.Fatalf("unexpected reparse: warn=%v blocks=%+v", reparsed.Warn, reparsed.Blocks)
	}
	cell := reparsed.Blocks[0].Rows[1][0]
	if !slices.Equal(cell, []Run{{Text: "a | b", Code: true}}) {
		t.Errorf("code cell corrupted on round-trip: %+v", cell)
	}
	nested := reparsed.Blocks[0].Rows[2][0]
	if !slices.Equal(nested, []Run{{Text: "x `|` y", Code: true}}) {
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
		{Text: "Use snake_case_var, foo__bar, Türkçe_değişken, and "},
		{Text: "foo_bar", I: true},
		{Text: "."},
	}
	if !slices.Equal(doc.Blocks[0].Runs, want) {
		t.Errorf("runs = %+v, want %+v", doc.Blocks[0].Runs, want)
	}

	// Intraword italic uses * so it round-trips cleanly alongside intraword _.
	inRuns := []Run{
		{Text: "un"},
		{Text: "believ", I: true},
		{Text: "able and Kitab"},
		{Text: "ı", I: true},
		{Text: " "},
		{Text: "normal", I: true},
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

func TestNestedBacktickCodeSpan(t *testing.T) {
	runs, unbalanced := ParseInline("see ``a ``` b`` end")
	if unbalanced {
		t.Fatal("expected balanced multi-backtick code span")
	}
	want := []Run{{Text: "see "}, {Text: "a ``` b", Code: true}, {Text: " end"}}
	if !slices.Equal(runs, want) {
		t.Errorf("runs = %+v, want %+v", runs, want)
	}
}
