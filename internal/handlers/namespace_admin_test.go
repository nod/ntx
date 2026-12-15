package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/models"
)

func (e *env) post(id int64) *models.Post {
	e.t.Helper()
	p, err := e.posts.ForSite(e.siteA.ID).GetByID(id)
	if err != nil || p == nil {
		e.t.Fatal(p, err)
	}
	return p
}

func postPathAdmin(p *models.Post, rest string) string {
	return "/admin/posts/" + itoa(p.ID) + rest
}

// in adds a choice of namespace to a post form.
func in(ns int64, form url.Values) url.Values {
	form.Set("namespace", itoa(ns))
	return form
}

func wantPage(t *testing.T, rec *httptest.ResponseRecorder, code int, parts ...string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != code {
		t.Fatalf("status %d, want %d: %s", rec.Code, code, body)
	}
	for _, s := range parts {
		if !strings.Contains(body, s) {
			t.Errorf("no %q in: %s", s, body)
		}
	}
}

var optionRe = regexp.MustCompile(`<option value="([^"]*)"( selected)?>([^<]*)</option>`)

// choices is what a page's dropdown offers: "value label", with a * after
// the selected one.
func choices(rec *httptest.ResponseRecorder) string {
	var out []string
	for _, m := range optionRe.FindAllStringSubmatch(rec.Body.String(), -1) {
		c := m[1] + " " + m[3]
		if m[2] != "" {
			c += "*"
		}
		out = append(out, c)
	}
	return strings.Join(out, ", ")
}

func TestEditorNamespaceDropdown(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		c := e.login(hostA)
		p := e.publishIn(0, "essay")
		first := "Blog"
		if base != "" {
			first = "Posts"
		}
		pages := []string{base + "/admin/posts/new", base + postPathAdmin(p, "/edit")}
		for _, page := range append(pages, base+"/admin/posts") {
			if body := e.do(http.MethodGet, hostA, page, nil, c).Body.String(); strings.Contains(body, "namespace") && !strings.Contains(body, "/admin/namespaces") || strings.Contains(body, "<select") || strings.Contains(body, first+"<") {
				t.Errorf("%s names a namespace on a site with one: %s", page, body)
			}
		}

		work := e.addNS("Work", "/work")
		for _, page := range pages {
			rec := e.do(http.MethodGet, hostA, page, nil, c)
			if got, want := choices(rec), fmt.Sprintf("0 %s*, %d Work", first, work); got != want {
				t.Errorf("%s offers %q, want %q", page, got, want)
			}
		}

		// Create, then move it back and forth.
		rec := e.do(http.MethodPost, hostA, base+"/admin/posts", in(work, postForm("Ntx", "ntx", "publish")), c)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
		}
		made, _ := e.posts.ForSite(e.siteA.ID).GetBySlug("ntx")
		if made == nil || made.NamespaceID != work {
			t.Fatalf("created %+v, want it in %d", made, work)
		}
		edit := base + postPathAdmin(made, "/edit")
		if got, want := choices(e.do(http.MethodGet, hostA, edit, nil, c)), fmt.Sprintf("0 %s, %d Work*", first, work); got != want {
			t.Errorf("editor offers %q, want %q", got, want)
		}
		for _, action := range []string{"save", "publish", "unpublish"} {
			for _, ns := range []int64{0, work} {
				if rec := e.do(http.MethodPost, hostA, base+postPathAdmin(made, ""), in(ns, postForm("Ntx", "ntx", action)), c); rec.Code != http.StatusSeeOther {
					t.Fatalf("%s: %d %s", action, rec.Code, rec.Body.String())
				}
				if got := e.post(made.ID); got.NamespaceID != ns {
					t.Errorf("after %s into %d it's in %d", action, ns, got.NamespaceID)
				}
			}
			// An editor from before there was a choice leaves it alone.
			e.do(http.MethodPost, hostA, base+postPathAdmin(made, ""), postForm("Ntx", "ntx", action), c)
			if got := e.post(made.ID); got.NamespaceID != work {
				t.Errorf("%s without the field moved the post to %d", action, got.NamespaceID)
			}
		}
		wantPage(t, e.do(http.MethodGet, hostA, base+"/admin/posts", nil, c), 200, `<span class="muted">Work</span>`, `<span class="muted">`+first+`</span>`)
	})
}

// The namespace someone picked can be gone when they save. Their text
// isn't, and nothing is picked for them.
func TestEditorNamespaceGone(t *testing.T) {
	e := newEnv(t)
	c := e.login(hostA)
	e.addNS("Work", "/work")
	p := e.publishIn(0, "essay")
	for name, path := range map[string]string{"new": "/admin/posts", "edit": postPathAdmin(p, "")} {
		for _, gone := range []string{"9999", "", "x", "-1"} {
			form := postForm("Typed title", "typed", "save")
			form.Set("namespace", gone)
			rec := e.do(http.MethodPost, hostA, path, form, c)
			wantPage(t, rec, 200, "Typed title", "pick another", `<option value="" selected>`)
			if got := choices(rec); strings.Count(got, "*") != 1 {
				t.Errorf("%s with namespace %q: %q", name, gone, got)
			}
		}
	}
	if got := e.post(p.ID); got.Slug != "essay" {
		t.Errorf("a refused save changed the post: %+v", got)
	}
}

func TestContributorMoveWaitsForReview(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		work := e.addNS("Work", "/work")
		u := e.member("c@x.io", models.RoleContributor, false)
		c, admin := e.sessionFor(u), e.login(hostA)
		live := e.authored(u, "live", true)
		save := func(form url.Values) *httptest.ResponseRecorder {
			form.Set("base", e.post(live.ID).ContentUpdatedAt.Format("2006-01-02T15:04:05.999999999Z07:00"))
			return e.do(http.MethodPost, hostA, base+postPathAdmin(live, ""), form, c)
		}
		if rec := save(in(work, postForm("New title", "live", "save"))); rec.Code != http.StatusSeeOther {
			t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
		}
		if got := e.post(live.ID); got.NamespaceID != 0 {
			t.Fatal("the move didn't wait for review")
		}
		rec := e.do(http.MethodGet, hostA, base+postPathAdmin(live, "/edit"), nil, c)
		if got := choices(rec); !strings.HasSuffix(got, "Work*") {
			t.Errorf("the contributor's editor shows %q, want their own choice", got)
		}
		// Saving from an editor without the dropdown keeps that choice.
		save(postForm("New title", "live", "save"))
		first := e.siteA.Namespaces[0].Label()
		wantPage(t, e.do(http.MethodGet, hostA, base+postPathAdmin(live, "/pending"), nil, admin), 200, "namespace: "+first, "namespace: Work")

		rev, _ := e.posts.ForSite(e.siteA.ID).GetPending(live.ID)
		if rec := e.do(http.MethodPost, hostA, base+pendingPath(live, "publish"), revisionForm(rev, ""), admin); rec.Code != http.StatusSeeOther {
			t.Fatalf("publish: %d %s", rec.Code, rec.Body.String())
		}
		if got := e.post(live.ID); got.NamespaceID != work || got.Title != "New title" {
			t.Errorf("after review: %+v", got)
		}
	})
}

func TestReviewPageHidesTheOnlyNamespace(t *testing.T) {
	e := newEnv(t)
	u := e.member("c@x.io", models.RoleContributor, false)
	live := e.authored(u, "live", true)
	e.pending(e.siteA.ID, u, live, "Pending")
	if body := e.do(http.MethodGet, hostA, postPathAdmin(live, "/pending"), nil, e.login(hostA)).Body.String(); strings.Contains(body, "namespace:") {
		t.Errorf("the review page names the only namespace: %s", body)
	}
}

// A contributor's change that can't be saved or published says why, and
// keeps what they wrote and the version it was based on.
func TestRefusedMoveIsExplained(t *testing.T) {
	e := newEnv(t)
	e.setPath("/posts")
	work := e.addNS("Work", "/work")
	u := e.member("c@x.io", models.RoleContributor, false)
	c, admin := e.sessionFor(u), e.login(hostA)
	ps := e.posts.ForSite(e.siteA.ID)
	add := func(slug string) *models.Post {
		p := &models.Post{Slug: slug, Title: "T", Body: ".", Published: true, NamespaceID: work, AuthorID: &u.ID}
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	static := add("static")
	e.pending(e.siteA.ID, u, static, "Earlier pending")
	form := in(0, postForm("Typed title", "static", "save"))
	form.Set("base", "2020-01-02T03:04:05Z")
	rec := e.do(http.MethodPost, hostA, "/posts"+postPathAdmin(static, ""), form, c)
	wantPage(t, rec, 200, "Typed title", `the slug &#34;static&#34; is used by ntx&#39;s own pages`, `name="base" value="2020-01-02T03:04:05Z"`, "will be reviewed")

	talk := add("talk")
	rev, err := ps.SavePending(u.ID, &models.Post{ID: talk.ID, Title: "T2", Body: "."}, talk.ContentUpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	e.addNS("Talk", "/posts/talk")
	rec = e.do(http.MethodPost, hostA, "/posts"+pendingPath(talk, "publish"), revisionForm(rev, ""), admin)
	wantPage(t, rec, http.StatusConflict, "/posts/talk", "pending changes", "T2")
}

func TestEditorSaysWhatALandingPageIs(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		c := e.login(hostA)
		work := e.addNS("Work", "/work")
		u := e.member("c@x.io", models.RoleContributor, false)
		p := e.authored(u, "making", true)
		if err := e.db.Exec("UPDATE posts SET namespace_id = ? WHERE id = ?", work, p.ID).Error; err != nil {
			t.Fatal(err)
		}
		edit := base + postPathAdmin(p, "/edit")
		const says = "landing page of Work"
		if body := e.do(http.MethodGet, hostA, edit, nil, c).Body.String(); strings.Contains(body, "landing page") {
			t.Errorf("an ordinary post's editor mentions a landing page: %s", body)
		}
		e.setLanding(work, p.ID)
		wantPage(t, e.do(http.MethodGet, hostA, edit, nil, c), 200, says, "/work shows the list of posts again",
			`value="unpublish" data-confirm="`, `value="delete" class="danger" data-confirm="This is the landing page of Work`)
		wantPage(t, e.do(http.MethodGet, hostA, edit, nil, e.sessionFor(u)), 200, says)
		wantPage(t, e.do(http.MethodGet, hostA, base+"/admin/posts", nil, c), 200, `<span class="badge">landing page</span>`)

		// A refused save still knows where the post is, not where it was
		// meant to go.
		wantPage(t, e.do(http.MethodPost, hostA, base+postPathAdmin(p, ""), in(9999, postForm("T", "making", "save")), c), 200, says)

		review := base + postPathAdmin(p, "/pending")
		e.pending(e.siteA.ID, u, p, "Stays")
		if body := e.do(http.MethodGet, hostA, review, nil, c).Body.String(); strings.Contains(body, says) {
			t.Errorf("changes that leave it there are announced as a move: %s", body)
		}
		if _, err := e.posts.ForSite(e.siteA.ID).SavePending(u.ID, &models.Post{ID: p.ID, Title: "Moves", Body: "."}, e.post(p.ID).ContentUpdatedAt); err != nil {
			t.Fatal(err)
		}
		wantPage(t, e.do(http.MethodGet, hostA, review, nil, c), 200, says, "/work shows the list of posts again")
	})
}
