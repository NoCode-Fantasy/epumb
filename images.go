// images.go: resim küçültme ve sıkıştırma yöntemi seçimi.
package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"image/color"
	"image/jpeg"
	"slices"
)

const maxPixels = 50_000_000

// bestMethod, deflate en az %2 kazandırıyorsa onu, yoksa Store seçer.
// EPUB yalnız bu iki yönteme izin verir.
func bestMethod(data []byte) uint16 {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return zip.Store
	}
	if _, err := w.Write(data); err != nil || w.Close() != nil {
		return zip.Store
	}
	if buf.Len() < len(data)*98/100 {
		return zip.Deflate
	}
	return zip.Store
}

// recompressJPEG kayıplıdır; en az %10 kazanç yoksa özgün dosya korunur.
// Renk profili (ICC) yeni dosyaya taşınır. EXIF döndürme ya da CMYK varsa
// dokunmaz (görünüm bozulur).
func recompressJPEG(data []byte, quality int) ([]byte, bool) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.ColorModel == color.CMYKModel || cfg.Width*cfg.Height > maxPixels {
		return nil, false
	}
	icc, rotated := jpegMeta(data)
	if rotated {
		return nil, false
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, false
	}
	out := slices.Concat(enc.Bytes()[:2], icc, enc.Bytes()[2:]) // SOI, profil, kalanı
	if len(out) > len(data)*9/10 {
		return nil, false
	}
	return out, true
}

// jpegMeta ICC profil segmentlerini ve EXIF döndürme bilgisini okur.
func jpegMeta(d []byte) (icc []byte, rotated bool) {
	for p := 2; p+4 <= len(d) && d[p] == 0xff && d[p+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(d[p+2:]))
		if n < 2 || p+2+n > len(d) {
			break
		}
		seg := d[p+4 : p+2+n]
		if d[p+1] == 0xe2 && bytes.HasPrefix(seg, []byte("ICC_PROFILE\x00")) {
			icc = append(icc, d[p:p+2+n]...)
		}
		if d[p+1] == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) && exifRotated(seg[6:]) {
			rotated = true
		}
		p += 2 + n
	}
	return icc, rotated
}

func exifRotated(t []byte) bool {
	if len(t) < 8 {
		return false
	}
	var bo binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		bo = binary.LittleEndian
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return false
	}
	for i := range int(bo.Uint16(t[off:])) {
		e := off + 2 + 12*i
		if e+12 > len(t) {
			return false
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			return bo.Uint16(t[e+8:]) > 1
		}
	}
	return false
}
