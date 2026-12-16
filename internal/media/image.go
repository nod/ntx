package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // decoder registration
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"runtime/debug"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	_ "golang.org/x/image/webp" // decoder registration
)

const (
	// MaxSide is the longest side a stored JPEG or PNG may have.
	MaxSide = 2048
	// MaxWideSide is MaxSide for an image displayed more than twice as wide
	// as it is high: a panorama across the page is soft at 2048 px.
	MaxWideSide = 4096
	// MaxPixels caps width × height before any full decode. It's 80
	// megapixels as cameras count them: those make up to 10368×7776.
	MaxPixels = 81_000_000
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

// decoding lets one full decode (and what's made from it) run at a time
// across the process, so concurrent uploads and crops can't multiply decode
// memory.
var decoding = make(chan struct{}, 1)

// turn waits until no other image is being decoded. done ends the turn; it
// first gives the decoded image's memory back: without that, Go keeps it a
// while and the next image's comes on top (295 MB instead of 170 for a row
// of 80 megapixel crops). turn fails if ctx ends first.
func turn(ctx context.Context) (done func(), err error) {
	select {
	case decoding <- struct{}{}:
		return func() {
			debug.FreeOSMemory()
			<-decoding
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// file is an image file before it's decoded.
type file struct {
	Prepared
	cfg  image.Config
	w, h int // as stored
	// orientation says how the stored pixels are turned for display: 1 to
	// 8, as in EXIF. With 5 and up, width and height change places.
	orientation int
}

// inspect checks data's type by its content, and its pixel count.
func inspect(data []byte) (*file, error) {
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
	return &file{Prepared{Data: data, Ext: ext, ContentType: ct}, cfg, cfg.Width, cfg.Height, orientation(data, ext)}, nil
}

// decode decodes f in full, if that doesn't take too much memory. The caller
// has the turn.
func (f *file) decode() (image.Image, error) {
	if err := f.affordable(); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(f.Data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	return img, nil
}

func (f *file) affordable() error {
	if decodeCost(f.Data, f.Ext, f.cfg) > MaxDecodeBytes {
		return ErrTooCostly
	}
	return nil
}

// animated reports whether f has several frames or may have: every GIF
// counts.
func (f *file) animated() bool {
	switch f.Ext {
	case "gif":
		return true
	case "png":
		return isAPNG(f.Data)
	case "webp":
		return isAnimatedWebP(f.Data)
	}
	return false
}

// displayed is a stored w×h the way it's displayed, and the other way
// round: width and height change places or they don't.
func (f *file) displayed(w, h int) (int, int) {
	if f.orientation >= 5 {
		return h, w
	}
	return w, h
}

// limited is the size at which a w×h image, as displayed, is stored.
func limited(w, h int) (int, int) {
	limit := MaxSide
	if w > 2*h {
		limit = MaxWideSide
	}
	long, short := max(w, h), min(w, h)
	if long <= limit {
		return w, h
	}
	short = max(1, int(math.Round(float64(short)*float64(limit)/float64(long))))
	if w >= h {
		return limit, short
	}
	return short, limit
}

// Prepare checks an upload's type by its content, its pixel count and its
// decode cost. Every JPEG and PNG is decoded in full, so a corrupt one is
// refused rather than stored; one whose longest side is over MaxSide (or
// MaxWideSide, if it's wide) is shrunk to that, keeping its metadata.
// Anything else comes back byte for byte. It waits for its turn until ctx
// ends.
func Prepare(ctx context.Context, data []byte) (*Prepared, error) {
	f, err := inspect(data)
	if err != nil {
		return nil, err
	}
	if f.Ext == "gif" || f.Ext == "webp" {
		return &f.Prepared, nil
	}
	if err := f.affordable(); err != nil {
		return nil, err
	}
	done, err := turn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	src, err := f.decode()
	if err != nil {
		return nil, err
	}
	large, _, err := f.large(src)
	return large, err
}

// large is what's stored of f, whose decoded form is src: f itself, or a
// shrunk copy with the original's metadata. It also returns the stored
// image's pixels, which are src's unless it was shrunk. The caller has the
// turn.
func (f *file) large(src image.Image) (*Prepared, image.Image, error) {
	w, h := f.displayed(f.w, f.h)
	lw, lh := limited(w, h)
	if lw == w && lh == h || (f.Ext == "png" && isAPNG(f.Data)) {
		return &f.Prepared, src, nil
	}
	w, h = f.displayed(lw, lh)
	p := Prepared{Ext: f.Ext, ContentType: f.ContentType}
	var buf bytes.Buffer
	if f.Ext == "jpg" {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		resample(dst, src, src.Bounds())
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
			return nil, nil, err
		}
		p.Data = spliceJPEG(buf.Bytes(), jpegMetadata(f.Data))
		return &p, dst, nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h)) // keeps transparency
	resample(dst, src, src.Bounds())
	if err := png.Encode(&buf, dst); err != nil {
		return nil, nil, err
	}
	p.Data = splicePNG(buf.Bytes(), pngMetadata(f.Data))
	return &p, dst, nil
}

// resample scales the part sr of src to fill dst with Catmull-Rom. Nothing
// outside sr shows in the result. It goes through
// Transform rather than Scale: Scale's separable pass keeps a float64
// scratch buffer of dst width × src height (about 200 MB for a 12 MP photo,
// 400 MB for 48 MP), while Transform samples each output pixel directly with
// the same kernel, at about three times the CPU.
func resample(dst draw.Image, src image.Image, sr image.Rectangle) {
	dr := dst.Bounds()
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
