// assets.go: resim ve font çıkarma.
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

func (u *unpacker) image(src string) string {
	if src == "" || strings.HasPrefix(src, "data:") || strings.Contains(src, "://") {
		return ""
	}
	p, _ := resolve(u.file, src)
	if name, ok := u.images[p]; ok {
		return name
	}
	if _, ok := u.book.Files[p]; !ok {
		u.warn = append(u.warn, "resim bulunamadı: "+p)
		return ""
	}
	ext := strings.ToLower(path.Ext(p))
	base := safeName(strings.TrimSuffix(path.Base(p), path.Ext(p)))
	if p == u.book.Cover {
		base = "cover"
	}
	name := "images/" + base + ext
	for i := 2; u.used[name]; i++ {
		name = fmt.Sprintf("images/%s-%d%s", base, i, ext)
	}
	u.images[p], u.used[name] = name, true
	return name
}

func (u *unpacker) small(src string) bool {
	p, _ := resolve(u.file, src)
	data, err := u.book.Read(p)
	if err != nil {
		return false
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && c.Height <= 80
}

// writeFonts gömülü fontları çıkarır; karıştırılmış olanlar kullanılamaz.
func (u *unpacker) writeFonts() (int, error) {
	n := 0
	seen := map[string]bool{}
	for _, f := range u.book.Fonts {
		if u.book.Scrambled[f] {
			u.warn = append(u.warn, "karıştırılmış (obfuscated) font atlandı: "+path.Base(f))
			continue
		}
		data, err := u.book.Read(f)
		if err != nil {
			u.warn = append(u.warn, err.Error())
			continue
		}
		ext := path.Ext(f)
		base := safeName(strings.TrimSuffix(path.Base(f), ext))
		name := base + ext
		for i := 2; seen[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		seen[strings.ToLower(name)] = true
		if err := os.MkdirAll(filepath.Join(u.out, "fonts"), 0o755); err != nil {
			return n, err
		}
		if err := os.WriteFile(filepath.Join(u.out, "fonts", name), data, 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// safeName dosya adını harf, rakam, - ve _ ile sınırlar.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	if s == "" {
		return "file"
	}
	return s
}
