// media.go: Media MIME types, safe/unique filenames, zip compression selection, and JPEG recompression.
package epub

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"image/color"
	"image/jpeg"
	"slices"
	"strings"
	"unicode"
)

const maxImagePixels = 50_000_000

// ImageTypes maps supported EPUB image extensions to their MIME types.
var ImageTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// FontTypes maps supported EPUB font extensions to their MIME types.
var FontTypes = map[string]string{
	".otf":   "font/otf",
	".ttf":   "font/ttf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// SafeName restricts a filename stem to letters, digits, '-' and '_'.
func SafeName(s string) string {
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

// UniqueName builds a safe filename "<stem><ext>" (or "<stem>-N<ext>") that does not collide
// case-insensitively with any entry already recorded in used, and marks the chosen name as used.
func UniqueName(used map[string]bool, stem, ext string) string {
	safe := SafeName(stem)
	name := safe + ext
	for suffix := 2; used[strings.ToLower(name)]; suffix++ {
		name = fmt.Sprintf("%s-%d%s", safe, suffix, ext)
	}
	used[strings.ToLower(name)] = true
	return name
}

type byteCounter int

func (c *byteCounter) Write(p []byte) (int, error) {
	*c += byteCounter(len(p))
	return len(p), nil
}

// BestMethod selects zip.Deflate if it saves at least 2% over raw size, otherwise zip.Store.
// EPUB only allows Store and Deflate compression methods.
func BestMethod(data []byte) uint16 {
	var compressed byteCounter
	writer, err := flate.NewWriter(&compressed, flate.BestCompression)
	if err != nil {
		return zip.Store
	}
	if _, err := writer.Write(data); err != nil || writer.Close() != nil {
		return zip.Store
	}
	if int(compressed) < len(data)*98/100 {
		return zip.Deflate
	}
	return zip.Store
}

// RecompressJPEG performs lossy JPEG recompression at the given quality.
// It keeps the original file if savings are under 10%, or if the image is CMYK,
// exceeds maxImagePixels, or has EXIF orientation metadata (to avoid rotated output).
// Any embedded ICC color profile segments are preserved in the recompressed output.
func RecompressJPEG(data []byte, quality int) ([]byte, bool) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.ColorModel == color.CMYKModel || cfg.Width*cfg.Height > maxImagePixels {
		return nil, false
	}

	iccProfile, rotated := jpegMeta(data)
	if rotated {
		return nil, false
	}

	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}

	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, false
	}

	// Re-insert ICC profile right after the 2-byte JPEG SOI marker (0xFF 0xD8).
	encBytes := encoded.Bytes()
	out := slices.Concat(encBytes[:2], iccProfile, encBytes[2:])

	// Only keep recompressed JPEG if it shrinks by at least 10%.
	if len(out) > len(data)*9/10 {
		return nil, false
	}
	return out, true
}

// jpegMeta scans JPEG APP markers before Start-Of-Scan (0xFFDA) to extract ICC profile
// segments (APP2) and check if an EXIF orientation tag (APP1) rotates the image.
func jpegMeta(data []byte) (icc []byte, rotated bool) {
	pos := 2 // skip SOI marker
	for pos+4 <= len(data) && data[pos] == 0xff && data[pos+1] != 0xda {
		segLen := int(binary.BigEndian.Uint16(data[pos+2:]))
		if segLen < 2 || pos+2+segLen > len(data) {
			break
		}

		marker := data[pos+1]
		payload := data[pos+4 : pos+2+segLen]

		if marker == 0xe2 && bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00")) {
			icc = append(icc, data[pos:pos+2+segLen]...)
		}
		if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) && exifRotated(payload[6:]) {
			rotated = true
		}

		pos += 2 + segLen
	}
	return icc, rotated
}

// exifRotated checks TIFF IFD0 inside an EXIF payload for Orientation tag (0x0112) > 1.
func exifRotated(tiff []byte) bool {
	if len(tiff) < 8 {
		return false
	}

	var order binary.ByteOrder = binary.BigEndian
	if tiff[0] == 'I' {
		order = binary.LittleEndian
	}

	ifdOffset := int(order.Uint32(tiff[4:]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return false
	}

	entryCount := int(order.Uint16(tiff[ifdOffset:]))
	for i := range entryCount {
		entryPos := ifdOffset + 2 + 12*i
		if entryPos+12 > len(tiff) {
			return false
		}
		if order.Uint16(tiff[entryPos:]) == 0x0112 {
			return order.Uint16(tiff[entryPos+8:]) > 1
		}
	}
	return false
}
