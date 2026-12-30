package handlers

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// exifSegment is an APP1 segment with an orientation tag and a fake GPS note.
func exifSegment(orientation uint16) []byte {
	tiff := []byte("II*\x00\x08\x00\x00\x00")
	tiff = binary.LittleEndian.AppendUint16(tiff, 1) // one entry
	tiff = binary.LittleEndian.AppendUint16(tiff, 0x0112)
	tiff = binary.LittleEndian.AppendUint16(tiff, 3) // SHORT
	tiff = binary.LittleEndian.AppendUint32(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, orientation)
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)
	tiff = append(tiff, []byte("GPS 43.2389N 76.8897E")...)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(payload)+2))
	return append(seg, payload...)
}

func TestJPEGMetadataRemovedAndTurnedUpright(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for x := 0; x < 40; x++ {
		for y := 0; y < 20; y++ {
			img.Set(x, y, color.RGBA{uint8(x * 6), 100, 50, 255})
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, nil)
	plain := buf.Bytes()
	comment := append([]byte{0xFF, 0xFE, 0, 9}, []byte("secret!")...)
	for _, tc := range []struct {
		orientation uint16
		w, h        int
	}{{1, 40, 20}, {6, 20, 40}, {3, 40, 20}} {
		tagged := append(append(append([]byte{}, plain[:2]...), exifSegment(tc.orientation)...), comment...)
		tagged = append(tagged, plain[2:]...)
		path := filepath.Join(t.TempDir(), "photo.jpg")
		os.WriteFile(path, tagged, 0644)
		if err := stripImageMetadata(path, "jpeg"); err != nil {
			t.Fatal(err)
		}
		out, _ := os.ReadFile(path)
		for _, secret := range []string{"GPS", "Exif", "secret!"} {
			if bytes.Contains(out, []byte(secret)) {
				t.Fatalf("orientation %d: %q still in the file", tc.orientation, secret)
			}
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
		if err != nil || cfg.Width != tc.w || cfg.Height != tc.h {
			t.Fatalf("orientation %d: %dx%d %v", tc.orientation, cfg.Width, cfg.Height, err)
		}
		if tc.orientation == 1 && !bytes.Equal(out[len(out)-200:], plain[len(plain)-200:]) {
			t.Fatal("an upright photo was re-encoded")
		}
	}
}

func pngChunk(kind string, data []byte) []byte {
	c := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	c = append(c, kind...)
	c = append(c, data...)
	return binary.BigEndian.AppendUint32(c, crc32.ChecksumIEEE(append([]byte(kind), data...)))
}

func TestPNGAndGIFMetadataRemoved(t *testing.T) {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewGray(image.Rect(0, 0, 3, 3)))
	data := buf.Bytes()
	// Insert text and Exif chunks after IHDR (8 + 25 bytes).
	tagged := append([]byte{}, data[:33]...)
	tagged = append(tagged, pngChunk("tEXt", []byte("Author\x00Akzhol"))...)
	tagged = append(tagged, pngChunk("eXIf", []byte("MM\x00*GPS"))...)
	tagged = append(tagged, data[33:]...)
	path := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(path, tagged, 0644)
	if err := stripImageMetadata(path, "png"); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if !bytes.Equal(out, data) {
		t.Fatal("PNG not restored to its chunks without metadata")
	}

	buf.Reset()
	pal := color.Palette{color.Black, color.White}
	anim := &gif.GIF{Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 2, 2), pal), image.NewPaletted(image.Rect(0, 0, 2, 2), pal)}, Delay: []int{10, 10}, LoopCount: 0}
	gif.EncodeAll(&buf, anim)
	g := buf.Bytes()
	// A comment block before the trailer.
	withComment := append(append([]byte{}, g[:len(g)-1]...), 0x21, 0xFE, 5, 'h', 'e', 'l', 'l', 'o', 0, 0x3B)
	path = filepath.Join(t.TempDir(), "a.gif")
	os.WriteFile(path, withComment, 0644)
	if err := stripImageMetadata(path, "gif"); err != nil {
		t.Fatal(err)
	}
	out, _ = os.ReadFile(path)
	if bytes.Contains(out, []byte("hello")) || !bytes.Equal(out, g) {
		t.Fatal("GIF comment kept or animation changed")
	}
	if decoded, err := gif.DecodeAll(bytes.NewReader(out)); err != nil || len(decoded.Image) != 2 {
		t.Fatalf("animation broken: %v", err)
	}
	// Garbage is refused.
	os.WriteFile(path, []byte("GIF89a....nonsense"), 0644)
	if stripImageMetadata(path, "gif") == nil {
		t.Fatal("broken GIF accepted")
	}
}
