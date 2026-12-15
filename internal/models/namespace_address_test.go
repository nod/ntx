package models

import (
	"strings"
	"testing"
	"time"

	"gorm.io/gorm/clause"
)

// step is one change to site A that a test makes through the stores.
type step func(f *peopleFixture) error

func addNS(name, route string) step {
	return func(f *peopleFixture) error {
		return f.sites.CreateNamespace(f.a.ID, &Namespace{Name: name, Route: route})
	}
}

// nsNamed is the ID of site A's namespace with this label.
func nsNamed(f *peopleFixture, label string) int64 {
	all, _ := f.sites.List()
	for _, s := range all {
		if s.ID != f.a.ID {
			continue
		}
		for _, n := range s.Namespaces {
			if n.Label() == label {
				return n.ID
			}
		}
	}
	return -1
}

func reroute(name, route string) step {
	return func(f *peopleFixture) error {
		return f.sites.UpdateNamespace(f.a.ID, Namespace{ID: nsNamed(f, name), Name: name, Route: route}, 0)
	}
}

func deleteNS(name string) step {
	return func(f *peopleFixture) error { return f.sites.DeleteNamespace(f.a.ID, nsNamed(f, name), 0) }
}

func section(slug string) step {
	return func(f *peopleFixture) error {
		return f.sites.SaveSettings(&Site{ID: f.a.ID, AboutSlug: "about"}, []Section{{Slug: slug, Pages: []SectionPage{{Slug: "one"}}}}, testPlatformHost)
	}
}

// draft adds an unpublished post: it counts, since it would be hidden once
// published. ns is the namespace's label.
func draft(ns, slug string) step {
	return func(f *peopleFixture) error {
		return NewPostStore(f.db).ForSite(f.a.ID).Create(&Post{Slug: slug, Title: "T", Body: ".", NamespaceID: nsNamed(f, ns)})
	}
}

// rename gives the draft called "spare" another slug.
func rename(slug string) step {
	return func(f *peopleFixture) error {
		ps := NewPostStore(f.db).ForSite(f.a.ID)
		p, err := ps.GetBySlug("spare")
		if err != nil {
			return err
		}
		p.Slug = slug
		return ps.UpdateContent(p)
	}
}

func sitePath(path string) step {
	return func(f *peopleFixture) error {
		f.a.Path = path
		return f.sites.Update(f.a, testPlatformHost)
	}
}

func run(t *testing.T, f *peopleFixture, steps ...step) {
	t.Helper()
	for i, s := range steps {
		if err := s(f); err != nil {
			t.Fatalf("step %d: %v", i+1, err)
		}
	}
}

// Two things can't have one address, whichever came first.
func TestAddressClashes(t *testing.T) {
	for name, tc := range map[string]struct {
		given []step
		a, b  step
		says  []string // the message names both sides
	}{
		"two namespaces":               {nil, addNS("Projects", "/projects"), addNS("Work", "/projects"), []string{"/projects"}},
		"a rerouted namespace":         {[]step{addNS("Work", "/work")}, addNS("Projects", "/projects"), reroute("Work", "/projects"), []string{"/projects", "Projects", "Work"}},
		"a section":                    {nil, addNS("Projects", "/projects"), section("projects"), []string{"Projects", "/projects", `"projects"`}},
		"under a section":              {nil, addNS("One", "/projects/one"), section("projects"), []string{"One", "/projects/one", `"projects"`}},
		"a section under a path":       {[]step{sitePath("/posts")}, addNS("Notes", "/posts/notes"), section("notes"), []string{"Notes", "/posts/notes", `"notes"`}},
		"a post in the first":          {nil, addNS("Talks", "/blog/talks"), draft("Blog", "talks"), []string{"Talks", "/blog/talks", `"talks"`}},
		"a post in another":            {[]step{addNS("Projects", "/projects")}, addNS("Talks", "/projects/talks"), draft("Projects", "talks"), []string{"Talks", "/projects/talks", `"talks"`}},
		"a renamed post":               {[]step{draft("Blog", "spare")}, addNS("Talks", "/blog/talks"), rename("talks"), []string{"Talks", "/blog/talks", `"talks"`}},
		"a post under a path":          {[]step{sitePath("/posts")}, addNS("Talks", "/posts/talks"), draft("Posts", "talks"), []string{"Talks", "/posts/talks", `"talks"`}},
		"the site's path":              {nil, addNS("Projects", "/posts"), sitePath("/posts"), []string{"/posts"}},
		"own pages under the path":     {nil, addNS("Files", "/posts/media"), sitePath("/posts"), []string{"Files", "/posts/media", "ntx's own"}},
		"below own pages":              {nil, addNS("Files", "/posts/static/x"), sitePath("/posts"), []string{"Files", "/posts/static/x", "ntx's own"}},
		"a section, by the path":       {[]step{section("notes")}, addNS("Notes", "/posts/notes"), sitePath("/posts"), []string{"Notes", "/posts/notes", `"notes"`}},
		"the path, under a namespace":  {[]step{addNS("Top", "/a")}, draft("Top", "b"), sitePath("/a/b"), []string{"/a/b", `"b"`}},
		"a post that the path reveals": {[]step{draft("Blog", "talks")}, addNS("Talks", "/posts/talks"), sitePath("/posts"), []string{"Talks", "/posts/talks", `"talks"`}},
	} {
		for order, steps := range map[string][2]step{"a first": {tc.a, tc.b}, "b first": {tc.b, tc.a}} {
			t.Run(name+", "+order, func(t *testing.T) {
				f := newPeople(t)
				run(t, f, tc.given...)
				run(t, f, steps[0])
				before := *siteNow(t, f.sites, f.a.ID)
				err := steps[1](f)
				if !isValidation(err) {
					t.Fatalf("second change = %v, want a ValidationError", err)
				}
				for _, s := range tc.says {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("%q doesn't mention %s", err, s)
					}
				}
				after := siteNow(t, f.sites, f.a.ID)
				if after.Path != before.Path || len(after.Namespaces) != len(before.Namespaces) || len(after.Sections) != len(before.Sections) {
					t.Errorf("a refused change was saved: %+v → %+v", before, *after)
				}
			})
		}
	}
}

// ntx's own addresses are never free.
func TestRoutesOfOwnPagesRefused(t *testing.T) {
	for path, routes := range map[string][]string{
		"":       {"/blog", "/about", "/about/me", "/auth", "/invite", "/invite/x", "/media", "/static", "/static/css"},
		"/posts": {"/posts", "/posts/about", "/posts/auth/x", "/posts/invite", "/posts/media", "/posts/static"},
	} {
		f := newPeople(t)
		run(t, f, sitePath(path))
		for _, r := range routes {
			if err := addNS("N", r)(f); !isValidation(err) || !strings.Contains(err.Error(), r) {
				t.Errorf("site at %q, route %s: %v, want a ValidationError naming it", path, r, err)
			}
		}
	}
}

// Addresses that only look alike.
func TestNeighboursAllowed(t *testing.T) {
	for name, steps := range map[string][]step{
		"a post named like a namespace":     {addNS("Projects", "/projects"), draft("Blog", "projects")},
		"a section with the same start":     {section("projects"), addNS("P", "/projects-2")},
		"a section under the path":          {sitePath("/posts"), section("projects"), addNS("P", "/projects")},
		"own names outside the path":        {sitePath("/posts"), addNS("S", "/static"), addNS("B", "/blog"), addNS("A", "/about")},
		"own names as slugs elsewhere":      {sitePath("/posts"), addNS("P", "/projects"), draft("P", "static"), draft("P", "admin"), draft("P", "about")},
		"two levels below a post":           {draft("Blog", "talks"), addNS("Old", "/blog/talks/old")},
		"the path under a namespace":        {addNS("Top", "/a"), sitePath("/a/b"), draft("Top", "c")},
		"same slug, below another's route":  {addNS("P", "/projects"), addNS("T", "/projects/talks"), draft("Blog", "talks")},
		"saving a namespace without change": {addNS("P", "/projects"), reroute("P", "/projects")},
	} {
		t.Run(name, func(t *testing.T) {
			run(t, newPeople(t), steps...)
		})
	}
}

func TestNamespaceNames(t *testing.T) {
	f := newPeople(t)
	run(t, f, addNS("  Projects ", " projects/ "))
	if n := siteNow(t, f.sites, f.a.ID).Namespaces[1]; n.Name != "Projects" || n.Route != "/projects" {
		t.Errorf("stored as %+v, want a tidied name and route", n)
	}
	for _, name := range []string{"", "  ", "projects", "BLOG"} {
		if err := addNS(name, "/other")(f); !isValidation(err) {
			t.Errorf("adding %q = %v, want a ValidationError", name, err)
		}
	}
	for _, route := range []string{"", "/", "/a b", "/x/admin"} {
		if err := addNS("Other", route)(f); !isValidation(err) || !strings.Contains(err.Error(), "route") {
			t.Errorf("adding at %q = %v, want a ValidationError about the route", route, err)
		}
	}
	// The first can be named and unnamed; its route isn't its own.
	for _, name := range []string{"Essays", ""} {
		if err := f.sites.UpdateNamespace(f.a.ID, Namespace{Name: name, Route: "/elsewhere"}, 0); err != nil {
			t.Fatal(err)
		}
		if n := siteNow(t, f.sites, f.a.ID).Namespaces[0]; n.Name != name || n.Route != "/blog" {
			t.Errorf("the first = %+v, want %q at /blog", n, name)
		}
	}
	if err := f.sites.UpdateNamespace(f.a.ID, Namespace{Name: "projects"}, 0); !isValidation(err) {
		t.Errorf("naming the first like another = %v, want a ValidationError", err)
	}
	// The same name and route on another site are fine.
	if err := f.sites.CreateNamespace(f.b.ID, &Namespace{Name: "Projects", Route: "/projects"}); err != nil {
		t.Error(err)
	}
}

func TestSetLanding(t *testing.T) {
	f := newNamespaces(t)
	in, other, elsewhere := f.post(t, f.projects, "in"), f.post(t, f.projects, "other"), f.post(t, 0, "elsewhere")
	d := &Post{Slug: "draft", Title: "D", Body: ".", NamespaceID: f.projects}
	if err := f.ps.Create(d); err != nil {
		t.Fatal(err)
	}
	set := func(ns, id int64) error {
		n := *siteNow(t, f.sites, f.a.ID).Namespace(ns)
		return f.sites.UpdateNamespace(f.a.ID, n, id)
	}
	landing := func(ns int64) string {
		p, err := f.ps.LandingPost(ns)
		if err != nil {
			t.Fatal(err)
		}
		if p == nil {
			return ""
		}
		return p.Slug
	}
	version := mustGet(t, f.ps, in.ID).ContentUpdatedAt
	for _, id := range []int64{in.ID, in.ID, other.ID} {
		if err := set(f.projects, id); err != nil {
			t.Fatal(err)
		}
	}
	if got := landing(f.projects); got != "other" {
		t.Errorf("landing = %q, want the last one picked", got)
	}
	if !mustGet(t, f.ps, in.ID).ContentUpdatedAt.Equal(version) {
		t.Error("becoming the landing page isn't an edit of the post")
	}
	for name, id := range map[string]int64{"a draft": d.ID, "a post elsewhere": elsewhere.ID, "no such post": 9999} {
		if err := set(f.projects, id); !isValidation(err) {
			t.Errorf("%s as landing page = %v, want a ValidationError", name, err)
		}
	}
	if err := set(0, elsewhere.ID); err != nil {
		t.Fatal(err)
	}
	if landing(f.projects) != "other" || landing(0) != "elsewhere" {
		t.Errorf("landings = %q and %q, want other and elsewhere", landing(f.projects), landing(0))
	}
	if err := set(f.projects, 0); err != nil || landing(f.projects) != "" || landing(0) != "elsewhere" {
		t.Errorf("after clearing one: %v, %q and %q", err, landing(f.projects), landing(0))
	}
}

func TestDeleteNamespace(t *testing.T) {
	f := newNamespaces(t)
	a, b := f.post(t, f.projects, "a"), f.post(t, f.projects, "b")
	essay := f.post(t, 0, "essay")
	f.setLanding(t, a.ID)
	if _, err := f.ps.SavePending(f.w.ID, &Post{ID: essay.ID, Title: "T", Body: ".", NamespaceID: f.projects}, essay.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if n, err := f.ps.PendingInto(f.projects); n != 1 || err != nil {
		t.Errorf("PendingInto = %d, %v; want 1", n, err)
	}
	foreign := dbNamespace{SiteID: f.b.ID, Name: "Other", Route: "/other"}
	if err := f.db.Create(&foreign).Error; err != nil {
		t.Fatal(err)
	}
	for name, ids := range map[string][2]int64{
		"the first": {0, f.talks}, "to itself": {f.projects, f.projects}, "to nowhere": {f.projects, 9999},
		"to another site's": {f.projects, int64(foreign.ID)}, "another site's": {int64(foreign.ID), 0}, "no such": {9999, 0},
	} {
		if err := f.sites.DeleteNamespace(f.a.ID, ids[0], ids[1]); !isValidation(err) {
			t.Errorf("deleting %s = %v, want a ValidationError", name, err)
		}
	}
	if got := f.listed(t, f.projects, ""); got != "b" {
		t.Fatalf("after refused deletes the namespace lists %q, want b", got)
	}

	if err := f.sites.DeleteNamespace(f.a.ID, f.projects, f.talks); err != nil {
		t.Fatal(err)
	}
	if got := f.listed(t, f.talks, ""); got != "a b" {
		t.Errorf("the target lists %q, want both posts, the old landing page too", got)
	}
	if r := mustPending(t, f.ps, essay.ID); r.NamespaceID != f.talks {
		t.Errorf("pending changes point at %d, want %d", r.NamespaceID, f.talks)
	}
	if now := mustGet(t, f.ps, b.ID); !now.ContentUpdatedAt.Equal(b.ContentUpdatedAt) {
		t.Error("the move counts as an edit of every post")
	}
	if n := len(siteNow(t, f.sites, f.a.ID).Namespaces); n != 2 {
		t.Errorf("%d namespaces left, want 2", n)
	}
}

// Moving the posts must not hide one behind something at the new place.
func TestDeleteNamespaceRefusedByTarget(t *testing.T) {
	f := newPeople(t)
	run(t, f, sitePath("/posts"), addNS("Projects", "/projects"), draft("Projects", "static"), draft("Projects", "fine"))
	err := f.sites.DeleteNamespace(f.a.ID, nsNamed(f, "Projects"), 0)
	if !isValidation(err) || !strings.Contains(err.Error(), `"static"`) || strings.Contains(err.Error(), "fine") {
		t.Fatalf("DeleteNamespace = %v, want a ValidationError naming only the post in the way", err)
	}
	if n, _ := NewPostStore(f.db).ForSite(f.a.ID).NamespaceCounts(); n[nsNamed(f, "Projects")] != 2 {
		t.Errorf("a refused delete moved posts: %v", n)
	}
}

// A pending move is checked when it's saved and again when it's published.
func TestPendingMoveRefusedByTarget(t *testing.T) {
	f := newPeople(t)
	run(t, f, sitePath("/posts"), addNS("Projects", "/projects"))
	u := f.person(t, "w@x.io")
	ps := NewPostStore(f.db).ForSite(f.a.ID)
	live := func(slug string) *Post {
		p := &Post{Slug: slug, Title: "T", Body: ".", Published: true, NamespaceID: nsNamed(f, "Projects"), AuthorID: &u.ID}
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := live("static")
	if _, err := ps.SavePending(u.ID, &Post{ID: p.ID, Title: "T", Body: "."}, p.ContentUpdatedAt); !isValidation(err) {
		t.Errorf("SavePending onto ntx's own page = %v, want a ValidationError", err)
	}
	p = live("talks")
	r, err := ps.SavePending(u.ID, &Post{ID: p.ID, Title: "T", Body: "."}, p.ContentUpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	run(t, f, addNS("Talks", "/posts/talks"))
	if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); !isValidation(err) || !strings.Contains(err.Error(), "Talks") {
		t.Errorf("PublishPending onto a route = %v, want a ValidationError naming the namespace", err)
	}
	if got := mustGet(t, ps, p.ID); got.NamespaceID == 0 {
		t.Error("the refused move was saved")
	}
}

// Two requests at once: the second waits for the first, then sees it.
func TestNamespaceRaces(t *testing.T) {
	for name, tc := range map[string]struct {
		given         []step
		first, second step
	}{
		"route, then post":        {nil, addNS("Talks", "/blog/talks"), draft("Blog", "talks")},
		"post, then route":        {nil, draft("Blog", "talks"), addNS("Talks", "/blog/talks")},
		"same route":              {nil, addNS("A", "/x"), addNS("B", "/x")},
		"route, then section":     {nil, addNS("P", "/projects"), section("projects")},
		"section, then route":     {nil, section("projects"), addNS("P", "/projects")},
		"route, then path":        {nil, addNS("P", "/posts"), sitePath("/posts")},
		"deleted, then post":      {[]step{addNS("P", "/projects")}, deleteNS("P"), draft("P", "x")},
		"rerouted, then new post": {[]step{addNS("P", "/p"), addNS("T", "/t")}, reroute("T", "/p/x"), draft("P", "x")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPeople(t)
			run(t, f, tc.given...)
			tx := begin(t, f.db)
			other := *f
			other.db, other.sites = tx, NewSiteStore(tx)
			a := *f.a
			other.a = &a
			if err := tc.first(&other); err != nil {
				t.Fatal(err)
			}
			if err := whileOpen(t, tx, true, func() error { return tc.second(f) }); !isValidation(err) {
				t.Errorf("second request = %v, want a ValidationError", err)
			}
		})
	}
	// The other way round, the delete takes the new post with it.
	t.Run("post, then deleted", func(t *testing.T) {
		f := newNamespaces(t)
		tx := begin(t, f.db)
		if err := NewPostStore(tx).ForSite(f.a.ID).Create(&Post{Slug: "x", Title: "X", Body: ".", Published: true, NamespaceID: f.projects}); err != nil {
			t.Fatal(err)
		}
		if err := whileOpen(t, tx, true, func() error { return f.sites.DeleteNamespace(f.a.ID, f.projects, f.talks) }); err != nil {
			t.Fatal(err)
		}
		if got := f.listed(t, f.talks, ""); got != "x" {
			t.Errorf("the target lists %q, want the post written meanwhile", got)
		}
	})
	t.Run("unpublished, then landing page", func(t *testing.T) {
		f := newNamespaces(t)
		p := f.post(t, f.projects, "x")
		tx := begin(t, f.db)
		p.Published = false
		if err := NewPostStore(tx).ForSite(f.a.ID).Update(p); err != nil {
			t.Fatal(err)
		}
		err := whileOpen(t, tx, true, func() error {
			return f.sites.UpdateNamespace(f.a.ID, Namespace{ID: f.projects, Name: "Projects", Route: "/projects"}, p.ID)
		})
		if !isValidation(err) {
			t.Errorf("making an unpublished post the landing page = %v, want a ValidationError", err)
		}
	})
}

// A path can give the unnamed first namespace the label another one has.
// That one can still be saved, under the name it already had.
func TestSameLabelAfterPathChange(t *testing.T) {
	f := newPeople(t)
	run(t, f, addNS("Essays", "/writing"), addNS("Talks", "/talks"), sitePath("/essays"))
	id := siteNow(t, f.sites, f.a.ID).Namespaces[1].ID
	if err := f.sites.UpdateNamespace(f.a.ID, Namespace{ID: id, Name: "Essays", Route: "/texts"}, 0); err != nil {
		t.Errorf("saving it under its own name: %v", err)
	}
	for _, n := range []Namespace{{ID: nsNamed(f, "Talks"), Name: "essays", Route: "/talks"}, {Name: "talks"}} {
		if err := f.sites.UpdateNamespace(f.a.ID, n, 0); !isValidation(err) {
			t.Errorf("taking the name %q: %v, want a ValidationError", n.Name, err)
		}
	}
}

// Deleting doesn't need to say where posts go while there are none. If one
// arrives first, it does.
func TestDeleteEmptyNamespace(t *testing.T) {
	const nowhere = -1
	f := newNamespaces(t)
	if err := f.sites.DeleteNamespace(f.a.ID, f.talks, nowhere); err != nil {
		t.Errorf("an empty one: %v", err)
	}
	p := f.post(t, f.projects, "late")
	if err := f.sites.DeleteNamespace(f.a.ID, f.projects, nowhere); !isValidation(err) {
		t.Errorf("with a post: %v, want a ValidationError", err)
	}
	moved := *mustGet(t, f.ps, p.ID)
	moved.NamespaceID = 0
	if err := f.ps.UpdateContent(&moved); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "T", Body: ".", NamespaceID: f.projects}, moved.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if err := f.sites.DeleteNamespace(f.a.ID, f.projects, nowhere); !isValidation(err) {
		t.Errorf("with a pending move into it: %v, want a ValidationError", err)
	}
}

// Settings are checked as they will be, not as they were: a save that
// removes what's in the way goes through. (A release from before namespaces
// could have saved it.)
func TestSettingsCanRemoveAClash(t *testing.T) {
	f := newPeople(t)
	run(t, f, section("projects"))
	if err := f.db.Create(&dbNamespace{SiteID: f.a.ID, Name: "Projects", Route: "/projects"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := section("projects")(f); !isValidation(err) {
		t.Errorf("keeping the section: %v, want a ValidationError", err)
	}
	if err := section("work")(f); err != nil {
		t.Errorf("removing it: %v", err)
	}
}

// Deleting a person changes all their posts, in any order. A namespace
// write that changes several posts waits for that before it locks anything
// (person, site, post), or the two could each hold a post the other needs.
func TestNamespaceWritesWaitForAuthors(t *testing.T) {
	for name, write := range map[string]func(f *nsFixture, p *Post) error{
		"landing page": func(f *nsFixture, p *Post) error {
			return f.sites.UpdateNamespace(f.a.ID, Namespace{ID: f.projects, Name: "Projects", Route: "/projects"}, p.ID)
		},
		"delete": func(f *nsFixture, p *Post) error { return f.sites.DeleteNamespace(f.a.ID, f.projects, f.talks) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newNamespaces(t)
			f.setLanding(t, f.post(t, f.projects, "old").ID)
			p := f.post(t, f.projects, "new")
			tx := begin(t, f.db)
			// As far as a delete gets before it reaches the posts.
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&dbUser{}, f.w.ID).Error; err != nil {
				t.Fatal(err)
			}
			err := whileOpen(t, tx, false, func() error { return write(f, p) })
			if err != nil {
				t.Error(err)
			}
		})
	}
}
