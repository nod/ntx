package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/validate"
)

// Tests for a site served under a path (https://a.example.com/posts), each
// also run at the root where the behaviour must be what it always was.

// atPaths runs fn with site A at the root and under a path.
func atPaths(t *testing.T, fn func(t *testing.T, e *env, base string)) {
	for _, base := range []string{"", "/posts"} {
		name := base
		if name == "" {
			name = "root"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.setPath(base)
			fn(t, e, base)
		})
	}
}

// blogAt is where a site at base lists its posts.
func blogAt(base string) string {
	if base == "" {
		return "/blog"
	}
	return base
}

// publish adds a published post to site A.
func (e *env) publish(slug, title, body string, tags ...string) *models.Post {
	e.t.Helper()
	p := &models.Post{Slug: slug, Title: title, Body: body, Published: true, Tags: tags}
	if err := e.posts.ForSite(e.siteA.ID).Create(p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// addSection gives site A the section page the test theme has a template
// for: /projects/one.
func (e *env) addSection() {
	e.t.Helper()
	secs := []models.Section{{Slug: "projects", Title: "Projects", Pages: []models.SectionPage{{Slug: "one", Title: "One"}}}}
	if err := e.sites.SetSections(e.siteA.ID, secs); err != nil {
		e.t.Fatal(err)
	}
	if err := e.reg.Reload(); err != nil {
		e.t.Fatal(err)
	}
	e.siteA = e.reg.ByHost(hostA)
}

func TestPathRoutes(t *testing.T) {
	for _, base := range []string{"", "/posts", "/a/b"} {
		t.Run("at "+base, func(t *testing.T) {
			e := newEnv(t)
			e.setPath(base)
			e.addSection()
			e.publish("hello", "Hello Post", "hi", "go")
			e.publish("other", "Other Post", "hi")
			// A post may share a section's slug: /projects is the post,
			// /projects/one the section page.
			e.publish("projects", "Projects Post", "hi")
			if err := e.posts.ForSite(e.siteA.ID).Create(&models.Post{Slug: "draft", Title: "Draft Post", Body: "."}); err != nil {
				t.Fatal(err)
			}
			img, _ := e.uploaded()
			_, token, err := e.invites.Create(e.siteA.ID, "i@x.io", models.RoleContributor, false, 0, time.Now())
			if err != nil {
				t.Fatal(err)
			}

			blog := blogAt(base)
			type want struct {
				path string
				code int
				body string
			}
			tests := []want{
				{blog, 200, "Hello Post"},
				{blog + "?tag=go", 200, "Hello Post"},
				{blog + "/hello", 200, "Hello Post"},
				{blog + "/projects", 200, "Projects Post"},
				{blog + "/draft", 404, ""},
				{blog + "/nope", 404, ""},
				{base + "/static/css/x.css", 200, "body{}"},
				{base + "/static/css/nope.css", 404, ""},
				{base + img, 200, ""},
				{base + "/media/nope.jpg", 404, ""},
				{base + "/projects/one", 200, "project One"},
				{base + "/projects/two", 404, ""},
				{base + "/admin/login", 200, "sign in"},
				{base + "/admin/assets/admin.css", 200, ""},
				{base + "/admin/assets/admin.js", 200, ""},
				{base + "/admin/posts", 303, ""},
				{base + "/admin/settings", 303, ""},
				{base + "/admin/platform/sites", 303, ""},
				{base + "/auth/start", 302, ""},
				{base + "/auth/callback", 400, "expired"},
				{base + "/invite/" + token, 200, "invited"},
				{base + "/invite/nope", 404, "no longer valid"},
			}
			if base == "" {
				tests = append(tests, want{"/", 200, "home of Site A"})
			} else {
				// No redirect between the two: nginx may redirect one to
				// the other, and that would loop.
				tests = append(tests, want{base + "/", 200, "Hello Post"}, want{base + "/admin", 404, ""}, want{base + "/static", 404, ""})
			}
			for _, tc := range tests {
				rec := e.do(http.MethodGet, hostA, tc.path, nil, nil)
				if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.body) {
					t.Errorf("GET %s: %d, want %d with %q in: %s", tc.path, rec.Code, tc.code, tc.body, rec.Body.String())
				}
			}
			if body := e.do(http.MethodGet, hostA, blog+"?tag=go", nil, nil).Body.String(); strings.Contains(body, "Other Post") {
				t.Errorf("the tag filter was lost: %s", body)
			}
		})
	}
}

// Everything on the hostname outside the path belongs to another server. If
// such a request reaches ntx anyway, it's an unknown URL like any other.
func TestOutsidePathIs404(t *testing.T) {
	e := newEnv(t)
	e.publish("hello", "Hello Post", "hi")
	unknown := e.do(http.MethodGet, hostA, "/no/such/page/here", nil, nil)
	img, _ := e.uploaded()
	e.setPath("/posts")
	for _, path := range []string{
		"/", "/blog", "/blog/hello", "/hello", "/about", "/static/css/x.css", img,
		"/admin/login", "/admin/assets/admin.css", "/admin/posts", "/auth/start", "/auth/callback", "/invite/x",
		"/postscript", "/posts2", "/posts2/hello", "/Posts", "/Posts/hello", "//posts/hello", "/po%73ts/hello",
	} {
		rec := e.do(http.MethodGet, hostA, path, nil, nil)
		if rec.Code != http.StatusNotFound || rec.Body.String() != unknown.Body.String() {
			t.Errorf("GET %s: %d %q, want 404 %q", path, rec.Code, rec.Body.String(), unknown.Body.String())
		}
	}
	if rec := e.do(http.MethodPost, hostA, "/admin/login", map[string][]string{"username": {"root"}, "password": {e.rootPass}}, nil); rec.Code != http.StatusNotFound || cookieNamed(rec, "ntx_session") != nil {
		t.Errorf("signing in outside the path: %d", rec.Code)
	}
	// There is no /blog segment under a path.
	for _, path := range []string{"/posts/blog", "/posts/blog/hello"} {
		if rec := e.do(http.MethodGet, hostA, path, nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", path, rec.Code)
		}
	}
}

// The platform host has no site, so no path.
func TestPlatformHostIgnoresSitePaths(t *testing.T) {
	e := newEnv(t)
	e.setPath("/posts")
	if rec := e.do(http.MethodGet, platformHost, "/admin/login", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("/admin/login on the platform host: %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, platformHost, "/posts/admin/login", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("/posts/admin/login on the platform host: %d, want 404", rec.Code)
	}
}

func TestAboutRedirectsToItsPost(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.siteA.AboutSlug = "me"
		e.setPath(base)
		rec := e.do(http.MethodGet, hostA, base+"/about", nil, nil)
		if want := blogAt(base) + "/me"; rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("%s/about: %d → %q, want 302 → %q", base, rec.Code, rec.Header().Get("Location"), want)
		}
	})
}

// With the default about slug, /posts/about is the about post: redirecting
// to /posts/about would loop.
func TestAboutUnderPath(t *testing.T) {
	e := newEnv(t)
	if rec := e.do(http.MethodGet, hostA, "/about", nil, nil); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/blog/about" {
		t.Errorf("/about at the root: %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	e.setPath("/posts")
	if rec := e.do(http.MethodGet, hostA, "/posts/about", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("/posts/about before it's written: %d, want 404", rec.Code)
	}
	e.publish("about", "About Us", "hi")
	if rec := e.do(http.MethodGet, hostA, "/posts/about", nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "About Us") {
		t.Errorf("/posts/about: %d %s", rec.Code, rec.Body.String())
	}
}

// A new route under a path needs its first segment reserved, or a post with
// that slug would be hidden by it.
func TestReservedSlugsCoverRoutes(t *testing.T) {
	e := newEnv(t)
	reserved := validate.ReservedPostSlugs("some-other-post")
	seen := map[string]bool{}
	err := chi.Walk(e.h.routes(true), func(_, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		first, _, _ := strings.Cut(strings.TrimPrefix(route, "/"), "/")
		if first != "" && !strings.HasPrefix(first, "{") {
			seen[first] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for first := range seen {
		if !slices.Contains(reserved, first) {
			t.Errorf("/%s is a route under a path, but a post can have the slug %q", first, first)
		}
	}
	if len(seen) != len(reserved) {
		t.Errorf("routes use %v, reserved are %v", seen, reserved)
	}
}
