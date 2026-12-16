// Package media stores uploaded images, one folder per site, on the
// filesystem or in an S3-compatible bucket, and prepares uploads for storage
// (type check, pixel cap, shrinking with metadata kept).
package media

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/nod/ntx/internal/validate"
)

// NameRe is the form of every stored image name: 16 random hex characters,
// a sanitised stem, and an extension taken from the sniffed type.
var NameRe = regexp.MustCompile(`^[0-9a-f]{16}-[a-z0-9-]{1,40}\.(jpg|png|gif|webp)$`)

var (
	ErrNotFound = errors.New("media: not found")
	ErrBadKey   = errors.New("media: bad key")
)

// CheckKey accepts only "<site key>/<name>", so no key can reach outside its
// site's folder.
func CheckKey(key string) error {
	site, name, ok := strings.Cut(key, "/")
	if !ok || validate.Key(site) != nil || !NameRe.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrBadKey, key)
	}
	return nil
}

// CheckPrefix accepts only "<site key>/".
func CheckPrefix(prefix string) error {
	site, ok := strings.CutSuffix(prefix, "/")
	if !ok || validate.Key(site) != nil {
		return fmt.Errorf("%w: prefix %q", ErrBadKey, prefix)
	}
	return nil
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// NewName returns a fresh name for an upload: "<16 hex>-<stem>.<ext>". The
// stem comes from filename without its extension; ext is the sniffed type's.
func NewName(filename, ext string) string {
	var b [8]byte
	rand.Read(b[:]) // never fails (crypto/rand)
	stem := strings.TrimSuffix(filename, path.Ext(filename))
	stem = nonAlnum.ReplaceAllString(strings.ToLower(stem), "-")
	stem = strings.Trim(stem, "-")
	if len(stem) > 40 {
		stem = strings.TrimRight(stem[:40], "-")
	}
	if stem == "" {
		stem = "image"
	}
	return hex.EncodeToString(b[:]) + "-" + stem + "." + ext
}

// Besides the image itself, a photo can have two more files under the same
// ID. Their stems start with '-', which NewName's never do, so no upload can
// be given such a name.
const (
	smallStem  = "-small"
	uploadStem = "-upload"
)

const idLen = 16

// CropName is a fresh name for a crop of the image called original. Half of
// its ID is random, and the other half says which image it belongs to, but
// only to those who know that one's name.
func CropName(original, ext string) string {
	name := NewName(stem(original), ext)
	return name[:idLen/2] + cropMark(name, original) + name[idLen:]
}

// IsCropOf reports whether name came from CropName(original, …).
func IsCropOf(name, original string) bool {
	return IsPhoto(name) && IsPhoto(original) && name[idLen/2:idLen] == cropMark(name, original)
}

func cropMark(name, original string) string {
	sum := sha256.Sum256([]byte(name[:idLen/2] + original[:idLen]))
	return hex.EncodeToString(sum[:])[:idLen/2]
}

// SmallName is the name of the small copy of the image called name.
func SmallName(name, ext string) string { return name[:idLen] + "-" + smallStem + "." + ext }

// UploadName is the name under which the upload that name was shrunk from is
// kept.
func UploadName(name string) string { return name[:idLen] + "-" + uploadStem + path.Ext(name) }

// IsPhoto reports whether name is an image's own, not one of those.
func IsPhoto(name string) bool { return NameRe.MatchString(name) && stem(name)[0] != '-' }

// IsUpload reports whether name is a kept upload, which is never served.
func IsUpload(name string) bool {
	return NameRe.MatchString(name) && stem(name) == uploadStem
}

// IsSmallOf reports whether small is the small copy of the image called name.
func IsSmallOf(small, name string) bool {
	return NameRe.MatchString(small) && NameRe.MatchString(name) && stem(small) == smallStem && stem(name) != smallStem && small[:idLen] == name[:idLen]
}

// stem is what a stored name has between its ID and its extension.
func stem(name string) string { return strings.TrimSuffix(name[idLen+1:], path.Ext(name)) }

// AltText turns an uploaded file name into markdown-safe alt text: no
// extension, '_' and '-' as spaces, and nothing that could close the
// brackets or break the line.
func AltText(filename string) string {
	alt := strings.TrimSuffix(filename, path.Ext(filename))
	return strings.Map(func(r rune) rune {
		switch r {
		case '_', '-':
			return ' '
		case '[', ']', '\\', '\r', '\n':
			return -1
		}
		return r
	}, alt)
}
