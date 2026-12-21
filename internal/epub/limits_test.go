package epub

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckZipLimits(t *testing.T) {
	entry := func(size uint64) *zip.File {
		return &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: size}}
	}

	if err := checkZipLimits([]*zip.File{entry(10), entry(20)}, 2, 30); err != nil {
		t.Errorf("archive at the limits rejected: %v", err)
	}
	if err := checkZipLimits([]*zip.File{entry(1), entry(1), entry(1)}, 2, 100); err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Errorf("expected too-many-entries error, got %v", err)
	}
	if err := checkZipLimits([]*zip.File{entry(20), entry(11)}, 10, 30); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected too-large error, got %v", err)
	}
	// Declared sizes that wrap around uint64 must not sneak under the limit.
	if err := checkZipLimits([]*zip.File{entry(^uint64(0)), entry(2)}, 10, 1<<30); err == nil {
		t.Error("expected overflowing total to be rejected")
	}
}

func TestOpenBookRejectsTooManyEntries(t *testing.T) {
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="c.opf"/></rootfiles></container>`,
		"c.opf":                  `<package><metadata><title>T</title></metadata><manifest/><spine/></package>`,
	}
	for i := range MaxEntries {
		files[fmt.Sprintf("junk/%d", i)] = ""
	}
	epubPath := filepath.Join(t.TempDir(), "many.epub")
	writeZip(t, epubPath, files)

	book, err := OpenBook(epubPath)
	if err == nil {
		book.Close()
		t.Fatal("expected archive with too many entries to be rejected")
	}
	if !strings.Contains(err.Error(), "too many entries") {
		t.Errorf("unexpected error: %v", err)
	}
	// The zip handle must be released on rejection (os.Remove fails on Windows otherwise).
	if err := os.Remove(epubPath); err != nil {
		t.Errorf("archive still open after rejection: %v", err)
	}
}
