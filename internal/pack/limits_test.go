package pack

import (
	"archive/zip"
	"epubmd/internal/epub"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestReadLimited(t *testing.T) {
	fsys := fstest.MapFS{
		"small.txt": {Data: []byte("0123456789")},
		"big.txt":   {Data: []byte("0123456789A")},
	}
	if data, err := readLimited(fsys, "small.txt", 10); err != nil || string(data) != "0123456789" {
		t.Errorf("file at the limit: data=%q err=%v", data, err)
	}
	if _, err := readLimited(fsys, "big.txt", 10); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected too-large error, got %v", err)
	}
	if _, err := readLimited(fsys, "missing.txt", 10); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestPackRejectsZipWithTooManyEntries(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "input.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("book.md")
	fmt.Fprint(w, "---\ntitle: Many\n---\n\n## One\n\nHi.\n")
	for i := range epub.MaxEntries {
		if _, err := zw.Create(fmt.Sprintf("junk/%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	_, err = Pack(zipPath, filepath.Join(dir, "out.epub"), Options{})
	if err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("expected too-many-entries error, got %v", err)
	}
}
