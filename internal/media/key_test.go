package media

import (
	"errors"
	"strings"
	"testing"
)

func TestCropName(t *testing.T) {
	original := NewName("Lake at dawn.jpg", "jpg")
	a, b := CropName(original, "png"), CropName(original, "png")
	if !IsPhoto(a) || !strings.HasSuffix(a, "-lake-at-dawn.png") || a == b || a[8:16] == b[8:16] {
		t.Errorf("crops of %s: %s and %s", original, a, b)
	}
	other := NewName("Lake at dawn.jpg", "jpg")
	for _, c := range []struct {
		name, original string
		want           bool
	}{
		{a, original, true},
		{b, original, true},
		{a, other, false},
		{other, original, false},
		{original, original, false},
		{original, a, false},
		{SmallName(a, "jpg"), original, false},
		{"", original, false},
		{a, "", false},
	} {
		if got := IsCropOf(c.name, c.original); got != c.want {
			t.Errorf("IsCropOf(%q, %q) = %v", c.name, c.original, got)
		}
	}
}

func TestNewNameAndAlt(t *testing.T) {
	names := []struct {
		filename, ext, suffix string
	}{
		{"IMG 0042.JPG", "jpg", "-img-0042.jpg"},
		{"日本.JPG", "jpg", "-image.jpg"},
		{"noext", "png", "-noext.png"},
		{strings.Repeat("a", 200) + ".png", "png", "-" + strings.Repeat("a", 40) + ".png"},
		{"--x--.gif", "gif", "-x.gif"},
		{"a]b[c\n.png", "png", "-a-b-c.png"},
	}
	for _, c := range names {
		got := NewName(c.filename, c.ext)
		if !NameRe.MatchString(got) {
			t.Errorf("NewName(%q, %q) = %q, doesn't match NameRe", c.filename, c.ext, got)
		}
		if !strings.HasSuffix(got, c.suffix) {
			t.Errorf("NewName(%q, %q) = %q, want suffix %q", c.filename, c.ext, got, c.suffix)
		}
		if len(got) != 16+len(c.suffix) {
			t.Errorf("NewName(%q, %q) = %q, want 16 hex chars then %q", c.filename, c.ext, got, c.suffix)
		}
	}
	if a, b := NewName("x.jpg", "jpg"), NewName("x.jpg", "jpg"); a == b {
		t.Errorf("two names for the same file are equal: %q", a)
	}

	alts := []struct{ filename, want string }{
		{"My_Cat-photo.jpg", "My Cat photo"},
		{"a]b[c\n.png", "abc"},
		{"noext", "noext"},
		{`a\.png`, "a"}, // a trailing backslash would escape the closing ]
	}
	for _, c := range alts {
		if got := AltText(c.filename); got != c.want {
			t.Errorf("AltText(%q) = %q, want %q", c.filename, got, c.want)
		}
	}
}

// badKeys are rejected by CheckKey and by every store method.
var badKeys = []string{
	"../x/0123456789abcdef-cat.jpg",
	"a/../b/0123456789abcdef-cat.jpg",
	"a/cat.jpg",
	"A/0123456789abcdef-cat.jpg",
	"a/0123456789abcdef-cat.svg",
	"a",
	"a/b/0123456789abcdef-cat.jpg",
	"a/0123456789abcdef-cat.jpg/",
}

func TestCheckKey(t *testing.T) {
	if err := CheckKey("a/0123456789abcdef-cat.jpg"); err != nil {
		t.Errorf("good key rejected: %v", err)
	}
	for _, k := range badKeys {
		if err := CheckKey(k); !errors.Is(err, ErrBadKey) {
			t.Errorf("CheckKey(%q) = %v, want ErrBadKey", k, err)
		}
	}
	if err := CheckPrefix("a/"); err != nil {
		t.Errorf("CheckPrefix(\"a/\") = %v", err)
	}
	for _, p := range []string{"", "a", "../", "a/b/"} {
		if err := CheckPrefix(p); !errors.Is(err, ErrBadKey) {
			t.Errorf("CheckPrefix(%q) = %v, want ErrBadKey", p, err)
		}
	}
}
