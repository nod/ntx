package media

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
)

// walkJPEG calls fn with each marker segment before the first scan (marker
// byte, and the segment from its 0xff through its payload) until fn returns
// false or the scan starts.
func walkJPEG(data []byte, fn func(marker byte, seg []byte) bool) {
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		m := data[i+1]
		switch {
		case m == 0xff: // fill byte
			i++
			continue
		case m == 0xda || m == 0xd9: // start of scan, end of image
			return
		case m == 0x01 || (m >= 0xd0 && m <= 0xd7): // no length
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(data[i+2:]))
		if n < 2 || i+2+n > len(data) {
			return
		}
		if !fn(m, data[i:i+2+n]) {
			return
		}
		i += 2 + n
	}
}

// jpegMetadata returns the original's APP1 segments (EXIF, XMP) and APP2
// ICC_PROFILE segments from before the first scan, concatenated in order.
// Other APP2 segments (MPF) point at data after the image and are dropped.
func jpegMetadata(data []byte) []byte {
	var out []byte
	walkJPEG(data, func(m byte, seg []byte) bool {
		if m == 0xe1 || (m == 0xe2 && bytes.HasPrefix(seg[4:], []byte("ICC_PROFILE\x00"))) {
			out = append(out, seg...)
		}
		return true
	})
	return out
}

// jpegFrame reads the start-of-frame segment: whether the JPEG is
// progressive, and each component's sampling byte (horizontal factor in the
// high nibble, vertical in the low). It returns no sampling if there's no
// readable frame.
func jpegFrame(data []byte) (progressive bool, sampling []byte) {
	walkJPEG(data, func(m byte, seg []byte) bool {
		if m < 0xc0 || m > 0xc2 { // baseline, extended, progressive
			return true
		}
		body := seg[4:] // precision, height, width, count, then 3 bytes a component
		if len(body) < 6 || len(body) < 6+3*int(body[5]) {
			return false
		}
		progressive = m == 0xc2
		for k := 0; k < int(body[5]); k++ {
			sampling = append(sampling, body[6+3*k+1])
		}
		return false
	})
	return progressive, sampling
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

// pngInterlaced reports whether data's IHDR asks for Adam7 interlacing.
func pngInterlaced(data []byte) bool {
	interlaced := false
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		interlaced = typ == "IHDR" && len(raw) >= 8+13 && raw[8+12] != 0
		return false
	})
	return interlaced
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

// pngMetadata returns the original's kept chunks, verbatim, in order.
func pngMetadata(data []byte) []byte {
	var out []byte
	walkPNG(data, func(typ string, _ int, raw []byte) bool {
		if keptPNGChunks[typ] {
			out = append(out, raw...)
		}
		return true
	})
	return out
}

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

// maxProfile caps an unpacked colour profile; real ones are far smaller.
const maxProfile = 4 << 20

// colourProfile is the ICC profile an image file carries, if it's one for
// RGB, the only kind that fits what ntx encodes. Otherwise it's nil.
func colourProfile(data []byte, ext string) []byte {
	var icc []byte
	switch ext {
	case "jpg":
		// In up to 255 numbered parts.
		var parts [256][]byte
		walkJPEG(data, func(m byte, seg []byte) bool {
			if m == 0xe2 && bytes.HasPrefix(seg[4:], iccHeader) && len(seg) > 4+len(iccHeader)+2 {
				body := seg[4+len(iccHeader):]
				parts[body[0]] = body[2:]
			}
			return true
		})
		for _, p := range parts {
			icc = append(icc, p...)
		}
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
			if typ == "ICCP" {
				icc = body
			}
			return icc == nil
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
	var out []byte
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
