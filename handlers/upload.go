package handlers

import (
	"errors"
	"fmt"
	"forum/database"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxPostImageSize = 20 << 20
	maxPostImages    = database.MaxPostImages
	maxPostBodySize  = maxPostImages*maxPostImageSize + (1 << 20)
	// thumbnailSize is the longest side of a feed and gallery thumbnail.
	thumbnailSize = 480
)

const maxAvatarSize = 5 << 20

var errImageFormat = errors.New("Upload a valid PNG, JPEG, or GIF image of at most 40 megapixels")

// savePostImages stores the images chosen in the form's "image" field (one
// or several), each with a thumbnail. room is how many more the post may
// hold. Files already saved are removed again if a later one is refused.
func savePostImages(r *http.Request, room int) ([]database.PostImage, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	var headers []*multipart.FileHeader
	for _, h := range r.MultipartForm.File["image"] {
		if h.Size > 0 || h.Filename != "" {
			headers = append(headers, h)
		}
	}
	if len(headers) > room {
		return nil, fmt.Errorf("A post can have at most %d images", maxPostImages)
	}
	var saved []database.PostImage
	for _, h := range headers {
		path, err := saveImageHeader(h, maxPostImageSize, "Each image must be at most 20 MB")
		if err != nil {
			removeImages(saved)
			return nil, err
		}
		saved = append(saved, database.PostImage{Path: path, ThumbPath: makeThumbnail(path)})
	}
	return saved, nil
}

// removeImages deletes stored image files and their thumbnails.
func removeImages(images []database.PostImage) {
	for _, img := range images {
		for _, p := range []string{img.Path, img.ThumbPath} {
			if p != "" && strings.HasPrefix(p, "uploads/") && !strings.Contains(p, "..") {
				_ = os.Remove(filepath.FromSlash(p))
			}
		}
	}
}

func saveUploadedImage(r *http.Request, field string, maxSize int64, tooBig string) (string, error) {
	file, header, err := r.FormFile(field)
	if err == http.ErrMissingFile {
		return "", nil
	}
	if err != nil {
		return "", errors.New("Unable to read image")
	}
	file.Close()
	return saveImageHeader(header, maxSize, tooBig)
}

func saveImageHeader(header *multipart.FileHeader, maxSize int64, tooBig string) (string, error) {
	if header.Size > maxSize {
		return "", errors.New(tooBig)
	}
	file, err := header.Open()
	if err != nil {
		return "", errors.New("Unable to read image")
	}
	defer file.Close()
	config, format, err := image.DecodeConfig(file)
	if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 40000000 {
		return "", errImageFormat
	}
	ext := map[string]string{"png": ".png", "jpeg": ".jpg", "gif": ".gif"}[format]
	if ext == "" {
		return "", errors.New("Unsupported image format")
	}
	if _, err = file.Seek(0, 0); err != nil {
		return "", err
	}
	if err = os.MkdirAll("uploads", 0755); err != nil {
		return "", err
	}
	name := filepath.Join("uploads", randomToken()+ext)
	output, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(output, io.LimitReader(file, maxSize+1))
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return "", errors.New("Unable to save image")
	}
	// Location, camera and other metadata never reach other people.
	if err = stripImageMetadata(filepath.ToSlash(name), format); err != nil {
		_ = os.Remove(name)
		return "", errImageFormat
	}
	return filepath.ToSlash(name), nil
}

// makeThumbnail writes a small JPEG next to a large image and returns its
// path, or "" when the image is small already or cannot be read (the full
// image is shown then). Transparent areas become white.
func makeThumbnail(path string) string {
	f, err := os.Open(filepath.FromSlash(path))
	if err != nil {
		return ""
	}
	src, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return ""
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= thumbnailSize && h <= thumbnailSize {
		return ""
	}
	tw, th := thumbnailSize, h*thumbnailSize/w
	if h > w {
		tw, th = w*thumbnailSize/h, thumbnailSize
	}
	tw, th = max(tw, 1), max(th, 1)
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	// Each output pixel averages a 4×4 grid of samples from its area: much
	// cheaper than reading every source pixel of a 40-megapixel photo.
	const grid = 4
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			var r, g, bl, n uint32
			for sy := 0; sy < grid; sy++ {
				py := b.Min.Y + ((y*grid+sy)*h+h/2)/(th*grid)
				for sx := 0; sx < grid; sx++ {
					px := b.Min.X + ((x*grid+sx)*w+w/2)/(tw*grid)
					cr, cg, cb, ca := src.At(min(px, b.Max.X-1), min(py, b.Max.Y-1)).RGBA()
					// Composite on white so transparent PNGs look right.
					white := 0xffff - ca
					r += cr + white
					g += cg + white
					bl += cb + white
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 0xff})
		}
	}
	name := strings.TrimSuffix(path, filepath.Ext(path)) + "-thumb.jpg"
	out, err := os.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return ""
	}
	encodeErr := jpeg.Encode(out, dst, &jpeg.Options{Quality: 82})
	if closeErr := out.Close(); encodeErr != nil || closeErr != nil {
		_ = os.Remove(filepath.FromSlash(name))
		return ""
	}
	return name
}
