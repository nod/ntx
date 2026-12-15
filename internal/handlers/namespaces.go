package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/models"
)

// namespaceLabel is what admin pages call the site's namespace with this ID,
// with its route if another has the same label.
func namespaceLabel(site *models.Site, id int64) string {
	ns := site.Namespace(id)
	if ns == nil {
		return "unknown"
	}
	for _, other := range site.Namespaces {
		if other.ID != id && strings.EqualFold(other.Label(), ns.Label()) {
			return ns.Label() + " (" + ns.Route + ")"
		}
	}
	return ns.Label()
}

// choice is one line of a dropdown. Value is "" for a line that can't be
// saved, shown when what was chosen doesn't exist.
type choice struct {
	Value, Label string
	Selected     bool
}

// namespaceChoices is the editor's dropdown, or nil if the site has only
// one namespace.
func namespaceChoices(site *models.Site, selected int64) []choice {
	if len(site.Namespaces) == 1 {
		return nil
	}
	var out []choice
	if site.Namespace(selected) == nil {
		out = append(out, choice{Label: "pick a namespace", Selected: true})
	}
	for _, ns := range site.Namespaces {
		out = append(out, choice{strconv.FormatInt(ns.ID, 10), namespaceLabel(site, ns.ID), ns.ID == selected})
	}
	return out
}

// landingOf is the namespace whose landing page is the post with this ID,
// or nil.
func (h *Handler) landingOf(site *models.Site, postID int64) (*models.Namespace, error) {
	all, err := h.posts(site).LandingPosts()
	if err != nil {
		return nil, err
	}
	for ns, p := range all {
		if p.ID == postID {
			return site.Namespace(ns), nil
		}
	}
	return nil, nil
}

// namespaceRow is one line of the namespaces page.
type namespaceRow struct {
	models.Namespace
	Landing *models.Post // nil: the list of posts
	Posts   int          // drafts included
}

func (h *Handler) Namespaces(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ps := h.posts(site)
		counts, err := ps.NamespaceCounts()
		if err != nil {
			h.serverError(w, err)
			return
		}
		landings, err := ps.LandingPosts()
		if err != nil {
			h.serverError(w, err)
			return
		}
		rows := make([]namespaceRow, len(site.Namespaces))
		for i, ns := range site.Namespaces {
			rows[i] = namespaceRow{Namespace: ns, Posts: counts[ns.ID]}
			if p, ok := landings[ns.ID]; ok {
				rows[i].Landing = &p
			}
		}
		h.admin(w, r, "namespaces", map[string]any{"Rows": rows})
	})
}

// namespaceFromParam is the site's namespace {id}; it writes a 404 and
// returns nil if there is none.
func (h *Handler) namespaceFromParam(w http.ResponseWriter, r *http.Request, site *models.Site) *models.Namespace {
	if id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64); err == nil {
		if ns := site.Namespace(id); ns != nil {
			return ns
		}
	}
	h.notFound(w)
	return nil
}

// formID reads the ID a dropdown sends. Anything that isn't a number is an
// ID nothing has, so saving refuses it.
func formID(r *http.Request, field string) int64 {
	id, err := strconv.ParseInt(r.FormValue(field), 10, 64)
	if err != nil {
		return -1
	}
	return id
}

// namespaceForm shows the form for a namespace as form has it: stored, or
// as typed with errMsg saying what's wrong. cur is the stored one, nil for a
// new one.
func (h *Handler) namespaceForm(w http.ResponseWriter, r *http.Request, site *models.Site, cur *models.Namespace, form models.Namespace, landing int64, errMsg string) {
	data := map[string]any{"Form": form, "IsNew": cur == nil, "Error": errMsg}
	if cur != nil {
		data["OldRoute"] = cur.Route
		published, err := h.posts(site).Listed(cur.ID, "")
		if err != nil {
			h.serverError(w, err)
			return
		}
		now, err := h.posts(site).LandingPost(cur.ID)
		if err != nil {
			h.serverError(w, err)
			return
		}
		if now != nil { // a list leaves it out
			published = slices.Insert(published, 0, *now)
		}
		choices := []choice{{"0", "list of posts", landing == 0}}
		for _, p := range published {
			choices = append(choices, choice{strconv.FormatInt(p.ID, 10), p.Title, p.ID == landing})
		}
		data["Landings"] = choices
	}
	h.admin(w, r, "namespace_form", data)
}

func (h *Handler) NewNamespace(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		h.namespaceForm(w, r, site, nil, models.Namespace{ID: -1}, 0, "")
	})
}

func (h *Handler) CreateNamespace(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns := models.Namespace{ID: -1, Name: r.FormValue("name"), Route: r.FormValue("route")}
		typed := ns
		h.savedNamespace(w, r, h.d.Sites.CreateNamespace(site.ID, &ns), func(msg string) {
			h.namespaceForm(w, r, site, nil, typed, 0, msg)
		})
	})
}

func (h *Handler) EditNamespace(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns := h.namespaceFromParam(w, r, site)
		if ns == nil {
			return
		}
		landing := int64(0)
		p, err := h.posts(site).LandingPost(ns.ID)
		if err != nil {
			h.serverError(w, err)
			return
		}
		if p != nil {
			landing = p.ID
		}
		h.namespaceForm(w, r, site, ns, *ns, landing, "")
	})
}

func (h *Handler) UpdateNamespace(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns := h.namespaceFromParam(w, r, site)
		if ns == nil {
			return
		}
		typed := *ns
		typed.Name = r.FormValue("name")
		if !ns.First() {
			typed.Route = r.FormValue("route")
		}
		landing := formID(r, "landing")
		h.savedNamespace(w, r, h.d.Sites.UpdateNamespace(site.ID, typed, landing), func(msg string) {
			h.namespaceForm(w, r, site, ns, typed, landing, msg)
		})
	})
}

// savedNamespace finishes a write to the site's namespaces: back to the
// list, or again the form (shown by again) with what was wrong.
func (h *Handler) savedNamespace(w http.ResponseWriter, r *http.Request, err error, again func(msg string)) {
	var v *models.ValidationError
	if errors.As(err, &v) {
		again(v.Msg)
		return
	}
	if err == nil {
		err = h.d.Registry.Reload()
	}
	if err != nil {
		h.serverError(w, err)
		return
	}
	h.redirect(w, r, "/admin/namespaces")
}

// deletable is the namespace {id}, if it's one that can be deleted.
func (h *Handler) deletable(w http.ResponseWriter, r *http.Request, site *models.Site) *models.Namespace {
	ns := h.namespaceFromParam(w, r, site)
	if ns != nil && ns.First() {
		h.notFound(w)
		return nil
	}
	return ns
}

// namespaceDelete shows the page that asks where ns's posts should go, if
// anything is or would be there. If not, its form names no namespace, and
// deleting is refused should a post have arrived since.
func (h *Handler) namespaceDelete(w http.ResponseWriter, r *http.Request, site *models.Site, ns *models.Namespace, moveTo int64, errMsg string) {
	ps := h.posts(site)
	counts, err := ps.NamespaceCounts()
	if err != nil {
		h.serverError(w, err)
		return
	}
	pending, err := ps.PendingInto(ns.ID)
	if err != nil {
		h.serverError(w, err)
		return
	}
	var targets []choice
	for _, other := range site.Namespaces {
		if other.ID != ns.ID {
			targets = append(targets, choice{strconv.FormatInt(other.ID, 10), namespaceLabel(site, other.ID), other.ID == moveTo})
		}
	}
	n := counts[ns.ID]
	what := plural(n, "post")
	switch {
	case n == 0 && pending > 0:
		what = plural(pending, "pending change")
	case pending > 0:
		what += " and " + plural(pending, "pending change")
	}
	h.admin(w, r, "namespace_delete", map[string]any{
		"Target": ns, "Targets": targets, "Ask": n+pending > 0, "What": what, "Error": errMsg,
	})
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (h *Handler) DeleteNamespaceForm(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		if ns := h.deletable(w, r, site); ns != nil {
			h.namespaceDelete(w, r, site, ns, -1, "")
		}
	})
}

func (h *Handler) DeleteNamespace(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		ns := h.deletable(w, r, site)
		if ns == nil {
			return
		}
		moveTo := formID(r, "move_to")
		h.savedNamespace(w, r, h.d.Sites.DeleteNamespace(site.ID, ns.ID, moveTo), func(msg string) {
			h.namespaceDelete(w, r, site, ns, moveTo, msg)
		})
	})
}
