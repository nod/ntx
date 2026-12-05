package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
)

// testStore is the contract every Store implementation passes.
func testStore(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	k := "a/0123456789abcdef-cat.jpg"

	if err := s.Put(ctx, k, bytes.NewReader([]byte("hello")), 5, "image/jpeg"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	obj, err := s.Open(ctx, k)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := io.ReadAll(obj.Content)
	if err != nil || string(got) != "hello" {
		t.Errorf("read %q, %v; want \"hello\"", got, err)
	}
	if obj.Size != 5 {
		t.Errorf("Size = %d, want 5", obj.Size)
	}
	if obj.ModTime.IsZero() {
		t.Error("ModTime is zero")
	}
	if _, err := obj.Content.Seek(1, io.SeekStart); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	got, err = io.ReadAll(obj.Content)
	if err != nil || string(got) != "ello" {
		t.Errorf("after seek read %q, %v; want \"ello\"", got, err)
	}
	if err := obj.Content.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}

	if _, err := s.Open(ctx, "a/fedcba9876543210-missing.jpg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open missing = %v, want ErrNotFound", err)
	}

	other := "b/0123456789abcdef-dog.png"
	if err := s.Put(ctx, other, bytes.NewReader([]byte("woof")), 4, "image/png"); err != nil {
		t.Fatalf("Put other: %v", err)
	}
	if keys := list(t, s, "a/"); !slices.Equal(keys, []string{k}) {
		t.Errorf("List(a/) = %q, want [%q]", keys, k)
	}

	for _, bad := range badKeys {
		if err := s.Put(ctx, bad, bytes.NewReader([]byte("x")), 1, "image/jpeg"); !errors.Is(err, ErrBadKey) {
			t.Errorf("Put(%q) = %v, want ErrBadKey", bad, err)
		}
		if _, err := s.Open(ctx, bad); !errors.Is(err, ErrBadKey) {
			t.Errorf("Open(%q) = %v, want ErrBadKey", bad, err)
		}
	}
	if err := s.List(ctx, "../", func(string) error { return nil }); !errors.Is(err, ErrBadKey) {
		t.Errorf("List(../) = %v, want ErrBadKey", err)
	}
	if err := s.DeletePrefix(ctx, ""); !errors.Is(err, ErrBadKey) {
		t.Errorf("DeletePrefix(\"\") = %v, want ErrBadKey", err)
	}

	if err := s.DeletePrefix(ctx, "a/"); err != nil {
		t.Fatalf("DeletePrefix(a/): %v", err)
	}
	if _, err := s.Open(ctx, k); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open after delete = %v, want ErrNotFound", err)
	}
	if obj, err := s.Open(ctx, other); err != nil {
		t.Errorf("other site's object gone after DeletePrefix(a/): %v", err)
	} else {
		obj.Content.Close()
	}
	if keys := list(t, s, "a/"); len(keys) != 0 {
		t.Errorf("List(a/) after delete = %q, want none", keys)
	}
	if err := s.DeletePrefix(ctx, "a/"); err != nil {
		t.Errorf("DeletePrefix on an empty prefix: %v", err)
	}
}

func list(t *testing.T, s Store, prefix string) []string {
	t.Helper()
	var keys []string
	err := s.List(context.Background(), prefix, func(k string) error {
		keys = append(keys, k)
		return nil
	})
	if err != nil {
		t.Fatalf("List(%q): %v", prefix, err)
	}
	return keys
}
