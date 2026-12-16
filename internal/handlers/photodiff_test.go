package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// photosNamed makes a list from letters, one photo each. An upper-case
// letter is the same photo, cropped.
func photosNamed(letters string) []models.Photo {
	var out []models.Photo
	for _, c := range letters {
		lower := strings.ToLower(string(c))
		p := models.Photo{URL: "/media/" + lower, W: 3, H: 2}
		if lower != string(c) {
			p = models.Photo{URL: "/media/cut-" + lower, W: 1, H: 1, Original: &models.Original{URL: "/media/" + lower, W: 3, H: 2, Crop: media.Frame{W: 0.5, H: 0.5}}}
		}
		out = append(out, p)
	}
	return out
}

// marks is a list of photos with what's said about each.
func marks(rows []photoRow) string {
	var out []string
	for _, r := range rows {
		s := fmt.Sprint(r.N, strings.TrimPrefix(r.URL, "/media/"))
		if len(r.Changes) > 0 {
			s += "(" + strings.Join(r.Changes, ", ") + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestPhotoDiff(t *testing.T) {
	captioned := func(ph []models.Photo, i int, c string) []models.Photo { ph[i].Caption = c; return ph }
	full := func(ph []models.Photo, i int) []models.Photo { ph[i].Full = true; return ph }
	recropped := photosNamed("aB")
	recropped[1].URL, recropped[1].Original.Crop.W = "/media/cut-again", 0.6
	for _, c := range []struct {
		name                   string
		was, is                []models.Photo
		current, next, summary string
	}{
		{"same", photosNamed("abc"), photosNamed("abc"), "1a 2b 3c", "1a 2b 3c", "no changes"},
		{"added and removed", photosNamed("abc"), photosNamed("axc"), "1a 2b(removed) 3c", "1a 2x(added) 3c", "1 added, 1 removed"},
		// One photo moved, not all the others.
		{"to the front", photosNamed("abcd"), photosNamed("dabc"), "1a 2b 3c 4d(moved to 1)", "1d(moved from 4) 2a 3b 4c", "1 moved"},
		{"to the end", photosNamed("abcd"), photosNamed("bcda"), "1a(moved to 4) 2b 3c 4d", "1b 2c 3d 4a(moved from 1)", "1 moved"},
		{"added in front", photosNamed("ab"), photosNamed("xab"), "1a 2b", "1x(added) 2a 3b", "1 added"},
		{"caption", photosNamed("ab"), captioned(photosNamed("ab"), 1, "new"), "1a 2b", "1a 2b(caption)", "1 changed"},
		{"full width", photosNamed("ab"), full(photosNamed("ab"), 0), "1a 2b", "1a(full width) 2b", "1 changed"},
		{"not full width", full(photosNamed("ab"), 0), photosNamed("ab"), "1a 2b", "1a(no longer full width) 2b", "1 changed"},
		{"cropped", photosNamed("ab"), photosNamed("aB"), "1a 2b", "1a 2cut-b(cropped)", "1 changed"},
		{"crop undone", photosNamed("aB"), photosNamed("ab"), "1a 2cut-b", "1a 2b(crop undone)", "1 changed"},
		{"cropped again", photosNamed("aB"), recropped, "1a 2cut-b", "1a 2cut-again(crop changed)", "1 changed"},
		{"several at once", photosNamed("abc"), captioned(photosNamed("Cab"), 0, "x"), "1a 2b 3c(moved to 1)", "1cut-c(moved from 3, cropped, caption) 2a 3b", "1 moved, 1 changed"},
		// The same photo twice is two photos.
		{"twice", photosNamed("aba"), photosNamed("ab"), "1a 2b 3a(removed)", "1a 2b", "1 removed"},
		{"from nothing", nil, photosNamed("a"), "", "1a(added)", "1 added"},
		{"to nothing", photosNamed("a"), []models.Photo{}, "1a(removed)", "", "1 removed"},
	} {
		d := diffPhotos(c.was, c.is, "")
		if got := marks(d.Current); got != c.current {
			t.Errorf("%s: current %q, want %q", c.name, got, c.current)
		}
		if got := marks(d.Pending); got != c.next {
			t.Errorf("%s: pending %q, want %q", c.name, got, c.next)
		}
		if d.Summary != c.summary {
			t.Errorf("%s: %q, want %q", c.name, d.Summary, c.summary)
		}
	}
}

func TestReviewPageShowsPhotos(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		u := e.member("w@x.io", models.RoleContributor, false)
		p := &models.Post{Kind: models.KindMosaic, Slug: "trip", Title: "Trip", Body: "old intro", Photos: testPhotos(), Published: true, AuthorID: &u.ID}
		ps := e.posts.ForSite(e.siteA.ID)
		if err := ps.Create(p); err != nil {
			t.Fatal(err)
		}
		edit := e.post(p.ID)
		edit.Photos = []models.Photo{edit.Photos[1]}
		edit.Photos[0].Caption = "<b>new</b>"
		if _, err := ps.SavePending(u.ID, edit, edit.ContentUpdatedAt); err != nil {
			t.Fatal(err)
		}
		c := e.siteAdminCookie()
		at := base + "/admin/posts/" + itoa(p.ID) + "/pending"
		rec := e.do(http.MethodGet, hostA, at, nil, c)
		wantPage(t, rec, 200, "1 removed, 1 changed", `src="`+base+`/media/`+smallOne+`"`, `href="`+base+`/media/`+photoTwo+`"`, "&lt;b&gt;new&lt;/b&gt;", ">removed<", ">caption<", "old intro")

		// Changes that say nothing about the photos leave them alone.
		if err := e.db.Exec("UPDATE post_revisions SET photos = ''").Error; err != nil {
			t.Fatal(err)
		}
		wantPage(t, e.do(http.MethodGet, hostA, at, nil, c), 200, "photos: no changes")
	})
}

func TestReviewPageOfArticleHasNoPhotos(t *testing.T) {
	e := newEnv(t)
	u := e.member("w@x.io", models.RoleContributor, false)
	p := e.authored(u, "text", true)
	e.pending(e.siteA.ID, u, e.post(p.ID), "New")
	rec := e.do(http.MethodGet, hostA, "/admin/posts/"+itoa(p.ID)+"/pending", nil, e.siteAdminCookie())
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "photo") {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}
