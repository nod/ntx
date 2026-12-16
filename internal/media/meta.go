package media

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
	"slices"
)

// walkJPEG calls fn with each marker segment before the first scan (marker
// byte, and the segment from its 0xff through its payload) until fn returns
// false or the scan starts. seg is only good until fn returns.
func walkJPEG(data []byte, fn func(marker byte, seg []byte) bool) {
	readJPEG(bufio.NewReader(bytes.NewReader(data)), fn)
}

// readJPEG is walkJPEG for a file that isn't in memory. It finds the segments
// exactly like Go's decoder, junk between them included. Otherwise a file
// could have one frame for the decoder, and another for whoever works out if
// there's enough memory for it.
func readJPEG(r *bufio.Reader, fn func(marker byte, seg []byte) bool) {
	var b [2]byte
	var buf []byte
	if _, err := io.ReadFull(r, b[:]); err != nil || b != [2]byte{0xff, 0xd8} {
		return
	}
	for {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return
		}
		var err error
		for b[0] != 0xff && err == nil {
			b[0] = b[1]
			b[1], err = r.ReadByte()
		}
		m := b[1]
		if m == 0 && err == nil {
			continue
		}
		for m == 0xff && err == nil { // fill bytes
			m, err = r.ReadByte()
		}
		if m == 0xd9 || err != nil { // end of image
			return
		}
		if m >= 0xd0 && m <= 0xd7 { // no length
			continue
		}
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(b[:]))
		if n < 2 || m == 0xda { // start of scan
			return
		}
		buf = slices.Grow(buf[:0], 2+n)
		seg := buf[:2+n]
		seg[0], seg[1], seg[2], seg[3] = 0xff, m, b[0], b[1]
		if _, err := io.ReadFull(r, seg[4:]); err != nil || !fn(m, seg) {
			return
		}
	}
}

// countScans is how many scans a JPEG has. Like the decoder it steps over
// other segments, whatever they contain, and stops at the end of the image.
func countScans(data []byte) int {
	n := 0
	for i := 2; i+1 < len(data); {
		next := bytes.IndexByte(data[i:], 0xff)
		if next < 0 || i+next+1 >= len(data) {
			break
		}
		i += next + 1
		switch m := data[i]; {
		case m == 0xff: // fill byte: the marker is still to come
			continue
		case m == 0xd9:
			return n
		case m == 0xda:
			n++
		}
		if m := data[i]; m != 0 && (m < 0xd0 || m > 0xd7) && i+2 < len(data) {
			i += int(binary.BigEndian.Uint16(data[i+1:]))
		}
		i++
	}
	return n
}

// jpegMetadata returns the original's APP1 segments (EXIF, XMP) and APP2
// ICC_PROFILE segments from before the first scan, concatenated in order.
// Other APP2 segments (MPF) point at data after the image and are dropped.
func jpegMetadata(data []byte) []byte {
	var out []byte
	kept := func(fn func(seg []byte)) {
		walkJPEG(data, func(m byte, seg []byte) bool {
			if m == 0xe1 || m == 0xe2 && bytes.HasPrefix(seg[4:], iccHeader) {
				fn(seg)
			}
			return true
		})
	}
	n := 0 // it can be megabytes, so it isn't left to append
	kept(func(seg []byte) { n += len(seg) })
	out = make([]byte, 0, n)
	kept(func(seg []byte) { out = append(out, seg...) })
	return out
}

// spliceJPEG puts meta right after enc's SOI.
func spliceJPEG(enc, meta []byte) []byte {
	out := make([]byte, 0, len(enc)+len(meta))
	out = append(out, enc[:2]...)
	out = append(out, meta...)
	return append(out, enc[2:]...)
}

// keptPNGChunks are the ancillary chunks a shrunk PNG keeps.
var keptPNGChunks = map[string]bool{
	"iCCP": true, "eXIf": true, "tEXt": true, "iTXt": true, "zTXt": true,
	"pHYs": true, "sRGB": true, "gAMA": true, "cHRM": true,
}

// walkPNG calls fn with each chunk's type, offset and raw bytes (length,
// type, data and CRC) until fn returns false or the chunks run out.
func walkPNG(data []byte, fn func(typ string, off int, raw []byte) bool) {
	for i := 8; i+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		if n < 0 || n > len(data)-i-12 {
			return
		}
		if !fn(string(data[i+4:i+8]), i, data[i:i+12+n]) {
			return
		}
		i += 12 + n
	}
}

// isAPNG reports whether data is an animated PNG: acTL comes before IDAT.
func isAPNG(data []byte) bool {
	found := false
	walkPNG(data, func(typ string, _ int, _ []byte) bool {
		found = typ == "acTL"
		return !found && typ != "IDAT"
	})
	return found
}

// pngMetadata returns the original's kept chunks, verbatim, in order, but
// for what lateEXIF returns.
func pngMetadata(data []byte) []byte {
	var out []byte
	pixels := false
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		pixels = pixels || typ == "IDAT"
		if keptPNGChunks[typ] && !(pixels && typ == "eXIf") {
			out = append(out, raw...)
		}
		return true
	})
	return out
}

// lateEXIF is the EXIF chunk of a PNG that only has one after its pixels,
// where browsers don't follow it.
func lateEXIF(data []byte) []byte {
	var out []byte
	pixels := false
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		pixels = pixels || typ == "IDAT"
		if typ != "eXIf" {
			return true
		}
		if pixels {
			out = raw
		}
		return false
	})
	return out
}

// pngEnd is the last chunk of every PNG.
var pngEnd = pngChunkBytes("IEND", nil)

// splicePNG puts meta before enc's first IDAT chunk.
func splicePNG(enc, meta []byte) []byte {
	at := -1
	walkPNG(enc, func(typ string, off int, _ []byte) bool {
		if typ == "IDAT" {
			at = off
		}
		return at < 0
	})
	if at < 0 {
		return enc
	}
	out := make([]byte, 0, len(enc)+len(meta))
	out = append(out, enc[:at]...)
	out = append(out, meta...)
	return append(out, enc[at:]...)
}

// walkWebP calls fn with each chunk's type and data until fn returns false
// or the chunks run out.
func walkWebP(data []byte, fn func(typ string, body []byte) bool) {
	for i := 12; i+8 <= len(data); {
		n := int64(binary.LittleEndian.Uint32(data[i+4:]))
		if n > int64(len(data)-i-8) {
			return
		}
		if !fn(string(data[i:i+4]), data[i+8:i+8+int(n)]) {
			return
		}
		i += 8 + int(n) + int(n&1)
	}
}

// isAnimatedWebP reports whether data's header has the animation flag.
func isAnimatedWebP(data []byte) bool {
	found := false
	walkWebP(data, func(typ string, body []byte) bool {
		found = typ == "VP8X" && len(body) > 0 && body[0]&0x02 != 0
		return false
	})
	return found
}

var iccHeader = []byte("ICC_PROFILE\x00")

// maxProfile is the longest colour profile that's passed on to a small copy
// or a crop. Real ones are far smaller.
const maxProfile = 4 << 20

// colourProfile is the ICC profile an image file carries, if it's one for
// RGB, the only kind that fits what ntx encodes. Otherwise it's nil.
func colourProfile(data []byte, ext string) []byte {
	var icc []byte
	switch ext {
	case "jpg":
		// In up to 255 numbered parts.
		var parts [256][]byte
		n := 0
		walkJPEG(data, func(m byte, seg []byte) bool {
			if m == 0xe2 && bytes.HasPrefix(seg[4:], iccHeader) && len(seg) > 4+len(iccHeader)+2 {
				body := seg[4+len(iccHeader):]
				n += len(body) - 2
				if n <= maxProfile {
					parts[body[0]] = bytes.Clone(body[2:])
				}
			}
			return n <= maxProfile
		})
		if n > maxProfile {
			return nil
		}
		icc = bytes.Join(parts[:], nil)
	case "png":
		walkPNG(data, func(typ string, _ int, raw []byte) bool {
			if typ != "iCCP" {
				return typ != "IDAT"
			}
			// A name, a zero, the compression method, the packed profile.
			_, packed, ok := bytes.Cut(raw[8:len(raw)-4], []byte{0})
			if !ok || len(packed) < 1 {
				return false
			}
			if zr, err := zlib.NewReader(bytes.NewReader(packed[1:])); err == nil {
				if b, err := io.ReadAll(io.LimitReader(zr, maxProfile+1)); err == nil && len(b) <= maxProfile {
					icc = b
				}
			}
			return false
		})
	case "webp":
		walkWebP(data, func(typ string, body []byte) bool {
			if typ == "ICCP" && len(body) <= maxProfile {
				icc = body
			}
			return typ != "ICCP"
		})
	}
	if len(icc) < 20 || string(icc[16:20]) != "RGB " {
		return nil
	}
	return icc
}

// jpegSegment is an application segment: 0xff, marker, length, body.
func jpegSegment(marker byte, body ...[]byte) []byte {
	seg := []byte{0xff, marker, 0, 0}
	for _, b := range body {
		seg = append(seg, b...)
	}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(seg)-2))
	return seg
}

// jpegProfile is a colour profile as JPEG segments, as many as it needs. It
// is nil for one too long for the format.
func jpegProfile(icc []byte) []byte {
	const most = 0xffff - 2 - 14
	n := (len(icc) + most - 1) / most
	if n > 255 {
		return nil
	}
	out := make([]byte, 0, len(icc)+n*(0xffff+2-most))
	for i := range n {
		part := icc[i*most : min(len(icc), (i+1)*most)]
		out = append(out, jpegSegment(0xe2, iccHeader, []byte{byte(i + 1), byte(n)}, part)...)
	}
	return out
}

func pngChunkBytes(typ string, body []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	b = append(append(b, typ...), body...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
}

func pngProfile(icc []byte) []byte {
	var z bytes.Buffer
	z.WriteString("icc\x00\x00")
	zw := zlib.NewWriter(&z)
	zw.Write(icc)
	zw.Close()
	return pngChunkBytes("iCCP", z.Bytes())
}

// pngColour returns the original's chunks that say how its colours are
// meant, without a profile. They're a few bytes each.
func pngColour(data []byte) []byte {
	var out []byte
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		switch typ {
		case "sRGB", "gAMA", "cHRM", "pHYs":
			if len(raw) <= 12+32 {
				out = append(out, raw...)
			}
		}
		return typ != "IDAT"
	})
	return out
}
