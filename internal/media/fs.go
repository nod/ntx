package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FS stores images in a folder on disk: <root>/<site key>/<name>.
type FS struct {
	root string
}

// NewFS returns a store rooted at root, creating the folder if it's missing.
func NewFS(root string) (*FS, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &FS{root: root}, nil
}

func (s *FS) path(key string) string {
	return filepath.Join(s.root, filepath.FromSlash(key))
}

func (s *FS) siteDir(prefix string) string {
	return filepath.Join(s.root, strings.TrimSuffix(prefix, "/"))
}

// Put writes to a temp file beside the destination and renames it into
// place, so a reader never sees half a file.
func (s *FS) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if err := CheckKey(key); err != nil {
		return err
	}
	dst := s.path(key)
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), dst)
	}
	if err != nil {
		os.Remove(f.Name())
		return fmt.Errorf("storing %s: %w", key, err)
	}
	return nil
}

func (s *FS) Open(ctx context.Context, key string) (*Object, error) {
	if err := CheckKey(key); err != nil {
		return nil, err
	}
	f, err := os.Open(s.path(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
	}
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Object{Content: f, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// List skips anything in the site folder that isn't a stored image, such as
// a temp file left by an interrupted Put.
func (s *FS) List(ctx context.Context, prefix string, fn func(key string) error) error {
	if err := CheckPrefix(prefix); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.siteDir(prefix))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		k := prefix + e.Name()
		if !e.Type().IsRegular() || CheckKey(k) != nil {
			continue
		}
		if err := fn(k); err != nil {
			return err
		}
	}
	return nil
}

func (s *FS) DeletePrefix(ctx context.Context, prefix string) error {
	if err := CheckPrefix(prefix); err != nil {
		return err
	}
	return os.RemoveAll(s.siteDir(prefix))
}
