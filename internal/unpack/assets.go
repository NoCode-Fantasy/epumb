// assets.go: Image registration, decorative image filtering, and image/font extraction.
package unpack

import (
	"bytes"
	"epubmd/internal/epub"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// registerImage resolves an image src relative to the current HTML file,
// assigns it a unique output name under images/, and returns that output path.
func (u *unpacker) registerImage(src string) string {
	// Skip empty, inline data URIs, and external URLs.
	if src == "" || strings.HasPrefix(src, "data:") || strings.Contains(src, "://") {
		return ""
	}

	archivePath, _ := epub.Resolve(u.currentFile, src)
	if existing, ok := u.images[archivePath]; ok {
		return existing
	}

	if _, ok := u.book.Files[archivePath]; !ok {
		u.warn = append(u.warn, "image not found: "+archivePath)
		return ""
	}

	ext := strings.ToLower(path.Ext(archivePath))
	stem := strings.TrimSuffix(path.Base(archivePath), path.Ext(archivePath))
	if archivePath == u.book.Cover {
		stem = "cover"
	}

	outName := "images/" + epub.UniqueName(u.usedNames, stem, ext)
	u.images[archivePath] = outName
	return outName
}

// isSmallImage returns true when an image's height is 80px or less (likely a small ornament).
func (u *unpacker) isSmallImage(src string) bool {
	archivePath, _ := epub.Resolve(u.currentFile, src)
	data, err := u.book.Read(archivePath)
	if err != nil {
		return false
	}

	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && config.Height <= 80
}

// writeReferencedImages writes every registered image that is still referenced in mdText.
func (u *unpacker) writeReferencedImages(mdText string) (int, error) {
	writtenCount := 0
	for archivePath, outName := range u.images {
		// Skip images that only appeared on removed pages.
		if !strings.Contains(mdText, outName) {
			continue
		}
		data, err := u.book.Read(archivePath)
		if err != nil {
			return writtenCount, err
		}
		if err := os.WriteFile(filepath.Join(u.outDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}
	return writtenCount, nil
}

// writeFonts extracts un-obfuscated embedded fonts into the fonts/ output directory.
// Obfuscated fonts cannot be reused cleanly without the original book's key, so they are skipped.
func (u *unpacker) writeFonts() (int, error) {
	writtenCount := 0
	seenLower := map[string]bool{}
	fontsDir := filepath.Join(u.outDir, "fonts")

	for _, fontPath := range u.book.Fonts {
		if u.book.Scrambled[fontPath] {
			u.warn = append(u.warn, "skipped obfuscated font: "+path.Base(fontPath))
			continue
		}

		data, err := u.book.Read(fontPath)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}

		ext := path.Ext(fontPath)
		stem := strings.TrimSuffix(path.Base(fontPath), ext)
		outName := epub.UniqueName(seenLower, stem, ext)

		if writtenCount == 0 {
			if err := os.MkdirAll(fontsDir, 0o755); err != nil {
				return writtenCount, err
			}
		}
		if err := os.WriteFile(filepath.Join(fontsDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}

	return writtenCount, nil
}
