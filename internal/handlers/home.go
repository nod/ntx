package handlers

import (
	"net/http"

	"github.com/nod/ntx/internal/models"
)

func (h *Handler) Home(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		h.render(w, site, "home.html", nil)
	})
}

// blogPath is where site lists its posts; a post is one segment below.
func blogPath(site *models.Site) string {
	if site.Path != "" {
		return site.Path
	}
	return "/blog"
}

// About sends /about to the post named by the site's about slug. Under a
// path, a post with the slug "about" is already there (/posts/about).
func (h *Handler) About(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		if site.Path != "" && site.AboutSlug == "about" {
			h.showPost(w, site, site.AboutSlug)
			return
		}
		http.Redirect(w, r, blogPath(site)+"/"+site.AboutSlug, http.StatusFound)
	})
}
