package models

import (
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Namespace is a place a site's posts can be in: the post my-post in the
// namespace at /projects is /projects/my-post.
//
// Every site has a first one, with ID 0, at the site's path or /blog. It has
// no row of its own (see 102_namespaces.sql): it can be named, but not
// moved or deleted.
type Namespace struct {
	ID    int64
	Name  string // "" only for the first, until someone names it
	Route string // from the top of the domain, unlike a section: "/projects"
}

func (n Namespace) First() bool { return n.ID == 0 }

// Label is what admin pages call the namespace. An unnamed one goes by the
// last part of its address: /essays is "Essays".
func (n Namespace) Label() string {
	if n.Name != "" {
		return n.Name
	}
	last := n.Route[strings.LastIndex(n.Route, "/")+1:]
	return strings.ToUpper(last[:1]) + last[1:]
}

// postsRoute is where a site served under path has its first namespace.
func postsRoute(path string) string {
	if path != "" {
		return path
	}
	return "/blog"
}

// PostsRoute is the route of the site's first namespace.
func (s *Site) PostsRoute() string { return postsRoute(s.Path) }

// Namespace returns the site's namespace with this ID, or nil.
func (s *Site) Namespace(id int64) *Namespace {
	for i := range s.Namespaces {
		if s.Namespaces[i].ID == id {
			return &s.Namespaces[i]
		}
	}
	return nil
}

type dbNamespace struct {
	ID        uint `gorm:"primarykey"`
	SiteID    int64
	Name      string
	Route     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (dbNamespace) TableName() string { return "namespaces" }

// siteNamespaces is every namespace of site: the first, then rows by name.
func siteNamespaces(site *dbSite, rows []dbNamespace) []Namespace {
	out := []Namespace{{Name: site.PostsName, Route: postsRoute(site.Path)}}
	for _, r := range rows {
		out = append(out, Namespace{ID: int64(r.ID), Name: r.Name, Route: r.Route})
	}
	slices.SortStableFunc(out[1:], func(a, b Namespace) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// namespacesBySite reads every site's rows, in the order they were added.
func namespacesBySite(d *gorm.DB) (map[int64][]dbNamespace, error) {
	var rows []dbNamespace
	if err := d.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	m := map[int64][]dbNamespace{}
	for _, r := range rows {
		m[r.SiteID] = append(m[r.SiteID], r)
	}
	return m, nil
}
