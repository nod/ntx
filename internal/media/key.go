// Package media stores uploaded images, one folder per site, on the
// filesystem or in an S3-compatible bucket, and prepares uploads for storage
// (type check, pixel cap, shrinking with metadata kept).
package media

import (
	"crypto/rand"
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
