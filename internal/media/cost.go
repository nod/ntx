package media

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"math"
	"slices"
)

// What decoding an image takes in memory. It's worked out from how Go's
// decoders allocate, before any of them runs, for the worst a file with such
// a header can do: nothing else keeps a small file from taking gigabytes.
// Whatever the header leaves open counts as the more expensive case.

// decodeCost is the most bytes decoding f in full allocates, but for buffers
// and tables of a few KB.
func (f *file) decodeCost() int64 {
	w, h := int64(f.w), int64(f.h)
	switch f.Ext {
	case "jpg":
		return f.jpegCost(w, h)
	case "png":
		return pngCost(f.Data, w, h)
	case "webp":
		return webpCost(f.Data, w*h)
	}
	return w * h * 8
}

// jpegCost: image/jpeg holds one byte per sample, in blocks of 8×8, where the
// colours can have fewer samples than the brightness. Odd ratios are spread
// out to one of each per pixel. A progressive JPEG also keeps every
// coefficient, 4 bytes a sample. CMYK and RGB are then copied to an image of
// 4 bytes a pixel, and two kinds of sampling are changed by quick.
func (f *file) jpegCost(w, h int64) int64 {
	sof := jpegFrame(f.Data)
	n := len(sof.sampling)
	if n == 0 || sof.w != f.w || sof.h != f.h {
		return w * h * 24 // progressive CMYK, the worst there is
	}
	if n == 1 { // its sampling has no meaning
		sof.sampling = []byte{0x11}
	}
	var hmax, vmax, sum int64 = 1, 1, 0
	for _, s := range sof.sampling {
		sh, sv := int64(s>>4), int64(s&0x0f)
		hmax, vmax = max(hmax, sh), max(vmax, sv)
		sum += sh * sv
	}
	units := ((w + 8*hmax - 1) / (8 * hmax)) * ((h + 8*vmax - 1) / (8 * vmax)) * 64
	samples := units * sum
	cost := samples
	if n == 3 && !usualSampling(sof.sampling) {
		cost = units * hmax * vmax * 3
	}
	if sof.progressive {
		cost += 4 * samples
	}
	if n == 3 && hmax == 4*int64(sof.sampling[1]>>4) {
		cost += units * hmax * vmax / int64(sof.sampling[0]&0x0f/max(1, sof.sampling[1]&0x0f))
	}
	if n == 4 || n == 3 && (f.cfg.ColorModel == color.RGBAModel || string(sof.ids) == "RGB" || saysRGB(f.Data)) {
		cost += 4 * w * h
	}
	return cost
}

// usualSampling reports whether the decoder keeps the three components as
// they're sampled.
func usualSampling(s []byte) bool {
	if s[1] != s[2] || s[0]>>4 < s[1]>>4 || s[0]&0x0f < s[1]&0x0f || s[1] == 0 || s[1]>>4 == 0 || s[1]&0x0f == 0 {
		return false
	}
	switch (s[0]>>4/(s[1]>>4))<<4 | (s[0] & 0x0f / (s[1] & 0x0f)) {
	case 0x11, 0x12, 0x21, 0x22, 0x41, 0x42:
		return true
	}
	return false
}

// saysRGB reports whether an Adobe segment anywhere in data says that the
// colours are RGB. The decoder also heeds one that comes after a scan.
func saysRGB(data []byte) bool {
	for {
		i := bytes.Index(data, []byte("\xff\xee"))
		if i < 0 {
			return false
		}
		if data = data[i+2:]; len(data) > 13 && string(data[2:7]) == "Adobe" && data[13] == 0 {
			return true
		}
	}
}

// pngCost: image/png returns an image of 1 to 8 bytes a pixel, and holds two
// rows as they're stored. It decodes the seven passes of an interlaced one on
// their own before merging them, each with rows of its own.
func pngCost(data []byte, w, h int64) int64 {
	var depth, kind, interlace byte
	transparent := false // one of the colours is
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		switch {
		case typ == "IHDR" && len(raw) >= 8+13:
			depth, kind, interlace = raw[8+8], raw[8+9], raw[8+12]
		case typ == "tRNS":
			transparent = true
		}
		return typ != "IDAT"
	})
	channels := map[byte]int64{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}[kind]
	bpp := int64(4)
	switch {
	case kind == 3, kind == 0 && !transparent:
		bpp = 1
	}
	if depth == 16 {
		bpp *= 2
		if kind == 2 || kind == 0 && transparent || kind == 4 || kind == 6 {
			bpp = 8
		}
	}
	cost := w * h * bpp
	rows := 2 * (1 + (w*channels*int64(depth)+7)/8)
	if interlace != 0 {
		cost, rows = cost*2, rows*3
	}
	return cost + rows
}

// webpCost: a lossy WebP takes less than 2 bytes a pixel, and its data once
// more. For its transparency, which is a lossless image of its own unless
// it's stored unpacked, a copy of 4 bytes a pixel is made as well (see
// quick).
func webpCost(data []byte, px int64) int64 {
	// Without image data it won't decode. Or that claims to be longer than
	// the file, and the decoder would make room for all of it.
	cost := int64(math.MaxInt64)
	var alpha int64
	walkWebP(data, func(typ string, body []byte) bool {
		size := int64(len(body))
		switch typ {
		case "ALPH":
			if alpha = 5 * px; size > 0 && body[0]&0x03 != 0 {
				alpha += losslessCost(size, px)
			}
		case "VP8 ":
			cost = 2*px + size + alpha
		case "VP8L":
			cost = losslessCost(size, px)
		}
		return cost == math.MaxInt64
	})
	return cost
}

// losslessCost is for the image data of a lossless WebP, size bytes of it:
// 4 bytes a pixel, and up to 3 more for packed pixels and the small images
// that say how to unpack them. Then there are Huffman codes. A file can have
// 2600 sets of those, of up to 54 KB each, and every byte of it can make for
// 260 bytes of them.
func losslessCost(size, px int64) int64 {
	const sets = 2600
	return 7*px + min(size/2, sets)*3<<10 + min(260*size, sets*51<<10)
}

// startOfFrame is what that segment of a JPEG says.
type startOfFrame struct {
	progressive bool
	w, h        int
	ids         []byte // the components' names
	// sampling has the components' horizontal factor in the high half and
	// the vertical one in the low half. It's empty if there's no sof.
	sampling []byte
}

func jpegFrame(data []byte) (f startOfFrame) {
	walkJPEG(data, func(m byte, seg []byte) bool {
		if m < 0xc0 || m > 0xc2 { // baseline, extended, progressive
			return true
		}
		body := seg[4:] // precision, height, width, count, then 3 bytes a component
		if len(body) < 6 || len(body) < 6+3*int(body[5]) {
			return false
		}
		f.progressive = m == 0xc2
		f.h, f.w = int(binary.BigEndian.Uint16(body[1:])), int(binary.BigEndian.Uint16(body[3:]))
		for c := range slices.Chunk(body[6:6+3*int(body[5])], 3) {
			f.ids, f.sampling = append(f.ids, c[0]), append(f.sampling, c[1])
		}
		return false
	})
	return f
}
