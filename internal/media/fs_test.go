package media

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFSContract(t *testing.T) {
	s, err := NewFS(filepath.Join(t.TempDir(), "m"))
	if err != nil {
		t.Fatal(err)
	}
	testStore(t, s)
}

func TestFSListSkipsStrayFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "m")
	s, err := NewFS(root)
	if err != nil {
		t.Fatal(err)
	}
	k := "a/0123456789abcdef-cat.jpg"
	if err := s.Put(context.Background(), k, bytes.NewReader([]byte("x")), 1, "image/jpeg"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".tmp-123", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(root, "a", name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if keys := list(t, s, "a/"); !slices.Equal(keys, []string{k}) {
		t.Errorf("List(a/) = %q, want [%q]", keys, k)
	}
}
