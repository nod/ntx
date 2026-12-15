package models

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/nod/ntx/internal/validate"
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

// AllSlug is what follows a namespace's route in the address of its full
// list, for when a landing page has the route. It isn't a valid slug, so no
// post can be there, and no route either.
const AllSlug = "_all"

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

// checkAddresses refuses a state of site, with these namespaces, in which
// two things would have the same address: two namespaces, a namespace and a
// section or one of ntx's own pages, or a post and any of these. The caller
// holds the site's row lock (lockSite), and passes what it is about to
// save; sections and posts are read from tx. A post write makes the same
// check for its own post (PostStore.checkPlace).
func checkAddresses(tx *gorm.DB, site *dbSite, namespaces []Namespace) error {
	var sections []string
	if err := tx.Model(&dbSection{}).Where("site_id = ?", site.ID).Order("position").Pluck("slug", &sections).Error; err != nil {
		return err
	}
	for i, n := range namespaces {
		for _, other := range namespaces[:i] {
			if n.Route == other.Route {
				return invalid("the namespaces %q and %q would both be at %s", other.Label(), n.Label(), n.Route)
			}
		}
		// Own pages and sections are one segment below the site's path.
		below, ok := strings.CutPrefix(n.Route, site.Path+"/")
		if n.First() || !ok {
			continue
		}
		seg, _, _ := strings.Cut(below, "/")
		if validate.OwnPage(seg) {
			return invalid("the namespace %q can't be at %s: ntx's own pages are at %s/%s", n.Label(), n.Route, site.Path, seg)
		}
		if slices.Contains(sections, seg) {
			return invalid("the namespace %q, at %s, and the section %q would share addresses", n.Label(), n.Route, seg)
		}
	}

	// Posts, drafts included: they'd be hidden once published.
	hidden := func(ns int64, slugs []string) ([]string, error) {
		var found []string
		err := tx.Model(&dbPost{}).Where("site_id = ? AND COALESCE(namespace_id, 0) = ? AND slug IN ?", site.ID, ns, slugs).
			Order("slug").Pluck("slug", &found).Error
		return found, err
	}
	if site.Path != "" {
		found, err := hidden(0, validate.ReservedPostSlugs(site.AboutSlug))
		if err != nil {
			return err
		}
		if len(found) > 0 {
			for i, slug := range found {
				found[i] = fmt.Sprintf("%q", slug)
			}
			return invalid("ntx's own pages under %s would hide the posts with these slugs; change them first: %s", site.Path, strings.Join(found, ", "))
		}
	}
	for _, n := range namespaces {
		for _, other := range namespaces {
			slug, ok := postSlugAt(n, other.Route)
			if !ok {
				continue
			}
			found, err := hidden(n.ID, []string{slug})
			if err != nil {
				return err
			}
			if len(found) > 0 {
				return invalid("the namespace %q would be at %s, the address of the post %q in %q; change that post's slug first", other.Label(), other.Route, slug, n.Label())
			}
		}
	}
	return nil
}

// postSlugAt is the slug of the post in n that would be at address, if
// address is one segment below n's route.
func postSlugAt(n Namespace, address string) (slug string, ok bool) {
	slug, ok = strings.CutPrefix(address, n.Route+"/")
	return slug, ok && !strings.Contains(slug, "/")
}

// changeNamespaces runs fn with the site's row locked, so that no post,
// section or path changes meanwhile. fn gets the site's namespaces.
//
// authors is a condition on users: whoever wrote the posts and pending
// changes fn will write to, if it's more than one. Deleting a person writes
// to all of theirs, so it and fn could each hold one that the other needs;
// locked first (in the order person, site, post), one waits for the other.
func (s *SiteStore) changeNamespaces(siteID int64, authors clause.Expr, fn func(tx *gorm.DB, site *dbSite, namespaces []Namespace) error) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if authors.SQL != "" {
			var ids []int64
			err := tx.Model(&dbUser{}).Clauses(clause.Locking{Strength: "KEY SHARE"}).Where(authors).Order("id").Pluck("id", &ids).Error
			if err != nil {
				return err
			}
		}
		site, err := lockSite(tx, siteID)
		if err != nil {
			return err
		}
		namespaces, err := loadNamespaces(tx, site)
		if err != nil {
			return err
		}
		return fn(tx, site, namespaces)
	})
}

func loadNamespaces(tx *gorm.DB, site *dbSite) ([]Namespace, error) {
	var rows []dbNamespace
	if err := tx.Where("site_id = ?", site.ID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return siteNamespaces(site, rows), nil
}

// normalizeNamespace tidies and checks n's own fields. others are the
// site's namespaces without n. The name must be new among them, unless n
// had it before (was): a new path can give an unnamed first namespace the
// label of another, which must still be possible to save.
func normalizeNamespace(n *Namespace, was string, others []Namespace) error {
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" && !n.First() {
		return invalid("a namespace needs a name")
	}
	for _, o := range others {
		if n.Name != "" && n.Name != was && strings.EqualFold(n.Name, o.Label()) {
			return invalid("there is already a namespace called %q", o.Label())
		}
	}
	if n.First() {
		return nil
	}
	n.Route = NormalizePath(n.Route)
	if err := validate.Route(n.Route); err != nil {
		return invalid("%s", err)
	}
	return nil
}

// CreateNamespace adds n to the site and sets its ID.
func (s *SiteStore) CreateNamespace(siteID int64, n *Namespace) error {
	return s.changeNamespaces(siteID, clause.Expr{}, func(tx *gorm.DB, site *dbSite, namespaces []Namespace) error {
		n.ID = -1 // not the first, and no post is in it yet
		if err := normalizeNamespace(n, "", namespaces); err != nil {
			return err
		}
		if err := checkAddresses(tx, site, append(namespaces, *n)); err != nil {
			return err
		}
		r := dbNamespace{SiteID: siteID, Name: n.Name, Route: n.Route}
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		n.ID = int64(r.ID)
		return nil
	})
}

// UpdateNamespace saves the name, route and landing page of the namespace
// with n.ID. The first one's route isn't its own (see Namespace) and is
// ignored. landingID is the post to show at the route, or 0 for the list;
// it must be published and in the namespace.
func (s *SiteStore) UpdateNamespace(siteID int64, n Namespace, landingID int64) error {
	authors := gorm.Expr("id IN (SELECT author_id FROM posts WHERE site_id = ? AND (id = ? OR is_landing AND COALESCE(namespace_id, 0) = ?))", siteID, landingID, n.ID)
	return s.changeNamespaces(siteID, authors, func(tx *gorm.DB, site *dbSite, namespaces []Namespace) error {
		i := slices.IndexFunc(namespaces, func(o Namespace) bool { return o.ID == n.ID })
		if i < 0 {
			return invalid("this namespace no longer exists")
		}
		others := slices.Delete(slices.Clone(namespaces), i, i+1)
		if err := normalizeNamespace(&n, namespaces[i].Name, others); err != nil {
			return err
		}
		var err error
		if n.First() {
			err = tx.Model(&dbSite{ID: site.ID}).UpdateColumn("posts_name", n.Name).Error
		} else {
			namespaces[i] = n
			if err := checkAddresses(tx, site, namespaces); err != nil {
				return err
			}
			err = tx.Model(&dbNamespace{ID: uint(n.ID)}).Updates(map[string]any{"name": n.Name, "route": n.Route}).Error
		}
		if err != nil {
			return err
		}
		return setLanding(tx, siteID, n.ID, landingID)
	})
}

// setLanding makes the post with this ID the namespace's landing page, or
// none if it is 0.
func setLanding(tx *gorm.DB, siteID, ns, postID int64) error {
	in := func() *gorm.DB {
		return tx.Model(&dbPost{}).Where("site_id = ? AND COALESCE(namespace_id, 0) = ?", siteID, ns)
	}
	if err := in().Where("is_landing = ? AND id <> ?", true, postID).UpdateColumn("is_landing", false).Error; err != nil {
		return err
	}
	if postID == 0 {
		return nil
	}
	res := in().Where("id = ? AND published = ?", postID, true).UpdateColumn("is_landing", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return invalid("the landing page must be a published post in this namespace")
	}
	return nil
}

// DeleteNamespace deletes the namespace with this ID. Its posts, and pending
// changes that would put a post there, go to the namespace moveTo, which
// only has to be one if there are any. A post that was its landing page is
// an ordinary one there.
func (s *SiteStore) DeleteNamespace(siteID, id, moveTo int64) error {
	authors := gorm.Expr("id IN (SELECT author_id FROM posts WHERE site_id = ? AND namespace_id = ?) OR id IN (SELECT author_id FROM post_revisions WHERE namespace_id = ?)", siteID, id, id)
	return s.changeNamespaces(siteID, authors, func(tx *gorm.DB, site *dbSite, namespaces []Namespace) error {
		has := func(id int64) bool {
			return slices.ContainsFunc(namespaces, func(n Namespace) bool { return n.ID == id })
		}
		switch {
		case id == 0:
			return invalid("the site's first namespace can't be deleted")
		case !has(id):
			return invalid("this namespace no longer exists")
		}
		posts := tx.Model(&dbPost{}).Where("site_id = ? AND namespace_id = ?", siteID, id).Session(&gorm.Session{})
		pending := tx.Model(&dbRevision{}).Where("namespace_id = ?", id).Session(&gorm.Session{})
		if id == moveTo || !has(moveTo) {
			var p, r int64
			if err := posts.Count(&p).Error; err != nil {
				return err
			}
			if err := pending.Count(&r).Error; err != nil {
				return err
			}
			if p+r > 0 {
				return invalid("pick another namespace for the posts to go to")
			}
			moveTo = 0 // nothing goes there
		}
		// The posts don't change, so this isn't an edit of them: their
		// versions stay, and pending changes don't become stale.
		if err := posts.UpdateColumns(map[string]any{"namespace_id": nsRef(moveTo), "is_landing": false}).Error; err != nil {
			return err
		}
		if err := pending.UpdateColumn("namespace_id", nsRef(moveTo)).Error; err != nil {
			return err
		}
		left := slices.DeleteFunc(namespaces, func(n Namespace) bool { return n.ID == id })
		if err := checkAddresses(tx, site, left); err != nil {
			return err
		}
		return tx.Delete(&dbNamespace{}, id).Error
	})
}
