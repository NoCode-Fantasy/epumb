// jpeg.go: Lossy JPEG recompression with ICC color profile preservation and EXIF rotation safety.
package pack

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/jpeg"
	"slices"
)

// ============================================================================
// JPEG Recompression
// ============================================================================

const maxImagePixels = 50_000_000

// recompressJPEG performs lossy JPEG recompression at the given quality.
// It keeps the original file if savings are under 10%, or if the image is CMYK,
// exceeds maxImagePixels, or has EXIF orientation metadata (to avoid rotated output).
// Any embedded ICC color profile segments are preserved in the recompressed output.
func recompressJPEG(data []byte, quality int) ([]byte, bool) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.ColorModel == color.CMYKModel || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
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

// ============================================================================
// APP Metadata Inspection (ICC & EXIF)
// ============================================================================

// jpegMeta scans JPEG APP markers before Start-Of-Scan (0xFFDA) to extract ICC profile
// segments (APP2) and check if an EXIF orientation tag (APP1) rotates the image.
func jpegMeta(data []byte) (icc []byte, rotated bool) {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
		return nil, false
	}
	pos := 2 // skip SOI marker
	for pos < len(data) {
		if data[pos] != 0xff {
			break
		}
		// Skip any repeated 0xFF fill bytes allowed before a marker code.
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos >= len(data) {
			break
		}
		marker := data[pos]
		pos++
		if marker == 0xda || marker == 0xd9 { // SOS or EOI
			break
		}
		// Standalone markers without a length field.
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if pos+2 > len(data) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[pos:]))
		if segLen < 2 || pos+segLen > len(data) {
			break
		}
		payload := data[pos+2 : pos+segLen]

		if marker == 0xe2 && bytes.HasPrefix(payload, []byte("ICC_PROFILE\x00")) {
			icc = append(icc, 0xff, 0xe2)
			icc = append(icc, data[pos:pos+segLen]...)
		}
		if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) && exifRotated(payload[6:]) {
			rotated = true
		}

		pos += segLen
	}
	return icc, rotated
}

// exifRotated checks TIFF IFD0 inside an EXIF payload for Orientation tag (0x0112) > 1.
func exifRotated(tiff []byte) bool {
	if len(tiff) < 8 {
		return false
	}

	var order binary.ByteOrder
	switch {
	case bytes.Equal(tiff[:4], []byte{'I', 'I', 0x2a, 0x00}):
		order = binary.LittleEndian
	case bytes.Equal(tiff[:4], []byte{'M', 'M', 0x00, 0x2a}):
		order = binary.BigEndian
	default:
		return false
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
