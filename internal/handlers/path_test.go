package handlers

import (
	"bytes"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/sitectx"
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
		if first != "" && !strings.HasPrefix(first, "{") && first != models.AllSlug {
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

// pageURL finds every URL an admin page sends the browser to.
var pageURL = regexp.MustCompile(`(?:\s(?:href|src|action|formaction|data-upload)="|content="0;url=)([^"]*)"`)

// crawl fetches start and every page it leads to on host, and returns each
// URL seen. A URL that leaves base's admin and sign-in pages, or that no
// route answers, fails the test.
func (e *env) crawl(host, base string, c *http.Cookie, start ...string) map[string]bool {
	e.t.Helper()
	isForm := func(path string) bool { // a form's action: only POST has a route
		return e.h.routes(base != "").Match(chi.NewRouteContext(), http.MethodPost, strings.TrimPrefix(path, base))
	}
	seen := map[string]bool{}
	for queue := start; len(queue) > 0; queue = queue[1:] {
		page := queue[0]
		rec := e.do(http.MethodGet, host, page, nil, c)
		if rec.Code >= 300 && rec.Code != http.StatusBadRequest {
			redirect := rec.Code < 400
			if !redirect && !isForm(page) {
				e.t.Errorf("%s: %d", page, rec.Code)
			}
			continue
		}
		for _, m := range pageURL.FindAllStringSubmatch(rec.Body.String(), -1) {
			u := html.UnescapeString(m[1])
			if seen[u] {
				continue
			}
			seen[u] = true
			if !strings.HasPrefix(u, base+"/admin/") && !strings.HasPrefix(u, base+"/auth/") {
				e.t.Errorf("%s links to %q, outside %s/admin/ and %s/auth/", page, u, base, base)
				continue
			}
			queue = append(queue, u)
		}
	}
	return seen
}

func TestAdminLinksStayUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		// Something on every page: a person with a login and a membership,
		// an invite, and a post with pending changes.
		e.ssoMember("writer@x.io")
		u := e.member("w2@x.io", models.RoleContributor, false)
		post := e.authored(u, "live", true)
		e.pending(e.siteA.ID, u, post, "Pending")
		work := itoa(e.addNS("Work", "/work"))
		inv, token, err := e.invites.Create(e.siteA.ID, "i@x.io", models.RoleContributor, false, 0, time.Now())
		if err != nil {
			t.Fatal(err)
		}

		anon := e.crawl(hostA, base, nil, base+"/admin/login", base+"/invite/"+token, base+"/auth/callback")
		for _, want := range []string{"/admin/assets/admin.css", "/admin/assets/admin.js", "/admin/login", "/auth/start"} {
			if !anon[base+want] {
				t.Errorf("signed out: no link to %s%s in %v", base, want, anon)
			}
		}
		root := e.crawl(hostA, base, e.login(hostA), base+"/admin/posts")
		id := "/admin/posts/" + itoa(post.ID)
		for _, want := range []string{
			"/admin/logout", "/admin/posts", "/admin/posts/new", id, id + "/edit", id + "/pending", id + "/pending/publish", id + "/pending/discard",
			"/admin/media", "/admin/members", "/admin/members/invite",
			"/admin/invites/" + itoa(inv.ID) + "/regenerate", "/admin/invites/" + itoa(inv.ID) + "/cancel", "/admin/settings",
			"/admin/namespaces", "/admin/namespaces/new", "/admin/namespaces/0", "/admin/namespaces/" + work, "/admin/namespaces/" + work + "/delete",
			"/admin/platform/sites", "/admin/platform/sites/new", "/admin/platform/sites/a", "/admin/platform/sites/a/delete",
			"/admin/platform/users", "/admin/platform/users/" + itoa(u.ID), "/admin/platform/users/" + itoa(u.ID) + "/memberships",
			"/admin/platform/users/" + itoa(u.ID) + "/memberships/a/remove", "/admin/platform/users/" + itoa(u.ID) + "/revoke", "/admin/platform/users/" + itoa(u.ID) + "/delete",
		} {
			if !root[base+want] {
				t.Errorf("signed in: no link to %s%s", base, want)
			}
		}
		// The platform host's pages are never under a site's path.
		e.crawl(platformHost, "", e.login(platformHost), "/admin/platform/sites", "/admin/login")
	})
}

// ssoMember adds a site admin to site A and signs them in, so they have a
// linked login.
func (e *env) ssoMember(email string) *http.Cookie {
	e.t.Helper()
	e.member(email, models.RoleAdmin, false)
	rec, c := e.ssoLogin(hostA, verified("sub-"+email, email), "")
	if rec.Code != http.StatusOK || c == nil {
		e.t.Fatalf("sign-in: %d %s", rec.Code, rec.Body.String())
	}
	return c
}

func TestAdminRedirectsUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		u := e.member("w@x.io", models.RoleContributor, false)
		post := e.authored(u, "live", true)
		postPath := "/admin/posts/" + itoa(post.ID)
		discard := url.Values{"revision": {e.pending(e.siteA.ID, u, post, "P1").UpdatedAt.Format(time.RFC3339Nano)}}
		inv, _, err := e.invites.Create(e.siteA.ID, "i@x.io", models.RoleContributor, false, 0, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		root := e.login(hostA)
		userPath := "/admin/platform/users/" + itoa(u.ID)
		for _, tc := range []struct {
			name, method, path string
			form               url.Values
			c                  *http.Cookie
			to                 string
		}{
			{"member page, signed out", "GET", "/admin/posts", nil, nil, "/admin/login"},
			{"site admin page, signed out", "GET", "/admin/members", nil, nil, "/admin/login"},
			{"platform page, signed out", "GET", "/admin/platform/users", nil, nil, "/admin/login"},
			{"sign in", "POST", "/admin/login", url.Values{"username": {"root"}, "password": {e.rootPass}}, nil, "/admin/posts"},
			{"sign-in page, signed in", "GET", "/admin/login", nil, root, "/admin/posts"},
			{"new post", "POST", "/admin/posts", postForm("N", "new-post", "save"), root, "/admin/posts"},
			{"save post", "POST", postPath, postForm("N", "live", "save"), root, "/admin/posts"},
			{"discard changes", "POST", postPath + "/pending/discard", discard, root, "/admin/posts"},
			{"delete post", "POST", postPath, postForm("N", "live", "delete"), root, "/admin/posts"},
			{"add member", "POST", "/admin/members", url.Values{"email": {"m@x.io"}, "role": {"contributor"}}, root, "/admin/members"},
			{"change member", "POST", "/admin/members/" + itoa(u.ID), url.Values{"role": {"admin"}}, root, "/admin/members"},
			{"cancel invite", "POST", "/admin/invites/" + itoa(inv.ID) + "/cancel", url.Values{}, root, "/admin/members"},
			{"save settings", "POST", "/admin/settings", url.Values{"name": {"A"}}, root, "/admin/settings"},
			{"create site", "POST", "/admin/platform/sites", url.Values{"key": {"n"}, "hostname": {"n.example.com"}, "theme": {"t1"}}, root, "/admin/platform/sites"},
			{"delete site", "POST", "/admin/platform/sites/n/delete", url.Values{"confirm": {"n"}}, root, "/admin/platform/sites"},
			{"sign person out", "POST", userPath + "/revoke", url.Values{}, root, userPath},
			{"delete person", "POST", userPath + "/delete", url.Values{}, root, "/admin/platform/users"},
			{"sign out", "POST", "/admin/logout", url.Values{}, root, "/admin/login"},
		} {
			rec := e.do(tc.method, hostA, base+tc.path, tc.form, tc.c)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != base+tc.to {
				t.Errorf("%s: %d → %q, want 303 → %q", tc.name, rec.Code, rec.Header().Get("Location"), base+tc.to)
			}
		}
	})
}

func TestSignInUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		_, token, err := e.invites.Create(e.siteA.ID, "i@x.io", models.RoleAdmin, false, 0, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		flow, back := e.startSSO(hostA, verified("s1", "i@x.io"), token)
		if flow.Path != base+"/auth" {
			t.Errorf("ntx_oauth Path = %q, want %q", flow.Path, base+"/auth")
		}
		if got := "https://" + back.Host + back.Path; got != "https://a.example.com"+base+"/auth/callback" {
			t.Errorf("callback URL = %q", got)
		}
		rec := e.doWith(http.MethodGet, hostA, back.RequestURI(), nil, flow)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `content="0;url=`+base+`/admin/posts"`) || !strings.Contains(rec.Body.String(), `href="`+base+`/admin/posts"`) {
			t.Fatalf("callback: %d %s", rec.Code, rec.Body.String())
		}
		if c := cookieNamed(rec, "ntx_oauth"); c == nil || c.MaxAge >= 0 || c.Path != base+"/auth" {
			t.Errorf("ntx_oauth not cleared at its path: %+v", c)
		}
		sess := cookieNamed(rec, "ntx_session")
		want := base
		if want == "" {
			want = "/"
		}
		if sess == nil || sess.Path != want {
			t.Fatalf("ntx_session = %+v, want Path %q", sess, want)
		}
		rec = e.do(http.MethodPost, hostA, base+"/admin/logout", url.Values{}, sess)
		if c := cookieNamed(rec, "ntx_session"); c == nil || c.MaxAge >= 0 || c.Path != want {
			t.Errorf("sign-out must clear the cookie at its path: %+v", c)
		}
	})
}

// A path set while someone is signing in: their session must not go into a
// cookie for the whole hostname, and they land on the new path.
func TestSignInWhilePathIsSet(t *testing.T) {
	check := func(t *testing.T, e *env, rec *httptest.ResponseRecorder, landing string) {
		t.Helper()
		c := cookieNamed(rec, "ntx_session")
		if c == nil || c.Path != "/posts" {
			t.Fatalf("ntx_session = %+v, want Path /posts (%d %s)", c, rec.Code, rec.Body.String())
		}
		if !strings.Contains(landing, "/posts/admin/posts") {
			t.Errorf("landing page: %q, want /posts/admin/posts", landing)
		}
		if rec := e.do(http.MethodGet, hostA, "/posts/admin/posts", nil, c); rec.Code != http.StatusOK {
			t.Errorf("the new session: %d, want 200", rec.Code)
		}
	}
	t.Run("provider", func(t *testing.T) {
		e := newEnv(t)
		e.member("m@x.io", models.RoleAdmin, false)
		flow, back := e.startSSO(hostA, verified("s1", "m@x.io"), "")
		e.h.d.IssuerFor = func(string, string) string { // called before the code is exchanged
			e.setPath("/posts")
			return e.fake.URL
		}
		rec := e.doWith(http.MethodGet, hostA, back.RequestURI(), nil, flow)
		check(t, e, rec, rec.Body.String())
	})
	t.Run("root password", func(t *testing.T) {
		e := newEnv(t)
		before := e.siteA
		e.setPath("/posts")
		form := url.Values{"username": {"root"}, "password": {e.rootPass}}
		req := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		e.h.LoginPost(rec, sitectx.With(req, before))
		check(t, e, rec, rec.Header().Get("Location"))
	})
}

// Browsers ask the hostname's root for /favicon.ico, which is another
// server's: the Referer must not give it invite tokens or provider codes.
func TestReferrerStaysUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		_, token, err := e.invites.Create(e.siteA.ID, "i@x.io", models.RoleAdmin, false, 0, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		want := ""
		if base != "" {
			want = "strict-origin"
		}
		for _, p := range []string{"/invite/" + token, "/invite/gone", "/invite/" + token + "/", "/auth/callback?code=c&state=s"} {
			rec := e.do(http.MethodGet, hostA, base+p, nil, nil)
			if got := rec.Header().Get("Referrer-Policy"); got != want {
				t.Errorf("%s: Referrer-Policy = %q, want %q", p, got, want)
			}
		}
	})
}

func TestExternalURLsUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		link := regexp.MustCompile(`value="https://a\.example\.com` + base + `/invite/([A-Za-z0-9_-]{20,})"`)
		c := e.login(hostA)
		rec := e.do(http.MethodPost, hostA, base+"/admin/members/invite", url.Values{"email": {"i@x.io"}, "role": {"contributor"}}, c)
		m := link.FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("no invite link under %q: %s", base, rec.Body.String())
		}
		if rec := e.do(http.MethodGet, hostA, base+"/invite/"+m[1], nil, nil); rec.Code != http.StatusOK {
			t.Errorf("the invite link: %d", rec.Code)
		}
		invs, err := e.invites.ListPending(e.siteA.ID, time.Now())
		if err != nil || len(invs) != 1 {
			t.Fatal(invs, err)
		}
		rec = e.do(http.MethodPost, hostA, base+"/admin/invites/"+itoa(invs[0].ID)+"/regenerate", url.Values{}, c)
		if link.FindStringSubmatch(rec.Body.String()) == nil {
			t.Errorf("no new link under %q: %s", base, rec.Body.String())
		}
		// Shown on another host, the callback URL is still the site's own.
		for _, host := range []string{hostA, platformHost} {
			rec := e.do(http.MethodGet, host, e.base(host)+"/admin/platform/sites/a", nil, e.login(host))
			if want := `value="https://a.example.com` + base + `/auth/callback"`; !strings.Contains(rec.Body.String(), want) {
				t.Errorf("site form on %s lacks %s: %s", host, want, rec.Body.String())
			}
		}
	})
}

// siteAForm is the site form for site A as the browser would send it back,
// with its provider untouched.
func (e *env) siteAForm(path string) url.Values {
	return url.Values{
		"hostname": {hostA}, "path": {path}, "name": {"Site A"}, "theme": {"t1"},
		"provider_type": {models.ProviderAuth0}, "provider_domain": {"a-tenant.example.com"}, "provider_client_id": {e.fake.ClientID},
	}
}

func TestSiteFormSavesPath(t *testing.T) {
	e := newEnv(t)
	c := e.login(platformHost)
	save := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		return e.do(http.MethodPost, platformHost, "/admin/platform/sites/a", e.siteAForm(path), c)
	}
	if rec := save("posts/"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/platform/sites" {
		t.Fatalf("saving a path: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.storedSite("a").Path; got != "/posts" {
		t.Fatalf("stored path %q, want /posts", got)
	}
	if rec := e.do(http.MethodGet, hostA, "/posts", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("/posts straight after saving: %d", rec.Code)
	}
	if body := e.do(http.MethodGet, platformHost, "/admin/platform/sites/a", nil, c).Body.String(); !strings.Contains(body, `name="path" value="/posts"`) {
		t.Errorf("the form must show the path: %s", body)
	}
	if body := e.do(http.MethodGet, platformHost, "/admin/platform/sites", nil, c).Body.String(); !strings.Contains(body, "a.example.com/posts<") {
		t.Errorf("the sites list must show the path: %s", body)
	}

	// The site's own settings don't include the path, and must not drop it.
	if rec := e.do(http.MethodPost, hostA, "/posts/admin/settings", url.Values{"name": {"Renamed"}}, e.login(hostA)); rec.Code != http.StatusSeeOther {
		t.Fatalf("saving settings: %d", rec.Code)
	}
	if got := e.storedSite("a"); got.Path != "/posts" || got.Name != "Renamed" {
		t.Errorf("after saving settings: path %q, name %q", got.Path, got.Name)
	}

	for _, bad := range []string{"/a b", "https://example.com/posts", "/../x"} {
		if rec := save(bad); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `class="error"`) || !strings.Contains(rec.Body.String(), "must look like") {
			t.Errorf("path %q: expected the form with an error, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}
	if rec := save(""); rec.Code != http.StatusSeeOther || e.storedSite("a").Path != "" {
		t.Fatalf("removing the path: %d, stored %q", rec.Code, e.storedSite("a").Path)
	}
	e.publish("admin", "Admin Post", "hi")
	rec := save("/posts")
	if rec.Code != http.StatusOK || !strings.Contains(html.UnescapeString(rec.Body.String()), `change them first: "admin"`) || e.storedSite("a").Path != "" {
		t.Errorf("a clashing post: %d, stored %q: %s", rec.Code, e.storedSite("a").Path, rec.Body.String())
	}

	if rec := e.do(http.MethodPost, platformHost, "/admin/platform/sites", url.Values{"key": {"new"}, "hostname": {"new.example.com"}, "path": {"/notes"}, "theme": {"t1"}}, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("creating a site with a path: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodGet, "new.example.com", "/notes", nil, nil); rec.Code != http.StatusOK {
		t.Errorf("a new site's path: %d", rec.Code)
	}
}

// A post with a slug ntx uses itself is refused in the editor, with the
// text kept.
func TestEditorRefusesReservedSlugUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		rec := e.do(http.MethodPost, hostA, base+"/admin/posts", postForm("My Title", "static", "publish"), e.login(hostA))
		if base == "" {
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("at the root: %d %s", rec.Code, rec.Body.String())
			}
			return
		}
		body := html.UnescapeString(rec.Body.String())
		if rec.Code != http.StatusOK || !strings.Contains(body, `the slug "static" is used by ntx's own pages`) || !strings.Contains(body, "My Title") {
			t.Fatalf("under a path: %d %s", rec.Code, body)
		}
	})
}

// Editing the path of the site you're on moves the admin you're using: the
// next page has to be at the new path, or it's a 404.
func TestEditingOwnSitesPath(t *testing.T) {
	e := newEnv(t)
	c := e.login(hostA)
	rec := e.do(http.MethodPost, hostA, "/admin/platform/sites/a", e.siteAForm("/posts"), c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/posts/admin/platform/sites" {
		t.Fatalf("setting the path: %d → %q", rec.Code, rec.Header().Get("Location"))
	}
	// The old session ended with the old path.
	rec = e.do(http.MethodGet, hostA, "/posts/admin/platform/sites", nil, c)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/posts/admin/login" {
		t.Fatalf("the session from the root: %d → %q, want 303 to sign-in", rec.Code, rec.Header().Get("Location"))
	}

	// The site's fields are saved before its provider, so a refused provider
	// re-shows the form with the path already changed.
	form := e.siteAForm("/news")
	form.Set("provider_client_id", "")
	rec = e.do(http.MethodPost, hostA, "/posts/admin/platform/sites/a", form, e.login(hostA))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "a client ID is required") {
		t.Fatalf("refused provider: %d %s", rec.Code, body)
	}
	if e.storedSite("a").Path != "/news" || !strings.Contains(body, `action="/news/admin/platform/sites/a"`) || strings.Contains(body, `"/posts/admin`) {
		t.Errorf("the form must be at the new path (stored %q): %s", e.storedSite("a").Path, body)
	}
}

// Bodies keep the /media/<name> links uploads put there; only the rendered
// page carries the path, so setting, changing or removing it needs no change
// to any post.
func TestImageLinksFollowPath(t *testing.T) {
	const img = "/media/0123456789abcdef-cat.jpg"
	for _, tc := range []struct{ name, src, want string }{
		{"image", "![cat](" + img + ")", `<img src="/posts` + img + `" alt="cat">`},
		{"image with a title", `![cat](` + img + ` "A cat")`, `<img src="/posts` + img + `" alt="cat" title="A cat">`},
		{"linked image", "[![cat](" + img + ")](" + img + ")", `<a href="/posts` + img + `"><img src="/posts` + img + `" alt="cat"></a>`},
		{"reference", "![cat][1]\n\n[1]: " + img, `<img src="/posts` + img + `" alt="cat">`},
		{"query and fragment", "[full](" + img + "?x=1#top)", `<a href="/posts` + img + `?x=1#top">full</a>`},
		{"in a table", "| a |\n|---|\n| ![cat](" + img + ") |", `<img src="/posts` + img + `" alt="cat">`},
		// Not an upload: it may be the other server's.
		{"other media", "![logo](/media/logo.png)", `<img src="/media/logo.png" alt="logo">`},
		{"below an upload", "[x](" + img + "/more)", `<a href="` + img + `/more">x</a>`},
		{"absolute", "![cat](https://example.com" + img + ")", `<img src="https://example.com` + img + `" alt="cat">`},
		{"another page", "[x](/blog/x)", `<a href="/blog/x">x</a>`},
		{"code", "`![cat](" + img + ")`", "<code>![cat](" + img + ")</code>"},
	} {
		got, err := renderMarkdown(tc.src, "/posts")
		if err != nil || !strings.Contains(string(got), tc.want) {
			t.Errorf("%s: got %s (%v), want %s", tc.name, got, err, tc.want)
		}
		var plain bytes.Buffer
		if err := md.Convert([]byte(tc.src), &plain); err != nil {
			t.Fatal(err)
		}
		if got, err := renderMarkdown(tc.src, ""); err != nil || string(got) != plain.String() {
			t.Errorf("%s at the root: got %s (%v), want %s", tc.name, got, err, plain.String())
		}
	}
}

func TestUploadedImageShowsAtAnyPath(t *testing.T) {
	e := newEnv(t)
	e.editTheme("templates/blog/post.html", `{{template "base.html" .}}{{define "content"}}{{.Rendered}}{{end}}`, 1)
	src := regexp.MustCompile(`<img src="([^"]*)"`)
	e.setPath("/first")
	url, data := e.uploaded()
	if !strings.HasPrefix(url, "/media/") {
		t.Fatalf("the upload's reply must be stored without the path, got %q", url)
	}
	e.publish("pic", "Pic", "![cat]("+url+")")
	for _, base := range []string{"/first", "/second/place", ""} {
		e.setPath(base)
		rec := e.do(http.MethodGet, hostA, blogAt(base)+"/pic", nil, nil)
		m := src.FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("at %q: no image in %s", base, rec.Body.String())
		}
		if got := e.do(http.MethodGet, hostA, m[1], nil, nil); m[1] != base+url || got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), data) {
			t.Errorf("at %q: image at %q: %d, %d bytes", base, m[1], got.Code, got.Body.Len())
		}
	}
}

// useShippedTheme puts one of the repo's own themes on site A.
func (e *env) useShippedTheme(name string) {
	e.t.Helper()
	if err := os.CopyFS(filepath.Join(e.themes, name), os.DirFS(filepath.Join("..", "..", "themes", name))); err != nil {
		e.t.Fatal(err)
	}
	e.siteA.Theme = name
	e.setPath(e.siteA.Path)
}

// rootRelative finds every URL on a public page that starts at the
// hostname's root.
var rootRelative = regexp.MustCompile(`(?:href|src|action|content)="(/[^"]*)"|url\((/[^)]*)\)`)

func TestShippedThemesFollowPath(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "themes"))
	if err != nil || len(entries) < 3 {
		t.Fatal(entries, err)
	}
	for _, theme := range entries {
		t.Run(theme.Name(), func(t *testing.T) {
			atPaths(t, func(t *testing.T, e *env, base string) {
				e.useShippedTheme(theme.Name())
				e.publish("hello", "Hello", "hi", "go lang")
				e.publish("about", "About", "hi")
				blog := blogAt(base)
				pages := []string{blog, blog + "?tag=go+lang", blog + "/hello"}
				home := base
				if base == "" {
					pages = append(pages, "/")
					home = "/"
				}
				links := map[string]bool{}
				for _, page := range pages {
					rec := e.do(http.MethodGet, hostA, page, nil, nil)
					if rec.Code != http.StatusOK {
						t.Fatalf("%s: %d %s", page, rec.Code, rec.Body.String())
					}
					for _, m := range rootRelative.FindAllStringSubmatch(rec.Body.String(), -1) {
						links[html.UnescapeString(m[1]+m[2])] = true
					}
				}
				for _, want := range []string{home, blog, blog + "/hello", blog + "?tag=go%20lang", base + "/about", base + "/static/css/main.css"} {
					if !links[want] {
						t.Errorf("no link to %s in %v", want, links)
					}
				}
				for link := range links {
					if link != base && !strings.HasPrefix(link, base+"/") && !strings.HasPrefix(link, base+"?") {
						t.Errorf("a link leaves the site's path: %s", link)
					}
					// The shipped themes link to /projects, which a site
					// has only if it defines that section.
					if strings.HasPrefix(link, base+"/projects") {
						continue
					}
					if rec := e.do(http.MethodGet, hostA, link, nil, nil); rec.Code != http.StatusOK && rec.Code != http.StatusFound {
						t.Errorf("%s: %d", link, rec.Code)
					}
				}
			})
		})
	}
}

// The tree is served at the domain's root, so a path is a folder in it.
func TestGenerateUnderPath(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.editTheme("templates/blog/post.html", `{{template "base.html" .}}{{define "content"}}{{.Post.Title}} {{.Rendered}} {{.BasePath}}|{{.BlogPath}}{{end}}`, 1)
		e.addSection()
		img, data := e.uploaded()
		e.publish("hello", "Hello Post", "![cat]("+img+")")
		e.publish("about", "About Us", "hi")
		out := t.TempDir()
		if err := e.h.Generate(out); err != nil {
			t.Fatal(err)
		}
		read := func(url string) string {
			t.Helper()
			b, err := os.ReadFile(filepath.Join(out, "a", filepath.FromSlash(url)))
			if err != nil {
				t.Error(err)
			}
			return string(b)
		}
		blog := blogAt(base)
		for url, want := range map[string]string{
			blog + "/index.html":              "Hello Post",
			blog + "/hello/index.html":        "Hello Post <p><img src=\"" + base + img + "\" alt=\"cat\"></p>\n " + base + "|" + blog,
			blog + "/about/index.html":        "About Us",
			base + "/projects/one/index.html": "project One",
			base + "/static/css/x.css":        "body{}",
			base + img:                        string(data),
		} {
			if got := read(url); !strings.Contains(got, want) {
				t.Errorf("%s = %q, want %q in it", url, got, want)
			}
		}
		if base == "" {
			if got := read("/index.html"); !strings.Contains(got, "home of Site A") {
				t.Errorf("/index.html = %q", got)
			}
			return
		}
		// Nothing outside the folder: that's the rest of the domain.
		top, err := os.ReadDir(filepath.Join(out, "a"))
		if err != nil || len(top) != 1 || top[0].Name() != "posts" {
			t.Errorf("the tree holds %v (%v), want only posts/", top, err)
		}
	})
}
