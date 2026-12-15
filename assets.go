// assets.go: Image registration, decorative image filtering, and font extraction.
package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

// registerImage resolves an image src relative to the current HTML file,
// assigns it a unique output name under images/, and returns that output path.
func (u *unpacker) registerImage(src string) string {
	// Skip empty, inline data URIs, and external URLs
	if src == "" || strings.HasPrefix(src, "data:") || strings.Contains(src, "://") {
		return ""
	}

	archivePath, _ := resolve(u.currentFile, src)
	if existing, ok := u.images[archivePath]; ok {
		return existing
	}

	if _, ok := u.book.Files[archivePath]; !ok {
		u.warn = append(u.warn, "image not found: "+archivePath)
		return ""
	}

	ext := strings.ToLower(path.Ext(archivePath))
	base := safeName(strings.TrimSuffix(path.Base(archivePath), path.Ext(archivePath)))
	if archivePath == u.book.Cover {
		base = "cover"
	}

	// Ensure unique filename in images/ if different source folders share a filename
	outName := "images/" + base + ext
	for suffix := 2; u.usedNames[outName]; suffix++ {
		outName = fmt.Sprintf("images/%s-%d%s", base, suffix, ext)
	}

	u.images[archivePath] = outName
	u.usedNames[outName] = true
	return outName
}

// isSmallImage returns true when an image's height is 80px or less (likely a small ornament).
func (u *unpacker) isSmallImage(src string) bool {
	archivePath, _ := resolve(u.currentFile, src)
	data, err := u.book.Read(archivePath)
	if err != nil {
		return false
	}

	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && config.Height <= 80
}

// writeFonts extracts un-obfuscated embedded fonts into the fonts/ output directory.
// Obfuscated fonts cannot be reused cleanly without the original book's key, so they are skipped.
func (u *unpacker) writeFonts() (int, error) {
	writtenCount := 0
	seenLower := map[string]bool{}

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
		base := safeName(strings.TrimSuffix(path.Base(fontPath), ext))
		outName := base + ext
		for suffix := 2; seenLower[strings.ToLower(outName)]; suffix++ {
			outName = fmt.Sprintf("%s-%d%s", base, suffix, ext)
		}
		seenLower[strings.ToLower(outName)] = true

		fontsDir := filepath.Join(u.outDir, "fonts")
		if err := os.MkdirAll(fontsDir, 0o755); err != nil {
			return writtenCount, err
		}
		if err := os.WriteFile(filepath.Join(fontsDir, outName), data, 0o644); err != nil {
			return writtenCount, err
		}
		writtenCount++
	}

	return writtenCount, nil
}

// safeName restricts a filename stem to letters, digits, '-' and '_'.
func safeName(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)

	if cleaned == "" {
		return "file"
	}
	return cleaned
}
