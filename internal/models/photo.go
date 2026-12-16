package models

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/nod/ntx/internal/media"
)

// What a post is. It's decided when the post is created and never changes.
const (
	KindArticle = "article"
	KindMosaic  = "mosaic"
)

const (
	// MaxPhotos is the most photos a mosaic can have.
	MaxPhotos = 500
	// MaxCaption is the longest caption, in characters.
	MaxCaption = 1000
)

// Photo is one photo of a mosaic. Addresses are in the stored form
// /media/<name>, without the site's path, like those in a post's body.
type Photo struct {
	URL string `json:"url"`
	// Small is the copy for the mosaic and for covers; "" if URL serves as
	// that too.
	Small string `json:"small,omitempty"`
	// W and H are the size of URL the way it's displayed.
	W       int    `json:"w"`
	H       int    `json:"h"`
	Caption string `json:"caption,omitempty"`
	// Full gives the photo a row to itself, as wide as the mosaic.
	Full bool `json:"full,omitempty"`
	// Original is what the photo was cropped from; nil if it wasn't. No
	// public page may mention its address.
	Original *Original `json:"original,omitempty"`
}

// Original is the uncropped photo, for another crop or none, and the part of
// it that the current crop shows.
type Original struct {
	URL   string      `json:"url"`
	Small string      `json:"small,omitempty"`
	W     int         `json:"w"`
	H     int         `json:"h"`
	Crop  media.Frame `json:"crop"`
}

// Thumb is the address of the smallest copy of the photo.
func (p Photo) Thumb() string {
	if p.Small != "" {
		return p.Small
	}
	return p.URL
}

// Mosaic reports whether the post is a mosaic.
func (p Post) Mosaic() bool { return p.Kind == KindMosaic }

// Cover is the photo that stands for the post in lists: a mosaic's first.
// It's nil for an article.
func (p Post) Cover() *Photo {
	if !p.Mosaic() || len(p.Photos) == 0 {
		return nil
	}
	return &p.Photos[0]
}

// encodePhotos is photos as the photos columns have them. nil is "": no
// list, as opposed to an empty one.
func encodePhotos(photos []Photo) (string, error) {
	if photos == nil {
		return "", nil
	}
	if err := CheckPhotos(photos); err != nil {
		return "", err
	}
	b, err := json.Marshal(photos)
	return string(b), err
}

// CheckPhotos refuses a list with too many photos or too long a caption.
func CheckPhotos(photos []Photo) error {
	if len(photos) > MaxPhotos {
		return invalid("a mosaic can have at most %d photos; this one has %d", MaxPhotos, len(photos))
	}
	for i, p := range photos {
		if utf8.RuneCountInString(p.Caption) > MaxCaption {
			return invalid("the caption of photo %d is too long: at most %d characters", i+1, MaxCaption)
		}
	}
	return nil
}

// decodePhotos is encodePhotos undone.
func decodePhotos(s string) ([]Photo, error) {
	if s == "" {
		return nil, nil
	}
	var photos []Photo
	if err := json.Unmarshal([]byte(s), &photos); err != nil {
		return nil, fmt.Errorf("photos: %w", err)
	}
	return photos, nil
}
