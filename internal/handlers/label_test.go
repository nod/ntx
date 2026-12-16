package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/models"
)

// labelled adds a date and a summary to a post form.
func labelled(form url.Values, date, summary string) url.Values {
	form.Set("date", date)
	form.Set("summary", summary)
	return form
}

// The editor's date and summary, from a new post to a conflict over them.
// One site for all of it: these tests are the slowest in the repo.
func TestDateAndSummaryInTheEditor(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	ps := e.posts.ForSite(e.siteA.ID)
	send := func(path string, form url.Values, code int, parts ...string) string {
		t.Helper()
		rec := e.do(http.MethodPost, hostA, path, form, c)
		wantPage(t, rec, code, parts...)
		return rec.Body.String()
	}
	is := func(p *models.Post, date, summary string) {
		t.Helper()
		if got := e.post(p.ID); got.PostDate != date || got.Summary != summary {
			t.Errorf("the post has %q, %q; want %q, %q", got.PostDate, got.Summary, date, summary)
		}
	}

	wantPage(t, e.do(http.MethodGet, hostA, "/admin/posts/new", nil, c), 200,
		`<input type="date" id="date" name="date" value="" min="1000-01-01" max="9999-12-31"`,
		`<input type="text" id="summary" name="summary" value="" pattern="[\s\S]{0,200}"`)
	form := labelled(postForm("Old", "old", "publish"), "2019-02-30", `Fish & "chips"`)
	send("/admin/posts", form, 200, "2019-02-30", "year from 1000", `value="Fish &amp; &#34;chips&#34;"`, `action="/admin/posts"`)
	send("/admin/posts", labelled(form, "2019-05-02", "Fish\r\n& \"chips\""), 303)
	p, err := ps.GetBySlug("old")
	if err != nil || p == nil {
		t.Fatal(p, err)
	}
	is(p, "2019-05-02", `Fish & "chips"`)
	at := postPathAdmin(p, "")
	wantPage(t, e.do(http.MethodGet, hostA, at+"/edit", nil, c), 200, `name="date" value="2019-05-02"`, `value="Fish &amp; &#34;chips&#34;"`)

	// The list says which posts have a date of their own.
	e.publish("plain", "Plain", "words")
	list := e.do(http.MethodGet, hostA, "/admin/posts", nil, c).Body.String()
	if strings.Count(list, "dated ") != 1 || !strings.Contains(list, "dated 2019-05-02") {
		t.Errorf("the posts list: %s", list)
	}

	// An editor from before these fields doesn't send them.
	send(at, postForm("Newer", "old", "save"), 303)
	is(p, "2019-05-02", `Fish & "chips"`)

	// Someone else sets a date. Neither a refused save nor the one after it
	// may undo that without saying so.
	base := e.do(http.MethodGet, hostA, at+"/edit", nil, c)
	mine := labelled(postForm("Mine", "old", "save"), "2019-05-02", strings.Repeat("x", models.MaxSummary+1))
	mine.Set("base", editorBase(t, base))
	theirs := e.post(p.ID)
	theirs.PostDate = "2018-01-01"
	if err := ps.UpdateContent(theirs); err != nil {
		t.Fatal(err)
	}
	refused := e.do(http.MethodPost, hostA, at, mine, c)
	wantPage(t, refused, 200, "at most 200 characters, and this one has 201")
	mine.Set("base", editorBase(t, refused))
	mine.Set("summary", "")
	send(at, mine, 409, "Someone else changed this post", `name="date" value="2019-05-02"`)
	is(p, "2018-01-01", `Fish & "chips"`)

	// Emptied, they're gone.
	send(at, labelled(postForm("Mine", "old", "save"), "", " "), 303)
	is(p, "", "")
}

func TestDateAndSummaryWaitForReview(t *testing.T) {
	e := newEnv(t)
	me := e.member("me@x.io", models.RoleContributor, false)
	c, admin := e.sessionFor(me), e.siteAdminCookie()
	p := e.authored(me, "live", true)
	at := postPathAdmin(p, "")
	made := e.post(p.ID).Date().Format("2006-01-02")
	save := func(form url.Values) {
		t.Helper()
		form.Set("base", editorBase(t, e.do(http.MethodGet, hostA, at+"/edit", nil, c)))
		if rec := e.do(http.MethodPost, hostA, at, form, c); rec.Code != 303 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	review := func() string {
		t.Helper()
		rec := e.do(http.MethodGet, hostA, at+"/pending", nil, admin)
		wantPage(t, rec, 200)
		return strings.Join(strings.Fields(text(rec)), " ")
	}

	// Nothing about either if the post and the changes have none.
	save(labelled(postForm("New title", "live", "save"), "", ""))
	if page := review(); strings.Contains(page, "date:") || strings.Contains(page, "summary:") {
		t.Errorf("the review page of other changes: %s", page)
	}

	save(labelled(postForm("New title", "live", "save"), "2019-05-02", "A <b> line."))
	page := review()
	for _, want := range []string{
		"date: " + made + " (the day it was made)</p>",
		`date: 2019-05-02 <span class="badge warn">changed</span></p>`,
		"summary: none</p>",
		`summary: A <b> line. <span class="badge warn">changed</span></p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the review page: %s", want, page)
		}
	}
	if got := e.post(p.ID); got.PostDate != "" || got.Summary != "" {
		t.Errorf("the post changed before the review: %+v", got)
	}
	wantPage(t, e.do(http.MethodGet, hostA, at+"/edit", nil, c), 200, `name="date" value="2019-05-02"`, `value="A &lt;b&gt; line."`)

	// Saved again from an editor without the fields, both still wait.
	save(postForm("Newer title", "live", "save"))
	rev, err := e.posts.ForSite(e.siteA.ID).GetPending(p.ID)
	if err != nil || rev.PostDate != "2019-05-02" || rev.Summary != "A <b> line." {
		t.Fatalf("%+v, %v", rev, err)
	}
	if rec := e.do(http.MethodPost, hostA, at+"/pending/publish", revisionForm(rev, ""), admin); rec.Code != 303 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if got := e.post(p.ID); got.PostDate != "2019-05-02" || got.Summary != "A <b> line." || got.Title != "Newer title" {
		t.Errorf("published: %+v", got)
	}

	// The other way round, and only one of the two.
	save(labelled(postForm("Newer title", "live", "save"), "", "A <b> line."))
	page = review()
	if !strings.Contains(page, `date: `+made+` (the day it was made) <span class="badge warn">changed</span>`) || strings.Count(page, ">changed<") != 1 {
		t.Errorf("the review page when a date is cleared: %s", page)
	}
}

func TestShippedThemesShowDateAndSummary(t *testing.T) {
	e := newEnv(t)
	e.siteA.Description = "All about <us>"
	ps := e.posts.ForSite(e.siteA.ID)
	add := func(p models.Post) *models.Post {
		t.Helper()
		p.Title, p.Published, p.Tags = p.Slug, true, []string{"t"}
		if err := ps.Create(&p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	const summary = `Fish & "chips" <b>`
	const shown, meta = `<p class="summary">Fish &amp; &#34;chips&#34; &lt;b&gt;</p>`, `<meta name="description" content="Fish &amp; &#34;chips&#34; &lt;b&gt;">`
	add(models.Post{Slug: "older", PostDate: "2019-05-02", Summary: summary})
	add(models.Post{Slug: "trip", Kind: models.KindMosaic, PostDate: "2020-06-03", Summary: summary})
	plain := add(models.Post{Slug: "plain"})
	welcome := add(models.Post{Slug: "welcome", PostDate: "2018-01-01", Summary: summary})
	made := e.post(plain.ID).Date()

	for _, th := range []struct{ name, list, page, site string }{
		{"default", "2006-01-02", "2006-01-02", `<meta name="description" content="All about &lt;us&gt;">`},
		{"blog", "2 Jan 2006", "2 January 2006", `<meta name="description" content="All about &lt;us&gt;">`},
		{"nerdtx", "2006-01-02", "2006-01-02", ""},
	} {
		e.useShippedTheme(th.name)
		get := func(path string, summaries int, desc string, parts ...string) string {
			t.Helper()
			rec := e.do(http.MethodGet, hostA, path, nil, nil)
			wantPage(t, rec, 200, parts...)
			body := rec.Body.String()
			if n := strings.Count(body, shown); n != summaries || strings.Count(body, "summary") != n {
				t.Errorf("%s %s: %d summaries, want %d: %s", th.name, path, n, summaries, body)
			}
			if n := strings.Count(body, `name="description"`); !strings.Contains(body, desc) || desc == "" && n != 0 || n > 1 {
				t.Errorf("%s %s: no description %q, or too many: %s", th.name, path, desc, body)
			}
			return body
		}
		day := func(p models.Post, format string) string { return ">" + p.Date().Format(format) + "<" }
		older, trip := models.Post{PostDate: "2019-05-02"}, models.Post{PostDate: "2020-06-03"}
		e.setLanding(0, 0)
		for _, list := range []string{"/blog", "/blog?tag=t"} {
			body := get(list, 3, th.site, day(older, th.list), day(trip, th.list), ">"+made.Format(th.list)+"<")
			last := 0
			for _, slug := range []string{"plain", "trip", "older", "welcome"} {
				i := strings.Index(body, `/blog/`+slug+`">`)
				if i < last {
					t.Errorf("%s %s: %s is out of order", th.name, list, slug)
				}
				last = i
			}
		}
		get("/blog/older", 1, meta, day(older, th.page))
		get("/blog/trip", 1, meta, day(trip, th.page))
		get("/blog/plain", 0, th.site, ">"+made.Format(th.page)+"<")
		get("/", 0, th.site)
		e.setLanding(0, welcome.ID)
		get("/blog", 3, meta, day(older, th.list))
		get("/blog/_all", 2, th.site)
	}

	// ntx generate writes the same pages.
	out := t.TempDir()
	if err := e.h.Generate(out); err != nil {
		t.Fatal(err)
	}
	for file, path := range map[string]string{"blog": "/blog", "blog/_all": "/blog/_all", "blog/older": "/blog/older", "blog/trip": "/blog/trip"} {
		b, err := os.ReadFile(filepath.Join(out, "a", file, "index.html"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != e.do(http.MethodGet, hostA, path, nil, nil).Body.String() || !strings.Contains(string(b), shown) {
			t.Errorf("%s isn't the page that's served", file)
		}
	}
}

// A section page's variables can replace the site's description, and need
// not be text.
func TestSectionPageDescription(t *testing.T) {
	e := newEnv(t)
	e.siteA.Description = "Site"
	for _, theme := range []string{"default", "blog", "nerdtx"} {
		e.useShippedTheme(theme)
		page := filepath.Join(e.themes, theme, "templates", "sections", "projects", "one", "index.html")
		if err := errors.Join(os.MkdirAll(filepath.Dir(page), 0755), os.WriteFile(page, []byte(`{{template "base.html" .}}`), 0644)); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			vars map[string]any
			want string
		}{
			{nil, "Site"},
			{map[string]any{"SiteDescription": "Mine"}, "Mine"},
			{map[string]any{"SiteDescription": 5}, "5"},
			{map[string]any{"SiteDescription": []any{"a"}}, "[a]"},
			{map[string]any{"PageDescription": 5}, "5"},
		} {
			if err := e.sites.SetSections(e.siteA.ID, []models.Section{{Slug: "projects", Pages: []models.SectionPage{{Slug: "one", Vars: tc.vars}}}}); err != nil {
				t.Fatal(err)
			}
			e.reload()
			rec := e.do(http.MethodGet, hostA, "/projects/one", nil, nil)
			wantPage(t, rec, 200)
			want := []string{`<meta name="description" content="` + tc.want + `">`}
			if theme == "nerdtx" && tc.vars["PageDescription"] == nil {
				want = nil // it only has descriptions of single pages
			}
			if got := regexp.MustCompile(`<meta name="description"[^>]*>`).FindAllString(rec.Body.String(), -1); !slices.Equal(got, want) {
				t.Errorf("%s with %v: %q, want %q", theme, tc.vars, got, want)
			}
		}
	}
}

// A theme of one's own gets the same fields, also in a namespace's own
// templates, and a section page's variables stay what they were.
func TestDateAndSummaryInAnyTemplate(t *testing.T) {
	e := newEnv(t)
	e.siteA.Description = "Site"
	e.setPath("")
	const fields = `{{define "content"}}{{with .Post}}[{{.Date.Format "Jan 2006"}} {{.Summary}} {{.CreatedAt.Year}}]{{end}}{{range .Posts}}({{.Date.Year}} {{.Summary}}){{end}} {{.PageDescription}}{{end}}`
	for _, f := range []string{"namespaces/notes/index.html", "namespaces/notes/post.html", "namespaces/notes/landing.html", "blog/mosaic.html"} {
		e.writeTemplate(f, `{{template "base.html" .}}`+fields)
	}
	e.writeTemplate("sections/projects/one/index.html", `{{template "base.html" .}}{{define "content"}}{{.PageDescription}} {{.Description}} {{.Summary}} {{.Date}}{{end}}`)
	ns := e.addNS("Notes", "/notes")
	vars := map[string]any{"Description": "mine", "Summary": "too", "Date": "today"}
	if err := e.sites.SetSections(e.siteA.ID, []models.Section{{Slug: "projects", Pages: []models.SectionPage{{Slug: "one", Vars: vars}}}}); err != nil {
		t.Fatal(err)
	}
	e.reload()
	ps := e.posts.ForSite(e.siteA.ID)
	year := ""
	var ids []int64
	for _, p := range []models.Post{
		{Slug: "one", NamespaceID: ns, PostDate: "2019-05-02", Summary: "First."},
		{Slug: "two", NamespaceID: ns, PostDate: "2020-05-02"},
		{Slug: "trip", Kind: models.KindMosaic, PostDate: "2021-05-02", Summary: "Photos."},
	} {
		p.Title, p.Published = p.Slug, true
		if err := ps.Create(&p); err != nil {
			t.Fatal(err)
		}
		ids, year = append(ids, p.ID), e.post(p.ID).CreatedAt.Format("2006")
	}
	for path, want := range map[string]string{
		"/notes":        "(2020 )(2019 First.) Site",
		"/notes/one":    "[May 2019 First. " + year + "] First.",
		"/notes/two":    "[May 2020  " + year + "] Site",
		"/blog/trip":    "[May 2021 Photos. " + year + "] Photos.",
		"/projects/one": "Site mine too today",
	} {
		wantPage(t, e.do(http.MethodGet, hostA, path, nil, nil), 200, want)
	}
	e.setLanding(ns, ids[0])
	wantPage(t, e.do(http.MethodGet, hostA, "/notes", nil, nil), 200, "[May 2019 First. "+year+"](2020 ) First.")
}
