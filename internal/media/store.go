package media

import (
	"context"
	"io"
	"time"
)

// Object is a stored image opened for serving. The caller closes Content.
type Object struct {
	Content io.ReadSeekCloser
	Size    int64
	ModTime time.Time
}

// Store holds images under "<site key>/<name>" keys. Every method rejects a
// key or prefix of any other form with ErrBadKey.
type Store interface {
	// Put stores r at key.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Open returns the object at key, or ErrNotFound.
	Open(ctx context.Context, key string) (*Object, error)
	// List calls fn for every key under prefix "<site key>/".
	List(ctx context.Context, prefix string, fn func(key string) error) error
	// DeletePrefix removes every object under prefix "<site key>/".
	DeletePrefix(ctx context.Context, prefix string) error
}
