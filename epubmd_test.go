package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"image"
	"image/jpeg"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sample = `## Bir[^1]

Metin ve _eğik_ **_kalın eğik_** sözcük, 5 \* 3 ve a\_b.\
\- satır kırmadan sonra liste sayılmaz

::: epigraph

Alıntı.

:::

\- tireli konuşma

- madde
- iki

| a | b |

* * *

---

### Alt

Son<sup>2</sup>.

`

func TestMarkdownRoundTrip(t *testing.T) {
	d := parseMD(sample)
	if len(d.Warn) != 0 {
		t.Fatal(d.Warn)
	}
	var b strings.Builder
	writeBlocks(&b, d.Blocks)
	again := parseMD(b.String())
	var c strings.Builder
	writeBlocks(&c, again.Blocks)
	if b.String() != c.String() {
		t.Errorf("kararsız:\n%s\n---\n%s", b.String(), c.String())
	}
	for _, want := range []string{"## Bir[^1]", "a\\_b.\\\n\\- satır", "\\- tireli", "::: epigraph", "- madde\n- iki\n", "Son<sup>2</sup>."} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("eksik %q:\n%s", want, b.String())
		}
	}
}

func TestParseWarnings(t *testing.T) {
	d := parseMD("_açık kaldı\n\n::: quote\n\nx\n")
	if len(d.Warn) != 2 {
		t.Errorf("2 uyarı beklenirdi: %v", d.Warn)
	}
}

func writeZip(t *testing.T, name string, files map[string]string) {
	t.Helper()
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	for n, data := range files {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, data)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func messyBook(encryption string) map[string]string {
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/b.opf"/></rootfiles></container>`,
		"O/b.opf": `<package><metadata><title>Deneme: Kitap</title><language>tr</language></metadata><manifest>
<item id="a" href="a.html" media-type="application/xhtml+xml"/><item id="c" href="c.html" media-type="application/xhtml+xml"/>
<item id="s" href="s.css" media-type="text/css"/></manifest><spine><itemref idref="c"/><itemref idref="a"/></spine></package>`,
		"O/s.css":  `.it{font-style:italic} .dc{float:left;font-weight:bold} .ep{margin:1em 2em;font-style:italic}`,
		"O/c.html": `<html><body><p>Telif hakkı</p></body></html>`,
		"O/a.html": `<html><head><title/></head><body><div class="ep"><p>Özdeyiş</p></div><h2>İLK</h2>
<p><a id="p1"/><span class="dc">B</span>ir <span class="it">eğik</span> söz<a href="#n1">1</a></p>
<p class="extract">Yeni sahne</p><aside id="n1"><p><a href="#x">1</a> Not metni</p></aside></body></html>`,
	}
	if encryption != "" {
		files["META-INF/encryption.xml"] = encryption
	}
	return files
}

func TestUnpackMessy(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "m.epub"), filepath.Join(dir, "m")
	writeZip(t, in, messyBook(""))
	opt := Options{Map: map[string]string{"extract": "break"}}
	if err := Unpack(in, out, opt); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, filepath.Join(out, "book.md"))
	want := "## İLK\n\n::: epigraph\n\nÖzdeyiş\n\n:::\n\nBir _eğik_ söz[^1]\n\n* * *\n\nYeni sahne\n\nTelif"
	want = strings.TrimSuffix(want, "\n\nTelif")
	if !strings.Contains(got, want) || !strings.Contains(got, "[^1]: Not metni") {
		t.Errorf("beklenmeyen çıktı:\n%s", got)
	}
	if Unpack(in, out, opt) == nil {
		t.Error("var olan book.md ezilmemeli")
	}
}

func TestDRMRejected(t *testing.T) {
	in := filepath.Join(t.TempDir(), "d.epub")
	writeZip(t, in, messyBook(`<encryption><EncryptedData><EncryptionMethod Algorithm="aes"/></EncryptedData></encryption>`))
	if _, err := OpenBook(in); err == nil {
		t.Error("DRM reddedilmeli")
	}
}

func noiseJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = uint8(rand.IntN(256))
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRecompress(t *testing.T) {
	data := noiseJPEG(t)
	small, ok := recompressJPEG(data, 50)
	if !ok || len(small) >= len(data) {
		t.Fatal("küçülmeliydi")
	}
	icc := append([]byte{0xff, 0xd8, 0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	out, ok := recompressJPEG(append(icc, data[2:]...), 50)
	if !ok || !bytes.HasPrefix(out, icc) {
		t.Fatal("renk profili korunmalı")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
}

func TestPack(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	dir := t.TempDir()
	src := filepath.Join(dir, "kitap")
	os.MkdirAll(filepath.Join(src, "images"), 0o755)
	os.MkdirAll(filepath.Join(src, "fonts"), 0o755)
	os.WriteFile(filepath.Join(src, "images/k.jpg"), noiseJPEG(t), 0o644)
	os.WriteFile(filepath.Join(src, "fonts/X-BoldIt.otf"), []byte("font"), 0o644)
	md := "---\ntitle: Ad & Soyad\nlanguage: tr\ncover: images/k.jpg\n---\n\n# Kısım\n\n" + sample + "[^1]: Not.\n"
	os.WriteFile(filepath.Join(src, "book.md"), []byte(md), 0o644)

	first, second := filepath.Join(dir, "1.epub"), filepath.Join(dir, "2.epub")
	for _, out := range []string{first, second} {
		if err := Pack(src, out, PackOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if readFile(t, first) != readFile(t, second) {
		t.Error("çıktı tekrarlanabilir değil")
	}

	z, err := zip.OpenReader(first)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if f := z.File[0]; f.Name != "mimetype" || f.Method != zip.Store {
		t.Error("mimetype ilk ve sıkıştırmasız olmalı")
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(r)
		r.Close()
		files[f.Name] = string(data)
		if strings.HasSuffix(f.Name, ".xhtml") || strings.HasSuffix(f.Name, ".opf") || strings.HasSuffix(f.Name, ".ncx") {
			d := xml.NewDecoder(bytes.NewReader(data))
			for {
				if _, err := d.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", f.Name, err)
				}
			}
		}
	}
	for _, n := range []string{"OEBPS/content.opf", "OEBPS/text/cover.xhtml", "OEBPS/text/toc.xhtml", "OEBPS/styles/style.css", "OEBPS/images/k.jpg", "OEBPS/fonts/X-BoldIt.otf"} {
		if _, ok := files[n]; !ok {
			t.Errorf("eksik dosya: %s", n)
		}
	}
	if !strings.Contains(files["OEBPS/text/toc.xhtml"], "<ol>\n<li><a href=\"cover.xhtml\">Ad &amp; Soyad</a></li>") {
		t.Error("ilk girdi kitap adı olmalı:\n" + files["OEBPS/text/toc.xhtml"])
	}
	if !strings.Contains(files["OEBPS/styles/style.css"], "font-weight: bold; font-style: italic") {
		t.Error("font kuralı eksik")
	}
}

func TestBackMatter(t *testing.T) {
	d := parseMD("## Harita\n\n# Kısım\n\n## 1\n\n## Sondeyiş\n\n## İsimler\n")
	promoteBackMatter(d.Blocks, "tr")
	var got []int
	for _, b := range d.Blocks {
		got = append(got, b.Level)
	}
	if want := []int{2, 1, 2, 1, 1}; !slices.Equal(got, want) {
		t.Errorf("seviyeler %v, beklenen %v", got, want)
	}
}

func FuzzParseMD(f *testing.F) {
	f.Add(sample)
	f.Add("---\n:::\n[^a]: [^a]\n# [^a]\n| _ |\n")
	f.Fuzz(func(t *testing.T, s string) {
		d := parseMD(s)
		newPacker(d).chapters()
		var b strings.Builder
		writeBlocks(&b, d.Blocks)
	})
}
