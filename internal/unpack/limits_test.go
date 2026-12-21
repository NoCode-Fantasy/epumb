package unpack

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestUnpackRejectsOversizedSpine(t *testing.T) {
	old := maxSpineBytes
	maxSpineBytes = 1 << 10
	t.Cleanup(func() { maxSpineBytes = old })

	dir := t.TempDir()
	inPath := filepath.Join(dir, "big.epub")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/>
<item id="b" href="b.html" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="a"/><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		// Each file fits on its own; together they exceed the budget.
		"O/a.html": `<html><body><p>` + strings.Repeat("a", 600) + `</p></body></html>`,
		"O/b.html": `<html><body><p>` + strings.Repeat("b", 600) + `</p></body></html>`,
	})

	_, err := Unpack(inPath, filepath.Join(dir, "out"), Options{})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected spine size error, got %v", err)
	}
}

func TestUnpackDuplicateSpineEntryCountedOnce(t *testing.T) {
	old := maxSpineBytes
	maxSpineBytes = 1 << 10
	t.Cleanup(func() { maxSpineBytes = old })

	dir := t.TempDir()
	inPath := filepath.Join(dir, "dup.epub")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="a"/><itemref idref="a"/></spine></package>`,
		"O/a.html": `<html><body><p>` + strings.Repeat("a", 600) + `</p></body></html>`,
	})

	if _, err := Unpack(inPath, filepath.Join(dir, "out"), Options{}); err != nil {
		t.Fatalf("duplicate spine entry should not count twice: %v", err)
	}
}

// Deeply nested markup must fail with an error, never overflow the stack in the recursive walkers.
func TestUnpackDeepNestingFailsGracefully(t *testing.T) {
	const depth = 100_000
	dir := t.TempDir()
	inPath := filepath.Join(dir, "deep.epub")
	writeTestZip(t, inPath, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>T</title></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"O/a.html": `<html><body>` + strings.Repeat("<div>", depth) + "x" + strings.Repeat("</div>", depth) + `</body></html>`,
	})

	_, err := Unpack(inPath, filepath.Join(dir, "out"), Options{})
	if err == nil || !strings.Contains(err.Error(), "a.html") {
		t.Fatalf("expected parse error naming the file, got %v", err)
	}
}
