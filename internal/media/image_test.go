package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"runtime"
	"slices"
	"testing"
)

// pattern returns a w×h image with some detail in it, so encoders and
// scalers do real work.
func pattern(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(x), uint8(y), uint8(x^y), 0xff
		}
	}
	return img
}

// appSeg builds a raw JPEG APPn segment.
func appSeg(n byte, payload []byte) []byte {
	seg := []byte{0xff, 0xe0 + n, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	return append(seg, payload...)
}

// jpegWith encodes a w×h JPEG and inserts segs right after SOI.
func jpegWith(t *testing.T, w, h int, segs ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, pattern(w, h), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	out := slices.Clone(b[:2])
	for _, s := range segs {
		out = append(out, s...)
	}
	return append(out, b[2:]...)
}

// jpegSegments returns the APP1 and APP2 segments before the scan, in order.
func jpegSegments(data []byte) [][]byte {
	var segs [][]byte
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		m := data[i+1]
		if m == 0xda || m == 0xd9 {
			break
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		if m == 0xe1 || m == 0xe2 {
			segs = append(segs, data[i:i+2+n])
		}
		i += 2 + n
	}
	return segs
}

// exifSeg is an APP1 Exif segment with Orientation = 6 and a GPS IFD
// holding GPSLatitudeRef = "N".
func exifSeg() []byte {
	be := binary.BigEndian
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08")
	tiff = be.AppendUint16(tiff, 2) // IFD0: two entries
	tiff = be.AppendUint16(tiff, 0x0112)
	tiff = be.AppendUint16(tiff, 3) // SHORT
	tiff = be.AppendUint32(tiff, 1)
	tiff = be.AppendUint16(tiff, 6)
	tiff = be.AppendUint16(tiff, 0)
	tiff = be.AppendUint16(tiff, 0x8825) // GPSInfo
	tiff = be.AppendUint16(tiff, 4)      // LONG
	tiff = be.AppendUint32(tiff, 1)
	tiff = be.AppendUint32(tiff, 8+2+2*12+4)
	tiff = be.AppendUint32(tiff, 0)      // no next IFD
	tiff = be.AppendUint16(tiff, 1)      // GPS IFD: one entry
	tiff = be.AppendUint16(tiff, 0x0001) // GPSLatitudeRef
	tiff = be.AppendUint16(tiff, 2)      // ASCII
	tiff = be.AppendUint32(tiff, 2)
	tiff = append(tiff, 'N', 0, 0, 0)
	tiff = be.AppendUint32(tiff, 0)
	return appSeg(1, append([]byte("Exif\x00\x00"), tiff...))
}

type pngChunk struct {
	typ  string
	data []byte
}

func (c pngChunk) bytes() []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(c.data)))
	b = append(b, c.typ...)
	b = append(b, c.data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

// pngChunks splits a PNG into its raw chunks (length, type, data and CRC).
func pngChunks(data []byte) (types []string, raw [][]byte) {
	for i := 8; i+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		types = append(types, string(data[i+4:i+8]))
		raw = append(raw, data[i:i+12+n])
		i += 12 + n
	}
	return types, raw
}

func pngChunkTypes(data []byte) []string {
	types, _ := pngChunks(data)
	return types
}

// pngWith encodes img and inserts chunks before the first IDAT.
func pngWith(t *testing.T, img image.Image, chunks ...pngChunk) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	at := 8
	for i := 8; ; {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if string(b[i+4:i+8]) == "IDAT" {
			at = i
			break
		}
		i += 12 + n
	}
	out := slices.Clone(b[:at])
	for _, c := range chunks {
		out = append(out, c.bytes()...)
	}
	return append(out, b[at:]...)
}

// pngHeaderOnly is a PNG signature, an IHDR claiming an 8-bit RGBA w×h,
// and IEND.
func pngHeaderOnly(w, h uint32) []byte { return pngHeader(w, h, 8) }

// pngHeader is pngHeaderOnly at the given bit depth.
func pngHeader(w, h uint32, depth byte) []byte {
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, depth, 6, 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, pngChunk{"IHDR", ihdr}.bytes()...)
	return append(out, pngChunk{"IEND", nil}.bytes()...)
}

// jpegHeader is SOI, a JFIF APP0 segment (without it DecodeConfig reads on
// to the scan), a start-of-frame segment (sof 0xc0 baseline, 0xc2
// progressive) for w×h with one component per sampling byte, and EOI:
// enough for image.DecodeConfig, nothing to decode.
func jpegHeader(sof byte, w, h uint16, sampling ...byte) []byte {
	jfif := appSeg(0, []byte("JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"))
	seg := []byte{0xff, sof, 0, 0, 8}
	binary.BigEndian.PutUint16(seg[2:], uint16(8+3*len(sampling)))
	seg = binary.BigEndian.AppendUint16(seg, h)
	seg = binary.BigEndian.AppendUint16(seg, w)
	seg = append(seg, byte(len(sampling)))
	for i, s := range sampling {
		seg = append(seg, byte(i+1), s, 0)
	}
	out := append([]byte{0xff, 0xd8}, jfif...)
	out = append(out, seg...)
	return append(out, 0xff, 0xd9)
}

const webp1x1 = "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="

func prepare(t *testing.T, in []byte) *Prepared {
	t.Helper()
	out, err := Prepare(t.Context(), in)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return out
}

func dims(t *testing.T, data []byte) (int, int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decoding output: %v", err)
	}
	return cfg.Width, cfg.Height
}

func TestPrepareShrinksLandscapeJPEG(t *testing.T) {
	out := prepare(t, jpegWith(t, 4000, 3000))
	if out.ContentType != "image/jpeg" || out.Ext != "jpg" {
		t.Errorf("type %q, ext %q", out.ContentType, out.Ext)
	}
	if w, h := dims(t, out.Data); w != 2048 || h != 1536 {
		t.Errorf("shrunk to %d×%d, want 2048×1536", w, h)
	}
}

func TestPrepareShrinksPortraitPNG(t *testing.T) {
	out := prepare(t, pngWith(t, pattern(3000, 4000)))
	if out.ContentType != "image/png" || out.Ext != "png" {
		t.Errorf("type %q, ext %q", out.ContentType, out.Ext)
	}
	if w, h := dims(t, out.Data); w != 1536 || h != 2048 {
		t.Errorf("shrunk to %d×%d, want 1536×2048", w, h)
	}
}

func TestPrepareBoundary(t *testing.T) {
	in := jpegWith(t, 2048, 1100)
	if out := prepare(t, in); !bytes.Equal(out.Data, in) {
		t.Error("a 2048 px image was changed")
	}
	if w, _ := dims(t, prepare(t, jpegWith(t, 2049, 1100)).Data); w != 2048 {
		t.Errorf("a 2049 px image came back %d px wide, want 2048", w)
	}
}

func TestPrepareKeepsJPEGMetadata(t *testing.T) {
	xmp := appSeg(1, []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta/>"))
	icc := appSeg(2, append([]byte("ICC_PROFILE\x00\x01\x01"), bytes.Repeat([]byte{0x42}, 128)...))
	in := jpegWith(t, 3000, 2000, exifSeg(), xmp, icc)
	out := prepare(t, in)
	if w, _ := dims(t, out.Data); w != 2048 {
		t.Fatalf("not shrunk: %d px wide", w)
	}
	want, got := jpegSegments(in), jpegSegments(out.Data)
	if len(want) != 3 {
		t.Fatalf("fixture has %d segments, want 3", len(want))
	}
	if !slices.EqualFunc(got, want, bytes.Equal) {
		t.Errorf("segments after shrinking:\n got %q\nwant %q", got, want)
	}
}

func TestPrepareKeepsPNGChunks(t *testing.T) {
	iccp := pngChunk{"iCCP", append([]byte("icc\x00\x00"), bytes.Repeat([]byte{0x42}, 64)...)}
	text := pngChunk{"tEXt", []byte("Comment\x00hello")}
	out := prepare(t, pngWith(t, pattern(5000, 100), iccp, text))
	if w, _ := dims(t, out.Data); w != 4096 {
		t.Fatalf("not shrunk: %d px wide", w)
	}
	types, raw := pngChunks(out.Data)
	idat := slices.Index(types, "IDAT")
	for _, c := range []pngChunk{iccp, text} {
		i := slices.Index(types, c.typ)
		if i < 0 {
			t.Errorf("%s chunk dropped; chunks are %q", c.typ, types)
			continue
		}
		if !bytes.Equal(raw[i], c.bytes()) {
			t.Errorf("%s chunk changed", c.typ)
		}
		if i > idat {
			t.Errorf("%s chunk after IDAT; chunks are %q", c.typ, types)
		}
	}
}

func TestPrepareKeepsTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 6000, 100))
	for y := 0; y < 100; y++ {
		for x := 3000; x < 6000; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0xff, A: 0xff})
		}
	}
	out := prepare(t, pngWith(t, img))
	dec, err := png.Decode(bytes.NewReader(out.Data))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := dec.At(0, 0).RGBA(); a != 0 {
		t.Errorf("transparent corner has alpha %#x, want 0", a)
	}
	if _, _, _, a := dec.At(4095, 50).RGBA(); a != 0xffff {
		t.Errorf("opaque side has alpha %#x, want 0xffff", a)
	}
}

func TestPreparePassThrough(t *testing.T) {
	apng := pngWith(t, pattern(5000, 10), pngChunk{"acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0}})
	pal := image.NewPaletted(image.Rect(0, 0, 5000, 10), color.Palette{color.Black, color.White})
	var g bytes.Buffer
	if err := gif.Encode(&g, pal, nil); err != nil {
		t.Fatal(err)
	}
	webp, _ := base64.StdEncoding.DecodeString(webp1x1)
	for _, c := range []struct {
		name string
		in   []byte
		ext  string
	}{
		{"apng", apng, "png"},
		{"gif", g.Bytes(), "gif"},
		{"webp", webp, "webp"},
	} {
		out := prepare(t, c.in)
		if !bytes.Equal(out.Data, c.in) {
			t.Errorf("%s was changed", c.name)
		}
		if out.Ext != c.ext {
			t.Errorf("%s: ext %q, want %q", c.name, out.Ext, c.ext)
		}
	}
}

// heavy skips a test of large images under the race detector, which makes
// them twenty times as slow. They're processed on one goroutine, and CI runs
// all tests without it too.
func heavy(t *testing.T) {
	t.Helper()
	if raceEnabled {
		t.Skip("too slow with the race detector")
	}
}

func TestPrepareRejectsTypes(t *testing.T) {
	for _, in := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		`<html><script>alert(1)</script></html>`,
		"hello",
		"",
	} {
		if _, err := Prepare(t.Context(), []byte(in)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Prepare(%q) = %v, want ErrUnsupported", in, err)
		}
	}
}

func TestPrepareRejectsTooManyPixels(t *testing.T) {
	if _, err := Prepare(t.Context(), pngHeaderOnly(10000, 8101)); !errors.Is(err, ErrTooManyPixels) {
		t.Errorf("10000×8101: %v, want ErrTooManyPixels", err)
	}
	// What cameras call 80 megapixels.
	for _, size := range [][2]uint32{{10368, 7776}, {10328, 7760}, {10000, 8000}} {
		if _, err := Prepare(t.Context(), pngHeaderOnly(size[0], size[1])); errors.Is(err, ErrTooManyPixels) {
			t.Errorf("%d×%d: %v", size[0], size[1], err)
		}
	}
}

// Under 80 megapixels can still be too much to decode: a 16-bit PNG takes 8
// bytes a pixel, and a progressive JPEG also keeps every DCT coefficient as
// an int32. Those are refused before decoding; ordinary photos are not.
func TestPrepareRefusesCostlyDecode(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []byte
	}{
		{"16-bit PNG, 49 MP", pngHeader(7000, 7000, 16)},
		{"progressive 4:4:4 JPEG, 49 MP", jpegHeader(0xc2, 7000, 7000, 0x11, 0x11, 0x11)},
		{"progressive 4:2:0 JPEG, 54 MP", jpegHeader(0xc2, 13500, 4000, 0x22, 0x11, 0x11)},
		{"4:4:4 JPEG, 81 MP", jpegHeader(0xc0, 16200, 5000, 0x11, 0x11, 0x11)},
	} {
		if _, err := Prepare(t.Context(), c.in); !errors.Is(err, ErrTooCostly) {
			t.Errorf("%s: %v, want ErrTooCostly", c.name, err)
		}
	}
	for _, c := range []struct {
		name string
		in   []byte
	}{
		{"baseline 4:2:0 JPEG, 49 MP", jpegHeader(0xc0, 7000, 7000, 0x22, 0x11, 0x11)},
		{"baseline 4:2:0 JPEG, 81 MP", jpegHeader(0xc0, 16200, 5000, 0x22, 0x11, 0x11)},
		{"baseline 4:2:2 JPEG, 81 MP", jpegHeader(0xc0, 16200, 5000, 0x21, 0x11, 0x11)},
		{"progressive 4:2:0 JPEG, 24 MP", jpegHeader(0xc2, 6000, 4000, 0x22, 0x11, 0x11)},
		{"8-bit PNG, 49 MP", pngHeader(7000, 7000, 8)},
	} {
		// These have no image data, so the decode after the check fails;
		// what matters is that the check let them through to it.
		if _, _, err := image.DecodeConfig(bytes.NewReader(c.in)); err != nil {
			t.Fatalf("%s: fixture unreadable: %v", c.name, err)
		}
		if _, err := Prepare(t.Context(), c.in); errors.Is(err, ErrTooCostly) {
			t.Errorf("%s refused as too costly", c.name)
		}
	}
}

// TestPrepareMemoryBounded pins the memory one shrink takes. Decoding a
// 4000×3000 JPEG takes about 18 MB and the 2048 px result about 13 MB; a
// resampler with a full-size scratch buffer would add about 200 MB more.
func TestPrepareMemoryBounded(t *testing.T) {
	in := jpegWith(t, 4000, 3000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	prepare(t, in)
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 80<<20 {
		t.Errorf("shrinking a 4000×3000 JPEG allocated %d MB, want under 80", n>>20)
	}
}

// Review Focus 1: a JPEG or PNG that won't decode is refused at any size,
// not only when it's big enough to shrink.
func TestPrepareRejectsCorrupt(t *testing.T) {
	smallPNG := pngWith(t, pattern(500, 400))
	for _, c := range []struct {
		name string
		in   []byte
	}{
		{"truncated 4000 px JPEG", jpegWith(t, 4000, 3000)[:2000]},
		{"truncated 1000 px JPEG", jpegWith(t, 1000, 1000)[:2000]},
		{"truncated 500 px PNG", smallPNG[:len(smallPNG)/2]},
	} {
		if _, err := Prepare(t.Context(), c.in); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: %v, want ErrUnreadable", c.name, err)
		}
	}
}
