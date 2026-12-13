package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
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
	// MaxPixels caps width × height before any full decode.
	MaxPixels = 50_000_000
	// MaxDecodeBytes caps the memory one full decode may take, as estimated
	// by decodeCost before decoding. Pixels alone aren't enough: some
	// encodings take far more than 4 bytes a pixel to decode.
	MaxDecodeBytes = 200 << 20
)

var (
	ErrUnsupported   = errors.New("unsupported image type")
	ErrTooManyPixels = errors.New("image has too many pixels")
	ErrUnreadable    = errors.New("image could not be read")
	ErrTooCostly     = errors.New("image would take too much memory to decode")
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

// decoding lets one full decode (and shrink) run at a time across the
// process, so concurrent uploads can't multiply decode memory.
var decoding = make(chan struct{}, 1)

// Prepare checks an upload's type by its content, its pixel count and its
// decode cost. Every JPEG and PNG is decoded in full, so a corrupt one is
// refused rather than stored; one whose longest side is over MaxSide is
// shrunk to MaxSide, keeping its metadata. Anything else comes back byte for
// byte.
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
	if ext == "gif" || ext == "webp" {
		return p, nil
	}
	if decodeCost(data, ext, cfg) > MaxDecodeBytes {
		return nil, ErrTooCostly
	}
	decoding <- struct{}{}
	defer func() { <-decoding }()
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if max(cfg.Width, cfg.Height) <= MaxSide || (ext == "png" && isAPNG(data)) {
		return p, nil
	}
	if p.Data, err = shrink(src, data, ext, cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return p, nil
}

// shrink scales the decoded src down to MaxSide on its longest side and
// re-encodes it with the original data's metadata. The caller holds the
// decoding slot.
func shrink(src image.Image, data []byte, ext string, w, h int) ([]byte, error) {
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

// decodeCost estimates the bytes Go's decoders allocate to decode data in
// full, from its header alone.
func decodeCost(data []byte, ext string, cfg image.Config) int64 {
	px := int64(cfg.Width) * int64(cfg.Height)
	switch ext {
	case "jpg":
		return jpegCost(data, px)
	case "png":
		cost := px * bytesPerPixel(cfg.ColorModel)
		if pngInterlaced(data) {
			cost += cost / 2 // each pass is decoded on its own, then merged in
		}
		return cost
	}
	return px * 8
}

// bytesPerPixel is what the image type the decoder returns for m holds.
func bytesPerPixel(m color.Model) int64 {
	if _, ok := m.(color.Palette); ok {
		return 1
	}
	switch m {
	case color.GrayModel:
		return 1
	case color.Gray16Model:
		return 2
	case color.RGBAModel, color.NRGBAModel:
		return 4
	}
	return 8 // RGBA64, NRGBA64, or anything unexpected
}

// jpegCost: image/jpeg holds one plane per component at that component's
// sampling (and, for a 4-component image, a CMYK copy as well), and a
// progressive JPEG also keeps every DCT coefficient as an int32: 4 more
// bytes per sample.
func jpegCost(data []byte, px int64) int64 {
	progressive, sampling := jpegFrame(data)
	if len(sampling) == 0 {
		return px * 16
	}
	var hmax, vmax, sum int64 = 1, 1, 0
	for _, s := range sampling {
		h, v := int64(s>>4), int64(s&0x0f)
		hmax, vmax = max(hmax, h), max(vmax, v)
		sum += h * v
	}
	samples := px * sum / (hmax * vmax)
	cost := samples
	if len(sampling) == 4 {
		cost += 4 * px
	}
	if progressive {
		cost += 4 * samples
	}
	return cost
}

// scaled is the short side when the long side becomes MaxSide.
func scaled(short, long int) int {
	return max(1, int(math.Round(float64(short)*MaxSide/float64(long))))
}
