package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // decoder registration
	"image/jpeg"
	"image/png"
	"math"
	"net/http"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/webp" // decoder registration
)

const (
	// MaxSide is the longest side a stored JPEG or PNG may have.
	MaxSide = 2048
	// MaxPixels caps width × height before any full decode, bounding the
	// memory one upload can take.
	MaxPixels = 50_000_000
)

var (
	ErrUnsupported   = errors.New("unsupported image type")
	ErrTooManyPixels = errors.New("image has too many pixels")
	ErrUnreadable    = errors.New("image could not be read")
)

// Prepared is an upload ready to store.
type Prepared struct {
	Data        []byte
	Ext         string // "jpg", "png", "gif", "webp"
	ContentType string
}

// exts maps the allowed sniffed types to stored-name extensions.
var exts = map[string]string{
	"image/jpeg": "jpg",
	"image/png":  "png",
	"image/gif":  "gif",
	"image/webp": "webp",
}

// shrinking lets one shrink run at a time across the process, so concurrent
// uploads can't multiply decode memory.
var shrinking = make(chan struct{}, 1)

// Prepare checks an upload's type by its content and its pixel count, and
// shrinks a JPEG or PNG whose longest side is over MaxSide to MaxSide,
// keeping its metadata. Anything else comes back byte for byte.
func Prepare(data []byte) (*Prepared, error) {
	ct := http.DetectContentType(data)
	ext, ok := exts[ct]
	if !ok {
		return nil, ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrUnreadable
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return nil, ErrTooManyPixels
	}
	p := &Prepared{Data: data, Ext: ext, ContentType: ct}
	if ext == "gif" || ext == "webp" || max(cfg.Width, cfg.Height) <= MaxSide || (ext == "png" && isAPNG(data)) {
		return p, nil
	}
	if p.Data, err = shrink(data, ext, cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return p, nil
}

func shrink(data []byte, ext string, w, h int) ([]byte, error) {
	shrinking <- struct{}{}
	defer func() { <-shrinking }()

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	r := image.Rect(0, 0, w, h)
	if w >= h {
		r.Max = image.Pt(MaxSide, scaled(h, w))
	} else {
		r.Max = image.Pt(scaled(w, h), MaxSide)
	}
	var buf bytes.Buffer
	if ext == "jpg" {
		dst := image.NewRGBA(r)
		resample(dst, src)
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
			return nil, err
		}
		return spliceJPEG(buf.Bytes(), jpegMetadata(data)), nil
	}
	dst := image.NewNRGBA(r) // keeps transparency
	resample(dst, src)
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return splicePNG(buf.Bytes(), pngMetadata(data)), nil
}

// resample scales src to fill dst with Catmull-Rom. It goes through
// Transform rather than Scale: Scale's separable pass keeps a float64
// scratch buffer of dst width × src height (about 200 MB for a 12 MP photo,
// 400 MB for 48 MP), while Transform samples each output pixel directly with
// the same kernel, at about three times the CPU.
func resample(dst draw.Image, src image.Image) {
	sr, dr := src.Bounds(), dst.Bounds()
	sx := float64(dr.Dx()) / float64(sr.Dx())
	sy := float64(dr.Dy()) / float64(sr.Dy())
	s2d := f64.Aff3{
		sx, 0, float64(dr.Min.X) - sx*float64(sr.Min.X),
		0, sy, float64(dr.Min.Y) - sy*float64(sr.Min.Y),
	}
	draw.CatmullRom.Transform(dst, s2d, src, sr, draw.Src, nil)
}

// scaled is the short side when the long side becomes MaxSide.
func scaled(short, long int) int {
	return max(1, int(math.Round(float64(short)*MaxSide/float64(long))))
}
