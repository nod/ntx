package media

import (
	"bytes"
	"encoding/binary"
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
