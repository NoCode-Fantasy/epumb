package markdown

import (
	"slices"
	"strings"
	"testing"
)

func TestFrontmatterRoundTrip(t *testing.T) {
	input := `---
title: "Sample: Book"
subtitle: A Subtitle
author:
  - Alice Smith
  - Bob Jones
language: en
direction: rtl
series: Epic Saga
series_index: 2
date: 2020-05-01
tags:
  - Fantasy
  - "Sci-Fi: Space Opera"
description: |
  First paragraph.

  ---

  Second paragraph.
calibre:rating: 10
schema:accessMode: textual
a11y:certifiedBy: Tester
---

## Chapter 1

Hello.
`

	doc := ParseMD(input)
	if len(doc.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v", doc.Warn)
	}
	if doc.Meta.Get("title") != "Sample: Book" {
		t.Errorf("title = %q", doc.Meta.Get("title"))
	}
	if doc.Meta.Get("direction") != "rtl" {
		t.Errorf("direction = %q", doc.Meta.Get("direction"))
	}
	if !slices.Equal(doc.Meta.Values("author"), []string{"Alice Smith", "Bob Jones"}) {
		t.Errorf("author = %v", doc.Meta.Values("author"))
	}
	if !slices.Equal(doc.Meta.Values("tags"), []string{"Fantasy", "Sci-Fi: Space Opera"}) {
		t.Errorf("tags = %v", doc.Meta.Values("tags"))
	}
	wantDesc := "First paragraph.\n\n---\n\nSecond paragraph."
	if doc.Meta.Get("description") != wantDesc {
		t.Errorf("description = %q, want %q", doc.Meta.Get("description"), wantDesc)
	}
	if doc.Meta.Get("calibre:rating") != "10" {
		t.Errorf("calibre:rating = %q", doc.Meta.Get("calibre:rating"))
	}
	if doc.Meta.Get("schema:accessMode") != "textual" {
		t.Errorf("schema:accessMode = %q", doc.Meta.Get("schema:accessMode"))
	}
	if doc.Meta.Get("a11y:certifiedBy") != "Tester" {
		t.Errorf("a11y:certifiedBy = %q", doc.Meta.Get("a11y:certifiedBy"))
	}

	// Verify serialized frontmatter round-trips cleanly.
	var first, second strings.Builder
	WriteFrontmatter(&first, doc.Meta)
	reparsed := ParseMD(first.String() + "## Ch\n\nBody.\n")
	WriteFrontmatter(&second, reparsed.Meta)

	if first.String() != second.String() {
		t.Errorf("frontmatter round-trip unstable:\n%s\n---\n%s", first.String(), second.String())
	}
}

func TestFrontmatterInlineListAndFoldedScalar(t *testing.T) {
	input := "\ufeff---\r\n# comment line\r\ntitle: Folded Test\r\ntags: [Fantasy, \"Sci-Fi, Epic\", 'High Magic', 'It''s Fine']\r\ndescription: >\r\n  Line one\r\n  line two.\r\n\r\n  Second paragraph.\r\n---\r\n\r\n## One\r\n\r\nText.\r\n"
	doc := ParseMD(input)
	wantTags := []string{"Fantasy", "Sci-Fi, Epic", "High Magic", "It's Fine"}
	if !slices.Equal(doc.Meta.Values("tags"), wantTags) {
		t.Errorf("tags = %v, want %v", doc.Meta.Values("tags"), wantTags)
	}
	wantDesc := "Line one line two.\n\nSecond paragraph."
	if doc.Meta.Get("description") != wantDesc {
		t.Errorf("description = %q, want %q", doc.Meta.Get("description"), wantDesc)
	}
}

func TestFrontmatterQuotingEdgeCases(t *testing.T) {
	for _, val := range []string{"", " leading", "trailing ", "\u00a0nbsp", "has: colon", "#hash", "-dash", "quote\"here", "[list]"} {
		quoted := Quote(val)
		if got := Unquote(quoted); got != val {
			t.Errorf("Unquote(Quote(%q)) = %q (quoted=%s)", val, got, quoted)
		}
	}

	// Multiline values that parseBlockScalar would alter must fall back to quoted strings and round-trip stably.
	for _, val := range []string{"\n", "\n\n", "a\n", " a\nb", "\n\ta\nb", "a\n \nb", "a\r\nb", "a\n\nb"} {
		var first, second strings.Builder
		WriteFrontmatter(&first, Meta{"k": {val}})
		doc := ParseMD(first.String())
		if got := doc.Meta.Get("k"); got != val {
			t.Errorf("round-trip value %q -> got %q (yaml:\n%s)", val, got, first.String())
		}
		WriteFrontmatter(&second, doc.Meta)
		if first.String() != second.String() {
			t.Errorf("unstable frontmatter for %q:\n1: %q\n2: %q", val, first.String(), second.String())
		}
	}
}

func TestUnclosedFrontmatterWarns(t *testing.T) {
	doc := ParseMD("---\ntitle: T\n\n## Chapter\n\nText\n")
	if len(doc.Warn) != 1 || !strings.Contains(doc.Warn[0], "closing ---") {
		t.Errorf("expected a missing-closing-fence warning, got %v", doc.Warn)
	}
	if doc := ParseMD("---\ntitle: T\n---\n\n## Chapter\n"); len(doc.Warn) != 0 {
		t.Errorf("closed frontmatter should not warn, got %v", doc.Warn)
	}
}

func TestWriteFrontmatterSkipsUnsafeKeys(t *testing.T) {
	meta := Meta{
		"title":        {"Safe"},
		"ok:key":       {"val"},
		"bad key":      {"nope"},
		"evil\n---\n":  {"nope"},
		"---":          {"nope"},
		"trailing:":    {"nope"},
		"-list":        {"nope"},
		"#comment":     {"nope"},
		"colon: value": {"nope"},
	}
	var out strings.Builder
	WriteFrontmatter(&out, meta)
	reparsed := ParseMD(out.String() + "## Ch\n\nBody.\n")
	if len(reparsed.Warn) != 0 {
		t.Fatalf("unexpected warnings: %v\n%s", reparsed.Warn, out.String())
	}
	if reparsed.Meta.Get("title") != "Safe" || reparsed.Meta.Get("ok:key") != "val" {
		t.Errorf("valid keys lost: %+v", reparsed.Meta)
	}
	if strings.Contains(out.String(), "nope") {
		t.Errorf("unsafe keys should not be emitted:\n%s", out.String())
	}
}

func TestMetaSetAndClone(t *testing.T) {
	m := Meta{"author": {"Alice"}}
	m.Set("title", "Book")
	if m.Get("title") != "Book" {
		t.Fatalf("Set failed: %+v", m)
	}
	m.Set("title", "")
	if _, exists := m["title"]; exists {
		t.Fatalf("Set empty should delete key: %+v", m)
	}
	clone := m.Clone()
	clone.Add("author", "Bob")
	if len(m.Values("author")) != 1 {
		t.Errorf("mutating clone modified original: orig=%v clone=%v", m.Values("author"), clone.Values("author"))
	}
}
