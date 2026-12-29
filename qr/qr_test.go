package qr

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestVersionsAndLimits(t *testing.T) {
	for n, want := range map[int]int{1: 1, 14: 1, 15: 2, 106: 6, 107: 7, 213: 10} {
		c, err := Encode(strings.Repeat("a", n))
		if err != nil || c.Size != want*4+17 {
			t.Fatalf("%d bytes: size %v err %v", n, c, err)
		}
	}
	if _, err := Encode(strings.Repeat("a", 214)); err != ErrTooLong {
		t.Fatal("expected ErrTooLong")
	}
}

// TestWritePNGs writes sample codes for an outside decoder when QR_OUT is set.
func TestWritePNGs(t *testing.T) {
	dir := os.Getenv("QR_OUT")
	if dir == "" {
		t.Skip("set QR_OUT to write sample images")
	}
	samples := []string{"HELLO", "otpauth://totp/Forum:tester?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=Forum&algorithm=SHA1&digits=6&period=30"}
	for _, n := range []int{20, 40, 60, 80, 100, 120, 150, 180, 213} {
		samples = append(samples, strings.Repeat("x", n-3)+"end")
	}
	for i, s := range samples {
		c, err := Encode(s)
		if err != nil {
			t.Fatal(err)
		}
		scale, n := 8, c.Size+8
		img := image.NewGray(image.Rect(0, 0, n*scale, n*scale))
		for y := 0; y < n*scale; y++ {
			for x := 0; x < n*scale; x++ {
				mx, my := x/scale-4, y/scale-4
				v := color.Gray{255}
				if mx >= 0 && my >= 0 && mx < c.Size && my < c.Size && c.Dark(mx, my) {
					v = color.Gray{0}
				}
				img.SetGray(x, y, v)
			}
		}
		f, _ := os.Create(filepath.Join(dir, strconv.Itoa(i)+".png"))
		png.Encode(f, img)
		f.Close()
		os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+".txt"), []byte(s), 0o644)
	}
}
