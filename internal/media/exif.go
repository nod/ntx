package media

import (
	"bytes"
	"encoding/binary"
	"slices"
)

// EXIF data is a TIFF file: directories of 12-byte entries, whose values
// are in the entry if they fit in 4 bytes and elsewhere in the block if not.

const (
	tagOrientation = 0x0112
	tagExif        = 0x8769 // these three point at another directory
	tagGPS         = 0x8825
	tagInterop     = 0xa005
)

// droppedTags are values scrubTIFF never keeps, because they hold pictures
// or can: strips and JPEG previews, other images, XMP, Photoshop's data and
// the camera maker's own.
var droppedTags = map[uint16]bool{
	0x0111: true, 0x0117: true, 0x0144: true, 0x0145: true, 0x014a: true,
	0x0201: true, 0x0202: true, 0x02bc: true, 0x8649: true, 0x927c: true,
}

// maxEXIF is the longest EXIF block a JPEG can hold. The other formats have
// no such limit, but nothing sensible is longer.
const maxEXIF = 0xffff

// maxKeptValue is the longest value scrubTIFF keeps. Ordinary ones are far
// shorter, and no preview is.
const maxKeptValue = 1 << 10

// tiffTypeSize is the bytes one value of each type takes; index 0 and
// unknown types take none.
var tiffTypeSize = [...]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8}

func tiffOrder(b []byte) binary.ByteOrder {
	switch {
	case len(b) < 8:
		return nil
	case string(b[:4]) == "MM\x00\x2a":
		return binary.BigEndian
	case string(b[:4]) == "II\x2a\x00":
		return binary.LittleEndian
	}
	return nil
}

// tiffDir is the entries of the directory at off, as one slice, or nil if
// it isn't all there.
func tiffDir(b []byte, o binary.ByteOrder, off uint32) []byte {
	if int64(off)+2 > int64(len(b)) {
		return nil
	}
	n := int64(o.Uint16(b[off:])) * 12
	start := int64(off) + 2
	if start+n > int64(len(b)) {
		return nil
	}
	return b[start : start+n]
}

// tiffOrientation is the orientation in an EXIF block, read as browsers do:
// anything unusual is 1, upright.
func tiffOrientation(b []byte) int {
	o := tiffOrder(b)
	if o == nil || len(b) > maxEXIF {
		return 1
	}
	for e := range slices.Chunk(tiffDir(b, o, o.Uint32(b[4:])), 12) {
		if o.Uint16(e) == tagOrientation {
			v := int(o.Uint16(e[8:]))
			if o.Uint16(e[2:]) == 3 && o.Uint32(e[4:]) == 1 && v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// scrubTIFF returns a copy of an EXIF block that has nothing left of the
// picture it came with, for a crop: what was cut out must not survive in an
// embedded thumbnail or preview. It copies what it knows to be safe into an
// empty block, at the same offsets, instead of looking for what isn't. An
// orientation in it becomes the given one. It returns nil if b isn't
// readable as EXIF.
//
// There are at most four directories in an EXIF block, each in its place. b
// may well claim to have more: it's whatever someone uploaded.
func scrubTIFF(b []byte, orientation int) []byte {
	o := tiffOrder(b)
	if o == nil || len(b) > maxEXIF {
		return nil
	}
	out := make([]byte, len(b))
	end := copy(out, b[:8])
	keep := func(off, n int64) bool {
		if off < 8 || off+n > int64(len(b)) {
			return false
		}
		copy(out[off:off+n], b[off:off+n])
		end = max(end, int(off+n))
		return true
	}
	// inside says in which directory another one's pointer may be. Each is
	// followed once.
	inside := map[uint16]uint16{tagExif: 0, tagGPS: 0, tagInterop: tagExif}
	seen := map[uint32]bool{}
	var dir func(off uint32, which uint16) bool
	dir = func(off uint32, which uint16) bool {
		entries := tiffDir(b, o, off)
		if entries == nil || off < 8 || seen[off] {
			return false
		}
		seen[off] = true
		var kept []byte
		for e := range slices.Chunk(entries, 12) {
			e = slices.Clone(e)
			tag, typ, count, val := o.Uint16(e), o.Uint16(e[2:]), o.Uint32(e[4:]), o.Uint32(e[8:])
			if droppedTags[tag] || int(typ) >= len(tiffTypeSize) {
				continue
			}
			n := int64(tiffTypeSize[typ]) * int64(count)
			switch {
			case tag == tagExif || tag == tagGPS || tag == tagInterop:
				if in, left := inside[tag]; !left || in != which {
					continue
				}
				delete(inside, tag)
				if !dir(val, tag) {
					continue
				}
			case n == 0 || n > maxKeptValue:
				continue
			case n > 4 && !keep(int64(val), n):
				continue
			case tag == tagOrientation && typ == 3 && count == 1:
				o.PutUint16(e[8:], uint16(orientation))
			}
			kept = append(kept, e...)
		}
		// The entries. After the first directory, the next one's place is
		// cleared: that would be the thumbnail's. The others have none, and
		// some programs put values there.
		at := int(off)
		o.PutUint16(out[at:], uint16(len(kept)/12))
		clear(out[at+2 : at+2+len(entries)])
		copy(out[at+2:], kept)
		end = max(end, at+2+len(kept))
		if next := at + 2 + len(kept); next+4 <= len(out) {
			if which == 0 {
				clear(out[next : next+4])
			}
			end = max(end, next+4)
		}
		return true
	}
	if !dir(o.Uint32(b[4:]), 0) {
		return nil
	}
	return out[:end]
}

// orientationTIFF is an EXIF block with an orientation and nothing else.
func orientationTIFF(orientation int) []byte {
	b := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	b[19] = byte(orientation)
	return b
}

var exifHeader = []byte("Exif\x00\x00")

// exifData is the EXIF block of an image file, or nil.
func exifData(data []byte, ext string) []byte {
	var exif []byte
	switch ext {
	case "jpg":
		walkJPEG(data, func(m byte, seg []byte) bool {
			if m == 0xe1 && bytes.HasPrefix(seg[4:], exifHeader) {
				exif = bytes.Clone(seg[4+len(exifHeader):])
			}
			return exif == nil
		})
	case "png":
		walkPNG(data, func(typ string, _ int, raw []byte) bool {
			if typ == "eXIf" {
				exif = raw[8 : len(raw)-4]
			}
			return exif == nil
		})
	case "webp":
		walkWebP(data, func(typ string, body []byte) bool {
			if typ == "EXIF" {
				exif = bytes.TrimPrefix(body, exifHeader)
			}
			return exif == nil
		})
	}
	return exif
}

// orientation is how browsers turn an image for display. They follow a
// JPEG's and a PNG's EXIF data, but not a WebP's, nor any that comes after a
// PNG's pixels.
func orientation(data []byte, ext string) int {
	if ext != "jpg" && (ext != "png" || lateEXIF(data) != nil) {
		return 1
	}
	return tiffOrientation(exifData(data, ext))
}
