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
	input := `---
title: Folded Test
tags: [Fantasy, "Sci-Fi, Epic", 'High Magic']
description: >
  Line one
  line two.

  Second paragraph.
---

## One

Text.
`
	doc := ParseMD(input)
	wantTags := []string{"Fantasy", "Sci-Fi, Epic", "High Magic"}
	if !slices.Equal(doc.Meta.Values("tags"), wantTags) {
		t.Errorf("tags = %v, want %v", doc.Meta.Values("tags"), wantTags)
	}
	wantDesc := "Line one line two.\n\nSecond paragraph."
	if doc.Meta.Get("description") != wantDesc {
		t.Errorf("description = %q, want %q", doc.Meta.Get("description"), wantDesc)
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
