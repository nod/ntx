package media

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// tiffEntry is one value of a test EXIF block. A value over 4 bytes is put
// after the directories; ifd makes it a pointer to another directory.
type tiffEntry struct {
	tag, typ uint16
	count    uint32
	val      []byte
	ifd      []tiffEntry
}

// tiffBlock lays out IFD0 and, if thumb isn't nil, an IFD1 pointing at it,
// as cameras do.
func tiffBlock(ifd0 []tiffEntry, thumb []byte) []byte {
	be := binary.BigEndian
	b := []byte("MM\x00\x2a\x00\x00\x00\x08")
	var write func(entries []tiffEntry) (next int)
	write = func(entries []tiffEntry) int {
		at := len(b)
		b = be.AppendUint16(b, uint16(len(entries)))
		b = append(b, make([]byte, 12*len(entries)+4)...)
		for i, e := range entries {
			p := at + 2 + 12*i
			be.PutUint16(b[p:], e.tag)
			be.PutUint16(b[p+2:], e.typ)
			be.PutUint32(b[p+4:], e.count)
			switch {
			case e.ifd != nil:
				be.PutUint32(b[p+8:], uint32(len(b)))
				write(e.ifd)
			case len(e.val) <= 4:
				copy(b[p+8:], e.val)
			default:
				be.PutUint32(b[p+8:], uint32(len(b)))
				b = append(b, e.val...)
				if len(b)%2 == 1 {
					b = append(b, 0)
				}
			}
		}
		return at + 2 + 12*len(entries)
	}
	next := write(ifd0)
	if thumb != nil {
		be.PutUint32(b[next:], uint32(len(b)))
		at := len(b) + 2 + 12*2 + 4
		write([]tiffEntry{
			{tag: 0x0201, typ: 4, count: 1, val: be.AppendUint32(nil, uint32(at))},
			{tag: 0x0202, typ: 4, count: 1, val: be.AppendUint32(nil, uint32(len(thumb)))},
		})
		b = append(b, thumb...)
	}
	return b
}

const (
	secretThumb = "THUMBNAIL-OF-THE-WHOLE-PICTURE"
	secretNote  = "MAKERNOTE-PREVIEW"
	secretLong  = "LONG-VALUE-PREVIEW"
	secretXMP   = "XMP-PREVIEW"
	secretText  = "PNG-TEXT-PREVIEW"
	latitude    = "\x00\x00\x00\x1d\x00\x00\x00\x01\x00\x00\x00\x0f\x00\x00\x00\x01\x00\x00\x00\x2a\x00\x00\x00\x01"
)

// cameraTIFF is what a phone writes: a rotation, a position, and several
// places that can hold a copy of the picture.
func cameraTIFF(orientation uint16) []byte {
	be := binary.BigEndian
	return tiffBlock([]tiffEntry{
		{tag: 0x010f, typ: 2, count: 12, val: []byte("ExampleCam\x00\x00")},
		{tag: 0x0112, typ: 3, count: 1, val: be.AppendUint16(nil, orientation)},
		{tag: 0x02bc, typ: 1, count: uint32(len(secretXMP)), val: []byte(secretXMP)},
		{tag: 0x8769, typ: 4, count: 1, ifd: []tiffEntry{
			{tag: 0x9003, typ: 2, count: 20, val: []byte("2026:01:02 03:04:05\x00")},
			{tag: 0x927c, typ: 7, count: uint32(len(secretNote)), val: []byte(secretNote)},
			{tag: 0x9286, typ: 7, count: 2000, val: []byte(strings.Repeat(secretLong, 112)[:2000])},
		}},
		{tag: 0x8825, typ: 4, count: 1, ifd: []tiffEntry{
			{tag: 1, typ: 2, count: 2, val: []byte("N\x00")},
			{tag: 2, typ: 5, count: 3, val: []byte(latitude)},
		}},
	}, []byte(secretThumb))
}

func exifJPEG(tiff []byte) []byte { return appSeg(1, append([]byte("Exif\x00\x00"), tiff...)) }

// rgbProfile is a made-up colour profile of n bytes for RGB data.
func rgbProfile(n int) []byte {
	p := bytes.Repeat([]byte{0x42, 0x17, 0x99}, n/3+1)[:n]
	copy(p[16:], "RGB ")
	return p
}

func iccSeg(p []byte) []byte {
	return appSeg(2, append([]byte("ICC_PROFILE\x00\x01\x01"), p...))
}

func photo(t *testing.T, in []byte) *Photo {
	t.Helper()
	p, err := PreparePhoto(t.Context(), in)
	if err != nil {
		t.Fatalf("PreparePhoto: %v", err)
	}
	return p
}

// shown is an image's size the way it's displayed.
func shown(t *testing.T, data []byte) (int, int) {
	t.Helper()
	w, h, err := Size(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Size: %v", err)
	}
	return w, h
}

func TestWideImagesKeepMore(t *testing.T) {
	heavy(t)
	turned := exifJPEG(tiffBlock([]tiffEntry{{tag: 0x0112, typ: 3, count: 1, val: []byte{0, 6}}}, nil))
	for _, c := range []struct {
		name         string
		in           []byte
		wantW, wantH int // as displayed
	}{
		{"a panorama over 50 MP", cheapJPEG(t, 13600, 4000), 4096, 1205},
		{"2:1 exactly", jpegWith(t, 2080, 1040), 2048, 1024},
		{"just over 2:1", jpegWith(t, 2082, 1040), 2082, 1040},
		{"a wide one that fits", jpegWith(t, 4096, 200), 4096, 200},
		{"a tall one", jpegWith(t, 500, 2500), 410, 2048},
		{"tall in the file, wide when turned", jpegWith(t, 500, 5000, turned), 4096, 410},
		{"wide in the file, tall when turned", jpegWith(t, 2500, 500, turned), 410, 2048},
	} {
		if w, h := shown(t, prepare(t, c.in).Data); w != c.wantW || h != c.wantH {
			t.Errorf("%s: %d×%d, want %d×%d", c.name, w, h, c.wantW, c.wantH)
		}
	}
}

func TestSmallCopy(t *testing.T) {
	heavy(t)
	turned := exifJPEG(tiffBlock([]tiffEntry{{tag: 0x0112, typ: 3, count: 1, val: []byte{0, 6}}}, nil))
	for _, c := range []struct {
		name         string
		in           []byte
		wantW, wantH int
		shrunk       bool
	}{
		{"landscape", jpegWith(t, 2080, 1560), 853, 640, true},
		{"not shrunk itself", jpegWith(t, 1000, 750), 853, 640, false},
		{"portrait", jpegWith(t, 750, 1000), 480, 640, false},
		{"portrait by its rotation", jpegWith(t, 1000, 750, turned), 480, 640, false},
		{"panorama", jpegWith(t, 4200, 700), 3838, 640, true},
		{"one pixel too high", jpegWith(t, 900, 641), 899, 640, false},
		{"opaque PNG", pngWith(t, pattern(1000, 750)), 853, 640, false},
	} {
		p := photo(t, c.in)
		if p.Shrunk != c.shrunk {
			t.Errorf("%s: Shrunk = %v", c.name, p.Shrunk)
		}
		if p.Small == nil {
			t.Errorf("%s: no small copy", c.name)
			continue
		}
		if w, h := shown(t, p.Small.Data); w != c.wantW || h != c.wantH || p.Small.Ext != "jpg" || p.Small.ContentType != "image/jpeg" {
			t.Errorf("%s: %d×%d %s, want %d×%d jpg", c.name, w, h, p.Small.Ext, c.wantW, c.wantH)
		}
	}
	// The photo itself is what an article would get.
	in := jpegWith(t, 2100, 1500, exifJPEG(cameraTIFF(6)))
	if got, want := photo(t, in).Large, prepare(t, in); !bytes.Equal(got.Data, want.Data) {
		t.Error("the large image differs from an article's")
	}
}

func TestNoSmallCopy(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 900, 900), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string][]byte{
		"low enough itself": jpegWith(t, 900, 640),
		"gif":               g.Bytes(),
		"animated PNG":      pngWith(t, pattern(900, 900), pngChunk{"acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0}}),
		"animated WebP":     animatedWebP(900, 900),
	} {
		p := photo(t, in)
		if p.Small != nil || p.Shrunk {
			t.Errorf("%s: small copy %v, shrunk %v; want neither", name, p.Small != nil, p.Shrunk)
		}
		if !bytes.Equal(p.Large.Data, in) {
			t.Errorf("%s: the photo was changed", name)
		}
	}
}

// A small copy is shown instead of the photo, so it needs its colours and
// rotation. It leaves out the rest: 40 embedded thumbnails weigh a lot.
// WebP is stored as it is, at any size: Go can't write it.
func TestLargeWebPIsKept(t *testing.T) {
	in := bigTrees(2112, 1)
	p := photo(t, in)
	if p.Shrunk || p.Large.Ext != "webp" || !bytes.Equal(p.Large.Data, in) {
		t.Errorf("shrunk %v, %s, %d bytes; want the upload's %d", p.Shrunk, http.DetectContentType(p.Large.Data), len(p.Large.Data), len(in))
	}
	if p.Small == nil {
		t.Fatal("no small copy")
	}
	if w, h := shown(t, p.Small.Data); w != 640 || h != 640 {
		t.Errorf("small copy %d×%d", w, h)
	}
}

// Two ways a JPEG can store its colours would take resample many times as
// long.
func TestQuickKeepsColours(t *testing.T) {
	for _, r := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410} {
		for _, size := range [][2]int{{64, 48}, {61, 47}, {1, 1}, {5, 3}} {
			src := image.NewYCbCr(image.Rect(0, 0, size[0]+8, size[1]+8), r)
			for i := range src.Y {
				src.Y[i] = uint8(i * 7)
			}
			for i := range src.Cb {
				src.Cb[i], src.Cr[i] = uint8(i*31), uint8(200-i*17)
			}
			src = src.SubImage(image.Rect(0, 0, size[0], size[1])).(*image.YCbCr) // as the decoder does
			got, ok := quick(src).(*image.YCbCr)
			if !ok || got.SubsampleRatio == r || got.Rect != src.Rect {
				t.Fatalf("%v: %T", r, quick(src))
			}
			for y := range size[1] {
				for x := range size[0] {
					if got.YCbCrAt(x, y) != src.YCbCrAt(x, y) {
						t.Fatalf("%v, %v: at %d, %d it's %v, want %v", r, size, x, y, got.YCbCrAt(x, y), src.YCbCrAt(x, y))
					}
				}
			}
			a, b := image.NewRGBA(image.Rect(0, 0, 20, 15)), image.NewRGBA(image.Rect(0, 0, 20, 15))
			resample(a, src, src.Rect)
			resample(b, got, got.Rect)
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Errorf("%v, %v: it shrinks to something else", r, size)
			}
		}
	}
}

func TestSmallCopyMetadata(t *testing.T) {
	icc := rgbProfile(3000)
	in := jpegWith(t, 1600, 1200, exifJPEG(cameraTIFF(6)), iccSeg(icc))
	small := photo(t, in).Small
	if o := orientation(small.Data, "jpg"); o != 6 {
		t.Errorf("orientation %d, want 6", o)
	}
	if !bytes.Equal(colourProfile(small.Data, "jpg"), icc) {
		t.Error("colour profile not kept")
	}
	for _, s := range []string{secretThumb, latitude, "ExampleCam"} {
		if bytes.Contains(small.Data, []byte(s)) {
			t.Errorf("small copy contains %q", s)
		}
	}
	// Other colour spaces' profiles don't fit what's in the small copy.
	grey := rgbProfile(300)
	copy(grey[16:], "GRAY")
	if p := colourProfile(photo(t, jpegWith(t, 1600, 1200, iccSeg(grey))).Small.Data, "jpg"); p != nil {
		t.Error("a greyscale profile was put on RGB data")
	}
	// From a PNG's compressed profile to a JPEG's.
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(icc)
	zw.Close()
	small = photo(t, pngWith(t, pattern(1600, 1200), pngChunk{"iCCP", append([]byte("p\x00\x00"), z.Bytes()...)})).Small
	if !bytes.Equal(colourProfile(small.Data, "jpg"), icc) {
		t.Error("a PNG's colour profile not kept")
	}
	// One that needs several segments.
	big := rgbProfile(150_000)
	if got := colourProfile(spliceJPEG(jpegWith(t, 10, 10), jpegProfile(big)), "jpg"); !bytes.Equal(got, big) {
		t.Errorf("a %d byte profile came back as %d bytes", len(big), len(got))
	}
}

func TestSmallCopyKeepsTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1200))
	for i := 3; i < len(img.Pix)/2; i += 4 {
		img.Pix[i] = 0xff
	}
	small := photo(t, pngWith(t, img)).Small
	if small == nil || small.Ext != "png" || small.ContentType != "image/png" {
		t.Fatalf("small copy %+v, want a PNG", small)
	}
	dec, err := png.Decode(bytes.NewReader(small.Data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := dec.At(400, 600).RGBA(); a != 0 {
		t.Errorf("transparent half has alpha %#x", a)
	}
}

func TestSize(t *testing.T) {
	for o := uint16(1); o <= 8; o++ {
		tiff := tiffBlock([]tiffEntry{{tag: 0x0112, typ: 3, count: 1, val: binary.BigEndian.AppendUint16(nil, o)}}, nil)
		wantW, wantH := 300, 200
		if o >= 5 {
			wantW, wantH = 200, 300
		}
		for name, in := range map[string][]byte{
			"jpg": jpegWith(t, 300, 200, exifJPEG(tiff)),
			"png": pngWith(t, pattern(300, 200), pngChunk{"eXIf", tiff}),
		} {
			if w, h := shown(t, in); w != wantW || h != wantH {
				t.Errorf("%s, orientation %d: %d×%d, want %d×%d", name, o, w, h, wantW, wantH)
			}
		}
	}
	// Nonsense counts as upright.
	for name, tiff := range map[string][]byte{
		"9":         tiffBlock([]tiffEntry{{tag: 0x0112, typ: 3, count: 1, val: []byte{0, 9}}}, nil),
		"as a LONG": tiffBlock([]tiffEntry{{tag: 0x0112, typ: 4, count: 1, val: []byte{0, 0, 0, 6}}}, nil),
		"cut off":   []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x05"),
		"empty":     {},
		"far away":  []byte("MM\x00\x2a\xff\xff\xff\xff"),
	} {
		if w, _ := shown(t, jpegWith(t, 300, 200, exifJPEG(tiff))); w != 300 {
			t.Errorf("orientation %s: turned", name)
		}
	}
	// A file whose size comes after a lot of metadata.
	far := [][]byte{exifSeg()}
	for range 10 {
		far = append(far, appSeg(1, make([]byte, 60_000)))
	}
	if w, h := shown(t, jpegWith(t, 300, 200, far...)); w != 200 || h != 300 {
		t.Errorf("size after 600 KB of metadata: %d×%d, want 200×300", w, h)
	}
	if _, _, err := Size(strings.NewReader("<html>")); err == nil {
		t.Error("Size of something else: no error")
	}
}

func TestPhotoNames(t *testing.T) {
	name := NewName("IMG 1.JPG", "jpg")
	small, upload := SmallName(name, "png"), UploadName(name)
	for _, n := range []string{small, upload} {
		if CheckKey("site/"+n) != nil {
			t.Errorf("%q can't be stored", n)
		}
	}
	if !IsSmallOf(small, name) || IsSmallOf(upload, name) || IsSmallOf(name, name) || IsSmallOf(SmallName(NewName("x", "jpg"), "jpg"), name) {
		t.Error("IsSmallOf mixes images up")
	}
	if !IsUpload(upload) || IsUpload(small) || IsUpload(name) {
		t.Error("IsUpload mixes images up")
	}
	// No upload can be given such a name.
	for _, f := range []string{"-small.jpg", "--upload.jpg", "small.jpg", "upload.jpg", "- upload -.jpg"} {
		if n := NewName(f, "jpg"); IsUpload(n) || IsSmallOf(n, n) {
			t.Errorf("a file called %q is stored as %q", f, n)
		}
	}
}

// Whoever gave up waiting (the browser went away) leaves the queue.
func TestWaitingCanBeCancelled(t *testing.T) {
	decoding <- struct{}{}
	defer func() { <-decoding }()
	in := jpegWith(t, 100, 100)
	for name, f := range map[string]func(ctx context.Context) error{
		"Prepare":      func(ctx context.Context) error { _, err := Prepare(ctx, in); return err },
		"PreparePhoto": func(ctx context.Context) error { _, err := PreparePhoto(ctx, in); return err },
		"Crop": func(ctx context.Context) error {
			_, err := Crop(ctx, func() ([]byte, error) { t.Error("the photo was read before its turn"); return in, nil }, Frame{0, 0, 1, 1})
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if err := f(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v, want the context's error", name, err)
		}
		cancel()
	}
}

func decode(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// quarters is a w×h image in four colours.
func quarters(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{0xff, 0, 0, 0xff} // top left
			switch {
			case x >= w/2 && y < h/2:
				c = color.RGBA{0, 0xff, 0, 0xff}
			case x < w/2 && y >= h/2:
				c = color.RGBA{0, 0, 0xff, 0xff}
			case x >= w/2:
				c = color.RGBA{0xff, 0xff, 0xff, 0xff}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image, segs ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return spliceJPEG(buf.Bytes(), slices.Concat(segs...))
}

// webpChunks builds an extended WebP file.
func webpChunks(flags byte, w, h int, chunks ...pngChunk) []byte {
	le := binary.LittleEndian
	x := []byte{flags, 0, 0, 0, byte(w - 1), byte((w - 1) >> 8), byte((w - 1) >> 16), byte(h - 1), byte((h - 1) >> 8), byte((h - 1) >> 16)}
	body := []byte("WEBP")
	for _, c := range append([]pngChunk{{"VP8X", x}}, chunks...) {
		body = append(body, c.typ...)
		body = le.AppendUint32(body, uint32(len(c.data)))
		body = append(body, c.data...)
		if len(c.data)%2 == 1 {
			body = append(body, 0)
		}
	}
	return append(le.AppendUint32([]byte("RIFF"), uint32(len(body))), body...)
}

func animatedWebP(w, h int) []byte {
	return webpChunks(0x02, w, h, pngChunk{"ANIM", make([]byte, 6)}, pngChunk{"ANMF", make([]byte, 16)})
}
