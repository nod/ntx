package media

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Files made to take far more memory or time than their size suggests.

// flatPNG is a black PNG of the given IHDR values; extra chunks come before
// its pixels.
func flatPNG(w, h uint32, depth, ct, interlace byte, extra ...[]byte) []byte {
	ih := make([]byte, 13)
	binary.BigEndian.PutUint32(ih, w)
	binary.BigEndian.PutUint32(ih[4:], h)
	ih[8], ih[9], ih[12] = depth, ct, interlace
	ch := map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}[ct]
	row := func(w int) int64 { return 1 + int64((w*ch*int(depth)+7)/8) }
	var total int64
	if interlace == 0 {
		total = int64(h) * row(int(w))
	} else {
		for _, p := range [][4]int{{8, 8, 0, 0}, {8, 8, 4, 0}, {4, 8, 0, 4}, {4, 4, 2, 0}, {2, 4, 0, 2}, {2, 2, 1, 0}, {1, 2, 0, 1}} {
			pw, ph := (int(w)-p[2]+p[0]-1)/p[0], (int(h)-p[3]+p[1]-1)/p[1]
			if pw > 0 && ph > 0 {
				total += int64(ph) * row(pw)
			}
		}
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zero := make([]byte, 1<<16)
	for total > 0 {
		n := min(total, int64(len(zero)))
		zw.Write(zero[:n])
		total -= n
	}
	zw.Close()
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, pngChunkBytes("IHDR", ih)...)
	for _, e := range extra {
		out = append(out, e...)
	}
	out = append(out, pngChunkBytes("IDAT", z.Bytes())...)
	return append(out, pngChunkBytes("IEND", nil)...)
}

func testSeg(m byte, body ...byte) []byte { return jpegSegment(m, body) }

// flatJPEG is a JPEG of one colour. ids and hv are its components' names and
// sampling; adobe is the Adobe segment's transform, or -1 for no segment.
// With fake, the frame is only found by a reader that skips junk the way
// Go's decoder does; one that doesn't finds a small grey frame.
func flatJPEG(w, h int, sof byte, ids []byte, hv []byte, adobe int, fake bool) []byte {
	sofb := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), byte(len(ids))}
	for i, id := range ids {
		sofb = append(sofb, id, hv[i], 0)
	}
	var head []byte
	if adobe >= 0 {
		head = append(head, testSeg(0xee, append([]byte("Adobe"), 0, 100, 0, 0, 0, 0, byte(adobe))...)...)
	}
	head = append(head, testSeg(sof, sofb...)...)
	out := []byte{0xff, 0xd8}
	if fake {
		// "\xff\x00" is junk, but looks like a segment that ends in the
		// comment, right before another frame.
		n := 2 + len(head) + 4
		out = append(out, 0xff, 0x00, byte(n>>8), byte(n))
		head = append(head, testSeg(0xfe, testSeg(0xc0, 8, byte(h>>8), byte(h), byte(w>>8), byte(w), 1, 1, 0x11, 0)...)...)
	}
	out = append(out, head...)
	// DHT: one 1-bit code for value 0, DC 0 and AC 0.
	for _, t := range []byte{0x00, 0x10} {
		out = append(out, testSeg(0xc4, append(append([]byte{t, 1}, make([]byte, 15)...), 0)...)...)
	}
	sos := []byte{byte(len(ids))}
	for _, id := range ids {
		sos = append(sos, id, 0)
	}
	blocks := 0
	hm, vm := 1, 1
	for _, s := range hv {
		hm, vm = max(hm, int(s>>4)), max(vm, int(s&15))
		blocks += int(s>>4) * int(s&15)
	}
	blocks *= ((w + 8*hm - 1) / (8 * hm)) * ((h + 8*vm - 1) / (8 * vm))
	bits := 2 * blocks
	if sof == 0xc2 {
		sos, bits = append(sos, 0, 0, 0), blocks
	} else {
		sos = append(sos, 0, 63, 0)
	}
	out = append(out, testSeg(0xda, sos...)...)
	out = append(out, make([]byte, bits/8+8)...)
	return append(out, 0xff, 0xd9)
}

// lsb writes bits the way lossless WebP has them.
type lsb struct {
	b   []byte
	acc uint64
	n   uint
}

func (w *lsb) put(v uint64, n uint) {
	w.acc |= v << w.n
	w.n += n
	for w.n >= 8 {
		w.b = append(w.b, byte(w.acc))
		w.acc >>= 8
		w.n -= 8
	}
}

// code writes a Huffman code, its top bit first.
func (w *lsb) code(c uint64, n uint) {
	for i := int(n) - 1; i >= 0; i-- {
		w.put(c>>i&1, 1)
	}
}

// clOrder is the order code length codes come in.
var clOrder = []int{17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

func (w *lsb) clc(lens map[int]uint64) {
	w.put(0, 1) // not simple
	w.put(15, 4)
	for _, s := range clOrder {
		w.put(lens[s], 3)
	}
	w.put(0, 1) // all symbols follow
}

func (w *lsb) simple(sym uint64) { w.put(1, 1); w.put(0, 1); w.put(1, 1); w.put(sym, 8) }

// run writes n lengths, the first as code c, the rest as repeats ('0').
func (w *lsb) run(c uint64, cn uint, n int) {
	w.code(c, cn)
	n--
	for n >= 6 {
		w.code(0, 1)
		w.put(3, 2)
		n -= 6
	}
	for ; n > 0; n-- {
		w.code(c, cn)
	}
}

// bigTrees is a lossless WebP of one colour with as many Huffman codes as
// possible, each as large as possible: more than 50 KB of memory for every
// 200 bytes.
func bigTrees(side, groups int) []byte {
	w := &lsb{}
	w.put(0x2f, 8)
	w.put(uint64(side-1), 14)
	w.put(uint64(side-1), 14)
	w.put(0, 1)
	w.put(0, 3)
	w.put(0, 1)  // no transform
	w.put(1, 1)  // colour cache
	w.put(11, 4) // of 2048
	w.put(1, 1)  // many Huffman groups
	w.put(2, 3)  // tiles of 16
	t := (side + 15) / 16
	w.put(0, 1) // the tile image: no cache
	w.clc(map[int]uint64{0: 1, 8: 1})
	for s := range 280 {
		if s < 256 {
			w.code(1, 1)
		} else {
			w.code(0, 1)
		}
	}
	w.clc(map[int]uint64{0: 1, 4: 1})
	for s := range 256 {
		if s < 16 {
			w.code(1, 1)
		} else {
			w.code(0, 1)
		}
	}
	w.simple(0)
	w.simple(0)
	w.simple(0)
	for i := range t * t {
		g := i % groups
		w.code(uint64(g&255), 8)
		w.code(uint64(g>>8), 4)
	}
	for range groups {
		w.clc(map[int]uint64{16: 1, 11: 2, 12: 2})
		w.run(2, 2, 1768)
		w.run(3, 2, 560)
		for range 3 {
			w.clc(map[int]uint64{16: 1, 8: 1})
			// '0' is 8, '1' is 16 here: canonical order is by symbol.
			w.code(0, 1)
			for range 42 {
				w.code(1, 1)
				w.put(3, 2)
			}
			w.code(1, 1)
			w.put(0, 2)
		}
		w.simple(1)
	}
	w.code(0, 11)
	for range 3 {
		w.code(0, 8)
	}
	left := side*side - 1
	for left > 0 {
		n := min(left, 4096)
		w.code(256+23, 11)
		w.put(uint64(n-3072-1), 10)
		left -= n
	}
	w.put(0, 32)
	out := []byte("RIFF\x00\x00\x00\x00WEBPVP8L")
	out = binary.LittleEndian.AppendUint32(out, uint32(len(w.b)))
	out = append(out, w.b...)
	if len(out)%2 == 1 {
		out = append(out, 0)
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out
}

// chain is an EXIF block of n directories with one entry each, which points
// at the next.
func chain(n int) []byte {
	b := []byte("MM\x00\x2a\x00\x00\x00\x08")
	for i := range n {
		b = append(b, 0, 1, 0x87, 0x69, 0, 4, 0, 0, 0, 1)
		b = binary.BigEndian.AppendUint32(b, uint32(8+14*(i+1)))
	}
	return b
}

// tight packs the directories 12 bytes apart: each one's only used entry is
// also where the next directory starts; its count is the low half of the
// pointer before it.
func tight(n int) []byte {
	b := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01")
	for i := range n {
		b = append(b, 0x87, 0x69, 0, 4, 0, 0, 0, 1)
		b = binary.BigEndian.AppendUint32(b, uint32(8+12*(i+1)))
	}
	// Room for the last directories' counts.
	return append(b, make([]byte, 65536*12)...)
}

// scans is a grey progressive JPEG with n refinement scans that each say
// "nothing more" for every block of it.
func scans(side, n int) []byte {
	out := []byte{0xff, 0xd8}
	out = append(out, testSeg(0xc2, 8, byte(side>>8), byte(side), byte(side>>8), byte(side), 1, 1, 0x11, 0)...)
	out = append(out, testSeg(0xc4, append(append([]byte{0x10, 1}, make([]byte, 15)...), 0xe0)...)...)
	one := testSeg(0xda, 1, 1, 0, 1, 63, 0x10)
	blocks := ((side + 7) / 8) * ((side + 7) / 8)
	var acc, nb uint
	put := func(v, c uint) {
		acc, nb = acc<<c|v, nb+c
		for nb >= 8 {
			b := byte(acc >> (nb - 8))
			nb -= 8
			one = append(one, b)
			if b == 0xff {
				one = append(one, 0)
			}
		}
	}
	for blocks > 0 {
		put(0, 1)
		put(1<<14-1, 14)
		blocks -= 32767
	}
	put(0, 7)
	for range n {
		out = append(out, one...)
	}
	return append(out, 0xff, 0xd9)
}

// allocated is how much memory f allocates, garbage included.
func allocated(f func()) int64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc - before.TotalAlloc)
}

// The estimate is all that stands between an upload and the server's memory,
// so it has to hold for every kind of image the decoders take.
func TestDecodeCostIsEnough(t *testing.T) {
	heavy(t)
	const s = 1600
	trns := func(b ...byte) []byte { return pngChunkBytes("tRNS", b) }
	jpg := func(sof byte, ids string, hv string, adobe int) []byte {
		return flatJPEG(s, s, sof, []byte(ids), []byte(hv), adobe, false)
	}
	palette := pngChunkBytes("PLTE", make([]byte, 6))
	for _, c := range []struct {
		name string
		in   []byte
		// rough: how many times the memory it needs the estimate may be.
		rough float64
	}{
		{"JPEG", jpg(0xc0, "\x01\x02\x03", "\x22\x11\x11", -1), 1.1},
		{"JPEG 4:4:4", jpg(0xc0, "\x01\x02\x03", "\x11\x11\x11", -1), 1.1},
		{"JPEG 4:2:2", jpg(0xc0, "\x01\x02\x03", "\x21\x11\x11", -1), 1.1},
		{"JPEG, odd sampling", jpg(0xc0, "\x01\x02\x03", "\x21\x12\x11", -1), 1.1},
		{"JPEG, little brightness", jpg(0xc0, "\x01\x02\x03", "\x11\x22\x22", -1), 1.1},
		{"JPEG 4:1:1", jpg(0xc0, "\x01\x02\x03", "\x41\x11\x11", -1), 1.1},
		{"JPEG 4:1:0", jpg(0xc0, "\x01\x02\x03", "\x42\x11\x11", -1), 1.1},
		{"progressive JPEG 4:1:1", jpg(0xc2, "\x01\x02\x03", "\x41\x11\x11", -1), 1.1},
		{"JPEG, grey", jpg(0xc0, "\x01", "\x11", -1), 1.1},
		{"JPEG, grey, sampling that doesn't count", jpg(0xc0, "\x01", "\x22", -1), 1.1},
		{"JPEG, RGB by its names", jpg(0xc0, "RGB", "\x11\x11\x11", -1), 1.1},
		{"JPEG, RGB 4:2:0", jpg(0xc0, "RGB", "\x22\x11\x11", -1), 1.1},
		{"JPEG, RGB by Adobe", jpg(0xc0, "\x01\x02\x03", "\x11\x11\x11", 0), 1.1},
		{"JPEG, RGB, said after the scan starts", lateAdobe(jpg(0xc0, "\x01\x02\x03", "\x22\x11\x11", -1)), 1.1},
		{"JPEG, Adobe, not RGB", jpg(0xc0, "\x01\x02\x03", "\x11\x11\x11", 1), 1.1},
		{"JPEG, CMYK", jpg(0xc0, "\x01\x02\x03\x04", "\x11\x11\x11\x11", 0), 1.1},
		{"JPEG, YCCK", jpg(0xc0, "\x01\x02\x03\x04", "\x22\x11\x11\x22", 2), 1.2},
		{"progressive JPEG", jpg(0xc2, "\x01\x02\x03", "\x22\x11\x11", -1), 1.1},
		{"progressive JPEG 4:4:4", jpg(0xc2, "\x01\x02\x03", "\x11\x11\x11", -1), 1.1},
		{"progressive JPEG, RGB", jpg(0xc2, "RGB", "\x11\x11\x11", -1), 1.1},
		{"progressive JPEG, CMYK", jpg(0xc2, "\x01\x02\x03\x04", "\x11\x11\x11\x11", 0), 1.1},
		{"JPEG with its frame behind junk", flatJPEG(s, s, 0xc2, []byte("\x01\x02\x03\x04"), []byte("\x11\x11\x11\x11"), 0, true), 1.1},
		{"JPEG, one pixel high", flatJPEG(60000, 1, 0xc2, []byte("\x01\x02\x03"), []byte("\x42\x11\x11"), -1, false), 1.1},
		{"PNG", flatPNG(s, s, 8, 2, 0), 1.1},
		{"PNG with one transparent colour", flatPNG(s, s, 8, 2, 0, trns(0, 1, 0, 1, 0, 1)), 1.1},
		{"PNG, RGBA", flatPNG(s, s, 8, 6, 0), 1.1},
		{"PNG, 16-bit", flatPNG(s, s, 16, 2, 0), 1.1},
		{"PNG, 16-bit RGBA", flatPNG(s, s, 16, 6, 0), 1.1},
		{"PNG, grey", flatPNG(s, s, 8, 0, 0), 1.1},
		{"PNG, black and white", flatPNG(s, s, 1, 0, 0), 1.1},
		{"PNG, grey with a transparent one", flatPNG(s, s, 8, 0, 0, trns(0, 1)), 1.1},
		{"PNG, 1-bit with a transparent one", flatPNG(s, s, 1, 0, 0, trns(0, 1)), 1.1},
		{"PNG, 16-bit grey", flatPNG(s, s, 16, 0, 0), 1.1},
		{"PNG, 16-bit grey with a transparent one", flatPNG(s, s, 16, 0, 0, trns(1, 1)), 1.1},
		{"PNG, grey and alpha", flatPNG(s, s, 8, 4, 0), 1.1},
		{"PNG, 16-bit grey and alpha", flatPNG(s, s, 16, 4, 0), 1.1},
		{"PNG, palette", flatPNG(s, s, 8, 3, 0, palette), 1.1},
		{"PNG, interlaced", flatPNG(s, s, 8, 6, 1), 1.1},
		{"PNG, interlaced 16-bit grey with a transparent one", flatPNG(s, s, 16, 0, 1, trns(1, 1)), 1.1},
		{"PNG, one row", flatPNG(s*s, 1, 8, 6, 0), 1.1},
		{"PNG, one row of 16-bit grey with a transparent one", flatPNG(s*s, 1, 16, 0, 0, trns(1, 1)), 1.1},
		{"PNG, interlaced, two rows", flatPNG(s*s/2, 2, 8, 6, 1), 1.6},
		{"PNG, interlaced, three rows of 16-bit grey with a transparent one", flatPNG(s*s/3, 3, 16, 0, 1, trns(1, 1)), 1.6},
		{"WebP, lossless", bigTrees(s, 1), 4},
		{"WebP, lossless, with many codes", bigTrees(s, 2600), 1.1},
	} {
		f, err := inspect(c.in)
		if err != nil && strings.Contains(err.Error(), "subsampling ratio") {
			continue // Go 1.26 doesn't take every kind
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if w, h, err := Size(bytes.NewReader(c.in)); err != nil || w != f.w || h != f.h {
			t.Errorf("%s: Size says %d×%d, %v; it's %d×%d", c.name, w, h, err, f.w, f.h)
		}
		took := allocated(func() {
			img, _, err := image.Decode(bytes.NewReader(c.in))
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
				return
			}
			quick(img)
		})
		if c.name == "WebP, lossless, with many codes" {
			// Making a code leaves two lists of its symbols behind, one code
			// at a time. The collector takes care of those.
			took -= 2600 * 2 * 4 * (256 + 24 + 2048 + 3*256 + 40)
		}
		const some = 1 << 20 // for buffers and tables
		if cost := f.decodeCost(); took > cost+some || float64(cost) > c.rough*float64(took)+some {
			t.Errorf("%s: estimated %.1f MB, took %.1f", c.name, float64(cost)/(1<<20), float64(took)/(1<<20))
		}
	}
}

// Every way three components can be sampled, common or not.
func TestDecodeCostOfAnySampling(t *testing.T) {
	heavy(t)
	var all []byte
	for _, h := range []byte{1, 2, 4} {
		for _, v := range []byte{1, 2, 4} {
			all = append(all, h<<4|v)
		}
	}
	decoded := 0
	for _, a := range all {
		for _, b := range all {
			for _, c := range all {
				hv := []byte{a, b, c}
				in := flatJPEG(700, 500, 0xc0, []byte("\x01\x02\x03"), hv, -1, false)
				f, err := inspect(in)
				if err != nil {
					continue
				}
				cost := f.decodeCost()
				var img image.Image
				took := allocated(func() {
					if img, _, err = image.Decode(bytes.NewReader(in)); err == nil {
						quick(img)
					}
				})
				if err == nil {
					decoded++
				}
				if took > cost+100<<10 {
					t.Errorf("% x: estimated %d KB, took %d", hv, cost>>10, took>>10)
				}
			}
		}
	}
	if decoded < 10 { // Go 1.27 takes hundreds
		t.Errorf("only %d kinds could be decoded", decoded)
	}
}

// lateAdobe puts an Adobe segment that says RGB at the end of a JPEG.
func lateAdobe(in []byte) []byte {
	eoi := len(in) - 2
	return append(append(bytes.Clone(in[:eoi]), testSeg(0xee, []byte("Adobe\x00\x64\x00\x00\x00\x00\x00")...)...), in[eoi:]...)
}

// A crop rewrites the EXIF data of a file anyone may have made.
func TestHostileEXIF(t *testing.T) {
	for _, c := range []struct {
		name string
		exif []byte
	}{
		{"a long chain of directories", chain(4000)},
		{"a longer one", chain(1_800_000)},
		{"overlapping directories", tight(4000)},
		{"more of them", tight(16_000)},
		{"many pointers in one directory", fan()},
	} {
		in := flatPNG(32, 32, 8, 2, 0, pngChunkBytes("eXIf", c.exif))
		start := time.Now()
		crop(t, in, Frame{0, 0, 1, 1})
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s: took %v", c.name, took)
		}
	}
}

// fan is a directory whose entries all point at directories that are long
// themselves.
func fan() []byte {
	b := make([]byte, 65000)
	copy(b, "MM\x00\x2a\x00\x00\x00\x08")
	const n = 2700
	binary.BigEndian.PutUint16(b[8:], n)
	for i := range n {
		e := b[10+12*i:]
		copy(e, "\x87\x69\x00\x04\x00\x00\x00\x01")
		at := 10 + 12*n + 2*i
		binary.BigEndian.PutUint32(e[8:], uint32(at))
		binary.BigEndian.PutUint16(b[at:], 2000)
	}
	return b
}

// A tiny file can ask for the same pixels again and again.
func TestManyScans(t *testing.T) {
	if _, err := Prepare(t.Context(), scans(64, maxScans)); err != nil {
		t.Errorf("%d scans: %v", maxScans, err)
	}
	// What looks like one in other data isn't: a video can follow a photo.
	in := jpegWith(t, 30, 20, testSeg(0xfe, bytes.Repeat([]byte{0xff, 0xda}, 300)...))
	in = append(in, bytes.Repeat([]byte{0xff, 0xda, 1}, 300)...)
	if _, err := Prepare(t.Context(), in); err != nil {
		t.Errorf("data around a photo: %v", err)
	}
	start := time.Now()
	if _, err := Prepare(t.Context(), scans(6000, 20_000)); !errors.Is(err, ErrTooCostly) {
		t.Errorf("20000 scans: %v, want ErrTooCostly", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("20000 scans took %v", took)
	}
}

func TestDecodingStops(t *testing.T) {
	in := scans(2000, maxScans)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Prepare(ctx, in); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("after the request ended: %v", err)
	}
	defer func(d time.Duration) { decodeTime = d }(decodeTime)
	decodeTime = 5 * time.Millisecond
	if _, err := Prepare(t.Context(), in); !errors.Is(err, ErrTooCostly) {
		t.Errorf("a request that waits: %v, want ErrTooCostly", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stopping took %v", took)
	}
	if len(decoding) != 0 {
		t.Error("the turn wasn't given back")
	}
}

// Looking up a size happens outside the queue, several at a time.
func TestSizeTakesLittleMemory(t *testing.T) {
	comment := testSeg(0xfe, make([]byte, 65000)...)
	exif := exifJPEG(orientationTIFF(6))
	small := jpegWith(t, 60, 40)
	long := bytes.Clone(small[:2])
	for range 300 {
		long = append(long, comment...)
	}
	long = append(append(long, exif...), small[2:]...)
	many := func(b []byte) []byte { return bytes.Repeat(b, 300) }
	manyFrames := append(append(append(bytes.Clone(small[:2]), testSeg(0xc0, 8, 0, 60, 0, 40, 1, 1, 0x11, 0)...), many(testSeg(0xc0, append([]byte{8, 0, 60, 0, 40, 1, 1, 0x11, 0}, make([]byte, 65000)...)...))...), small[2:]...)
	text := pngChunkBytes("tEXt", make([]byte, 20<<20))
	fullEXIF := pngChunkBytes("eXIf", append(orientationTIFF(6), make([]byte, 65000)...))
	for _, c := range []struct {
		name string
		in   []byte
		w, h int
	}{
		{"JPEG", long, 40, 60},
		{"JPEG with many frames", manyFrames, 40, 60},
		{"PNG", flatPNG(60, 40, 8, 2, 0, text, pngChunkBytes("eXIf", orientationTIFF(6))), 40, 60},
		{"PNG with EXIF data many times", flatPNG(60, 40, 8, 2, 0, many(fullEXIF)), 40, 60},
		{"PNG whose first EXIF data is too long", flatPNG(60, 40, 8, 2, 0, pngChunkBytes("eXIf", append(orientationTIFF(6), make([]byte, 1<<20)...)), fullEXIF), 60, 40},
		{"PNG with EXIF data before and after", lateEXIFPNG(flatPNG(60, 40, 8, 2, 0, fullEXIF), 3), 40, 60},
		{"PNG with EXIF data after its pixels", lateEXIFPNG(flatPNG(60, 40, 8, 2, 0), 6), 60, 40},
		{"PNG with a palette many times", flatPNG(60, 40, 8, 3, 0, pngChunkBytes("PLTE", make([]byte, 6)), many(pngChunkBytes("PLTE", make([]byte, 65001)))), 60, 40},
	} {
		// Read by hand, as from storage: nothing is in memory already.
		r := io.MultiReader(bytes.NewReader(c.in))
		var w, h int
		var err error
		took := allocated(func() { w, h, err = Size(r) })
		if w != c.w || h != c.h || err != nil {
			t.Errorf("%s: %d×%d, %v", c.name, w, h, err)
		}
		if took > 1<<20 {
			t.Errorf("%s: took %d KB", c.name, took>>10)
		}
		// The same as from all of the file, if that can be uploaded.
		if f, err := inspect(c.in); err != nil {
			continue
		} else if w, h := f.displayed(f.w, f.h); w != c.w || h != c.h {
			t.Errorf("%s: %d×%d when it's uploaded", c.name, w, h)
		}
	}
}

// lateEXIFPNG puts EXIF data at the end of a PNG.
func lateEXIFPNG(in []byte, orientation int) []byte {
	end := len(in) - len(pngEnd)
	return append(append(bytes.Clone(in[:end]), pngChunkBytes("eXIf", orientationTIFF(orientation))...), in[end:]...)
}

// Browsers don't follow EXIF data that comes after a PNG's pixels.
func TestEXIFAfterPixels(t *testing.T) {
	heavy(t)
	late := func(w, h int) []byte { return lateEXIFPNG(pngWith(t, pattern(w, h)), 6) }
	p := photo(t, late(1200, 700))
	if w, h := shown(t, p.Large.Data); w != 1200 || h != 700 {
		t.Errorf("shown as %d×%d", w, h)
	}
	if w, h := shown(t, p.Small.Data); w != 1097 || h != 640 {
		t.Errorf("small copy shown as %d×%d", w, h)
	}
	// Nor may it start to count when the image is shrunk.
	p = photo(t, late(2100, 900))
	if w, h := shown(t, p.Large.Data); w != 2100 || h != 900 {
		t.Errorf("wide: shown as %d×%d", w, h)
	}
	p = photo(t, late(2100, 1400))
	if w, h := shown(t, p.Large.Data); w != 2048 || h != 1365 {
		t.Errorf("shrunk: shown as %d×%d", w, h)
	}
	if !bytes.Contains(p.Large.Data, []byte("eXIf")) {
		t.Error("shrunk: the EXIF data is gone")
	}
}

// A chunk can claim to be longer than the file, and the decoder makes room
// for it before it finds out.
func TestWebPLongerThanItsFile(t *testing.T) {
	le := binary.LittleEndian
	in := []byte("RIFF\x00\x00\x00\x10WEBPVP8 \x00\x00\x00\x08")
	// A 16×16 key frame with a first partition of 20 bytes, whose header asks
	// for 8 more partitions.
	in = append(in, 0x90, 0x02, 0x00, 0x9d, 0x01, 0x2a, 16, 0, 16, 0)
	in = append(in, make([]byte, 80)...)
	le.PutUint32(in[4:], 1<<28)
	le.PutUint32(in[16:], 1<<27)
	f, err := inspect(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.affordable(); !errors.Is(err, ErrTooCostly) {
		t.Errorf("%v, want ErrTooCostly", err)
	}
	if p := photo(t, in); p.Small != nil || !bytes.Equal(p.Large.Data, in) {
		t.Error("it isn't stored as it is")
	}
}

// Colour profiles are unpacked and put together. Real ones have a few KB.
func TestHugeColourProfile(t *testing.T) {
	icc := rgbProfile(16 << 20)
	var segs []byte
	for i := range 255 {
		segs = append(segs, appSeg(2, append([]byte{'I', 'C', 'C', '_', 'P', 'R', 'O', 'F', 'I', 'L', 'E', 0, byte(i + 1), 255}, icc[i*65000:(i+1)*65000]...))...)
	}
	for name, in := range map[string][]byte{"jpg": jpegWith(t, 900, 700, segs), "webp": webpWithICC(icc)} {
		var got []byte
		if took := allocated(func() { got = colourProfile(in, name) }); got != nil || took > 6<<20 {
			t.Errorf("%s: %d bytes of profile, took %d MB", name, len(got), took>>20)
		}
	}
}

func webpWithICC(icc []byte) []byte {
	b := append([]byte("RIFF\x00\x00\x00\x00WEBPICCP"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(b[16:], uint32(len(icc)))
	return append(b, icc...)
}
