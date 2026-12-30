package handlers

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
)

// Photos carry metadata their owners rarely think about: the phone model,
// the time, and often the GPS position where they were taken. Every uploaded
// image is cleaned before anyone can download it. The pixels are kept as
// they are; only a JPEG that a camera stored sideways is turned upright and
// saved again, because its orientation lives in the metadata being removed.

var errBadImageData = errors.New("malformed image data")

// stripImageMetadata rewrites the file at path without metadata.
func stripImageMetadata(path, format string) error {
	name := filepath.FromSlash(path)
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	var clean []byte
	switch format {
	case "jpeg":
		clean, err = cleanJPEG(data)
	case "png":
		clean, err = cleanPNG(data)
	case "gif":
		clean, err = cleanGIF(data)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	if bytes.Equal(clean, data) {
		return nil
	}
	tmp := name + ".tmp"
	if err = os.WriteFile(tmp, clean, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// cleanJPEG drops APP1 (Exif, XMP), APP13 (Photoshop/IPTC) and comment
// segments. APP0 (JFIF), APP2 (colour profile) and APP14 (Adobe colour
// transform) stay, since they change how the picture looks.
func cleanJPEG(data []byte) ([]byte, error) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return nil, errBadImageData
	}
	out := make([]byte, 0, len(data))
	out = append(out, 0xFF, 0xD8)
	orientation := 1
	i := 2
	for {
		if i+4 > len(data) || data[i] != 0xFF {
			return nil, errBadImageData
		}
		marker := data[i+1]
		if marker == 0xFF { // fill byte
			i++
			continue
		}
		if marker == 0xD9 { // end of image without scan data
			out = append(out, data[i:]...)
			break
		}
		length := int(binary.BigEndian.Uint16(data[i+2:]))
		if length < 2 || i+2+length > len(data) {
			return nil, errBadImageData
		}
		segment := data[i : i+2+length]
		if marker == 0xDA {
			// Start of scan: the rest is compressed picture data.
			out = append(out, data[i:]...)
			break
		}
		drop := marker == 0xE1 || marker == 0xED || marker == 0xFE
		if marker == 0xE1 && bytes.HasPrefix(segment[4:], []byte("Exif\x00\x00")) {
			orientation = exifOrientation(segment[10:])
		}
		if !drop {
			out = append(out, segment...)
		}
		i += 2 + length
	}
	if orientation > 1 && orientation <= 8 {
		return uprightJPEG(out, orientation)
	}
	return out, nil
}

// exifOrientation reads tag 0x0112 from the first directory of TIFF data.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := int(order.Uint32(tiff[4:]))
	if offset < 8 || offset+2 > len(tiff) {
		return 1
	}
	count := int(order.Uint16(tiff[offset:]))
	for e := 0; e < count; e++ {
		p := offset + 2 + e*12
		if p+12 > len(tiff) {
			return 1
		}
		if order.Uint16(tiff[p:]) == 0x0112 {
			return int(order.Uint16(tiff[p+8:]))
		}
	}
	return 1
}

// uprightJPEG turns a picture as the orientation tag says and saves it again.
func uprightJPEG(data []byte, orientation int) ([]byte, error) {
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, orient(src, orientation), &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// orient applies an Exif orientation (2–8) to an image.
func orient(src image.Image, orientation int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	in := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(in, in.Bounds(), src, b.Min, draw.Src)
	ow, oh := w, h
	if orientation >= 5 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch orientation {
			case 2: // mirrored
				nx, ny = w-1-x, y
			case 3: // upside down
				nx, ny = w-1-x, h-1-y
			case 4: // upside down, mirrored
				nx, ny = x, h-1-y
			case 5: // transposed
				nx, ny = y, x
			case 6: // turned right
				nx, ny = h-1-y, x
			case 7: // transversed
				nx, ny = h-1-y, w-1-x
			case 8: // turned left
				nx, ny = y, w-1-x
			default:
				nx, ny = x, y
			}
			i, o := in.PixOffset(x, y), out.PixOffset(nx, ny)
			copy(out.Pix[o:o+4], in.Pix[i:i+4])
		}
	}
	return out
}

// cleanPNG drops text, time and Exif chunks.
func cleanPNG(data []byte) ([]byte, error) {
	const signature = "\x89PNG\r\n\x1a\n"
	if len(data) < 8 || string(data[:8]) != signature {
		return nil, errBadImageData
	}
	out := append(make([]byte, 0, len(data)), data[:8]...)
	for i := 8; i < len(data); {
		if i+12 > len(data) {
			return nil, errBadImageData
		}
		length := int(binary.BigEndian.Uint32(data[i:]))
		end := i + 12 + length
		if length < 0 || end > len(data) {
			return nil, errBadImageData
		}
		switch string(data[i+4 : i+8]) {
		case "tEXt", "zTXt", "iTXt", "eXIf", "tIME":
		default:
			out = append(out, data[i:end]...)
		}
		if string(data[i+4:i+8]) == "IEND" {
			break
		}
		i = end
	}
	return out, nil
}

// cleanGIF drops comment blocks and application blocks other than the one
// that makes an animation loop.
func cleanGIF(data []byte) ([]byte, error) {
	if len(data) < 13 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
		return nil, errBadImageData
	}
	i := 13
	if data[10]&0x80 != 0 { // global colour table
		i += 3 << (int(data[10]&0x07) + 1)
	}
	if i > len(data) {
		return nil, errBadImageData
	}
	out := append(make([]byte, 0, len(data)), data[:i]...)
	// subBlocks returns the end of a chain of data sub-blocks starting at p.
	subBlocks := func(p int) (int, error) {
		for {
			if p >= len(data) {
				return 0, errBadImageData
			}
			n := int(data[p])
			p++
			if n == 0 {
				return p, nil
			}
			p += n
		}
	}
	for i < len(data) {
		switch data[i] {
		case 0x3B: // trailer
			return append(out, 0x3B), nil
		case 0x21: // extension
			if i+2 > len(data) {
				return nil, errBadImageData
			}
			end, err := subBlocks(i + 2)
			if err != nil {
				return nil, err
			}
			keep := true
			switch data[i+1] {
			case 0xFE: // comment
				keep = false
			case 0xFF: // application
				id := ""
				if i+3+11 <= len(data) && data[i+2] == 11 {
					id = string(data[i+3 : i+3+11])
				}
				keep = id == "NETSCAPE2.0" || id == "ANIMEXTS1.0"
			}
			if keep {
				out = append(out, data[i:end]...)
			}
			i = end
		case 0x2C: // image
			if i+10 > len(data) {
				return nil, errBadImageData
			}
			p := i + 10
			if data[i+9]&0x80 != 0 { // local colour table
				p += 3 << (int(data[i+9]&0x07) + 1)
			}
			p++ // LZW minimum code size
			end, err := subBlocks(p)
			if err != nil {
				return nil, err
			}
			out = append(out, data[i:end]...)
			i = end
		default:
			return nil, errBadImageData
		}
	}
	// No trailer: keep what was read and end it properly.
	return append(out, 0x3B), nil
}
