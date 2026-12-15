package models

import (
	"strings"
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

// pathFixture: site A served under /posts, and a person to write posts.
func pathFixture(t *testing.T, path string) (*peopleFixture, *PostStore, *User) {
	t.Helper()
	f := newPeople(t)
	f.a.Path = path
	if err := f.sites.Update(f.a, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	return f, NewPostStore(f.db).ForSite(f.a.ID), f.person(t, "w@x.io")
}

var ownSegments = []string{"admin", "auth", "invite", "media", "static"}

// Under a path, /posts/admin is the admin, so no post can be there.
func TestReservedSlugsUnderPath(t *testing.T) {
	_, ps, u := pathFixture(t, "/posts")
	draft := &Post{Slug: "draft", Title: "Draft", Body: ".", AuthorID: &u.ID}
	if err := ps.Create(draft); err != nil {
		t.Fatal(err)
	}
	for _, slug := range ownSegments {
		if err := ps.Create(&Post{Slug: slug, Title: "T", Body: "."}); !isValidation(err) {
			t.Errorf("Create(%q) = %v, want a ValidationError", slug, err)
		}
		for name, save := range map[string]func(*Post) error{
			"Update": ps.Update, "UpdateContent": ps.UpdateContent, "UpdateDraft": ps.UpdateDraft,
		} {
			if err := save(&Post{ID: draft.ID, Slug: slug, Title: "Changed", Body: "."}); !isValidation(err) {
				t.Errorf("%s(%q) = %v, want a ValidationError", name, slug, err)
			}
		}
	}
	if got := mustGet(t, ps, draft.ID); got.Slug != "draft" || got.Title != "Draft" {
		t.Errorf("a refused save changed the post: %q %q", got.Slug, got.Title)
	}
	// There is no /blog segment under a path.
	for _, slug := range []string{"blog", "administrator", "about"} {
		if err := ps.Create(&Post{Slug: slug, Title: "T", Body: "."}); err != nil {
			t.Errorf("Create(%q): %v", slug, err)
		}
	}
}

func TestSlugsNotReservedAtRoot(t *testing.T) {
	_, ps, _ := pathFixture(t, "")
	for _, slug := range append(ownSegments, "about", "blog") {
		p := &Post{Slug: slug, Title: "T", Body: "."}
		if err := ps.Create(p); err != nil {
			t.Errorf("Create(%q): %v", slug, err)
			continue
		}
		if err := ps.UpdateContent(p); err != nil {
			t.Errorf("UpdateContent(%q): %v", slug, err)
		}
	}
}

func TestSettingPathRefusedByPosts(t *testing.T) {
	f, ps, _ := pathFixture(t, "")
	for _, p := range []*Post{
		{Slug: "admin", Title: "A draft", Body: "."},
		{Slug: "static", Title: "Live", Body: ".", Published: true},
		{Slug: "fine", Title: "Fine", Body: ".", Published: true},
	} {
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
	}
	// Another site's posts don't count.
	if err := NewPostStore(f.db).ForSite(f.b.ID).Create(&Post{Slug: "media", Title: "B", Body: "."}); err != nil {
		t.Fatal(err)
	}
	f.a.Path = "/posts"
	err := f.sites.Update(f.a, testPlatformHost)
	if !isValidation(err) {
		t.Fatalf("Update = %v, want a ValidationError", err)
	}
	for _, want := range []string{`"admin"`, `"static"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must name %s: %s", want, err)
		}
	}
	for _, not := range []string{`"fine"`, `"media"`} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("the error must not name %s: %s", not, err)
		}
	}
	if got := storedPath(t, f.sites, f.a.ID); got != "" {
		t.Errorf("a refused update set the path to %q", got)
	}
}

// The about page is a post, by default one called "about": under a path it
// sits at /posts/about itself, so it isn't in the way. Only when the about
// slug names another post would one called "about" be hidden.
func TestPathAllowsAboutPost(t *testing.T) {
	f, ps, _ := pathFixture(t, "")
	if err := ps.Create(&Post{Slug: "about", Title: "About", Body: ".", Published: true}); err != nil {
		t.Fatal(err)
	}
	f.a.Path = "/posts"
	if err := f.sites.Update(f.a, testPlatformHost); err != nil {
		t.Fatalf("setting a path on a site with an about post: %v", err)
	}
	moved := *f.a
	moved.AboutSlug = "me"
	if err := f.sites.SaveSettings(&moved, nil, testPlatformHost); !isValidation(err) || !strings.Contains(err.Error(), `"about"`) {
		t.Fatalf("pointing the about page elsewhere = %v, want a ValidationError naming the about post", err)
	}
	p, err := ps.GetBySlug("about")
	if err != nil || p == nil {
		t.Fatal(p, err)
	}
	p.Slug = "me"
	if err := ps.UpdateContent(p); err != nil {
		t.Fatal(err)
	}
	if err := f.sites.SaveSettings(&moved, nil, testPlatformHost); err != nil {
		t.Fatalf("after renaming the post: %v", err)
	}
	if err := ps.Create(&Post{Slug: "about", Title: "T", Body: "."}); !isValidation(err) {
		t.Errorf("Create(about) with the about page elsewhere = %v, want a ValidationError", err)
	}
}

// A path set while a post is being saved must see that post.
func TestSettingPathWaitsForPostWrite(t *testing.T) {
	for name, write := range map[string]func(ps *PostStore, draft *Post) error{
		"create": func(ps *PostStore, _ *Post) error { return ps.Create(&Post{Slug: "admin", Title: "T", Body: "."}) },
		"rename": func(ps *PostStore, draft *Post) error {
			return ps.UpdateContent(&Post{ID: draft.ID, Slug: "admin", Title: "T", Body: "."})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, ps, _ := pathFixture(t, "")
			draft := &Post{Slug: "draft", Title: "T", Body: "."}
			if err := ps.Create(draft); err != nil {
				t.Fatal(err)
			}
			tx := begin(t, f.db)
			if err := write(NewPostStore(tx).ForSite(f.a.ID), draft); err != nil {
				t.Fatal(err)
			}
			f.a.Path = "/posts"
			err := whileOpen(t, tx, true, func() error { return f.sites.Update(f.a, testPlatformHost) })
			if !isValidation(err) {
				t.Fatalf("Update = %v, want a ValidationError", err)
			}
		})
	}
}

// And a post saved while a path is being set must see the path.
func TestPostWriteWaitsForSettingPath(t *testing.T) {
	for name, write := range map[string]func(ps *PostStore, draft *Post) error{
		"create": func(ps *PostStore, _ *Post) error { return ps.Create(&Post{Slug: "admin", Title: "T", Body: "."}) },
		"rename": func(ps *PostStore, draft *Post) error {
			return ps.UpdateContent(&Post{ID: draft.ID, Slug: "admin", Title: "T", Body: "."})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, ps, _ := pathFixture(t, "")
			draft := &Post{Slug: "draft", Title: "T", Body: "."}
			if err := ps.Create(draft); err != nil {
				t.Fatal(err)
			}
			tx := begin(t, f.db)
			f.a.Path = "/posts"
			if err := NewSiteStore(tx).Update(f.a, testPlatformHost); err != nil {
				t.Fatal(err)
			}
			err := whileOpen(t, tx, true, func() error { return write(ps, draft) })
			if !isValidation(err) {
				t.Fatalf("post write = %v, want a ValidationError", err)
			}
		})
	}
}

// The settings page doesn't edit where a site is served or its theme. A
// save that started before they were changed must not put them back.
func TestSaveSettingsKeepsPlatformFields(t *testing.T) {
	f, _, u := pathFixture(t, "")
	before := *f.a
	moved := *f.a
	moved.Hostname, moved.Path, moved.Theme = "moved.example.com", "/posts", "other"
	if err := f.sites.Update(&moved, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sess.Create(u.ID, &f.a.ID, "", time.Hour); err != nil {
		t.Fatal(err)
	}
	before.Name = "Renamed"
	if err := f.sites.SaveSettings(&before, nil, testPlatformHost); err != nil {
		t.Fatal(err)
	}
	all, err := f.sites.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.ID == f.a.ID && (s.Name != "Renamed" || s.Hostname != "moved.example.com" || s.Path != "/posts" || s.Theme != "other") {
			t.Errorf("after the settings save: name %q at %s%s, theme %q", s.Name, s.Hostname, s.Path, s.Theme)
		}
	}
	if n := countRows(t, f.db, "sessions"); n != 1 {
		t.Errorf("%d sessions after the settings save, want 1: it signed people out", n)
	}
}
