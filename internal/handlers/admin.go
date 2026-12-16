package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/auth"
	"github.com/nod/ntx/internal/authz"
	"github.com/nod/ntx/internal/clientip"
	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/sitectx"
)

// landing is where a successful sign-in goes: the site's posts on a site
// host, the platform views on the platform host.
func landing(r *http.Request) string {
	if sitectx.From(r) != nil {
		return "/admin/posts"
	}
	return "/admin/platform/sites"
}

func (h *Handler) LoginForm(w http.ResponseWriter, r *http.Request) {
	if auth.ActorFrom(r) != nil {
		h.redirect(w, r, landing(r))
		return
	}
	h.admin(w, r, "login", nil)
}

// LoginPost signs root in. Only failures count against the client IP's
// budget, so a correct password is never refused because of someone else's
// guesses (the IP is the real client's; see clientip).
func (h *Handler) LoginPost(w http.ResponseWriter, r *http.Request) {
	ip := clientip.IP(r)
	// Reserve counts the attempt as a failure before the password check,
	// so parallel guesses can't all get past the budget; a success gives
	// it back.
	if !h.d.Limiter.Reserve(ip) {
		h.admin(w, r, "login", map[string]any{"Error": "Too many attempts. Try again later."})
		return
	}
	if r.FormValue("username") != "root" || auth.CheckPassword(h.d.RootPasswordHash, r.FormValue("password")) != nil {
		h.admin(w, r, "login", map[string]any{"Error": "Invalid username or password."})
		return
	}
	h.d.Limiter.Release(ip)
	root, err := h.d.Users.EnsureRoot()
	if err != nil {
		h.serverError(w, err)
		return
	}
	r = h.withFreshSite(r)
	if err := h.d.Auth.Login(w, root, sitectx.From(r)); err != nil {
		h.serverError(w, err)
		return
	}
	h.redirect(w, r, landing(r))
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if err := h.d.Auth.Logout(w, r, sitectx.From(r)); err != nil {
		h.serverError(w, err)
		return
	}
	h.redirect(w, r, "/admin/login")
}

// postRow is one line of the posts list.
type postRow struct {
	models.Post
	Status string // draft, published or unpublished
	Author string
	// Pending: the post has changes waiting for a site admin; Review:
	// this actor can publish or discard them.
	Pending, Review bool
	// Namespace is where the post is, on a site with several.
	Namespace string
}

func postStatus(p *models.Post) string {
	switch {
	case p.Published:
		return "published"
	case p.LiveOnce():
		return "unpublished"
	}
	return "draft"
}

// Posts lists every post for site admins, and only their own for
// contributors.
func (h *Handler) Posts(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		a := auth.ActorFrom(r)
		ps := h.posts(site)
		var posts []models.Post
		var err error
		admin := authz.SiteAdmin(a)
		if admin {
			posts, err = ps.List(false)
		} else {
			posts, err = ps.ListByAuthor(a.User.ID)
		}
		if err != nil {
			h.serverError(w, err)
			return
		}
		var ids []int64
		for _, p := range posts {
			if p.AuthorID != nil {
				ids = append(ids, *p.AuthorID)
			}
		}
		authors, err := h.d.Users.GetByIDs(ids)
		if err != nil {
			h.serverError(w, err)
			return
		}
		pending, err := ps.PendingIDs()
		if err != nil {
			h.serverError(w, err)
			return
		}
		rows := make([]postRow, len(posts))
		for i, p := range posts {
			rows[i] = postRow{Post: p, Status: postStatus(&p), Author: "former member", Pending: pending[p.ID]}
			rows[i].Review = rows[i].Pending && authz.CanReviewChanges(a, &p)
			if p.AuthorID != nil {
				rows[i].Author = authorLabel(authors[*p.AuthorID])
			}
			if len(site.Namespaces) > 1 {
				rows[i].Namespace = namespaceLabel(site, p.NamespaceID)
			}
		}
		data := map[string]any{"Posts": rows, "ShowStats": admin}
		if admin {
			total, published, drafts, tagCount, err := ps.Stats()
			if err != nil {
				h.serverError(w, err)
				return
			}
			data["Total"], data["Published"], data["Drafts"], data["TagCount"] = total, published, drafts, tagCount
		}
		h.admin(w, r, "posts", data)
	})
}

// editor renders the post editor, offering only the actions the actor is
// allowed. A post with ID 0 is new. Mode "pending" is a contributor's own
// live-once post without can_publish: the form shows their pending
// changes (if any), the slug is fixed, and Save stores a revision. With an
// errMsg, post is what they typed, and is shown as it is.
func (h *Handler) editor(w http.ResponseWriter, r *http.Request, site *models.Site, post *models.Post, errMsg string) {
	h.editorStatus(w, r, site, http.StatusOK, post, errMsg)
}

func (h *Handler) editorStatus(w http.ResponseWriter, r *http.Request, site *models.Site, status int, post *models.Post, errMsg string) {
	a := auth.ActorFrom(r)
	data := map[string]any{"Post": post, "Error": errMsg, "Mode": "direct", "Mosaic": post != nil && post.Mosaic(), "MaxUpload": h.d.MaxUploadBytes}
	ns := int64(0)
	if post != nil {
		ns = post.NamespaceID
	}
	data["Namespaces"] = namespaceChoices(site, ns)
	if post == nil || post.ID == 0 {
		data["CanPublish"], data["CanDelete"] = authz.CanPublishOwn(a), false
		data["New"], data["Photos"] = true, photosJSON(nil)
		if post != nil {
			data["Photos"] = photosJSON(post.Photos)
		}
		h.adminStatus(w, r, status, "editor", data)
		return
	}
	rev, err := h.posts(site).GetPending(post.ID)
	if err != nil {
		h.serverError(w, err)
		return
	}
	data["Pending"] = rev
	if data["Landing"], err = h.landingOf(site, post.ID); err != nil {
		h.serverError(w, err)
		return
	}
	// Base is the post as this editor shows it. A save that turns into
	// pending changes -- including a draft published while it was open --
	// compares against it to warn the reviewer.
	data["Base"] = post.ContentUpdatedAt.Format(time.RFC3339Nano)
	if authz.SavesAsPending(a, post) {
		data["Mode"] = "pending"
		if rev != nil && errMsg == "" {
			shown := *post
			shown.Title, shown.Body, shown.Tags = rev.Title, rev.Body, rev.Tags
			shown.PostDate, shown.Summary = rev.PostDate, rev.Summary
			if rev.Photos != nil {
				shown.Photos = rev.Photos
			}
			data["Post"] = &shown
			data["Namespaces"] = namespaceChoices(site, rev.NamespaceID)
		}
	} else {
		data["CanPublish"], data["CanDelete"] = authz.CanPublishPost(a, post), authz.CanDeletePost(a, post)
		data["ReviewLink"] = authz.CanReviewChanges(a, post)
	}
	if post.Mosaic() {
		data["Photos"] = photosJSON(data["Post"].(*models.Post).Photos)
	}
	h.adminStatus(w, r, status, "editor", data)
}

func (h *Handler) forbidden(w http.ResponseWriter, r *http.Request) {
	h.message(w, r, http.StatusForbidden, "not allowed", "You can't do that to this post.", "/admin/posts", "back to posts")
}

func (h *Handler) NewPost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		h.editor(w, r, site, nil, "")
	})
}

func (h *Handler) CreatePost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		done, ok := h.receivePost(w, r)
		if !ok {
			return
		}
		defer done()
		a := auth.ActorFrom(r)
		post := postFromForm(r)
		post.Published = r.FormValue("action") == "publish"
		if post.Published && !authz.CanPublishOwn(a) {
			h.forbidden(w, r)
			return
		}
		post.AuthorID = &a.User.ID
		post.Kind = r.FormValue("kind")
		var err error
		if post.Mosaic() {
			post.Photos, err = h.formPhotos(w, r, site, nil)
		}
		if err == nil {
			err = h.posts(site).Create(post)
		}
		if err != nil {
			post.ID = 0
			h.editor(w, r, site, post, err.Error())
			return
		}
		h.redirect(w, r, "/admin/posts")
	})
}

func (h *Handler) EditPost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		post, ok := h.postFromParam(w, r, site)
		if !ok {
			return
		}
		a := auth.ActorFrom(r)
		if !authz.CanEditPost(a, post) && !authz.SavesAsPending(a, post) {
			h.forbidden(w, r)
			return
		}
		h.editor(w, r, site, post, "")
	})
}

// UpdatePost applies one editor action, each gated by the role table.
func (h *Handler) UpdatePost(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		existing, ok := h.postFromParam(w, r, site)
		if !ok {
			return
		}
		a := auth.ActorFrom(r)
		ps := h.posts(site)
		done, ok := h.receivePost(w, r)
		if !ok {
			return
		}
		defer done()
		action := r.FormValue("action")
		if action == "delete" {
			if !authz.CanDeletePost(a, existing) {
				h.forbidden(w, r)
				return
			}
			// Someone who may only delete drafts: the check is repeated in
			// the delete, in case the post went live since it was read.
			del := ps.Delete
			if !authz.CanPublishOwn(a) {
				del = ps.DeleteDraft
			}
			if err := del(existing.ID); errors.Is(err, models.ErrLiveOnce) {
				h.message(w, r, http.StatusConflict, "post is live", "This post was published in the meantime, so only a site admin can delete it now.", "/admin/posts", "back to posts")
				return
			} else if err != nil {
				h.serverError(w, err)
				return
			}
			h.redirect(w, r, "/admin/posts")
			return
		}

		updated := postFromForm(r)
		updated.ID = existing.ID
		unsent := keepUnsent(r, updated, existing.NamespaceID, existing.PostDate, existing.Summary)
		if authz.SavesAsPending(a, existing) {
			// The edit waits for a site admin; the post is not touched.
			if action != "save" {
				h.forbidden(w, r)
				return
			}
			if unsent {
				// Their earlier choices, which this editor showed nothing of.
				rev, err := ps.GetPending(existing.ID)
				if err != nil {
					h.serverError(w, err)
					return
				}
				if rev != nil {
					keepUnsent(r, updated, rev.NamespaceID, rev.PostDate, rev.Summary)
				}
			}
			if h.readPhotos(w, r, site, existing, updated) {
				h.savePending(w, r, site, existing, updated)
			}
			return
		}

		// Every other action saves the form's content too.
		if !authz.CanEditPost(a, existing) {
			h.forbidden(w, r)
			return
		}
		// The content version this editor opened; a save over someone
		// else's newer edit is refused (models.ErrEditConflict). A form
		// without one isn't checked.
		updated.ContentUpdatedAt, _ = time.Parse(time.RFC3339Nano, r.FormValue("base"))
		if !h.readPhotos(w, r, site, existing, updated) {
			return
		}
		var err error
		switch action {
		case "publish", "unpublish":
			if !authz.CanPublishPost(a, existing) {
				h.forbidden(w, r)
				return
			}
			updated.Published = action == "publish"
			err = ps.Update(updated)
		default: // "save" changes content only, never the published state
			if authz.CanPublishOwn(a) {
				err = ps.UpdateContent(updated)
			} else {
				// Someone who may only edit drafts: if the post was
				// published since it was read, the edit waits for review.
				err = ps.UpdateDraft(updated)
				if errors.Is(err, models.ErrLiveOnce) {
					h.savePending(w, r, site, existing, updated)
					return
				}
			}
			updated.Published = existing.Published
		}
		if errors.Is(err, models.ErrEditConflict) {
			h.editConflict(w, r, site, ps, updated)
			return
		}
		if err != nil {
			updated.AuthorID, updated.FirstPublishedAt, updated.UpdatedAt = existing.AuthorID, existing.FirstPublishedAt, existing.UpdatedAt
			// Otherwise still the version they opened, so that the next save
			// notices changes made since.
			if updated.ContentUpdatedAt.IsZero() {
				updated.ContentUpdatedAt = existing.ContentUpdatedAt
			}
			showPhotos(updated, existing)
			h.editor(w, r, site, updated, err.Error())
			return
		}
		h.redirect(w, r, "/admin/posts")
	})
}

// readPhotos puts the form's photo list into updated, the edit of existing.
// If the list can't be used it shows the editor again and returns false. An
// article has no list, and neither does the form of an editor from before
// mosaics: then the photos stay as they are.
func (h *Handler) readPhotos(w http.ResponseWriter, r *http.Request, site *models.Site, existing, updated *models.Post) bool {
	updated.Kind = existing.Kind
	if !existing.Mosaic() {
		return true
	}
	var err error
	if updated.Photos, err = h.formPhotos(w, r, site, existing); err == nil {
		return true
	}
	if !errors.As(err, new(*models.ValidationError)) {
		h.serverError(w, err)
		return false
	}
	updated.AuthorID, updated.FirstPublishedAt, updated.UpdatedAt, updated.Published = existing.AuthorID, existing.FirstPublishedAt, existing.UpdatedAt, existing.Published
	if authz.SavesAsPending(auth.ActorFrom(r), existing) {
		updated.Slug = existing.Slug
	}
	// Still the version they opened: nobody has looked at changes made
	// since, so the next save has to notice them.
	if base, err := time.Parse(time.RFC3339Nano, r.FormValue("base")); err == nil {
		updated.ContentUpdatedAt = base
	}
	showPhotos(updated, existing)
	h.editor(w, r, site, updated, err.Error())
	return false
}

// showPhotos gives an edit without a photo list the post's, for showing it
// in the editor again.
func showPhotos(edit, existing *models.Post) {
	if edit.Photos == nil {
		edit.Photos = existing.Photos
	}
}

// editConflict shows the editor again with the person's edit, refused
// because someone else changed the post since it was opened. Its base is
// the post's current version, so saving again overwrites on purpose.
func (h *Handler) editConflict(w http.ResponseWriter, r *http.Request, site *models.Site, ps *models.PostStore, edit *models.Post) {
	cur, err := ps.GetByID(edit.ID)
	if err != nil {
		h.serverError(w, err)
		return
	}
	if cur == nil {
		h.notFound(w)
		return
	}
	edit.AuthorID, edit.FirstPublishedAt, edit.Published = cur.AuthorID, cur.FirstPublishedAt, cur.Published
	edit.UpdatedAt, edit.ContentUpdatedAt = cur.UpdatedAt, cur.ContentUpdatedAt
	showPhotos(edit, cur)
	h.editorStatus(w, r, site, http.StatusConflict, edit,
		"Someone else changed this post since you opened it. Your version is below, and nothing was saved. Save again to replace their changes with yours, or open the post in another tab to see theirs.")
}

// savePending stores the form's edit as the pending changes of the post
// existing and returns to the posts list.
func (h *Handler) savePending(w http.ResponseWriter, r *http.Request, site *models.Site, existing, edit *models.Post) {
	// Without the base the editor sent, there's no telling what the
	// contributor saw: the zero time marks the revision stale.
	base, err := time.Parse(time.RFC3339Nano, r.FormValue("base"))
	if err != nil {
		base = time.Time{}
	}
	_, err = h.posts(site).SavePending(auth.ActorFrom(r).User.ID, edit, base)
	var v *models.ValidationError
	if errors.As(err, &v) {
		// Still based on what they opened, not on the post as it is now.
		edit.Slug, edit.AuthorID, edit.FirstPublishedAt, edit.ContentUpdatedAt = existing.Slug, existing.AuthorID, existing.FirstPublishedAt, base
		showPhotos(edit, existing)
		h.editor(w, r, site, edit, v.Msg)
		return
	}
	if err != nil {
		h.serverError(w, err)
		return
	}
	h.redirect(w, r, "/admin/posts")
}

// postFromParam loads the {id} post from site, writing a 404 or 500 and
// returning ok=false if it can't. A post the actor may not see is a 404,
// so contributors can't probe for others' drafts.
func (h *Handler) postFromParam(w http.ResponseWriter, r *http.Request, site *models.Site) (*models.Post, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		h.notFound(w)
		return nil, false
	}
	post, err := h.posts(site).GetByID(id)
	if err != nil {
		h.serverError(w, err)
		return nil, false
	}
	if post == nil || !authz.CanSeePost(auth.ActorFrom(r), post) {
		h.notFound(w)
		return nil, false
	}
	return post, true
}

// keepUnsent gives edit these values where the form has no field for them, and
// reports whether there were any. The namespace has none on a site with only
// one, and an editor opened before ntx had dates and summaries sends neither.
func keepUnsent(r *http.Request, edit *models.Post, ns int64, date, summary string) bool {
	_, hasNamespace := r.Form["namespace"]
	_, hasDate := r.Form["date"]
	_, hasSummary := r.Form["summary"]
	if !hasNamespace {
		edit.NamespaceID = ns
	}
	if !hasDate {
		edit.PostDate = date
	}
	if !hasSummary {
		edit.Summary = summary
	}
	return !(hasNamespace && hasDate && hasSummary)
}

// postFromForm reads the editor's form. Without a namespace field (there was
// only one to choose) the post is in the first one; what's in the field is
// checked when the post is saved.
func postFromForm(r *http.Request) *models.Post {
	var tags []string
	for t := range strings.SplitSeq(r.FormValue("tags"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
		if len(tags) > models.MaxTags { // refused, however many more there are
			break
		}
	}
	post := &models.Post{
		Slug:  r.FormValue("slug"),
		Title: r.FormValue("title"),
		Body:  r.FormValue("body"),
		Tags:  tags,

		PostDate: r.FormValue("date"),
		Summary:  r.FormValue("summary"),
	}
	if _, ok := r.Form["namespace"]; ok {
		post.NamespaceID = formID(r, "namespace")
	}
	return post
}
