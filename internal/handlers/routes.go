package handlers

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/adminui"
	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/sitectx"
)

// Mount serves every route on r. Host resolution and session loading are
// the caller's middleware (see server.New).
//
// A site with a path (/posts) has its own route table, and is routed by what
// follows the path, so neither the table nor the handlers see it there:
// links and redirects add it back (basePath).
//
// Namespaces other than the first can be anywhere on the hostname, next to
// the path too. They are looked for first, and have a small table of their
// own for what follows their route. Anything else outside the path is a
// plain 404.
func (h *Handler) Mount(r chi.Router) {
	atRoot, underPath, inNamespace := h.routes(false), h.routes(true), h.namespaceRoutes()
	r.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := basePath(r)
		table, cut := atRoot, base
		if base != "" {
			table = underPath
		}
		if site := sitectx.From(r); site != nil {
			if ns := routedNamespace(site, r.URL.Path); ns != nil {
				table, cut = inNamespace, ns.Route
				r = withNamespace(r, ns)
			}
		}
		if cut == "" {
			table.ServeHTTP(w, r)
			return
		}
		r, ok := cutBase(r, cut)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if base == "" {
			table.ServeHTTP(w, r)
			return
		}
		// The rest of the hostname is another server's. Browsers ask it for
		// /favicon.ico, and by default the Referer would be the full URL of
		// an invite or a sign-in. Not "no-referrer": that also blanks the
		// Origin header the cross-origin check may need.
		w.Header().Set("Referrer-Policy", "strict-origin")
		table.ServeHTTP(w, r)
	}))
}

// namespaceRoutes is the route table for what follows a namespace's route,
// for every namespace but the first, whose pages are among routes'.
func (h *Handler) namespaceRoutes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.BlogIndex)
	r.Get("/"+models.AllSlug, h.BlogAll)
	r.Get("/{slug}", h.BlogPost)
	return r
}

// basePath is the path the request's site is served under, "" at the root
// and on the platform host. Every URL ntx hands out on the site starts
// with it.
func basePath(r *http.Request) string {
	if site := sitectx.From(r); site != nil {
		return site.Path
	}
	return ""
}

// cutBase returns a copy of r with base cut off the front of its URL's
// path, or r and false if the path isn't base or below it. base itself and
// base with a slash both become "/".
func cutBase(r *http.Request, base string) (*http.Request, bool) {
	cut := func(p string) (string, bool) {
		rest, ok := strings.CutPrefix(p, base)
		if rest == "" {
			rest = "/"
		}
		return rest, ok && rest[0] == '/'
	}
	path, ok := cut(r.URL.Path)
	if !ok {
		return r, false
	}
	// Set only when the path has unusual escapes; chi routes by it then.
	raw := r.URL.RawPath
	if raw != "" {
		if raw, ok = cut(raw); !ok {
			return r, false
		}
	}
	r2 := new(http.Request)
	*r2 = *r
	r2.URL = new(url.URL)
	*r2.URL = *r.URL
	r2.URL.Path, r2.URL.RawPath = path, raw
	return r2, true
}

// routes is the route table: for a site at the root, or for what follows
// the path of a site that has one. They differ only in where posts are:
// under /blog, or at the path itself. There, posts sit next to the fixed
// routes, whose first segments validate.ReservedPostSlugs keeps free.
func (h *Handler) routes(underPath bool) chi.Router {
	r := chi.NewRouter()
	if underPath {
		r.Get("/", h.BlogIndex)
		r.Get("/"+models.AllSlug, h.BlogAll)
		r.Get("/{slug}", h.BlogPost)
	} else {
		r.Get("/", h.Home)
		r.Get("/blog", h.BlogIndex)
		r.Get("/blog/"+models.AllSlug, h.BlogAll)
		r.Get("/blog/{slug}", h.BlogPost)
	}
	r.Get("/about", h.About)
	r.Get("/static/*", h.Static)
	r.Get("/media/{name}", h.Media)

	r.Handle("/admin/assets/*", http.StripPrefix("/admin/assets/", adminui.Assets()))
	r.Get("/admin/login", h.LoginForm)
	r.Post("/admin/login", h.LoginPost)
	r.Post("/admin/logout", h.Logout)

	r.Get("/auth/start", h.AuthStart)
	r.Post("/auth/start", h.AuthStart)
	r.Get("/auth/callback", h.AuthCallback)
	r.Get("/invite/{token}", h.InvitePage)

	// Posts: any member; each action is checked against authz in the
	// handler.
	r.Group(func(r chi.Router) {
		r.Use(h.RequireMember)
		r.Get("/admin/posts", h.Posts)
		r.Get("/admin/posts/new", h.NewPost)
		r.Post("/admin/posts", h.CreatePost)
		r.Get("/admin/posts/{id}/edit", h.EditPost)
		r.Post("/admin/posts/{id}", h.UpdatePost)
		r.Get("/admin/posts/{id}/pending", h.PendingChanges)
		r.Post("/admin/posts/{id}/pending/publish", h.PublishChanges)
		r.Post("/admin/posts/{id}/pending/discard", h.DiscardChanges)
		// Not tied to a post: anyone who can open the editor can upload.
		r.Post("/admin/media", h.MediaUpload)
	})

	r.Group(func(r chi.Router) {
		r.Use(h.RequireSiteAdmin)
		r.Get("/admin/members", h.Members)
		r.Post("/admin/members", h.MembersAdd)
		r.Post("/admin/members/invite", h.MembersInvite)
		r.Post("/admin/members/{userID}", h.MemberUpdate)
		r.Post("/admin/members/{userID}/remove", h.MemberRemove)
		r.Post("/admin/invites/{id}/cancel", h.InviteCancel)
		r.Post("/admin/invites/{id}/regenerate", h.InviteRegenerate)
		r.Get("/admin/namespaces", h.Namespaces)
		r.Get("/admin/namespaces/new", h.NewNamespace)
		r.Post("/admin/namespaces", h.CreateNamespace)
		r.Get("/admin/namespaces/{id}", h.EditNamespace)
		r.Post("/admin/namespaces/{id}", h.UpdateNamespace)
		r.Get("/admin/namespaces/{id}/delete", h.DeleteNamespaceForm)
		r.Post("/admin/namespaces/{id}/delete", h.DeleteNamespace)
		r.Get("/admin/settings", h.Settings)
		r.Post("/admin/settings", h.SettingsPost)
	})

	r.Group(func(r chi.Router) {
		r.Use(h.RequirePlatform)
		r.Get("/admin/platform/sites", h.PlatformSites)
		r.Get("/admin/platform/sites/new", h.PlatformNewSite)
		r.Post("/admin/platform/sites", h.PlatformCreateSite)
		r.Get("/admin/platform/sites/{key}", h.PlatformEditSite)
		r.Post("/admin/platform/sites/{key}", h.PlatformUpdateSite)
		r.Get("/admin/platform/sites/{key}/delete", h.PlatformDeleteSiteForm)
		r.Post("/admin/platform/sites/{key}/delete", h.PlatformDeleteSite)
		r.Get("/admin/platform/users", h.PlatformUsers)
		r.Get("/admin/platform/users/{id}", h.PlatformUser)
		r.Post("/admin/platform/users/{id}", h.PlatformUpdateUser)
		r.Post("/admin/platform/users/{id}/memberships", h.PlatformAddMembership)
		r.Post("/admin/platform/users/{id}/memberships/{key}/remove", h.PlatformRemoveMembership)
		r.Post("/admin/platform/users/{id}/identities/{identityID}/unlink", h.PlatformUnlinkIdentity)
		r.Post("/admin/platform/users/{id}/revoke", h.PlatformRevokeSessions)
		r.Post("/admin/platform/users/{id}/delete", h.PlatformDeleteUser)
	})

	// Registered last: chi prefers static segments, so /blog/{slug},
	// /static/* and /admin/... keep precedence, and reserved section slugs
	// keep sections from colliding with them.
	r.Get("/{section}/{page}", h.Section)
	return r
}
