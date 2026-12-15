package handlers

import (
	"bytes"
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

func (h *Handler) BlogIndex(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ps := h.posts(site)
		tag := r.URL.Query().Get("tag")
		var posts []models.Post
		var err error
		if tag != "" {
			posts, err = ps.ListByTag(tag)
		} else {
			posts, err = ps.List(true)
		}
		if err != nil {
			h.serverError(w, err)
			return
		}
		allTags, err := ps.AllTags()
		if err != nil {
			h.serverError(w, err)
			return
		}
		h.render(w, site, "blog/index.html", map[string]interface{}{
			"Posts":     posts,
			"AllTags":   allTags,
			"ActiveTag": tag,
		})
	})
}

func (h *Handler) BlogPost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		h.showPost(w, site, chi.URLParam(r, "slug"))
	})
}

// showPost writes site's published post with this slug, or a 404.
func (h *Handler) showPost(w http.ResponseWriter, site *models.Site, slug string) {
	post, err := h.posts(site).GetBySlug(slug)
	if err != nil {
		h.serverError(w, err)
		return
	}
	if post == nil || !post.Published {
		h.notFound(w)
		return
	}
	rendered, err := renderMarkdown(post.Body, site.Path)
	if err != nil {
		h.serverError(w, err)
		return
	}
	h.render(w, site, "blog/post.html", map[string]interface{}{
		"Post":     post,
		"Rendered": rendered,
	})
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
