package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"

	"golang.org/x/image/draw"
)

// SmallHeight is how high a small copy is, as displayed. A mosaic's rows are
// about 330 to 480 px high, so this is sharp on most screens.
const SmallHeight = 640

// minCrop is the least a crop may have on each side, in pixels.
const minCrop = 16

var (
	ErrAnimated = errors.New("an animated image can't be cropped")
	ErrBadFrame = errors.New("crop frame outside the photo or too small")
)

// Photo is an upload or a crop ready to store for a mosaic.
type Photo struct {
	// Large is what an article would store.
	Large *Prepared
	// Small is the copy for rows and covers; nil if Large serves as that.
	Small *Prepared
	// Shrunk: Large has less detail than the upload, which is worth keeping
	// for later crops.
	Shrunk bool
}

// PreparePhoto is Prepare for a mosaic's photo: it makes the small copy too.
func PreparePhoto(ctx context.Context, data []byte) (*Photo, error) {
	f, err := inspect(data)
	if err != nil {
		return nil, err
	}
	asIs := &Photo{Large: &f.Prepared}
	if f.Ext == "gif" || f.Ext == "webp" && f.animated() {
		return asIs, nil
	}
	if err := f.affordable(); err != nil {
		if f.Ext == "webp" { // stored as it is, at any cost to decode
			return asIs, nil
		}
		return nil, err
	}
	done, err := turn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	src, err := f.decode(ctx)
	if err != nil {
		if f.Ext == "webp" { // only its header was ever checked
			return asIs, nil
		}
		return nil, err
	}
	if f.animated() {
		return asIs, nil
	}
	large, img, err := f.large(quick(src))
	if err != nil {
		return nil, err
	}
	p := &Photo{Large: large, Shrunk: large != &f.Prepared}
	p.Small, err = f.small(img)
	return p, err
}

// quick returns img in a form resample has a fast path for. A lossy WebP
// with transparency has none, nor has a JPEG with one colour sample for four
// pixels in a row, and would take many times as long.
func quick(img image.Image) image.Image {
	switch m := img.(type) {
	case *image.NYCbCrA:
		out := image.NewNRGBA(m.Rect)
		draw.Draw(out, out.Rect, m, out.Rect.Min, draw.Src)
		return out
	case *image.YCbCr:
		switch m.SubsampleRatio {
		case image.YCbCrSubsampleRatio411:
			return widen(m, image.YCbCrSubsampleRatio422)
		case image.YCbCrSubsampleRatio410:
			return widen(m, image.YCbCrSubsampleRatio420)
		}
	}
	return img
}

// widen doubles each of m's colour samples sideways, which makes their ratio
// to.
func widen(m *image.YCbCr, to image.YCbCrSubsampleRatio) *image.YCbCr {
	out := &image.YCbCr{Y: m.Y, YStride: m.YStride, Rect: m.Rect, SubsampleRatio: to}
	if m.Rect.Empty() {
		return out
	}
	// One row of samples in the old image; every row starts at pixel 0.
	last := m.COffset(m.Rect.Max.X-1, m.Rect.Max.Y-1)
	n := (m.Rect.Max.X + 3) / 4
	rows := last/m.CStride + 1
	out.CStride = 2 * n
	out.Cb, out.Cr = make([]uint8, rows*out.CStride), make([]uint8, rows*out.CStride)
	for y := range rows {
		for _, c := range [2][2][]uint8{{out.Cb, m.Cb}, {out.Cr, m.Cr}} {
			to, from := c[0][y*out.CStride:], c[1][y*m.CStride:]
			for x := range n {
				to[2*x], to[2*x+1] = from[x], from[x]
			}
		}
	}
	return out
}

// canvas is an empty w×h image to draw src on. resample is twice as fast on
// an RGBA, but only an NRGBA keeps the colours under transparency exactly.
func canvas(src image.Image, w, h int) draw.Image {
	if o, ok := src.(interface{ Opaque() bool }); ok && o.Opaque() {
		return image.NewRGBA(image.Rect(0, 0, w, h))
	}
	return image.NewNRGBA(image.Rect(0, 0, w, h))
}

// small makes the small copy of img, which is turned the way f is. It's nil
// if img is low enough itself. The caller has the turn.
func (f *file) small(img image.Image) (*Prepared, error) {
	w, h := f.displayed(img.Bounds().Dx(), img.Bounds().Dy())
	if h <= SmallHeight {
		return nil, nil
	}
	w = max(1, int(math.Round(float64(w)*SmallHeight/float64(h))))
	w, h = f.displayed(w, SmallHeight)
	dst := canvas(img, w, h)
	resample(dst, img, img.Bounds())
	var exif []byte
	if f.orientation != 1 {
		exif = orientationTIFF(f.orientation)
	}
	return encode(dst, "", 80, exif, colourProfile(f.Data, f.Ext), nil)
}

// encode writes img as ext. With ext "" it's a JPEG, or a PNG if any of img
// is transparent. colour is used in a PNG without a profile.
func encode(img image.Image, ext string, quality int, exif, icc, colour []byte) (*Prepared, error) {
	if ext == "" {
		if ext = "png"; img.(interface{ Opaque() bool }).Opaque() {
			ext = "jpg"
		}
	}
	var buf bytes.Buffer
	if ext == "jpg" {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		var meta []byte
		if exif != nil && len(exif) <= 0xffff-2-len(exifHeader) {
			meta = jpegSegment(0xe1, exifHeader, exif)
		}
		return &Prepared{Data: spliceJPEG(buf.Bytes(), append(meta, jpegProfile(icc)...)), Ext: "jpg", ContentType: "image/jpeg"}, nil
	}
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	meta := colour
	if icc != nil {
		meta = pngProfile(icc)
	}
	if exif != nil {
		meta = append(bytes.Clone(meta), pngChunkBytes("eXIf", exif)...)
	}
	return &Prepared{Data: splicePNG(buf.Bytes(), meta), Ext: "png", ContentType: "image/png"}, nil
}

// Frame is the part of a photo to keep: left, top, width and height, as
// fractions of the photo the way it's displayed.
type Frame struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// slack forgives a browser's rounding at the photo's edge.
const slack = 1e-6

// Valid reports whether f is inside a photo, whatever its size.
func (f Frame) Valid() bool {
	// Written so that NaN fails.
	return f.X >= -slack && f.Y >= -slack && f.W > 0 && f.H > 0 && f.X+f.W <= 1+slack && f.Y+f.H <= 1+slack
}

// on is the frame in src's stored pixels.
func (fr Frame) on(f *file) (image.Rectangle, error) {
	if !fr.Valid() {
		return image.Rectangle{}, ErrBadFrame
	}
	dw, dh := f.displayed(f.w, f.h)
	at := func(v float64, n int) int { return max(0, min(n, int(math.Round(v*float64(n))))) }
	r := image.Rect(at(fr.X, dw), at(fr.Y, dh), at(fr.X+fr.W, dw), at(fr.Y+fr.H, dh))
	if r.Dx() < minCrop || r.Dy() < minCrop {
		return image.Rectangle{}, ErrBadFrame
	}
	// Two opposite corners, from where they're displayed to where they're
	// stored.
	stored := func(x, y int) image.Point {
		switch f.orientation {
		case 2:
			x = f.w - x
		case 3:
			x, y = f.w-x, f.h-y
		case 4:
			y = f.h - y
		case 5:
			x, y = y, x
		case 6:
			x, y = y, f.h-x
		case 7:
			x, y = f.w-y, f.h-x
		case 8:
			x, y = f.w-y, x
		}
		return image.Pt(x, y)
	}
	return image.Rectangle{Min: stored(r.Min.X, r.Min.Y), Max: stored(r.Max.X, r.Max.Y)}.Canon(), nil
}

// Crop makes a new photo of the part of another that is inside frame. load
// reads the original's file. It's called when the crop's turn comes, so that
// crops waiting for theirs hold no image. Nothing outside the frame is left
// in the result, neither in its pixels nor in its metadata.
func Crop(ctx context.Context, load func() ([]byte, error), frame Frame) (*Photo, error) {
	if !frame.Valid() {
		return nil, ErrBadFrame
	}
	done, err := turn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	data, err := load()
	if err != nil {
		return nil, err
	}
	f, err := inspect(data)
	if err != nil {
		return nil, err
	}
	if f.animated() {
		return nil, ErrAnimated
	}
	from, err := frame.on(f)
	if err != nil {
		return nil, err
	}
	src, err := f.decode(ctx)
	if err != nil {
		return nil, err
	}
	src = quick(src)
	w, h := f.displayed(limited(f.displayed(from.Dx(), from.Dy())))
	dst := canvas(src, w, h)
	if from = from.Add(src.Bounds().Min); w == from.Dx() && h == from.Dy() {
		draw.Draw(dst, dst.Bounds(), src, from.Min, draw.Src)
	} else {
		resample(dst, src, from)
	}
	src = nil

	exif := scrubTIFF(exifData(f.Data, f.Ext), f.orientation)
	if exif == nil && f.orientation != 1 {
		exif = orientationTIFF(f.orientation)
	}
	ext := f.Ext
	if ext == "webp" { // Go can't write one
		ext = ""
	}
	p := new(Photo)
	if p.Large, err = encode(dst, ext, 85, exif, colourProfile(f.Data, f.Ext), pngColour(f.Data)); err != nil {
		return nil, err
	}
	p.Small, err = f.small(dst)
	return p, err
}

// Size reads how large a stored image is, the way it's displayed. It holds
// only what it needs of the file: it isn't in the queue, and a file can have
// megabytes of other data first.
func Size(r io.Reader) (w, h int, err error) {
	in := &noting{r: r}
	f, err := inspect(brief(bufio.NewReader(in)))
	if in.err != nil {
		return 0, 0, in.err
	}
	if err != nil {
		return 0, 0, err
	}
	w, h = f.displayed(f.w, f.h)
	return w, h, nil
}

// noting remembers why its reader failed.
type noting struct {
	r   io.Reader
	err error
}

func (n *noting) Read(p []byte) (int, error) {
	m, err := n.r.Read(p)
	if err != nil && err != io.EOF {
		n.err = err
	}
	return m, err
}

// brief is an image file cut down to what inspect looks at.
func brief(r *bufio.Reader) []byte {
	start, _ := r.Peek(512)
	switch http.DetectContentType(start) {
	case "image/jpeg":
		out, frame, exif := []byte{0xff, 0xd8}, false, false
		readJPEG(r, func(m byte, seg []byte) bool {
			switch {
			case !frame && m >= 0xc0 && m <= 0xc2:
				frame = true
			case !exif && m == 0xe1 && bytes.HasPrefix(seg[4:], exifHeader):
				exif = true
			default:
				return true
			}
			out = append(out, seg...)
			return true
		})
		return append(out, 0xff, 0xda, 0, 2)
	case "image/png":
		out := make([]byte, 8, 1<<10)
		io.ReadFull(r, out)
		want := map[string]bool{"IHDR": true, "PLTE": true, "eXIf": true} // the first of each
		for {
			head, err := r.Peek(8)
			if err != nil {
				return out
			}
			n, typ := int64(binary.BigEndian.Uint32(head))+12, string(head[4:])
			if typ == "IDAT" {
				return append(out, head...) // a palette's reader looks for it
			}
			if want[typ] && n <= maxEXIF+12 {
				chunk := make([]byte, n)
				_, err = io.ReadFull(r, chunk)
				out = append(out, chunk...)
			} else {
				_, err = io.CopyN(io.Discard, r, n)
			}
			want[typ] = false
			if err != nil {
				return out
			}
		}
	}
	out, _ := io.ReadAll(io.LimitReader(r, 64<<10))
	return out
}
