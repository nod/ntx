package handlers

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"path/filepath"

	"github.com/go-chi/chi/v5"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	mdtext "github.com/yuin/goldmark/text"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/themes"
)

var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
)

// renderMarkdown renders a post's body. Uploaded images are stored in it as
// /media/<name>, wherever the site is served; basePath is put in front of
// them here, so a path can be set, changed or removed without touching any
// post.
func renderMarkdown(src, basePath string) (template.HTML, error) {
	source := []byte(src)
	doc := md.Parser().Parse(mdtext.NewReader(source))
	if basePath != "" {
		ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			switch n := n.(type) {
			case *ast.Image:
				if entering {
					n.Destination = underBase(n.Destination, basePath)
				}
			case *ast.Link: // an image linked to its own file
				if entering {
					n.Destination = underBase(n.Destination, basePath)
				}
			}
			return ast.WalkContinue, nil
		})
	}
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, source, doc); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// underBase puts basePath in front of dest if it is an uploaded image's
// URL. Any other URL is left alone, even under /media/: on a hostname ntx
// shares, it's the other server's.
func underBase(dest []byte, basePath string) []byte {
	name, ok := bytes.CutPrefix(dest, []byte("/media/"))
	if i := bytes.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	if !ok || !media.NameRe.Match(name) {
		return dest
	}
	return append([]byte(basePath), dest...)
}

// BlogIndex answers a namespace's route: its landing page if it has one,
// otherwise the list of its posts. With ?tag= it's always the list.
func (h *Handler) BlogIndex(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns, tag := namespaceOf(r, site), r.URL.Query().Get("tag")
		landing, err := h.posts(site).LandingPost(ns.ID)
		if err != nil {
			h.serverError(w, err)
			return
		}
		if landing != nil && tag == "" {
			p, err := h.landingPage(site, ns, landing)
			h.renderPage(w, site, p, err)
			return
		}
		p, err := h.listPage(site, ns, tag, landing != nil)
		h.renderPage(w, site, p, err)
	})
}

// BlogPost answers what is one segment below a namespace's route: a post, or
// the full list.
func (h *Handler) BlogPost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns, slug := namespaceOf(r, site), chi.URLParam(r, "slug")
		if slug == models.AllSlug {
			h.showAll(w, r, site, ns)
			return
		}
		h.showPost(w, r, site, ns, slug)
	})
}

// showAll is the full list, at its own address while a landing page has the
// route. Otherwise it leads to the route; on a site that has neither landing
// page nor other namespaces, it's as if there were no such page.
func (h *Handler) showAll(w http.ResponseWriter, r *http.Request, site *models.Site, ns *models.Namespace) {
	landing, err := h.posts(site).LandingPost(ns.ID)
	switch {
	case err != nil:
		h.serverError(w, err)
	case landing != nil:
		p, err := h.listPage(site, ns, r.URL.Query().Get("tag"), true)
		h.renderPage(w, site, p, err)
	case len(site.Namespaces) > 1:
		http.Redirect(w, r, ns.Route, http.StatusFound)
	default:
		h.notFound(w)
	}
}

// showPost writes site's published post with this slug, or a 404. A post
// has one address: if it's in another namespace, or it's a landing page,
// the answer is a redirect there. Not a permanent one, as posts can move
// back.
func (h *Handler) showPost(w http.ResponseWriter, r *http.Request, site *models.Site, ns *models.Namespace, slug string) {
	post, err := h.posts(site).GetBySlug(slug)
	if err != nil {
		h.serverError(w, err)
		return
	}
	if post == nil || !post.Published {
		h.notFound(w)
		return
	}
	if post.Landing || post.NamespaceID != ns.ID {
		to := postPath(site, post)
		if to == "" {
			h.notFound(w)
			return
		}
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	p, err := h.postPage(site, ns, post)
	h.renderPage(w, site, p, err)
}

func (h *Handler) renderPage(w http.ResponseWriter, site *models.Site, p *page, err error) {
	if err != nil {
		h.serverError(w, fmt.Errorf("site %q: %w", site.Key, err))
		return
	}
	h.render(w, site, p.template, p.data)
}

// Static serves /static/* from the site's theme.
func (h *Handler) Static(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		dir, err := themes.Dir(h.d.ThemesPath, site.Theme)
		if err != nil {
			h.notFound(w)
			return
		}
		http.StripPrefix("/static/", http.FileServer(http.Dir(filepath.Join(dir, "static")))).ServeHTTP(w, r)
	})
}
