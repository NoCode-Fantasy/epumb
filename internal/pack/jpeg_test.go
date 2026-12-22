package pack

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"testing"
)

func generateNoiseJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for i := range img.Pix {
		img.Pix[i] = uint8(rand.IntN(256))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRecompressJPEG(t *testing.T) {
	data := generateNoiseJPEG(t)
	small, ok := recompressJPEG(data, 50)
	if !ok || len(small) >= len(data) {
		t.Fatal("expected recompressed JPEG to be smaller")
	}

	iccSegment := append([]byte{0xff, 0xd8, 0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	out, ok := recompressJPEG(append(iccSegment, data[2:]...), 50)
	if !ok || !bytes.HasPrefix(out, iccSegment) {
		t.Fatal("ICC color profile should be preserved")
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatal(err)
	}
}

func TestRecompressJPEGSkipsRotatedAndTinySavings(t *testing.T) {
	data := generateNoiseJPEG(t)

	// Build minimal APP1 Exif segment with Orientation = 6 (rotated).
	tiff := make([]byte, 22)
	copy(tiff[0:2], "II")
	binary.LittleEndian.PutUint16(tiff[2:4], 42)
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112) // Orientation tag
	binary.LittleEndian.PutUint16(tiff[12:14], 3)      // SHORT
	binary.LittleEndian.PutUint32(tiff[14:18], 1)
	binary.LittleEndian.PutUint16(tiff[18:20], 6) // rotate 90 CW

	exifPayload := append([]byte("Exif\x00\x00"), tiff...)
	app1 := make([]byte, 4+len(exifPayload))
	app1[0], app1[1] = 0xff, 0xe1
	binary.BigEndian.PutUint16(app1[2:4], uint16(2+len(exifPayload)))
	copy(app1[4:], exifPayload)

	rotated := append(append([]byte{0xff, 0xd8}, app1...), data[2:]...)
	if _, ok := recompressJPEG(rotated, 50); ok {
		t.Error("EXIF-rotated JPEG must not be recompressed")
	}

	// Solid-color JPEG compressed at quality 50 won't shrink >=10% when recompressed at quality 95.
	solid := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			solid.Set(x, y, color.RGBA{120, 140, 160, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, solid, &jpeg.Options{Quality: 50}); err != nil {
		t.Fatal(err)
	}
	if _, ok := recompressJPEG(buf.Bytes(), 95); ok {
		t.Error("JPEG with <10% savings must keep original")
	}

	// Invalid bytes return false.
	if _, ok := recompressJPEG([]byte("not a jpeg"), 80); ok {
		t.Error("invalid JPEG should return false")
	}
}

func TestJPEGMetaHandlesFFFillBytes(t *testing.T) {
	data := generateNoiseJPEG(t)

	// Insert multiple 0xFF fill bytes before APP2 (ICC) and APP1 (EXIF Orientation = 6).
	iccSeg := append([]byte{0xff, 0xff, 0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	withICC := append(append([]byte{0xff, 0xd8}, iccSeg...), data[2:]...)
	icc, rotated := jpegMeta(withICC)
	wantICC := append([]byte{0xff, 0xe2, 0, 14}, "ICC_PROFILE\x00"...)
	if rotated || !bytes.Equal(icc, wantICC) {
		t.Fatalf("ICC with fill bytes: icc=%x rotated=%v, want %x false", icc, rotated, wantICC)
	}

	tiff := make([]byte, 22)
	copy(tiff[0:4], []byte{'I', 'I', 0x2a, 0x00})
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112)
	binary.LittleEndian.PutUint16(tiff[12:14], 3)
	binary.LittleEndian.PutUint32(tiff[14:18], 1)
	binary.LittleEndian.PutUint16(tiff[18:20], 6)
	exifPayload := append([]byte("Exif\x00\x00"), tiff...)
	app1 := make([]byte, 6+len(exifPayload))
	app1[0], app1[1], app1[2], app1[3] = 0xff, 0xff, 0xff, 0xe1
	binary.BigEndian.PutUint16(app1[4:6], uint16(2+len(exifPayload)))
	copy(app1[6:], exifPayload)

	rotatedBytes := append(append([]byte{0xff, 0xd8}, app1...), data[2:]...)
	if _, ok := recompressJPEG(rotatedBytes, 50); ok {
		t.Error("EXIF-rotated JPEG with 0xFF fill bytes must not be recompressed")
	}

	// Bogus TIFF magic should not be treated as rotated.
	badTIFF := append([]byte(nil), tiff...)
	badTIFF[2] = 0x99
	if exifRotated(badTIFF) {
		t.Error("invalid TIFF magic should return false")
	}

	// Big-endian ("MM") EXIF Orientation = 3 (180 deg) must be detected as rotated.
	mmTIFF := make([]byte, 22)
	copy(mmTIFF[0:4], []byte{'M', 'M', 0x00, 0x2a})
	binary.BigEndian.PutUint32(mmTIFF[4:8], 8)
	binary.BigEndian.PutUint16(mmTIFF[8:10], 1)
	binary.BigEndian.PutUint16(mmTIFF[10:12], 0x0112)
	binary.BigEndian.PutUint16(mmTIFF[12:14], 3)
	binary.BigEndian.PutUint32(mmTIFF[14:18], 1)
	binary.BigEndian.PutUint16(mmTIFF[18:20], 3)
	if !exifRotated(mmTIFF) {
		t.Error("big-endian EXIF orientation 3 should be detected as rotated")
	}
	// Orientation = 1 (normal) is not rotated.
	binary.BigEndian.PutUint16(mmTIFF[18:20], 1)
	if exifRotated(mmTIFF) {
		t.Error("EXIF orientation 1 must not be treated as rotated")
	}
}
