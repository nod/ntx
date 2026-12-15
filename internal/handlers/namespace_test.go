package handlers

import (
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/models"
)

// Tests for sites whose posts are in several namespaces.

// addNS adds a namespace to site A.
func (e *env) addNS(name, route string) int64 {
	e.t.Helper()
	n := &models.Namespace{Name: name, Route: route}
	if err := e.sites.CreateNamespace(e.siteA.ID, n); err != nil {
		e.t.Fatal(err)
	}
	e.reload()
	return n.ID
}

func (e *env) reload() {
	e.t.Helper()
	if err := e.reg.Reload(); err != nil {
		e.t.Fatal(err)
	}
	e.siteA = e.reg.ByHost(hostA)
}

// publishIn adds a published post to one of site A's namespaces.
func (e *env) publishIn(ns int64, slug string, tags ...string) *models.Post {
	e.t.Helper()
	p := &models.Post{Slug: slug, Title: "T-" + slug, Body: "body of " + slug, Published: true, NamespaceID: ns, Tags: tags}
	if err := e.posts.ForSite(e.siteA.ID).Create(p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// setLanding makes the post with this ID ns's landing page; 0 is none.
func (e *env) setLanding(ns, id int64) {
	e.t.Helper()
	if err := e.sites.UpdateNamespace(e.siteA.ID, *e.siteA.Namespace(ns), id); err != nil {
		e.t.Fatal(err)
	}
	e.reload()
}

func (e *env) writeTemplate(rel, content string) {
	e.t.Helper()
	e.editTheme("templates/"+rel, content, 1)
}

// nsTheme makes the test theme print what it is given.
func (e *env) nsTheme() {
	const where = `[{{with .Namespace}}{{.Name}} {{.Path}} {{.First}}{{end}}]`
	const list = `{{range .Posts}}{{.Slug}} {{end}}tags:{{range .AllTags}}{{.}} {{end}}active:{{.ActiveTag}} all:{{.ListPath}}`
	page := func(s string) string { return `{{template "base.html" .}}{{define "content"}}` + s + `{{end}}` }
	e.writeTemplate("blog/index.html", page(`list`+where+list))
	e.writeTemplate("blog/post.html", page(`post`+where+`{{.Post.Slug}} {{.Rendered}}`))
	e.writeTemplate("home.html", page(`home`+where+`{{range .Namespaces}}{{.Name}} {{.Path}} {{.First}};{{end}}`))
}

type request struct {
	path string
	code int
	want string // in the page, or the whole Location of a redirect
}

func (e *env) check(tests []request) {
	e.t.Helper()
	for _, tc := range tests {
		rec := e.do(http.MethodGet, hostA, tc.path, nil, nil)
		got := rec.Body.String()
		ok := strings.Contains(got, tc.want)
		if tc.code == http.StatusFound {
			got = rec.Header().Get("Location")
			ok = got == tc.want
		}
		if rec.Code != tc.code || !ok {
			e.t.Errorf("GET %s: %d %q, want %d %q", tc.path, rec.Code, got, tc.code, tc.want)
		}
	}
}

func TestNamespacePages(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		e.addSection() // /projects/one, under the path
		blog := blogAt(base)
		work := e.addNS("Work", "/work/all")
		e.addNS("Talks", blog+"/talks")
		e.publishIn(0, "essay", "words", "both")
		e.publishIn(work, "ntx", "code", "both")
		e.publishIn(work, "kit", "code")
		making := e.publishIn(work, "making", "only-landing")
		if err := e.posts.ForSite(e.siteA.ID).Create(&models.Post{Slug: "draft", Title: "D", Body: ".", NamespaceID: work}); err != nil {
			t.Fatal(err)
		}
		first := "[ " + blog + " true]"
		const there = "[Work /work/all false]"
		e.check([]request{
			{blog, 200, "list" + first + "essay tags:both words active: all:" + blog},
			{blog + "?tag=both", 200, "list" + first + "essay tags:both words active:both all:" + blog},
			{blog + "?tag=code", 200, "list" + first + "tags:both words active:code"},
			{blog + "/essay", 200, "post" + first + "essay <p>body of essay"},
			{blog + "/ntx", 302, "/work/all/ntx"},
			{blog + "/draft", 404, "Not Found"},
			{blog + "/nope", 404, "Not Found"},
			{blog + "/_all", 302, blog},
			{"/work/all", 200, "list" + there + "making kit ntx tags:both code only-landing active: all:/work/all"},
			{"/work/all/", 200, "list" + there},
			{"/work/all?tag=both", 200, "list" + there + "ntx tags:both code only-landing active:both"},
			{"/work/all/ntx", 200, "post" + there + "ntx"},
			{"/work/all/essay", 302, blog + "/essay"},
			{"/work/all/draft", 404, "Not Found"},
			{"/work/all/nope", 404, "Not Found"},
			{"/work/all/ntx/more", 404, ""},
			{"/work/all/_all", 302, "/work/all"},
			{"/work/allx", 404, ""},
			{"/work", 404, ""},
			// Inside the first namespace's route, and still its own.
			{blog + "/talks", 200, "list[Talks " + blog + "/talks false]tags:"},
			{blog + "/talks/ntx", 302, "/work/all/ntx"},
			// The rest of the site is where it was.
			{base + "/projects/one", 200, "project One"},
			{base + "/static/css/x.css", 200, "body{}"},
			{base + "/admin/login", 200, "sign in"},
		})

		e.setLanding(work, making.ID)
		e.check([]request{
			{"/work/all", 200, "post" + there + "making"},
			{"/work/all/", 200, "post" + there + "making"},
			{"/work/all?tag=", 200, "post" + there + "making"},
			{"/work/all?tag=both", 200, "list" + there + "ntx tags:both code active:both all:/work/all/_all"},
			{"/work/all/_all", 200, "list" + there + "kit ntx tags:both code active: all:/work/all/_all"},
			{"/work/all/making", 302, "/work/all"},
			{blog + "/making", 302, "/work/all"},
			{"/work/all/ntx", 200, "post" + there + "ntx"},
			{blog, 200, "list" + first + "essay"},
		})

		// Unpublished, it ends; published again, it's an ordinary post.
		ps := e.posts.ForSite(e.siteA.ID)
		for _, published := range []bool{false, true} {
			making.Published = published
			if err := ps.Update(making); err != nil {
				t.Fatal(err)
			}
		}
		e.check([]request{
			{"/work/all", 200, "list" + there + "making kit ntx"},
			{"/work/all/making", 200, "post" + there + "making"},
		})
	})
}

// The first namespace can have a landing page too, on a site that has no
// other.
func TestLandingPageOfTheOnlyNamespace(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		blog := blogAt(base)
		e.publishIn(0, "essay", "words")
		welcome := e.publishIn(0, "welcome")
		e.check([]request{{blog + "/_all", 404, "Not Found"}})
		e.setLanding(0, welcome.ID)
		first := "[ " + blog + " true]"
		e.check([]request{
			{blog, 200, "post" + first + "welcome"},
			{blog + "/_all", 200, "list" + first + "essay tags:words active: all:" + blog + "/_all"},
			{blog + "?tag=words", 200, "list" + first + "essay"},
			{blog + "/welcome", 302, blog},
		})
		e.setLanding(0, 0)
		e.check([]request{{blog, 200, "list" + first + "welcome essay"}, {blog + "/_all", 404, "Not Found"}})
	})
}

// A site's path can be inside a namespace's route, and the other way round:
// the longer one decides.
func TestNamespaceAroundThePath(t *testing.T) {
	e := newEnv(t)
	e.nsTheme()
	e.setPath("/a/b")
	outer, inner := e.addNS("Outer", "/a"), e.addNS("Inner", "/a/b/c")
	e.publishIn(0, "mine")
	e.publishIn(outer, "admin")
	e.publishIn(inner, "static")
	e.check([]request{
		{"/a", 200, "list[Outer /a false]admin"},
		{"/a/admin", 200, "post[Outer /a false]admin"},
		{"/a/b", 200, "list[ /a/b true]mine"},
		{"/a/b/mine", 200, "post[ /a/b true]mine"},
		{"/a/b/admin/login", 200, "sign in"},
		{"/a/b/c", 200, "list[Inner /a/b/c false]static"},
		{"/a/b/c/static", 200, "post[Inner /a/b/c false]static"},
		{"/", 404, ""},
		{"/blog", 404, ""},
	})
}

// ntx shares the hostname, as for a site's own path.
func TestReferrerOnNamespacePages(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.publishIn(e.addNS("Work", "/work"), "ntx")
		want := ""
		if base != "" {
			want = "strict-origin"
		}
		for _, p := range []string{"/work", "/work/ntx"} {
			if got := e.do(http.MethodGet, hostA, p, nil, nil).Header().Get("Referrer-Policy"); got != want {
				t.Errorf("%s: Referrer-Policy %q, want %q", p, got, want)
			}
		}
	})
}

func TestAboutInAnotherNamespace(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.publishIn(e.addNS("Work", "/work"), "about")
		follow := base + "/about"
		for range 3 {
			rec := e.do(http.MethodGet, hostA, follow, nil, nil)
			if rec.Code == http.StatusOK {
				break
			}
			follow = rec.Header().Get("Location")
		}
		if follow != "/work/about" {
			t.Errorf("%s/about ends at %q, want /work/about", base, follow)
		}
	})
}

func TestThemeNamespaces(t *testing.T) {
	e := newEnv(t)
	e.nsTheme()
	e.check([]request{{"/", 200, "home[] /blog true;<"}})
	e.addNS("Work", "/work")
	if err := e.sites.UpdateNamespace(e.siteA.ID, models.Namespace{Name: "Essays"}, 0); err != nil {
		t.Fatal(err)
	}
	e.reload()
	e.check([]request{{"/", 200, "home[]Essays /blog true;Work /work false;<"}})
}

// A theme can give a namespace its own list, post and landing templates, and
// every namespace a landing template.
func TestNamespaceTemplates(t *testing.T) {
	e := newEnv(t)
	e.nsTheme()
	work, talks := e.addNS("Work", "/work/all"), e.addNS("Talks", "/talks")
	e.publishIn(work, "ntx")
	e.publishIn(talks, "talk")
	for _, ns := range []int64{0, work, talks} {
		e.setLanding(ns, e.publishIn(ns, "landing-"+itoa(ns)).ID)
	}
	page := func(s string) string { return `{{template "base.html" .}}{{define "content"}}` + s + `{{end}}` }
	e.check([]request{{"/blog", 200, "post[ /blog"}, {"/work/all", 200, "post[Work"}, {"/talks", 200, "post[Talks"}})

	e.writeTemplate("namespaces/work/all/index.html", page(`own list {{range .Posts}}{{.Slug}}{{end}}`))
	e.writeTemplate("namespaces/work/all/post.html", page(`own post {{.Post.Slug}}`))
	e.check([]request{
		{"/work/all/_all", 200, "own list ntx"}, {"/work/all/ntx", 200, "own post ntx"}, {"/work/all", 200, "own post landing"},
		{"/talks/_all", 200, "list[Talks"}, {"/talks/talk", 200, "post[Talks"}, {"/blog/_all", 200, "list[ /blog"},
	})

	e.writeTemplate("blog/landing.html", page(`landing {{.Post.Slug}} {{.Rendered}} posts:{{range .Posts}}{{.Slug}} {{end}}all:{{.ListPath}}`))
	e.check([]request{
		{"/work/all", 200, "landing landing-" + itoa(work)},
		{"/talks", 200, "landing landing-" + itoa(talks) + " <p>body of landing-" + itoa(talks) + "</p>\n posts:talk all:/talks/_all"},
		{"/talks/talk", 200, "post[Talks"},
	})

	e.writeTemplate("namespaces/work/all/landing.html", page(`own landing {{.Post.Slug}}`))
	e.writeTemplate("namespaces/blog/landing.html", page(`the blog landing`))
	e.check([]request{
		{"/work/all", 200, "own landing landing"}, {"/talks", 200, "landing landing"}, {"/blog", 200, "the blog landing"},
	})
}

// Every link on every public page of a shipped theme works, with posts in
// several namespaces.
func TestShippedThemesWithNamespaces(t *testing.T) {
	for _, theme := range []string{"default", "blog", "nerdtx"} {
		t.Run(theme, func(t *testing.T) {
			atPaths(t, func(t *testing.T, e *env, base string) {
				e.useShippedTheme(theme)
				work, talks := e.addNS("Work", "/projects"), e.addNS("Talks", "/talks")
				e.publishIn(0, "about")
				e.publishIn(0, "essay", "words")
				e.publishIn(work, "ntx", "code")
				e.setLanding(work, e.publishIn(work, "making", "only-landing").ID)
				e.publishIn(talks, "talk", "stage")

				start := base
				if base == "" {
					start = "/"
				}
				pages := map[string]string{start: e.do(http.MethodGet, hostA, start, nil, nil).Body.String()}
				for queue := []string{start}; len(queue) > 0; queue = queue[1:] {
					for _, m := range rootRelative.FindAllStringSubmatch(pages[queue[0]], -1) {
						link := html.UnescapeString(m[1] + m[2])
						if _, ok := pages[link]; ok {
							continue
						}
						rec := e.do(http.MethodGet, hostA, link, nil, nil)
						if rec.Code != http.StatusOK && link != base+"/about" {
							t.Errorf("%s links to %s: %d", queue[0], link, rec.Code)
						}
						pages[link] = rec.Body.String()
						queue = append(queue, link)
					}
				}
				for link, want := range map[string][]string{
					"/projects":          {"body of making", "/projects/ntx", "/projects?tag=code", "/projects/_all"},
					"/projects/_all":     {"<h1>Work</h1>", "/projects/ntx", "/projects?tag=code"},
					"/projects?tag=code": {"T-ntx", "/projects/_all"},
					"/projects/ntx":      {"body of ntx", `href="/projects">`, "/projects?tag=code"},
					"/talks":             {"<h1>Talks</h1>", "/talks/talk", "/talks?tag=stage"},
					"/talks/talk":        {"body of talk", `href="/talks">`},
					blogAt(base):         {"T-essay", blogAt(base) + "?tag=words"},
				} {
					page, ok := pages[link]
					if !ok {
						t.Errorf("nothing links to %s", link)
					}
					for _, s := range want {
						if !strings.Contains(page, s) {
							t.Errorf("no %q on %s: %s", s, link, page)
						}
					}
					// The menu is the same everywhere.
					for _, item := range []string{`<li><a href="/projects">Work</a></li>`, `<li><a href="/talks">Talks</a></li>`} {
						if !strings.Contains(page, item) {
							t.Errorf("no %s on %s", item, link)
						}
					}
				}
				if page := pages["/talks"]; strings.Contains(page, "T-ntx") || strings.Contains(page, "essays, notes") {
					t.Errorf("/talks shows what belongs elsewhere: %s", page)
				}
			})
		})
	}
}

func TestGenerateNamespaces(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		work, talks := e.addNS("Work", "/work/all"), e.addNS("Talks", "/talks")
		e.publishIn(0, "essay", "words")
		e.publishIn(work, "ntx", "code")
		e.setLanding(work, e.publishIn(work, "making").ID)
		e.publishIn(talks, "talk")
		if err := e.posts.ForSite(e.siteA.ID).Create(&models.Post{Slug: "draft", Title: "D", Body: ".", NamespaceID: talks}); err != nil {
			t.Fatal(err)
		}
		out := t.TempDir()
		if err := e.h.Generate(out); err != nil {
			t.Fatal(err)
		}
		// Each file is the page ntx serves there.
		want := map[string]bool{}
		urls := []string{blogAt(base), blogAt(base) + "/essay", "/work/all", "/work/all/_all", "/work/all/ntx", "/talks", "/talks/talk"}
		if base == "" {
			urls = append(urls, "/")
		}
		for _, url := range urls {
			file := strings.TrimPrefix(url+"/index.html", "/")
			if url == "/" {
				file = "index.html"
			}
			want[file] = true
			got, err := os.ReadFile(filepath.Join(out, "a", filepath.FromSlash(file)))
			if err != nil {
				t.Error(err)
				continue
			}
			if rec := e.do(http.MethodGet, hostA, url, nil, nil); rec.Code != 200 || rec.Body.String() != string(got) {
				t.Errorf("%s = %q, but %s serves %d %q", file, got, url, rec.Code, rec.Body.String())
			}
		}
		err := filepath.WalkDir(filepath.Join(out, "a"), func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Name() == "index.html" {
				if rel, _ := filepath.Rel(filepath.Join(out, "a"), p); !want[filepath.ToSlash(rel)] {
					t.Errorf("unexpected %s", rel)
				}
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	})
}

// The shipped home pages use the first namespace's name, once it has one.
func TestShippedHomeNamesTheFirst(t *testing.T) {
	for _, theme := range []string{"default", "blog", "nerdtx"} {
		e := newEnv(t)
		e.useShippedTheme(theme)
		if err := e.sites.UpdateNamespace(e.siteA.ID, models.Namespace{Name: "Essays"}, 0); err != nil {
			t.Fatal(err)
		}
		e.reload()
		page := e.do(http.MethodGet, hostA, "/", nil, nil).Body.String()
		for _, old := range []string{">blog<", ">writing<", "read the writing", "writing lives"} {
			if strings.Contains(page, old) {
				t.Errorf("%s: the home page still says %q", theme, old)
			}
		}
		if strings.Count(page, "Essays") < 2 {
			t.Errorf("%s: want the name in the menu and on the page: %s", theme, page)
		}
	}
}
