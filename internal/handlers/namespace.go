package handlers

import (
	"context"
	"net/http"
	"strings"

	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/mosaic"
)

type namespaceKey struct{}

func withNamespace(r *http.Request, ns *models.Namespace) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), namespaceKey{}, ns))
}

// namespaceOf is the namespace whose pages r asks for: the one Mount found,
// or the site's first.
func namespaceOf(r *http.Request, site *models.Site) *models.Namespace {
	if ns, ok := r.Context().Value(namespaceKey{}).(*models.Namespace); ok {
		return ns
	}
	return site.Namespace(0)
}

// routedNamespace is the namespace that path belongs to, or nil if it's the
// site's own route table's to answer. The first namespace is always that:
// it shares its route with the rest of the site. Where routes are inside
// each other, the longest decides.
func routedNamespace(site *models.Site, path string) *models.Namespace {
	in := func(route string) bool {
		rest, ok := strings.CutPrefix(path, route)
		return ok && (rest == "" || rest[0] == '/')
	}
	var best *models.Namespace
	for i := range site.Namespaces {
		ns := &site.Namespaces[i]
		if !ns.First() && in(ns.Route) && (best == nil || len(ns.Route) > len(best.Route)) {
			best = ns
		}
	}
	if best != nil && len(site.Path) > len(best.Route) && in(site.Path) {
		return nil
	}
	return best
}

// postPath is where a visitor finds p: below its namespace's route, or at
// the route itself if it's the landing page. It is "" if p is in a
// namespace that site doesn't have (one added or deleted this instant).
func postPath(site *models.Site, p *models.Post) string {
	ns := site.Namespace(p.NamespaceID)
	switch {
	case ns == nil:
		return ""
	case p.Landing:
		return ns.Route
	}
	return ns.Route + "/" + p.Slug
}

// themeNamespace is a namespace as a theme sees it. Name is "" for a first
// namespace nobody has named, so that a theme can use its own word for it.
type themeNamespace struct {
	Name  string
	Path  string
	First bool
}

func themeNS(ns models.Namespace) themeNamespace {
	return themeNamespace{Name: ns.Name, Path: ns.Route, First: ns.First()}
}

// page is one public page of a namespace: the theme template to render, and
// its data.
type page struct {
	template string
	data     map[string]any
}

// nsTemplate picks the template for a namespace's page: the first of kinds
// that the theme has. They are "index" (the list), "landing", "mosaic" and
// "post". A theme can have one for this namespace, in namespaces/<route>/;
// blog/ has those for every namespace.
func (h *Handler) nsTemplate(site *models.Site, ns *models.Namespace, kinds ...string) (string, error) {
	tc, err := h.templates(site)
	if err != nil {
		return "", err
	}
	for _, k := range kinds {
		for _, dir := range []string{"namespaces" + ns.Route, "blog"} {
			name := dir + "/" + k + ".html"
			if has, err := tc.Has(name); has || err != nil {
				return name, err
			}
		}
	}
	return "blog/" + kinds[len(kinds)-1] + ".html", nil // rendering says it's missing
}

// listData is what a list of ns's posts needs: the posts with this tag, or
// all if it's "". hasLanding says whether the list is at its own address
// because a landing page has the route.
func (h *Handler) listData(site *models.Site, ns *models.Namespace, tag string, hasLanding bool) (map[string]any, error) {
	ps := h.posts(site)
	posts, err := ps.Listed(ns.ID, tag)
	if err != nil {
		return nil, err
	}
	tags, err := ps.AllTags(ns.ID)
	if err != nil {
		return nil, err
	}
	all := ns.Route
	if hasLanding {
		all += "/" + models.AllSlug
	}
	return map[string]any{
		"Namespace": themeNS(*ns),
		"Posts":     posts,
		"AllTags":   tags,
		"ActiveTag": tag,
		"ListPath":  all,
	}, nil
}

func (h *Handler) listPage(site *models.Site, ns *models.Namespace, tag string, hasLanding bool) (*page, error) {
	data, err := h.listData(site, ns, tag, hasLanding)
	if err != nil {
		return nil, err
	}
	name, err := h.nsTemplate(site, ns, "index")
	return &page{name, data}, err
}

func (h *Handler) postPage(site *models.Site, ns *models.Namespace, post *models.Post) (*page, error) {
	rendered, err := renderMarkdown(post.Body, site.Path)
	if err != nil {
		return nil, err
	}
	data := map[string]any{"Namespace": themeNS(*ns), "Post": post, "Rendered": rendered}
	if post.Summary != "" {
		data["PageDescription"] = post.Summary
	}
	if post.Mosaic() {
		// Rendered is all of it, so a theme that has no template for
		// mosaics shows them too.
		photos := mosaic.HTML(post.Photos, site.Path)
		data["Intro"], data["Mosaic"], data["Photos"] = rendered, photos, mosaic.Photos(post.Photos, site.Path)
		data["Rendered"] = rendered + photos
	}
	name, err := h.nsTemplate(site, ns, postTemplates(post)...)
	return &page{name, data}, err
}

// postTemplates is the kinds of template a post can be shown with, the one
// for its type first.
func postTemplates(post *models.Post) []string {
	if post.Mosaic() {
		return []string{"mosaic", "post"}
	}
	return []string{"post"}
}

// landingPage is the post a namespace shows at its route, with what its
// list would have.
func (h *Handler) landingPage(site *models.Site, ns *models.Namespace, post *models.Post) (*page, error) {
	data, err := h.listData(site, ns, "", true)
	if err != nil {
		return nil, err
	}
	p, err := h.postPage(site, ns, post)
	if err != nil {
		return nil, err
	}
	for k, v := range p.data {
		data[k] = v
	}
	name, err := h.nsTemplate(site, ns, append([]string{"landing"}, postTemplates(post)...)...)
	return &page{name, data}, err
}
