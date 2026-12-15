package models

import (
	"testing"
	"time"
)

// storedPath reads a site's path back from the database.
func storedPath(t *testing.T, s *SiteStore, id int64) string {
	t.Helper()
	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, site := range all {
		if site.ID == id {
			return site.Path
		}
	}
	t.Fatalf("site %d not found", id)
	return ""
}

func TestNormalizePath(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "/": "", "  ": "", "//": "",
		"/posts": "/posts", "posts": "/posts", " /posts/ ": "/posts", "posts//": "/posts", "a/b/": "/a/b",
		// Left for validate.Path to refuse.
		"//posts": "//posts", "/a//b": "/a//b",
	} {
		if got := NormalizePath(in); got != want {
			t.Errorf("NormalizePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSitePathSavedAndLoaded(t *testing.T) {
	s := NewSiteStore(newTestSiteDB(t))
	site := &Site{Key: "a", Hostname: "a.example.com", Theme: "default", Path: "posts/"}
	if err := s.Create(site, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	if got := storedPath(t, s, site.ID); got != "/posts" || site.Path != "/posts" {
		t.Fatalf("created with posts/: stored %q, returned %q, want /posts", got, site.Path)
	}
	site.Path = "/a b"
	if err := s.Update(site, testPlatformHost); !isValidation(err) {
		t.Fatalf("Update to a bad path = %v, want a ValidationError", err)
	}
	if got := storedPath(t, s, site.ID); got != "/posts" {
		t.Errorf("a refused update changed the path to %q", got)
	}
	site.Path = ""
	if err := s.Update(site, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	if got := storedPath(t, s, site.ID); got != "" {
		t.Errorf("path after removing it: %q", got)
	}
}

// Cookies are limited to the path, so sessions from the old one end, as
// they do when the hostname changes.
func TestPathChangeEndsSessions(t *testing.T) {
	f := newPeople(t)
	u := f.person(t, "w@x.io")
	for _, site := range []*Site{f.a, f.b} {
		if _, err := f.sess.Create(u.ID, &site.ID, "", time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	f.a.Name = "Renamed"
	if err := f.sites.Update(f.a, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, f.db, "sessions"); n != 2 {
		t.Fatalf("%d sessions after an update that kept the path, want 2", n)
	}
	f.a.Path = "/posts"
	if err := f.sites.Update(f.a, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, f.db, "sessions"); n != 1 {
		t.Errorf("%d sessions after the path changed, want only site B's", n)
	}
}
