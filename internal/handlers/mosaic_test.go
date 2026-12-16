package handlers

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/mosaic"
)

// Tests for how mosaics are shown to visitors. Saving them is in
// photos_test.go.

const (
	photoOne   = "0000000000000001-one.jpg"
	photoTwo   = "0000000000000002-two.jpg"
	smallOne   = "0000000000000001--small.jpg"
	uploadOne  = "0000000000000001--upload.jpg"
	uncutTwo   = "0000000000000003-two.jpg"
	uncutSmall = "0000000000000003--small.jpg"
)

func testPhotos() []models.Photo {
	return []models.Photo{
		{URL: "/media/" + photoOne, Small: "/media/" + smallOne, W: 1200, H: 800, Caption: "The <first>"},
		{URL: "/media/" + photoTwo, W: 600, H: 400, Original: &models.Original{URL: "/media/" + uncutTwo, Small: "/media/" + uncutSmall, W: 900, H: 800}},
	}
}

// publishMosaic adds a published mosaic to one of site A's namespaces.
func (e *env) publishMosaic(ns int64, slug string, photos []models.Photo) *models.Post {
	e.t.Helper()
	p := &models.Post{Kind: models.KindMosaic, Slug: slug, Title: "T-" + slug, Body: "*intro* of " + slug, Photos: photos, Published: true, NamespaceID: ns}
	if err := e.posts.ForSite(e.siteA.ID).Create(p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// A theme that knows nothing about mosaics shows them: the photos come after
// the intro, where an article's text is.
func TestMosaicPage(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		e.publishMosaic(0, "trip", testPhotos())
		e.publish("text", "Text", "*words*")
		rec := e.do(http.MethodGet, hostA, blogAt(base)+"/trip", nil, nil)
		wantPage(t, rec, 200, "post[", "<p><em>intro</em> of trip</p>\n<link", `<div class="ntx-mosaic">`,
			`href="`+base+`/media/`+photoOne+`"`, `src="`+base+`/media/`+smallOne+`"`, "The &lt;first&gt;", `src="`+base+`/media/`+photoTwo+`"`)
		if body := rec.Body.String(); strings.Contains(body, uncutTwo) || strings.Contains(body, uncutSmall) {
			t.Error("the page gives away the uncropped photo")
		}
		if body := e.do(http.MethodGet, hostA, blogAt(base)+"/text", nil, nil).Body.String(); strings.Contains(body, "mosaic") {
			t.Errorf("an article mentions mosaics: %s", body)
		}
	})
}

func TestMosaicTemplates(t *testing.T) {
	e := newEnv(t)
	e.nsTheme()
	work := e.addNS("Work", "/work")
	first := e.publishMosaic(0, "first", testPhotos())
	e.publishMosaic(work, "there", testPhotos())
	e.publish("text", "Text", "words")
	page := func(name string) string {
		return `{{template "base.html" .}}{{define "content"}}` + name + `:{{.Post.Title}}|{{.Intro}}|{{range .Photos}}{{.URL}} {{.Small}} {{.Width}}x{{.Height}} {{.Caption}} {{.Full}};{{end}}|{{.Mosaic}}{{end}}`
	}
	e.writeTemplate("blog/mosaic.html", page("M"))
	const photos = "|/media/" + photoOne + " /media/" + smallOne + " 1200x800 The &lt;first&gt; false;/media/" + photoTwo + " /media/" + photoTwo + " 600x400  false;|"
	e.check([]request{
		{"/blog/first", 200, "M:T-first|<p><em>intro</em> of first</p>\n" + photos + "<link"},
		{"/blog/text", 200, "post["},
		{"/work/there", 200, "M:T-there|"},
	})
	e.writeTemplate("namespaces/work/mosaic.html", page("W"))
	e.check([]request{{"/blog/first", 200, "M:"}, {"/work/there", 200, "W:"}})

	// As a landing page: the template for those, then this one, then a
	// post's.
	e.setLanding(0, first.ID)
	e.check([]request{{"/blog", 200, "M:T-first"}})
	e.writeTemplate("blog/landing.html", page("L"))
	e.check([]request{{"/blog", 200, "L:T-first|<p><em>intro</em>"}})
}

func TestMosaicLandingInPostTemplate(t *testing.T) {
	e := newEnv(t)
	e.nsTheme()
	p := e.publishMosaic(0, "first", testPhotos())
	e.setLanding(0, p.ID)
	e.check([]request{{"/blog", 200, "post[ /blog true]first <p><em>intro</em>"}, {"/blog", 200, "ntx-mosaic"}})
}

func TestMosaicAssets(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		for _, name := range []string{"mosaic.css", "mosaic.js"} {
			a, _ := mosaic.Asset(name)
			at := base + "/media/" + name
			rec := e.get(hostA, at+"?v="+a.Version, nil)
			if rec.Code != 200 || rec.Body.String() != string(a.Data) || rec.Header().Get("Content-Type") != a.Type {
				t.Errorf("%s: %d, %q", at, rec.Code, rec.Header())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
				t.Errorf("%s: Cache-Control %q", at, cc)
			}
			// Another version's address must not pin this one's content.
			for _, q := range []string{"", "?v=old"} {
				rec := e.get(hostA, at+q, nil)
				if cc := rec.Header().Get("Cache-Control"); rec.Code != 200 || cc != "no-cache" {
					t.Errorf("%s%s: %d, Cache-Control %q", at, q, rec.Code, cc)
				}
				tag := rec.Header().Get("ETag")
				if rec := e.get(hostA, at+q, map[string]string{"If-None-Match": tag}); tag == "" || rec.Code != http.StatusNotModified {
					t.Errorf("%s%s with its ETag %q: %d, want 304", at, q, tag, rec.Code)
				}
			}
		}
	})
}

// The file as uploaded is for crops only: nobody can fetch it.
func TestKeptUploadIsNotServed(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{photoOne, smallOne, uploadOne} {
		e.put("a/"+name, []byte("data"))
	}
	e.check([]request{{"/media/" + photoOne, 200, "data"}, {"/media/" + smallOne, 200, "data"}, {"/media/" + uploadOne, 404, ""}})
	out := t.TempDir()
	if err := e.h.Generate(out); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{photoOne: true, smallOne: true, uploadOne: false} {
		if _, err := os.Stat(filepath.Join(out, "a", "media", name)); (err == nil) != want {
			t.Errorf("%s in the export: %v, want %v", name, err == nil, want)
		}
	}
}

func TestGenerateMosaics(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		e.nsTheme()
		work := e.addNS("Work", "/work")
		assets := func() []string {
			out := t.TempDir()
			if err := e.h.Generate(out); err != nil {
				t.Fatal(err)
			}
			for _, route := range []string{blogAt(base), "/work"} {
				for _, slug := range []string{"trip", "draft"} {
					page, err := os.ReadFile(filepath.Join(out, "a", route, slug, "index.html"))
					if errors.Is(err, fs.ErrNotExist) {
						continue
					}
					if got := e.do(http.MethodGet, hostA, route+"/"+slug, nil, nil).Body.String(); err != nil || string(page) != got {
						t.Errorf("%s/%s: %v\n%s\nserved:\n%s", route, slug, err, page, got)
					}
				}
			}
			got, err := filepath.Glob(filepath.Join(out, "a", base, "media", "mosaic.*"))
			if err != nil {
				t.Fatal(err)
			}
			for i, f := range got {
				a, _ := mosaic.Asset(filepath.Base(f))
				if data, _ := os.ReadFile(f); string(data) != string(a.Data) {
					t.Errorf("%s differs", f)
				}
				got[i] = filepath.Base(f)
			}
			return got
		}
		// A site without mosaics gets nothing new.
		e.publish("text", "Text", "words")
		if err := e.posts.ForSite(e.siteA.ID).Create(&models.Post{Kind: models.KindMosaic, Slug: "draft", Title: "D", Photos: testPhotos()}); err != nil {
			t.Fatal(err)
		}
		if got := assets(); len(got) != 0 {
			t.Errorf("assets without a published mosaic: %q", got)
		}
		p := e.publishMosaic(work, "trip", testPhotos())
		if got := assets(); len(got) != 2 {
			t.Errorf("assets %q, want the style sheet and the script", got)
		}
		e.setLanding(work, p.ID)
		if got := assets(); len(got) != 2 {
			t.Errorf("assets with the mosaic as a landing page: %q", got)
		}
	})
}

// The shipped themes show a mosaic's first photo in their lists, and
// nothing for an article.
func TestShippedThemesShowMosaics(t *testing.T) {
	for _, theme := range []string{"default", "blog", "nerdtx"} {
		t.Run(theme, func(t *testing.T) {
			atPaths(t, func(t *testing.T, e *env, base string) {
				e.useShippedTheme(theme)
				for _, name := range []string{photoOne, photoTwo, smallOne} {
					e.put("a/"+name, []byte("img"))
				}
				blog := blogAt(base)
				e.publish("text", "Text", "words")
				e.publishMosaic(0, "trip", testPhotos())
				e.publishMosaic(0, "bare", nil)
				cover := `<img src="` + base + `/media/` + smallOne + `" width="1200" height="800" alt=""`
				check := func(page string) {
					t.Helper()
					body := e.do(http.MethodGet, hostA, page, nil, nil).Body.String()
					if !strings.Contains(body, cover) || !strings.Contains(body, `<a href="`+blog+`/trip" class="cover"`) {
						t.Errorf("%s: no cover in\n%s", page, body)
					}
					if n := strings.Count(body, `class="cover"`); n != 1 {
						t.Errorf("%s: %d covers, want only the mosaic's", page, n)
					}
					for _, m := range rootRelative.FindAllStringSubmatch(body, -1) {
						if link := m[1] + m[2]; strings.Contains(link, "/media/") {
							if rec := e.do(http.MethodGet, hostA, link, nil, nil); rec.Code != 200 {
								t.Errorf("%s links to %s: %d", page, link, rec.Code)
							}
						}
					}
				}
				check(blog)
				wantPage(t, e.do(http.MethodGet, hostA, blog+"/trip", nil, nil), 200, "ntx-mosaic", "<em>intro</em>")
				e.setLanding(0, e.publish("welcome", "Welcome", "hi").ID)
				check(blog)

				css := e.do(http.MethodGet, hostA, base+"/static/css/main.css", nil, nil).Body.String()
				if !strings.Contains(css, "--mosaic-margin:") {
					t.Error("photos stay in the text column")
				}
			})
		})
	}
}
