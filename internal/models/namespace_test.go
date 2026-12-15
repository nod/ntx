package models

import "testing"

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
