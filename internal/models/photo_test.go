package models

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nod/ntx/internal/media"
)

// threePhotos has one plain photo, one with everything, and one without a
// small copy.
func threePhotos() []Photo {
	return []Photo{
		{URL: "/media/aaaaaaaaaaaaaaaa-one.jpg", Small: "/media/aaaaaaaaaaaaaaaa--small.jpg", W: 2048, H: 1536},
		{
			URL: "/media/bbbbbbbbbbbbbbbb-two.jpg", Small: "/media/bbbbbbbbbbbbbbbb--small.jpg", W: 1000, H: 1500,
			Caption: `Dusk & "rain" <3 über`, Full: true,
			Original: &Original{
				URL: "/media/cccccccccccccccc-two.jpg", Small: "/media/cccccccccccccccc--small.jpg", W: 2048, H: 1536,
				Crop: media.Frame{X: 0.1, Y: 1.0 / 3, W: 0.4882812, H: 2.0 / 3},
			},
		},
		{URL: "/media/dddddddddddddddd-three.gif", W: 600, H: 400},
	}
}

func mosaicPost(t *testing.T, ps *PostStore, u *User, slug string, published bool) *Post {
	t.Helper()
	p := &Post{Kind: KindMosaic, Slug: slug, Title: "Title " + slug, Body: "intro", Photos: threePhotos(), Published: published, AuthorID: &u.ID}
	if err := ps.Create(p); err != nil {
		t.Fatal(err)
	}
	return mustGet(t, ps, p.ID)
}

func TestMosaicRoundTrip(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	p := mosaicPost(t, ps, u, "m", true)
	check := func(from string, got *Post) {
		t.Helper()
		if got.Kind != KindMosaic || !reflect.DeepEqual(got.Photos, threePhotos()) {
			t.Errorf("%s: kind %q, photos %+v", from, got.Kind, got.Photos)
		}
	}
	check("GetByID", p)
	bySlug, err := ps.GetBySlug("m")
	if err != nil {
		t.Fatal(err)
	}
	check("GetBySlug", bySlug)
	for name, list := range map[string]func() ([]Post, error){
		"List":         func() ([]Post, error) { return ps.List(true) },
		"Listed":       func() ([]Post, error) { return ps.Listed(0, "") },
		"ListByAuthor": func() ([]Post, error) { return ps.ListByAuthor(u.ID) },
	} {
		posts, err := list()
		if err != nil || len(posts) != 1 {
			t.Fatalf("%s = %v, %v", name, posts, err)
		}
		check(name, &posts[0])
	}
	empty := &Post{Kind: KindMosaic, Slug: "empty", Title: "E"}
	if err := ps.Create(empty); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, ps, empty.ID); got.Kind != KindMosaic || got.Photos == nil || len(got.Photos) != 0 {
		t.Errorf("a mosaic without photos = %+v", got)
	}
}

// Articles are as they were: no type given means article, and they have no
// photos.
func TestArticlesHaveNoPhotos(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	p := livePost(t, ps, u, "a", true)
	if p.Kind != KindArticle || p.Photos != nil {
		t.Errorf("article = kind %q, photos %v", p.Kind, p.Photos)
	}
	version := p.ContentUpdatedAt
	p.Photos = threePhotos()
	for name, save := range map[string]func(*Post) error{"Update": ps.Update, "UpdateContent": ps.UpdateContent} {
		if err := save(p); err != nil {
			t.Fatal(err)
		}
		if got := mustGet(t, ps, p.ID); got.Photos != nil || !got.ContentUpdatedAt.Equal(version) {
			t.Errorf("%s gave an article photos %v, or a new version", name, got.Photos)
		}
	}
	if _, err := ps.SavePending(u.ID, p, p.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	r := mustPending(t, ps, p.ID)
	if r.Photos != nil {
		t.Errorf("an article's pending changes have photos %v", r.Photos)
	}
	if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, ps, p.ID); got.Photos != nil {
		t.Errorf("published changes gave an article photos %v", got.Photos)
	}
}

func TestKindIsFixed(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	m := mosaicPost(t, ps, u, "m", false)
	a := livePost(t, ps, u, "a", true)
	m.Kind, a.Kind = KindArticle, KindMosaic
	for _, p := range []*Post{m, a} {
		want := map[string]string{"m": KindMosaic, "a": KindArticle}[p.Slug]
		for name, save := range map[string]func(*Post) error{"Update": ps.Update, "UpdateContent": ps.UpdateContent} {
			if err := save(p); err != nil {
				t.Fatal(err)
			}
			if got := mustGet(t, ps, p.ID); got.Kind != want {
				t.Errorf("%s made %q a %q", name, p.Slug, got.Kind)
			}
		}
	}
	if got := mustGet(t, ps, m.ID); len(got.Photos) != 3 {
		t.Errorf("the mosaic lost its photos: %+v", got.Photos)
	}
	if err := ps.Create(&Post{Kind: "video", Slug: "v", Title: "V"}); err == nil {
		t.Error("a post of an unknown type was created")
	}
}

// Every change to the list is a change of the post's content, so that
// pending changes started before it are known to be out of date.
func TestPhotoChangesMoveTheVersion(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	p := mosaicPost(t, ps, u, "m", true)
	for _, c := range []struct {
		name  string
		edit  func([]Photo) []Photo
		moves bool
	}{
		{"nothing", func(ph []Photo) []Photo { return ph }, false},
		{"no list given", func([]Photo) []Photo { return nil }, false},
		{"order", func(ph []Photo) []Photo { ph[0], ph[1] = ph[1], ph[0]; return ph }, true},
		{"caption", func(ph []Photo) []Photo { ph[0].Caption += "!"; return ph }, true},
		{"full width", func(ph []Photo) []Photo { ph[0].Full = !ph[0].Full; return ph }, true},
		{"crop", func(ph []Photo) []Photo {
			for i := range ph {
				if ph[i].Original != nil {
					ph[i].Original.Crop.X += 0.01
				}
			}
			return ph
		}, true},
		{"removed", func(ph []Photo) []Photo { return ph[:2] }, true},
		{"all removed", func([]Photo) []Photo { return []Photo{} }, true},
	} {
		before := mustGet(t, ps, p.ID)
		edit := mustGet(t, ps, p.ID)
		edit.Photos = c.edit(edit.Photos)
		want := edit.Photos
		if want == nil {
			want = before.Photos
		}
		if err := ps.UpdateContent(edit); err != nil {
			t.Fatal(err)
		}
		after := mustGet(t, ps, p.ID)
		if moved := !after.ContentUpdatedAt.Equal(before.ContentUpdatedAt); moved != c.moves {
			t.Errorf("%s: version moved: %v, want %v", c.name, moved, c.moves)
		}
		if !reflect.DeepEqual(after.Photos, want) {
			t.Errorf("%s: photos %+v, want %+v", c.name, after.Photos, want)
		}
	}
}

func TestPendingPhotos(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	p := mosaicPost(t, ps, u, "m", true)
	edit := mustGet(t, ps, p.ID)
	edit.Photos = edit.Photos[1:]
	edit.Photos[0].Caption = "new"
	if _, err := ps.SavePending(u.ID, edit, p.ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, ps, p.ID); !reflect.DeepEqual(got.Photos, threePhotos()) {
		t.Fatalf("the post changed before the review: %+v", got.Photos)
	}
	r := mustPending(t, ps, p.ID)
	if !reflect.DeepEqual(r.Photos, edit.Photos) {
		t.Fatalf("pending photos %+v, want %+v", r.Photos, edit.Photos)
	}
	// Saved again: a new list replaces it, no list leaves it.
	again := *edit
	again.Photos = again.Photos[:1]
	for _, photos := range [][]Photo{again.Photos, nil} {
		again.Photos = photos
		if _, err := ps.SavePending(u.ID, &again, p.ContentUpdatedAt); err != nil {
			t.Fatal(err)
		}
		if r = mustPending(t, ps, p.ID); !reflect.DeepEqual(r.Photos, edit.Photos[:1]) {
			t.Fatalf("pending photos saved again %+v, want %+v", r.Photos, edit.Photos[:1])
		}
	}

	// The post's photos change in between: publishing would undo that.
	direct := mustGet(t, ps, p.ID)
	direct.Photos[2].Caption = "direct"
	if err := ps.UpdateContent(direct); err != nil {
		t.Fatal(err)
	}
	if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); !errors.Is(err, ErrStale) {
		t.Fatalf("publishing over a direct change of the photos = %v, want ErrStale", err)
	}
	if err := ps.PublishPending(p.ID, r.UpdatedAt, mustGet(t, ps, p.ID).ContentUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, ps, p.ID); !reflect.DeepEqual(got.Photos, edit.Photos[:1]) || got.Kind != KindMosaic {
		t.Fatalf("published photos %+v, want %+v", got.Photos, edit.Photos[:1])
	}
}

// An emptied list is a change, unlike one that was never recorded.
func TestPendingPhotosEmptyOrAbsent(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	for _, c := range []struct {
		slug   string
		photos []Photo
		want   int
	}{{"emptied", []Photo{}, 0}, {"absent", nil, 3}} {
		p := mosaicPost(t, ps, u, c.slug, true)
		if _, err := ps.SavePending(u.ID, &Post{ID: p.ID, Title: "New", Photos: c.photos}, p.ContentUpdatedAt); err != nil {
			t.Fatal(err)
		}
		r := mustPending(t, ps, p.ID)
		if (r.Photos == nil) != (c.photos == nil) {
			t.Errorf("%s: pending photos %#v", c.slug, r.Photos)
		}
		if err := ps.PublishPending(p.ID, r.UpdatedAt, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if got := mustGet(t, ps, p.ID); got.Title != "New" || len(got.Photos) != c.want {
			t.Errorf("%s: title %q and %d photos, want %d", c.slug, got.Title, len(got.Photos), c.want)
		}
	}
}

func TestPhotoLimits(t *testing.T) {
	_, ps, u := pathFixture(t, "")
	p := mosaicPost(t, ps, u, "m", true)
	many := func(n int) []Photo {
		ph := make([]Photo, n)
		for i := range ph {
			ph[i] = Photo{URL: fmt.Sprintf("/media/%016x-x.jpg", i), W: 3, H: 2}
		}
		return ph
	}
	captioned := func(n int) []Photo {
		ph := many(2)
		ph[1].Caption = strings.Repeat("é", n)
		return ph
	}
	for _, c := range []struct {
		name   string
		photos []Photo
		want   string // in the message; empty: allowed
	}{
		{"as many as allowed", many(MaxPhotos), ""},
		{"one more", many(MaxPhotos + 1), "500 photos"},
		{"longest caption", captioned(MaxCaption), ""},
		{"one letter more", captioned(MaxCaption + 1), "photo 2"},
	} {
		saves := map[string]func() error{
			"Create": func() error {
				return ps.Create(&Post{Kind: KindMosaic, Slug: strings.ReplaceAll(c.name, " ", "-"), Title: "T", Photos: c.photos})
			},
			"UpdateContent": func() error { return ps.UpdateContent(&Post{ID: p.ID, Slug: "m", Title: "T", Photos: c.photos}) },
			"SavePending": func() error {
				_, err := ps.SavePending(u.ID, &Post{ID: p.ID, Title: "T", Photos: c.photos}, p.ContentUpdatedAt)
				return err
			},
		}
		for name, save := range saves {
			err := save()
			if c.want == "" && err != nil {
				t.Errorf("%s, %s: %v", name, c.name, err)
			}
			if c.want != "" && (!isValidation(err) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s, %s: %v, want a ValidationError with %q", name, c.name, err, c.want)
			}
		}
	}
}

func TestCover(t *testing.T) {
	m := Post{Kind: KindMosaic, Photos: threePhotos()}
	if c := m.Cover(); c == nil || c.URL != m.Photos[0].URL || c.Thumb() != m.Photos[0].Small {
		t.Errorf("cover = %+v", c)
	}
	if th := m.Photos[2].Thumb(); th != m.Photos[2].URL {
		t.Errorf("a photo without a small copy shows %q", th)
	}
	if c := (Post{Kind: KindMosaic}).Cover(); c != nil {
		t.Errorf("a mosaic without photos has the cover %+v", c)
	}
	if c := (Post{Kind: KindArticle, Body: "![x](/media/x.jpg)"}).Cover(); c != nil {
		t.Errorf("an article has the cover %+v", c)
	}
}

// A list ntx can't read is an error, not an empty list that the next save
// would write.
func TestUnreadablePhotos(t *testing.T) {
	f, ps, u := pathFixture(t, "")
	p := mosaicPost(t, ps, u, "m", true)
	if err := f.db.Exec("UPDATE posts SET photos = '[{' WHERE id = ?", p.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ps.GetByID(p.ID); err == nil {
		t.Error("GetByID hid it")
	}
	if _, err := ps.List(false); err == nil {
		t.Error("List hid it")
	}
}
