package models

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// siteNow reads site id from the database, as the registry does.
func siteNow(t *testing.T, s *SiteStore, id int64) *Site {
	t.Helper()
	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if all[i].ID == id {
			return &all[i]
		}
	}
	t.Fatalf("site %d not found", id)
	return nil
}

// Every site has its first namespace, where its posts always were.
func TestFirstNamespace(t *testing.T) {
	f := newPeople(t)
	for _, tc := range []struct{ path, route, label string }{
		{"", "/blog", "Blog"},
		{"/essays", "/essays", "Essays"},
		{"/notes/daily", "/notes/daily", "Daily"},
	} {
		f.a.Path = tc.path
		if err := f.sites.Update(f.a, testPlatformHost); err != nil {
			t.Fatal(err)
		}
		site := siteNow(t, f.sites, f.a.ID)
		if len(site.Namespaces) != 1 {
			t.Fatalf("path %q: namespaces = %+v, want only the first", tc.path, site.Namespaces)
		}
		n := site.Namespaces[0]
		if n.ID != 0 || !n.First() || n.Name != "" || n.Route != tc.route || n.Label() != tc.label {
			t.Errorf("path %q: first namespace = %+v (label %q), want an unnamed one at %s labelled %q", tc.path, n, n.Label(), tc.route, tc.label)
		}
		if site.PostsRoute() != tc.route {
			t.Errorf("path %q: PostsRoute = %q, want %q", tc.path, site.PostsRoute(), tc.route)
		}
	}
}

// The others follow it by name, and only on their own site.
func TestNamespacesOnASite(t *testing.T) {
	f := newPeople(t)
	for _, n := range []struct {
		site        int64
		name, route string
	}{{f.a.ID, "talks", "/talks"}, {f.a.ID, "Projects", "/projects"}, {f.b.ID, "Other", "/other"}} {
		if err := f.db.Create(&dbNamespace{SiteID: n.site, Name: n.name, Route: n.route}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.Exec("UPDATE sites SET posts_name = 'Zebra' WHERE id = ?", f.a.ID).Error; err != nil {
		t.Fatal(err)
	}
	site := siteNow(t, f.sites, f.a.ID)
	var got string
	for _, n := range site.Namespaces {
		got += n.Label() + " " + n.Route + "; "
	}
	if want := "Zebra /blog; Projects /projects; talks /talks; "; got != want {
		t.Fatalf("namespaces = %q, want %q", got, want)
	}
	for _, n := range site.Namespaces {
		if at := site.Namespace(n.ID); at == nil || *at != n {
			t.Errorf("Namespace(%d) = %+v, want %+v", n.ID, at, n)
		}
	}
	other := siteNow(t, f.sites, f.b.ID).Namespaces[1].ID
	if n := site.Namespace(other); n != nil {
		t.Errorf("another site's namespace: %+v, want nil", n)
	}
}

// nsFixture is site A with two more namespaces, Projects and Talks.
type nsFixture struct {
	*peopleFixture
	ps              *PostStore
	w               *User
	projects, talks int64
}

func newNamespaces(t *testing.T) *nsFixture {
	t.Helper()
	p, ps, w := pathFixture(t, "")
	f := &nsFixture{peopleFixture: p, ps: ps, w: w}
	for _, n := range []struct {
		id          *int64
		name, route string
	}{{&f.projects, "Projects", "/projects"}, {&f.talks, "Talks", "/talks"}} {
		r := dbNamespace{SiteID: f.a.ID, Name: n.name, Route: n.route}
		if err := f.db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		*n.id = int64(r.ID)
	}
	return f
}

// post adds a published post to a namespace.
func (f *nsFixture) post(t *testing.T, ns int64, slug string, tags ...string) *Post {
	t.Helper()
	p := &Post{Slug: slug, Title: "Title " + slug, Body: ".", Published: true, NamespaceID: ns, Tags: tags, AuthorID: &f.w.ID}
	if err := f.ps.Create(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *nsFixture) setLanding(t *testing.T, id int64) {
	t.Helper()
	if err := f.db.Exec("UPDATE posts SET is_landing = TRUE WHERE id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
}

func slugs(posts []Post) string {
	var out []string
	for _, p := range posts {
		out = append(out, p.Slug)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// listed is the slugs namespace ns lists, filtered by tag if it's set.
func (f *nsFixture) listed(t *testing.T, ns int64, tag string) string {
	t.Helper()
	posts, err := f.ps.Listed(ns, tag)
	if err != nil {
		t.Fatal(err)
	}
	return slugs(posts)
}

func TestListsAndTagsPerNamespace(t *testing.T) {
	f := newNamespaces(t)
	f.post(t, 0, "essay", "go", "words")
	f.post(t, f.projects, "ntx", "go", "web")
	f.post(t, f.projects, "kit", "web")
	f.setLanding(t, f.post(t, f.projects, "making", "go", "about-me").ID)
	if err := f.ps.Create(&Post{Slug: "draft", Title: "D", Body: ".", NamespaceID: f.projects, Tags: []string{"secret"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ns        int64
		tag, want string
	}{
		{0, "", "essay"}, {0, "go", "essay"}, {0, "web", ""},
		{f.projects, "", "kit ntx"}, {f.projects, "go", "ntx"}, {f.projects, "web", "kit ntx"}, {f.projects, "words", ""},
		{f.projects, "secret", ""}, {f.talks, "", ""},
	} {
		if got := f.listed(t, tc.ns, tc.tag); got != tc.want {
			t.Errorf("Listed(%d, %q) = %q, want %q", tc.ns, tc.tag, got, tc.want)
		}
	}
	for ns, want := range map[int64]string{0: "go words", f.projects: "go web", f.talks: ""} {
		tags, err := f.ps.AllTags(ns)
		if err != nil || strings.Join(tags, " ") != want {
			t.Errorf("AllTags(%d) = %v, %v; want %q", ns, tags, err, want)
		}
	}
	for ns, want := range map[int64]string{0: "", f.projects: "making", f.talks: ""} {
		p, err := f.ps.LandingPost(ns)
		if err != nil {
			t.Fatal(err)
		}
		if (p == nil) != (want == "") || p != nil && (p.Slug != want || !p.Landing || p.NamespaceID != ns) {
			t.Errorf("LandingPost(%d) = %+v, want %q", ns, p, want)
		}
	}
	counts, err := f.ps.NamespaceCounts()
	if err != nil || counts[0] != 1 || counts[f.projects] != 4 || counts[f.talks] != 0 {
		t.Errorf("NamespaceCounts = %v, %v", counts, err)
	}
	landings, err := f.ps.LandingPosts()
	if err != nil || len(landings) != 1 || landings[f.projects].Slug != "making" {
		t.Errorf("LandingPosts = %v, %v", landings, err)
	}
	if n := NewPostStore(f.db).ForSite(f.b.ID); true {
		if p, err := n.LandingPost(f.projects); p != nil || err != nil {
			t.Errorf("another site sees the landing page: %+v, %v", p, err)
		}
		if posts, err := n.Listed(f.projects, ""); len(posts) != 0 || err != nil {
			t.Errorf("another site lists the posts: %+v, %v", posts, err)
		}
	}
}

// Moving a post is an edit of it: someone else's open editor and older
// pending changes must notice.
func TestMovingAPost(t *testing.T) {
	f := newNamespaces(t)
	p := f.post(t, 0, "ntx", "go")
	if _, err := f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "Pending", Body: "."}, p.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	before := mustGet(t, f.ps, p.ID)

	same := *before
	if err := f.ps.UpdateContent(&same); err != nil {
		t.Fatal(err)
	}
	if now := mustGet(t, f.ps, p.ID); !now.ContentUpdatedAt.Equal(before.ContentUpdatedAt) {
		t.Fatal("a save that changed nothing counts as an edit")
	}

	moved := *before
	moved.NamespaceID = f.projects
	if err := f.ps.UpdateContent(&moved); err != nil {
		t.Fatal(err)
	}
	now := mustGet(t, f.ps, p.ID)
	if now.NamespaceID != f.projects || !now.Published {
		t.Fatalf("after the move: %+v", now)
	}
	if now.ContentUpdatedAt.Equal(before.ContentUpdatedAt) || !moved.ContentUpdatedAt.Equal(now.ContentUpdatedAt) {
		t.Errorf("a move must change the content version: %v → %v (returned %v)", before.ContentUpdatedAt, now.ContentUpdatedAt, moved.ContentUpdatedAt)
	}
	if r := mustPending(t, f.ps, p.ID); !r.Stale(now) {
		t.Error("pending changes from before the move must be stale")
	}
	late := *before
	if err := f.ps.UpdateContent(&late); !errors.Is(err, ErrEditConflict) {
		t.Errorf("a save from before the move = %v, want ErrEditConflict", err)
	}
}

func TestUnknownNamespaceRefused(t *testing.T) {
	f := newNamespaces(t)
	p := f.post(t, 0, "ntx")
	other := dbNamespace{SiteID: f.b.ID, Name: "Other", Route: "/other"}
	if err := f.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	for _, ns := range []int64{int64(other.ID), 9999, -1} {
		edit := *p
		edit.NamespaceID = ns
		if err := f.ps.Create(&Post{Slug: "new", Title: "N", Body: ".", NamespaceID: ns}); !isValidation(err) {
			t.Errorf("Create in namespace %d = %v, want a ValidationError", ns, err)
		}
		if err := f.ps.UpdateContent(&edit); !isValidation(err) {
			t.Errorf("UpdateContent to namespace %d = %v, want a ValidationError", ns, err)
		}
		if _, err := f.ps.SavePending(f.w.ID, &edit, p.ContentUpdatedAt); !isValidation(err) {
			t.Errorf("SavePending to namespace %d = %v, want a ValidationError", ns, err)
		}
	}
	if got := mustGet(t, f.ps, p.ID); got.NamespaceID != 0 {
		t.Errorf("the post moved to %d", got.NamespaceID)
	}
}

func TestPendingMove(t *testing.T) {
	f := newNamespaces(t)
	p := f.post(t, f.projects, "ntx")
	f.setLanding(t, p.ID)
	r, err := f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "T", Body: ".", NamespaceID: f.talks}, p.ContentUpdatedAt)
	if err != nil || r.NamespaceID != f.talks {
		t.Fatalf("SavePending = %+v, %v", r, err)
	}
	if got := mustGet(t, f.ps, p.ID); got.NamespaceID != f.projects || !got.Landing {
		t.Fatalf("a pending move changed the post: %+v", got)
	}
	// Saving again can change where it would go, the first included.
	if r, err = f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "T", Body: "."}, p.ContentUpdatedAt); err != nil || r.NamespaceID != 0 {
		t.Fatalf("second SavePending = %+v, %v", r, err)
	}
	if err := f.ps.PublishPending(p.ID, mustPending(t, f.ps, p.ID).UpdatedAt, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, f.ps, p.ID); got.NamespaceID != 0 || got.Landing {
		t.Errorf("after publishing the move: %+v, want it in the first namespace and no landing page", got)
	}
}

// The route goes back to the list when its landing page is unpublished,
// moved or deleted, and publishing it again doesn't bring it back.
func TestLandingEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(f *nsFixture, p *Post) error
		kept   bool
	}{
		"save":      {func(f *nsFixture, p *Post) error { p.Title = "New"; return f.ps.UpdateContent(p) }, true},
		"publish":   {func(f *nsFixture, p *Post) error { return f.ps.Update(p) }, true},
		"pending":   {func(f *nsFixture, p *Post) error { return f.publishEdit(p, p.NamespaceID) }, true},
		"unpublish": {func(f *nsFixture, p *Post) error { p.Published = false; return f.ps.Update(p) }, false},
		"move":      {func(f *nsFixture, p *Post) error { p.NamespaceID = 0; return f.ps.UpdateContent(p) }, false},
		"delete":    {func(f *nsFixture, p *Post) error { return f.ps.Delete(p.ID) }, false},
		"republished": {func(f *nsFixture, p *Post) error {
			p.Published = false
			if err := f.ps.Update(p); err != nil {
				return err
			}
			p.Published = true
			return f.ps.Update(p)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newNamespaces(t)
			p := f.post(t, f.projects, "making")
			f.setLanding(t, p.ID)
			if err := tc.change(f, p); err != nil {
				t.Fatal(err)
			}
			got, err := f.ps.LandingPost(f.projects)
			if err != nil || (got != nil) != tc.kept {
				t.Errorf("LandingPost = %+v, %v; want kept %v", got, err, tc.kept)
			}
			all, err := f.ps.LandingPosts()
			if err != nil || len(all) > 0 != tc.kept {
				t.Errorf("LandingPosts = %+v, %v; a post that moved takes its place nowhere", all, err)
			}
		})
	}
}

// publishEdit saves p as pending changes in ns and publishes them.
func (f *nsFixture) publishEdit(p *Post, ns int64) error {
	r, err := f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "Edited", Body: ".", NamespaceID: ns}, p.ContentUpdatedAt)
	if err != nil {
		return err
	}
	return f.ps.PublishPending(p.ID, r.UpdatedAt, time.Time{})
}

// Nothing can be at the address of a namespace's full list.
func TestAllSlugIsFree(t *testing.T) {
	f := newNamespaces(t)
	if err := f.ps.Create(&Post{Slug: AllSlug, Title: "T", Body: ".", NamespaceID: f.projects}); err == nil {
		t.Error("a post can have the slug " + AllSlug)
	}
	if err := f.sites.CreateNamespace(f.a.ID, &Namespace{Name: "All", Route: "/projects/" + AllSlug}); !isValidation(err) {
		t.Errorf("a namespace can be at /projects/%s: %v", AllSlug, err)
	}
}

// Deleting a site takes its namespaces, their landing pages and pending
// moves with it, whichever table the database empties first. On Postgres
// that depends on the order its foreign keys were made in, which a dump and
// restore changes.
func TestDeleteSiteWithNamespaces(t *testing.T) {
	for name, remake := range map[string]string{"as migrated": "", "namespaces first": "posts", "posts first": "namespaces"} {
		t.Run(name, func(t *testing.T) {
			f := newNamespaces(t)
			if remake != "" {
				if f.db.Name() != "postgres" {
					t.Skip("the order is fixed on SQLite")
				}
				for _, q := range []string{" DROP CONSTRAINT " + remake + "_site_id_fkey", " ADD CONSTRAINT " + remake + "_site_id_fkey FOREIGN KEY (site_id) REFERENCES sites(id) ON DELETE CASCADE"} {
					if err := f.db.Exec("ALTER TABLE " + remake + q).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, ns := range []int64{0, f.projects, f.talks} {
				f.setLanding(t, f.post(t, ns, "landing-"+string(rune('a'+ns))).ID)
			}
			p := f.post(t, 0, "moving")
			if _, err := f.ps.SavePending(f.w.ID, &Post{ID: p.ID, Title: "T", Body: ".", NamespaceID: f.projects}, p.ContentUpdatedAt); err != nil {
				t.Fatal(err)
			}
			if err := f.sites.Delete(f.a.ID); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"namespaces", "posts"} {
				var n int64
				if err := f.db.Table(table).Where("site_id = ?", f.a.ID).Count(&n).Error; err != nil || n != 0 {
					t.Errorf("%d rows left in %s (%v)", n, table, err)
				}
			}
		})
	}
}

// A namespace can't be deleted from under its posts, whoever tries.
func TestNamespaceWithPostsStays(t *testing.T) {
	f := newNamespaces(t)
	f.post(t, f.projects, "ntx")
	if err := f.db.Exec("DELETE FROM namespaces WHERE id = ?", f.projects).Error; err == nil {
		t.Error("the namespace was deleted with a post in it")
	}
	if err := f.db.Exec("DELETE FROM namespaces WHERE id = ?", f.talks).Error; err != nil {
		t.Errorf("an empty one: %v", err)
	}
}

// A release from before namespaces can unpublish a landing page without
// knowing it is one. It isn't one any more then, and publishing it doesn't
// make it one again.
func TestLandingUnpublishedByAnOlderRelease(t *testing.T) {
	f := newNamespaces(t)
	p := f.post(t, f.projects, "making")
	f.setLanding(t, p.ID)
	if err := f.db.Exec("UPDATE posts SET published = FALSE WHERE id = ?", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	if all, err := f.ps.LandingPosts(); err != nil || len(all) != 0 {
		t.Errorf("LandingPosts = %v, %v; want none", all, err)
	}
	p.Published = true
	if err := f.ps.Update(p); err != nil {
		t.Fatal(err)
	}
	if got, err := f.ps.LandingPost(f.projects); err != nil || got != nil {
		t.Errorf("LandingPost after publishing again = %+v, %v; want none", got, err)
	}
}
