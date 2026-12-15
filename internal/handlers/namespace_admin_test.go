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

func nsForm(name, route string, landing int64) url.Values {
	return url.Values{"name": {name}, "route": {route}, "landing": {itoa(landing)}}
}

func TestNamespacesForSiteAdminsOnly(t *testing.T) {
	e := newEnv(t)
	work := itoa(e.addNS("Work", "/work"))
	writer := e.sessionFor(e.member("w@x.io", models.RoleContributor, true))
	admin := e.sessionFor(e.member("a@x.io", models.RoleAdmin, true))
	for _, tc := range []struct{ method, path string }{
		{"GET", "/admin/namespaces"}, {"GET", "/admin/namespaces/new"}, {"POST", "/admin/namespaces"},
		{"GET", "/admin/namespaces/" + work}, {"POST", "/admin/namespaces/" + work},
		{"GET", "/admin/namespaces/" + work + "/delete"}, {"POST", "/admin/namespaces/" + work + "/delete"},
	} {
		if rec := e.do(tc.method, hostA, tc.path, url.Values{}, nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s %s signed out: %d to %s", tc.method, tc.path, rec.Code, rec.Header().Get("Location"))
		}
		if rec := e.do(tc.method, hostA, tc.path, url.Values{}, writer); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as a contributor: %d", tc.method, tc.path, rec.Code)
		}
	}
	if e.reload(); len(e.siteA.Namespaces) != 2 {
		t.Error("someone who may not changed the namespaces")
	}
	wantPage(t, e.do(http.MethodGet, hostA, "/admin/namespaces", nil, admin), 200, "Work")
	if body := e.do(http.MethodGet, hostA, "/admin/posts", nil, writer).Body.String(); strings.Contains(body, "/admin/namespaces") {
		t.Error("a contributor's menu links to namespaces")
	}
}

func TestManageNamespaces(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		c := e.login(hostA)
		list := base + "/admin/namespaces"
		blog := blogAt(base)
		e.publishIn(0, "essay")

		rec := e.do(http.MethodGet, hostA, list, nil, c)
		wantPage(t, rec, 200, e.siteA.Namespaces[0].Label(), "(where new posts start)", "<code>"+blog+"</code>", "list of posts", list+"/0", list+"/new")
		if strings.Contains(rec.Body.String(), "/delete") {
			t.Error("the first namespace has a delete link")
		}

		// Add. ntx tidies the route like a site's path.
		if rec := e.do(http.MethodPost, hostA, list, nsForm(" Work ", "work/", 0), c); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != list {
			t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
		}
		e.reload()
		work := e.siteA.Namespaces[1]
		if work.Name != "Work" || work.Route != "/work" {
			t.Fatalf("added %+v", work)
		}
		id := list + "/" + itoa(work.ID)
		ntx := e.publishIn(work.ID, "ntx")
		making := e.publishIn(work.ID, "making")
		e.check([]request{{"/work", 200, "list[Work /work false]making ntx"}})

		// Set a landing page, and reroute.
		rec = e.do(http.MethodGet, hostA, id, nil, c)
		wantPage(t, rec, 200, `value="Work"`, `value="/work"`, "stop working")
		if got, want := choices(rec), "0 list of posts*, "+itoa(making.ID)+" T-making, "+itoa(ntx.ID)+" T-ntx"; got != want {
			t.Errorf("landing pages offered: %q, want %q", got, want)
		}
		if rec := e.do(http.MethodPost, hostA, id, nsForm("Projects", "/projects", making.ID), c); rec.Code != http.StatusSeeOther {
			t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
		}
		e.check([]request{
			{"/projects", 200, "post[Projects /projects false]making"},
			{"/projects/ntx", 200, "post[Projects /projects false]ntx"},
			{"/work", 404, ""}, {"/work/ntx", 404, ""},
		})
		wantPage(t, e.do(http.MethodGet, hostA, list, nil, c), 200, "Projects", "/projects", "T-making", base+postPathAdmin(making, "/edit"), id+"/delete")
		if got := choices(e.do(http.MethodGet, hostA, id, nil, c)); !strings.Contains(got, "T-making*") {
			t.Errorf("the form shows %q, want the landing page selected", got)
		}

		// The first: a name and a landing page, whatever the route says.
		essay, _ := e.posts.ForSite(e.siteA.ID).GetBySlug("essay")
		if rec := e.do(http.MethodPost, hostA, list+"/0", nsForm("Essays", "/elsewhere", essay.ID), c); rec.Code != http.StatusSeeOther {
			t.Fatalf("edit the first: %d %s", rec.Code, rec.Body.String())
		}
		e.check([]request{{blog, 200, "post[Essays " + blog + " true]essay"}, {"/elsewhere", 404, ""}})
		if body := e.do(http.MethodGet, hostA, list+"/0", nil, c).Body.String(); strings.Contains(body, `name="route"`) {
			t.Errorf("the first one's route can be edited: %s", body)
		}

		// Delete, after saying where the posts go.
		rec = e.do(http.MethodGet, hostA, id+"/delete", nil, c)
		wantPage(t, rec, 200, "Projects", "/projects", "2 posts")
		if got := choices(rec); got != "0 Essays" {
			t.Errorf("posts can go to %q, want only the other namespace", got)
		}
		if rec := e.do(http.MethodPost, hostA, id+"/delete", url.Values{"move_to": {"0"}}, c); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != list {
			t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
		}
		e.check([]request{
			{"/projects", 404, ""}, {"/projects/ntx", 404, ""},
			{blog + "/ntx", 200, "ntx"}, {blog + "/making", 200, "making"}, {blog, 200, "essay"},
		})
	})
}

func TestNamespaceFormErrors(t *testing.T) {
	e := newEnv(t)
	c := e.login(hostA)
	e.addSection()
	work := e.addNS("Work", "/work")
	ntx := e.publishIn(work, "ntx")
	draft := &models.Post{Slug: "draft", Title: "D", Body: ".", NamespaceID: work}
	if err := e.posts.ForSite(e.siteA.ID).Create(draft); err != nil {
		t.Fatal(err)
	}
	edit := "/admin/namespaces/" + itoa(work)
	for name, tc := range map[string]struct {
		path string
		form url.Values
		says []string
	}{
		"no name":           {"/admin/namespaces", nsForm("", "/typed", 0), []string{"needs a name", `value="/typed"`}},
		"bad route":         {"/admin/namespaces", nsForm("Typed", "/a b", 0), []string{"route", `value="Typed"`, `value="/a b"`}},
		"another's route":   {"/admin/namespaces", nsForm("Typed", "/work", 0), []string{"Work", "/work", `value="Typed"`}},
		"a section's":       {"/admin/namespaces", nsForm("Typed", "/projects", 0), []string{`the section "projects"`, `value="Typed"`}},
		"ntx's own":         {"/admin/namespaces", nsForm("Typed", "/media", 0), []string{"ntx's own pages", `value="Typed"`}},
		"a post's address":  {"/admin/namespaces", nsForm("Typed", "/work/ntx", 0), []string{`the post "ntx"`, `value="Typed"`}},
		"edited to another": {edit, nsForm("Typed", "/blog", 0), []string{"/blog", `value="Typed"`}},
		"a draft landing":   {edit, nsForm("Typed", "/work", draft.ID), []string{"published post", `value="Typed"`}},
		"no landing field":  {edit, url.Values{"name": {"Typed"}, "route": {"/work"}}, []string{"published post", `value="Typed"`}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := e.do(http.MethodPost, hostA, tc.path, tc.form, c)
			page := text(rec)
			if rec.Code != http.StatusOK {
				t.Fatalf("%d: %s", rec.Code, page)
			}
			for _, s := range tc.says {
				if !strings.Contains(page, s) {
					t.Errorf("no %q in: %s", s, page)
				}
			}
		})
	}
	e.reload()
	if n := *e.siteA.Namespace(work); len(e.siteA.Namespaces) != 2 || n.Name != "Work" || n.Route != "/work" {
		t.Errorf("a refused save changed something: %+v", e.siteA.Namespaces)
	}
	// What was typed stays, the landing page too.
	rec := e.do(http.MethodPost, hostA, edit, nsForm("", "/work", ntx.ID), c)
	if got := choices(rec); !strings.Contains(got, "T-ntx*") {
		t.Errorf("after an error the landing page is %q, want the one picked", got)
	}

	for _, path := range []string{"/admin/namespaces/9999", "/admin/namespaces/x", "/admin/namespaces/9999/delete", "/admin/namespaces/0/delete"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if rec := e.do(method, hostA, path, nsForm("N", "/n", 0), c); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d, want 404", method, path, rec.Code)
			}
		}
	}
}

func TestDeleteNamespacePage(t *testing.T) {
	e := newEnv(t)
	e.setPath("/posts")
	c := e.login(hostA)
	empty, work := e.addNS("Empty", "/empty"), e.addNS("Work", "/work")
	del := func(id int64) string { return "/posts/admin/namespaces/" + itoa(id) + "/delete" }

	// Nothing to move, nothing to ask.
	rec := e.do(http.MethodGet, hostA, del(empty), nil, c)
	wantPage(t, rec, 200, "Empty")
	if strings.Contains(rec.Body.String(), "<select") {
		t.Errorf("asks where no posts should go: %s", rec.Body.String())
	}

	// A change that waits to go there counts.
	u := e.member("w@x.io", models.RoleContributor, false)
	live := e.authored(u, "live", true)
	if _, err := e.posts.ForSite(e.siteA.ID).SavePending(u.ID, &models.Post{ID: live.ID, Title: "T", Body: ".", NamespaceID: empty}, live.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	wantPage(t, e.do(http.MethodGet, hostA, del(empty), nil, c), 200, "<select", "pending")

	// A post that would be hidden where it goes stops the delete.
	e.publishIn(work, "static")
	rec = e.do(http.MethodPost, hostA, del(work), url.Values{"move_to": {"0"}}, c)
	if page := text(rec); rec.Code != 200 || !strings.Contains(page, `"static"`) || !strings.Contains(page, "<select") {
		t.Errorf("a refused delete: %d %s", rec.Code, page)
	}
	for _, to := range []string{"", "x", itoa(work), "9999"} {
		rec := e.do(http.MethodPost, hostA, del(work), url.Values{"move_to": {to}}, c)
		if page := text(rec); rec.Code != 200 || !strings.Contains(page, "pick another namespace") {
			t.Errorf("posts to %q: %d %s", to, rec.Code, page)
		}
	}
	if rec := e.do(http.MethodPost, hostA, del(work), url.Values{"move_to": {itoa(empty)}}, c); rec.Code != http.StatusSeeOther {
		t.Errorf("delete: %d %s", rec.Code, text(rec))
	}
	if e.reload(); len(e.siteA.Namespaces) != 2 {
		t.Errorf("namespaces left: %+v", e.siteA.Namespaces)
	}
}

// Settings refuse what would collide, and say with what.
func TestOtherFormsNameTheNamespace(t *testing.T) {
	e := newEnv(t)
	c := e.login(hostA)
	e.addNS("Work", "/projects")
	e.addNS("Posts", "/posts")
	form := url.Values{"name": {"A"}, "about_slug": {"about"}, "sections": {`[{"slug":"projects","pages":[{"slug":"one"}]}]`}}
	if rec := e.do(http.MethodPost, hostA, "/admin/settings", form, c); rec.Code != 200 || !strings.Contains(text(rec), `the namespace "Work", at /projects, and the section "projects"`) {
		t.Errorf("settings: %d %s", rec.Code, text(rec))
	}
	rec := e.do(http.MethodPost, platformHost, "/admin/platform/sites/a", e.siteAForm("/posts"), e.login(platformHost))
	if rec.Code != 200 || !strings.Contains(text(rec), "/posts") || !strings.Contains(text(rec), "would both be at") {
		t.Errorf("site form: %d %s", rec.Code, text(rec))
	}
}

// A post can arrive while the page that asked nothing is open.
func TestDeleteNamespaceAsksAboutNewPosts(t *testing.T) {
	e := newEnv(t)
	c := e.login(hostA)
	work := e.addNS("Work", "/work")
	del := "/admin/namespaces/" + itoa(work) + "/delete"
	form := url.Values{}
	for _, m := range regexp.MustCompile(`name="([^"]*)" value="([^"]*)"`).FindAllStringSubmatch(e.do(http.MethodGet, hostA, del, nil, c).Body.String(), -1) {
		form.Set(m[1], m[2])
	}
	p := e.publishIn(work, "late")
	wantPage(t, e.do(http.MethodPost, hostA, del, form, c), 200, "<select", "1 post ", "pick another namespace")
	if got := e.post(p.ID); got.NamespaceID != work {
		t.Errorf("the post went to %d without asking", got.NamespaceID)
	}
}

// Two namespaces can share a label after the path changes; the admin tells
// them apart.
func TestSameLabelsAreToldApart(t *testing.T) {
	e := newEnv(t)
	work := e.addNS("Essays", "/writing")
	e.setPath("/essays")
	c := e.login(hostA)
	if got, want := choices(e.do(http.MethodGet, hostA, "/essays/admin/posts/new", nil, c)), "0 Essays (/essays)*, "+itoa(work)+" Essays (/writing)"; got != want {
		t.Errorf("dropdown: %q, want %q", got, want)
	}
}
