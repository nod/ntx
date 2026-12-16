package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"
	"time"
)

const (
	// quarters(960, 720), lossless.
	webpQuarters = "UklGRnwAAABXRUJQVlA4THAAAAAvv8OzAB8gEEjeHzqN+RcQFPwf3fxHZA/ATNs2IzmSIzkE7euI/k/Axd7Y/Md//Md//Md//Md//Md//Md//Md//Md//Md//Md//FfSxP7Y/Md//Md//Md//Md//Md//Md//Md//Md//Md//Md//FcS"
	// 96×660, the left half red, the right half transparent; lossy.
	webpAlpha = "UklGRgIBAABXRUJQVlA4WAoAAAAQAAAAXwAAkwIAQUxQSBYAAAABDzD/ERFCIJDkLz3GEf2PqgL2f3IBVlA4IMYAAABwEQCdASpgAJQCP3G42WW0ryunICgCkC4JaW7hdqAAE9gHvyL3JdWbc2vHA4JyHvtk5D32ych77ZOQ99snIe+2Tkf88oGXi8y/UD9LuN5t2LM8xlp8AQD6F9L1hwhMAfAfpdxvNuxZnmMtPgCAfQvpesOEJgD4D9LuN5t2LM8xlp8AQD6F9L1hwhMAfAfpdxvNuwoAAP7+3Df+qjscnP//wQX4g/UGpGGcKNpY4VQmlG29cDPRVrfQCFFZCAAAAAAAAAAAAAA="
)

func unbase64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func crop(t *testing.T, in []byte, f Frame) *Photo {
	t.Helper()
	p, err := Crop(t.Context(), func() ([]byte, error) { return in, nil }, f)
	if err != nil {
		t.Fatalf("Crop: %v", err)
	}
	return p
}

// upright returns raw the way a browser displays it with this orientation.
func upright(raw image.Image, o int) *image.RGBA {
	w, h := raw.Bounds().Dx(), raw.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			// Where EXIF says the file's row y and column x go.
			p := [9]image.Point{1: {x, y}, 2: {w - 1 - x, y}, 3: {w - 1 - x, h - 1 - y}, 4: {x, h - 1 - y},
				5: {y, x}, 6: {h - 1 - y, x}, 7: {h - 1 - y, w - 1 - x}, 8: {y, w - 1 - x}}[o]
			out.Set(p.X, p.Y, raw.At(x, y))
		}
	}
	return out
}

// near reports whether two colours differ by no more than a JPEG's noise.
func near(a, b color.Color) bool {
	r1, g1, b1, a1 := a.RGBA()
	r2, g2, b2, a2 := b.RGBA()
	for _, d := range []int64{int64(r1) - int64(r2), int64(g1) - int64(g2), int64(b1) - int64(b2), int64(a1) - int64(a2)} {
		if d > 0x2000 || d < -0x2000 {
			return false
		}
	}
	return true
}

// Whatever a file's own rotation, the crop is what was inside the frame on
// the screen, and it is displayed the same way up. So is one that has to be
// shrunk.
func TestCropOnEveryRotation(t *testing.T) {
	f := Frame{0.3, 0.1, 0.6, 0.7}
	check := func(name string, raw *image.RGBA, o int, wantW, wantH int) {
		t.Helper()
		out := crop(t, encodeJPEG(t, raw, exifJPEG(cameraTIFF(uint16(o)))), f)
		got := upright(decode(t, out.Large.Data), orientation(out.Large.Data, out.Large.Ext))
		if got.Rect.Dx() != wantW || got.Rect.Dy() != wantH {
			t.Errorf("%s: %v, want %d×%d", name, got.Rect, wantW, wantH)
			return
		}
		whole := upright(raw, o)
		for i := range 20 {
			for j := range 20 {
				// Where this point of the crop is on the photo. The colours
				// meet in its middle, where a JPEG blurs them.
				u, v := (float64(i)+0.5)/20, (float64(j)+0.5)/20
				x, y := f.X+u*f.W, f.Y+v*f.H
				if math.Abs(x-0.5) < 0.02 || math.Abs(y-0.5) < 0.02 {
					continue
				}
				g := got.At(int(u*float64(wantW)), int(v*float64(wantH)))
				w := whole.At(int(x*float64(whole.Rect.Dx())), int(y*float64(whole.Rect.Dy())))
				if !near(g, w) {
					t.Errorf("%s: at %.2f, %.2f it's %v, want %v", name, u, v, g, w)
					return
				}
			}
		}
	}
	for o := 1; o <= 4; o++ {
		check(fmt.Sprint("orientation ", o), quarters(400, 300), o, 240, 210)
	}
	for o := 5; o <= 8; o++ {
		check(fmt.Sprint("orientation ", o), quarters(400, 300), o, 180, 280)
	}
	heavy(t)
	check("shrunk", quarters(3600, 2400), 1, 2048, 1593)
	check("shrunk and turned", quarters(4000, 2400), 8, 1053, 2048)
}

// A crop follows the same limits as an upload and has a small copy too.
func TestCropSizes(t *testing.T) {
	heavy(t)
	big := jpegWith(t, 4200, 2100)
	for _, c := range []struct {
		name         string
		f            Frame
		wantW, wantH int
	}{
		{"pixels as they are", Frame{0.5, 0.5, 0.25, 0.4}, 1050, 840},
		{"still too large", Frame{0, 0, 0.6, 1}, 2048, 1707},
		{"a strip", Frame{0, 0.4, 1, 0.2}, 4096, 410},
		{"all of it", Frame{0, 0, 1, 1}, 2048, 1024},
		{"rounding a hair outside", Frame{0.5, 0.5, 0.5000001, 0.5}, 2048, 1024},
		{"and on the other side", Frame{-5e-17, -5e-9, 0.1, 0.1}, 420, 210},
	} {
		out := crop(t, big, c.f)
		if w, h := shown(t, out.Large.Data); w != c.wantW || h != c.wantH {
			t.Errorf("%s: %d×%d, want %d×%d", c.name, w, h, c.wantW, c.wantH)
		}
		if (out.Small != nil) != (c.wantH > SmallHeight) {
			t.Errorf("%s: small copy %v", c.name, out.Small != nil)
		} else if out.Small != nil {
			if _, h := shown(t, out.Small.Data); h != SmallHeight {
				t.Errorf("%s: small copy %d high", c.name, h)
			}
		}
		if out.Shrunk {
			t.Errorf("%s: says to keep an upload", c.name)
		}
	}
}

// What was cut out is gone from the file too, not just from the picture.
func TestCropLeavesNothingBehind(t *testing.T) {
	icc := rgbProfile(3000)
	xmp := appSeg(1, []byte("http://ns.adobe.com/xap/1.0/\x00"+secretXMP))
	note := appSeg(13, []byte("Photoshop 3.0\x00"+secretThumb))
	in := encodeJPEG(t, quarters(1600, 1400), exifJPEG(cameraTIFF(6)), xmp, iccSeg(icc), note)
	secrets := []string{secretThumb, secretNote, secretLong, secretXMP, secretText}
	for _, s := range secrets[:4] {
		if !bytes.Contains(in, []byte(s)) {
			t.Fatalf("the test photo has no %q", s)
		}
	}
	pngIn := pngWith(t, quarters(1600, 1400), pngChunk{"eXIf", cameraTIFF(6)},
		pngChunk{"tEXt", []byte("Comment\x00" + secretText)}, pngChunk{"iTXt", []byte("XML:com.adobe.xmp\x00\x00\x00\x00\x00" + secretXMP)},
		pngChunk{"gAMA", []byte{0, 0, 0xb1, 0x8f}})
	for name, in := range map[string][]byte{"jpeg": in, "png": pngIn} {
		out := crop(t, in, Frame{0, 0, 0.5, 0.5})
		for _, p := range []*Prepared{out.Large, out.Small} {
			for _, s := range secrets {
				if bytes.Contains(p.Data, []byte(s)) {
					t.Errorf("%s: the crop's file contains %q", name, s)
				}
			}
		}
		// The location stays, by decision, and so does the rotation.
		for _, s := range []string{latitude, "ExampleCam", "2026:01:02"} {
			if !bytes.Contains(out.Large.Data, []byte(s)) {
				t.Errorf("%s: the crop lost %q", name, s)
			}
		}
		if o := orientation(out.Large.Data, out.Large.Ext); o != 6 {
			t.Errorf("%s: orientation %d, want 6", name, o)
		}
	}
	if !bytes.Equal(colourProfile(crop(t, in, Frame{0, 0, 0.5, 0.5}).Large.Data, "jpg"), icc) {
		t.Error("the crop lost its colour profile")
	}
	if !bytes.Contains(crop(t, pngIn, Frame{0, 0, 0.5, 0.5}).Large.Data, []byte("gAMA")) {
		t.Error("the PNG crop lost its gamma")
	}
}

func TestScrubSurvivesNonsense(t *testing.T) {
	whole := cameraTIFF(6)
	for n := range len(whole) {
		scrubTIFF(whole[:n], 6) // must not panic
	}
	// A directory that points at itself.
	loop := tiffBlock([]tiffEntry{{tag: 0x8769, typ: 4, count: 1, val: []byte{0, 0, 0, 8}}}, nil)
	scrubTIFF(loop, 1)
	if scrubTIFF([]byte("hello"), 1) != nil {
		t.Error("something that isn't EXIF came back")
	}
	le := []byte("II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x03\x00\x00\x00\x00\x00\x00\x00")
	if out := scrubTIFF(le, 3); tiffOrientation(out) != 3 {
		t.Errorf("little-endian: %q", out)
	}
	if out := scrubTIFF(le, 1); tiffOrientation(out) != 1 {
		t.Errorf("orientation not replaced: %q", out)
	}
}

func TestCropWebP(t *testing.T) {
	vp8l := unbase64(t, webpQuarters)[20:]
	// Browsers show a WebP the way it is in the file whatever its EXIF
	// says. A JPEG's they follow, so the crop's has to say "upright".
	in := webpChunks(0x28, 960, 720, pngChunk{"ICCP", rgbProfile(900)}, pngChunk{"VP8L", vp8l}, pngChunk{"EXIF", cameraTIFF(6)})
	if w, h := shown(t, in); w != 960 || h != 720 {
		t.Errorf("displayed at %d×%d, want 960×720", w, h)
	}
	if p := photo(t, in); p.Small == nil || p.Small.Ext != "jpg" || !bytes.Equal(colourProfile(p.Small.Data, "jpg"), rgbProfile(900)) {
		t.Errorf("small copy of a WebP: %+v", p.Small)
	} else if w, h := shown(t, p.Small.Data); w != 853 || h != 640 {
		t.Errorf("small copy %d×%d, want 853×640", w, h)
	}
	out := crop(t, in, Frame{0.5, 0, 0.5, 0.5})
	if out.Large.Ext != "jpg" || !near(decode(t, out.Large.Data).At(100, 100), color.RGBA{0, 0xff, 0, 0xff}) {
		t.Errorf("crop is a %s, %v", out.Large.Ext, decode(t, out.Large.Data).At(100, 100))
	}
	if w, h := shown(t, out.Large.Data); w != 480 || h != 360 {
		t.Errorf("crop displayed at %d×%d, want 480×360", w, h)
	}
	if !bytes.Contains(out.Large.Data, []byte(latitude)) || !bytes.Equal(colourProfile(out.Large.Data, "jpg"), rgbProfile(900)) {
		t.Error("the crop lost its location or colour profile")
	}

	alpha := unbase64(t, webpAlpha)
	if out := crop(t, alpha, Frame{0.25, 0, 0.5, 1}); out.Large.Ext != "png" || out.Small.Ext != "png" {
		t.Errorf("a see-through crop is a %s and %s, want png", out.Large.Ext, out.Small.Ext)
	} else if _, _, _, a := decode(t, out.Large.Data).At(40, 300).RGBA(); a != 0 {
		t.Errorf("alpha %#x, want 0", a)
	}
	if out := crop(t, alpha, Frame{0, 0, 0.4, 1}); out.Large.Ext != "jpg" {
		t.Errorf("an opaque crop is a %s, want jpg", out.Large.Ext)
	}
}

func TestCropRefuses(t *testing.T) {
	nan, in := math.NaN(), jpegWith(t, 400, 300)
	for _, f := range []Frame{
		{}, {0, 0, 0, 1}, {0, 0, 1, -1}, {-0.1, 0, 0.5, 0.5}, {0.6, 0, 0.5, 0.5}, {0, 0.6, 0.5, 0.5},
		{nan, 0, 0.5, 0.5}, {0, 0, nan, 0.5}, {0, 0, math.Inf(1), 0.5}, {0.5, 0.5, 0.01, 0.5},
	} {
		if _, err := Crop(t.Context(), func() ([]byte, error) { return in, nil }, f); !errors.Is(err, ErrBadFrame) {
			t.Errorf("frame %v: %v, want ErrBadFrame", f, err)
		}
	}
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 900, 900), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("storage is down")
	for _, c := range []struct {
		name string
		in   []byte
		err  error
		want error
	}{
		{"gif", g.Bytes(), nil, ErrAnimated},
		{"animated PNG", pngWith(t, pattern(900, 900), pngChunk{"acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0}}), nil, ErrAnimated},
		{"animated WebP", animatedWebP(900, 900), nil, ErrAnimated},
		{"huge WebP", webpChunks(0, 9000, 8000, pngChunk{"VP8L", unbase64(t, webpQuarters)[20:]}), nil, ErrTooCostly},
		{"costly JPEG", jpegHeader(0xc2, 13500, 4000, 0x22, 0x11, 0x11), nil, ErrTooCostly},
		{"cut off", in[:2000], nil, ErrUnreadable},
		{"not an image", []byte("hello"), nil, ErrUnsupported},
		{"unreadable", nil, failed, failed},
	} {
		if _, err := Crop(t.Context(), func() ([]byte, error) { return c.in, c.err }, Frame{0, 0, 0.5, 0.5}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if len(decoding) != 0 {
		t.Error("a refused crop kept its turn")
	}
}

// cheapJPEG is a large image that is quick to make and to compress.
func cheapJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for i := range img.Y {
		img.Y[i] = uint8(i / w)
	}
	for i := range img.Cb {
		img.Cb[i], img.Cr[i] = 128, 128
	}
	return encodeJPEG(t, img)
}

// Two people cropping large photos at once need no more memory than one: for
// 32 megapixels, 48 MB for the photo and 22 for the crop.
func TestTwoLargeCropsAtOnce(t *testing.T) {
	heavy(t)
	// Go collects garbage when it sees fit. Without that, what one crop
	// leaves behind is only gone if its turn ended with a collection.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	in := cheapJPEG(t, 10000, 3200)
	var base runtime.MemStats
	debug.FreeOSMemory()
	runtime.ReadMemStats(&base)
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		var most uint64
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapInuse)
			select {
			case <-stop:
				peak <- most
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			out, err := Crop(t.Context(), func() ([]byte, error) { return in, nil }, Frame{0.05 * float64(i), 0, 0.9, 1})
			if err != nil {
				t.Error(err)
				return
			}
			if w, _ := shown(t, out.Large.Data); w != 4096 {
				t.Errorf("crop is %d wide", w)
			}
		})
	}
	wg.Wait()
	close(stop)
	if grew := int64(<-peak-base.HeapInuse) >> 20; grew > 100 {
		t.Errorf("two crops at once took %d MB, want at most 100", grew)
	}
}

// Some programs leave out the end of every directory but the first, and put
// its values there.
func TestCropKeepsTightEXIF(t *testing.T) {
	be := binary.BigEndian
	b := []byte("MM\x00\x2a\x00\x00\x00\x08")
	b = append(b, 0, 1, 0x88, 0x25, 0, 4, 0, 0, 0, 1, 0, 0, 0, 26) // GPS, at 26
	b = append(b, 0, 0, 0, 0)
	b = append(b, 0, 2, 0, 1, 0, 2, 0, 0, 0, 2, 'N', 0, 0, 0, 0, 2, 0, 5, 0, 0, 0, 3)
	b = be.AppendUint32(b, uint32(len(b)+4))
	b = append(b, latitude...)
	if got := scrubTIFF(b, 1); !bytes.Equal(got, b) {
		t.Errorf("% x, want % x", got, b)
	}
}
