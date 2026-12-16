package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"image"
	"image/color"
	"image/gif"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// Tests for a mosaic's photos: uploading, cropping, and saving the list the
// editor sends.

// photoReply is the answer to an upload or a crop.
type photoReply struct {
	URL   string `json:"url"`
	Small string `json:"small"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	Error string `json:"error"`
}

func (p photoReply) photo() models.Photo {
	return models.Photo{URL: p.URL, Small: p.Small, W: p.W, H: p.H}
}

func readReply(t *testing.T, rec *httptest.ResponseRecorder) photoReply {
	t.Helper()
	var p photoReply
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("%d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return p
}

func (e *env) sendPhoto(host string, data []byte, c *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.postMultipartTo(host, "/admin/photos", func(mw *multipart.Writer) {
		w, err := mw.CreateFormFile("file", "My Trip.jpg")
		if err != nil {
			e.t.Fatal(err)
		}
		w.Write(data)
	}, c)
}

// addPhoto uploads a photo to site A and returns it as the editor would list
// it.
func (e *env) addPhoto(w, h int, c *http.Cookie) models.Photo {
	e.t.Helper()
	rec := e.sendPhoto(hostA, testJPEG(e.t, w, h), c)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	return readReply(e.t, rec).photo()
}

func (e *env) crop(host, address string, f media.Frame, c *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	num := func(v float64) string { b, _ := json.Marshal(v); return string(b) }
	return e.do(http.MethodPost, host, e.base(host)+"/admin/photos/crop",
		url.Values{"url": {address}, "x": {num(f.X)}, "y": {num(f.Y)}, "w": {num(f.W)}, "h": {num(f.H)}}, c)
}

func key(address string) string { return "a/" + strings.TrimPrefix(address, "/media/") }

func TestPhotoUpload(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		c := e.contributor()
		// Already small enough: stored as it is, with a small copy.
		in := testJPEG(t, 1200, 900)
		p := readReply(t, e.sendPhoto(hostA, in, c))
		name := regexp.MustCompile(`^/media/([0-9a-f]{16})-my-trip\.jpg$`).FindStringSubmatch(p.URL)
		if name == nil || p.Small != "/media/"+name[1]+"--small.jpg" || p.W != 1200 || p.H != 900 {
			t.Fatalf("reply %+v", p)
		}
		if !bytes.Equal(e.readStored(key(p.URL)), in) {
			t.Error("the photo isn't the upload")
		}
		if w, h, err := media.Size(bytes.NewReader(e.readStored(key(p.Small)))); w != 853 || h != 640 || err != nil {
			t.Errorf("small copy %d×%d, %v", w, h, err)
		}
		if n := len(e.stored("a/")); n != 2 {
			t.Errorf("%d files, want the photo and its small copy", n)
		}
		// Shrunk: the upload is kept for crops.
		in = testJPEG(t, 2100, 1050)
		p = readReply(t, e.sendPhoto(hostA, in, c))
		if p.W != 2048 || p.H != 1024 || p.Small == "" {
			t.Errorf("reply %+v", p)
		}
		if kept := e.readStored("a/" + media.UploadName(strings.TrimPrefix(p.URL, "/media/"))); !bytes.Equal(kept, in) {
			t.Error("the kept file isn't the upload")
		}
		// So low that it's its own small copy.
		if p = readReply(t, e.sendPhoto(hostA, testJPEG(t, 600, 400), c)); p.Small != "" || p.W != 600 {
			t.Errorf("reply %+v", p)
		}
	})
}

func TestPhotoUploadRefuses(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	check := func(name string, rec *httptest.ResponseRecorder, code int, msg string) {
		t.Helper()
		if rec.Code != code || msg != "" && readReply(t, rec).Error != msg {
			t.Errorf("%s: %d %q, want %d %q", name, rec.Code, rec.Body.String(), code, msg)
		}
	}
	check("text", e.sendPhoto(hostA, []byte("hello"), c), 415, "Only JPEG, PNG, GIF and WebP images can be uploaded.")
	check("too many pixels", e.sendPhoto(hostA, pngClaiming(10000, 10000, 8), c), 413, "That image is too large (over 80 megapixels).")
	check("nobody", e.sendPhoto(hostA, testJPEG(t, 10, 10), nil), 303, "")
	check("platform", e.sendPhoto(platformHost, testJPEG(t, 10, 10), e.login(platformHost)), 404, "")
	e.h.d.MaxUploadBytes = 1 << 20
	check("too many bytes", e.sendPhoto(hostA, make([]byte, 2<<20), c), 413, "That image is larger than 1 MB.")
	if got := e.stored("a/"); len(got) != 0 {
		t.Errorf("stored %q", got)
	}
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	check("storage", e.sendPhoto(hostA, testJPEG(t, 10, 10), c), 500, "The image couldn't be stored.")
}

func TestPhotoCrop(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		c := e.contributor()
		large, plain := e.addPhoto(2100, 1050, c), e.addPhoto(1200, 900, c)
		before := e.stored("a/")
		// From the upload, not from the 2048 px copy.
		rec := e.crop(hostA, large.URL, media.Frame{X: 0.25, Y: 0, W: 0.5, H: 1}, c)
		p := readReply(t, rec)
		if rec.Code != 201 || p.W != 1050 || p.H != 1050 || p.Small == "" || p.URL == large.URL || !strings.HasSuffix(p.URL, "-my-trip.jpg") {
			t.Errorf("crop: %d %+v", rec.Code, p)
		}
		if w, h, err := media.Size(bytes.NewReader(e.readStored(key(p.URL)))); w != 1050 || h != 1050 || err != nil {
			t.Errorf("stored crop %d×%d, %v", w, h, err)
		}
		if media.IsSmallOf(strings.TrimPrefix(p.URL, "/media/"), strings.TrimPrefix(large.URL, "/media/")) || p.URL[:23] == large.URL[:23] {
			t.Error("the crop's address gives away the original's")
		}
		if n := len(e.stored("a/")); n != len(before)+2 {
			t.Errorf("%d new files, want the crop and its small copy", n-len(before))
		}
		if p := readReply(t, e.crop(hostA, plain.URL, media.Frame{X: 0, Y: 0, W: 0.5, H: 0.5}, c)); p.W != 600 || p.H != 450 || p.Small != "" {
			t.Errorf("crop of a photo stored as it is: %+v", p)
		}
		e.readStored(key(large.URL)) // still there
	})
}

func TestPhotoCropRefuses(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	p := e.addPhoto(2100, 1050, c)
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 90, 90), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	e.put("a/0123456789abcdef-x.gif", g.Bytes())
	e.put("b/0123456789abcdef-b.jpg", testJPEG(t, 100, 100))
	before := len(e.stored("a/"))
	half := media.Frame{X: 0, Y: 0, W: 0.5, H: 0.5}
	const gone, bad = "That photo isn't stored here any more.", "That part of the photo can't be used."
	name := strings.TrimPrefix(p.URL, "/media/")
	for _, tc := range []struct {
		name, address string
		f             media.Frame
		code          int
		msg           string
	}{
		{"outside", p.URL, media.Frame{X: 0.6, Y: 0, W: 0.5, H: 0.5}, 400, bad},
		{"nothing", p.URL, media.Frame{}, 400, bad},
		{"tiny", p.URL, media.Frame{X: 0, Y: 0, W: 0.001, H: 0.5}, 400, bad},
		{"missing", "/media/ffffffffffffffff-x.jpg", half, 404, gone},
		{"another site's", "/media/0123456789abcdef-b.jpg", half, 404, gone},
		{"not an address", "https://example.com/x.jpg", half, 404, gone},
		{"climbing", "/media/../b/0123456789abcdef-b.jpg", half, 404, gone},
		{"the kept upload", "/media/" + media.UploadName(name), half, 404, gone},
		{"the small copy", p.Small, half, 404, gone},
		{"gif", "/media/0123456789abcdef-x.gif", half, 415, "GIFs and animated images can't be cropped."},
	} {
		rec := e.crop(hostA, tc.address, tc.f, c)
		if rec.Code != tc.code || readReply(t, rec).Error != tc.msg {
			t.Errorf("%s: %d %s, want %d %q", tc.name, rec.Code, rec.Body.String(), tc.code, tc.msg)
		}
	}
	if rec := e.do("POST", hostA, "/admin/photos/crop", url.Values{"url": {p.URL}, "x": {"NaN"}, "y": {"0"}, "w": {"1"}, "h": {"1"}}, c); rec.Code != 400 {
		t.Errorf("NaN: %d", rec.Code)
	}
	if rec := e.do("POST", hostA, "/admin/photos/crop", url.Values{"url": {p.URL}}, c); rec.Code != 400 {
		t.Errorf("no frame: %d", rec.Code)
	}
	if rec := e.crop(hostA, p.URL, half, nil); rec.Code != 303 {
		t.Errorf("nobody: %d, want a redirect to the sign-in", rec.Code)
	}
	if n := len(e.stored("a/")); n != before {
		t.Errorf("refused crops stored %d files", n-before)
	}
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	if rec := e.crop(hostA, p.URL, half, c); rec.Code != 500 || strings.Contains(rec.Body.String(), "fire") {
		t.Errorf("storage: %d %s", rec.Code, rec.Body.String())
	}
}

// mosaicForm is the editor's form for a mosaic with this list of photos.
func mosaicForm(slug, action string, photos any) url.Values {
	f := postForm("T-"+slug, slug, action)
	f.Set("kind", "mosaic")
	if s, ok := photos.(string); ok {
		f.Set("photos", s)
	} else {
		b, err := json.Marshal(photos)
		if err != nil {
			panic(err)
		}
		f.Set("photos", string(b))
	}
	return f
}

// formPhotos is the list the editor in rec starts with.
func formPhotos(t *testing.T, rec *httptest.ResponseRecorder) []models.Photo {
	t.Helper()
	m := regexp.MustCompile(`<textarea name="photos" hidden>([^<]*)</textarea>`).FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no photo list in the editor (%d):\n%s", rec.Code, rec.Body.String())
	}
	var photos []models.Photo
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &photos); err != nil {
		t.Fatal(err)
	}
	return photos
}

func (e *env) bySlug(slug string) *models.Post {
	e.t.Helper()
	p, err := e.posts.ForSite(e.siteA.ID).GetBySlug(slug)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestSaveMosaic(t *testing.T) {
	atPaths(t, func(t *testing.T, e *env, base string) {
		c := e.siteAdminCookie()
		a, b := e.addPhoto(1200, 900, c), e.addPhoto(600, 400, c)
		frame := media.Frame{X: 0.5, Y: 0, W: 0.5, H: 1}
		cut := readReply(t, e.crop(hostA, a.URL, frame, c)).photo()
		cut.Original = &models.Original{URL: a.URL, Small: a.Small, W: a.W, H: a.H, Crop: frame}
		cut.Caption = `"Quotes" & <tags>`
		b.Full = true
		want := []models.Photo{b, cut}

		if rec := e.do("POST", hostA, base+"/admin/posts", mosaicForm("trip", "publish", want), c); rec.Code != 303 {
			t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
		}
		p := e.bySlug("trip")
		if p == nil || p.Kind != models.KindMosaic || !p.Published || !reflect.DeepEqual(p.Photos, want) {
			t.Fatalf("saved %+v", p)
		}
		edit := base + "/admin/posts/" + itoa(p.ID)
		if got := formPhotos(t, e.do("GET", hostA, edit+"/edit", nil, c)); !reflect.DeepEqual(got, want) {
			t.Errorf("the editor has %+v", got)
		}
		// The type can't be changed afterwards, whatever the form says.
		form := mosaicForm("trip", "save", want[:1])
		form.Set("kind", "article")
		if rec := e.do("POST", hostA, edit, form, c); rec.Code != 303 {
			t.Fatalf("save: %d", rec.Code)
		}
		if p = e.bySlug("trip"); p.Kind != models.KindMosaic || !reflect.DeepEqual(p.Photos, want[:1]) {
			t.Errorf("saved %+v", p)
		}
		// An editor opened before this release, or another client: no list.
		form.Del("photos")
		form.Set("title", "Renamed")
		e.do("POST", hostA, edit, form, c)
		if p = e.bySlug("trip"); p.Title != "Renamed" || len(p.Photos) != 1 {
			t.Errorf("a form without a list: %+v", p)
		}
	})
}

func TestNewPostTypes(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	p := e.addPhoto(600, 400, c)
	// The new post form has the list for either type.
	form := mosaicForm("text", "save", []models.Photo{p})
	form.Set("kind", "article")
	e.do("POST", hostA, "/admin/posts", form, c)
	if got := e.bySlug("text"); got.Kind != models.KindArticle || got.Photos != nil {
		t.Errorf("article: %+v", got)
	}
	form = mosaicForm("odd", "save", "[]")
	form.Set("kind", "video")
	wantPage(t, e.do("POST", hostA, "/admin/posts", form, c), 200, "there is no type of post called")
	if e.bySlug("odd") != nil {
		t.Error("a post of an unknown type was saved")
	}
	e.do("POST", hostA, "/admin/posts", mosaicForm("empty", "save", "[]"), c)
	if got := e.bySlug("empty"); got == nil || got.Kind != models.KindMosaic || len(got.Photos) != 0 {
		t.Errorf("a mosaic without photos: %+v", got)
	}
}

// The list comes from a browser: what it says about files is checked.
func TestPhotoListIsChecked(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	good, other := e.addPhoto(1200, 900, c), e.addPhoto(1200, 800, c)
	half := media.Frame{W: 0.5, H: 1}
	cut := readReply(t, e.crop(hostA, other.URL, half, c)).photo()
	lost := "/media/ffffffffffffffff-x.jpg"
	lostCut := "/media/" + media.CropName("ffffffffffffffff-x.jpg", "jpg")
	e.put("a/"+strings.TrimPrefix(lostCut, "/media/"), testJPEG(t, 100, 100))
	e.put("b/0123456789abcdef-b.jpg", testJPEG(t, 100, 100))
	e.put("a/0123456789abcdef-broken.jpg", []byte("not a photo"))
	lies := func(change func(*models.Photo)) []models.Photo {
		p := good
		change(&p)
		return []models.Photo{good, p}
	}
	for _, tc := range []struct {
		name   string
		photos any
		msg    string
	}{
		{"another site's", lies(func(p *models.Photo) { p.URL = "/media/0123456789abcdef-b.jpg" }), "photo 2 isn't stored here any more"},
		{"missing", lies(func(p *models.Photo) { p.URL = "/media/ffffffffffffffff-x.jpg" }), "photo 2 isn't stored here any more"},
		{"a missing original", lies(func(p *models.Photo) {
			p.URL, p.Original = lostCut, &models.Original{URL: lost, Crop: media.Frame{W: 1, H: 1}}
		}), "photo 2 isn't stored here any more"},
		{"not a photo", lies(func(p *models.Photo) { p.URL = "/media/0123456789abcdef-broken.jpg" }), "photo 2 can't be read"},
		{"elsewhere", lies(func(p *models.Photo) { p.URL = "https://example.com/x.jpg" }), "the list of photos was damaged"},
		{"script", lies(func(p *models.Photo) { p.URL = "javascript:alert(1)" }), "the list of photos was damaged"},
		{"a kept upload", lies(func(p *models.Photo) { p.URL = "/media/0123456789abcdef--upload.jpg" }), "the list of photos was damaged"},
		{"original elsewhere", lies(func(p *models.Photo) {
			p.Original = &models.Original{URL: "//example.com/x.jpg", Crop: media.Frame{W: 1, H: 1}}
		}), "the list of photos was damaged"},
		{"crop outside", lies(func(p *models.Photo) {
			p.Original = &models.Original{URL: other.URL, Crop: media.Frame{X: 0.9, W: 1, H: 1}}
		}), "the list of photos was damaged"},
		{"not JSON", `[{"url":`, "the list of photos was damaged"},
		{"not a list", `{"url":"x"}`, "the list of photos was damaged"},
		{"null", `null`, "the list of photos was damaged"},
	} {
		rec := e.do("POST", hostA, "/admin/posts", mosaicForm("trip", "publish", tc.photos), c)
		if !strings.Contains(html.UnescapeString(rec.Body.String()), tc.msg) || rec.Code != 200 {
			t.Errorf("%s: %d, want the editor with %q", tc.name, rec.Code, tc.msg)
		}
		if body := rec.Body.String(); strings.Contains(body, "javascript:") || strings.Contains(body, "example.com/x.jpg") {
			t.Errorf("%s: the editor repeats the address", tc.name)
		}
		if got := formPhotos(t, rec); strings.Contains(tc.msg, "photo 2") && len(got) != 2 {
			t.Errorf("%s: the editor lost the list: %+v", tc.name, got)
		}
		if e.bySlug("trip") != nil {
			t.Fatalf("%s: saved", tc.name)
		}
	}

	// These are put right rather than refused.
	for _, tc := range []struct {
		name   string
		photos []models.Photo
		want   models.Photo
	}{
		{"sizes", lies(func(p *models.Photo) { p.W, p.H = 9999, -1 }), good},
		{"a caption of spaces", lies(func(p *models.Photo) { p.Caption = " \u00a0 " }), good},
		{"sizes of the original", lies(func(p *models.Photo) {
			*p = cut
			p.Original = &models.Original{URL: other.URL, Small: good.Small, W: -5, H: 1, Crop: half}
		}), models.Photo{URL: cut.URL, Small: cut.Small, W: 600, H: 800, Original: &models.Original{URL: other.URL, W: 1200, H: 800, Crop: half}}},
		{"another photo's original", lies(func(p *models.Photo) {
			p.Original = &models.Original{URL: other.URL, Crop: half}
		}), good},
		{"another photo's small copy", lies(func(p *models.Photo) { p.Small = other.Small }), models.Photo{URL: good.URL, W: 1200, H: 900}},
		{"a small copy elsewhere", lies(func(p *models.Photo) { p.Small = "https://example.com/x.jpg" }), models.Photo{URL: good.URL, W: 1200, H: 900}},
		{"a small copy that isn't there", []models.Photo{good, {URL: good.URL, Small: strings.Replace(good.Small, ".jpg", ".png", 1)}}, models.Photo{URL: good.URL, W: 1200, H: 900}},
	} {
		slug := strings.ReplaceAll(strings.ToLower(tc.name), " ", "-")
		slug = strings.ReplaceAll(slug, "'", "")
		// Alone, so that nothing is known about the photo from before.
		rec := e.do("POST", hostA, "/admin/posts", mosaicForm(slug, "save", tc.photos[1:]), c)
		p := e.bySlug(slug)
		if rec.Code != 303 || p == nil || !reflect.DeepEqual(p.Photos, []models.Photo{tc.want}) {
			t.Errorf("%s: %d, saved %+v, want %+v", tc.name, rec.Code, p, tc.want)
		}
	}
}

// What's known about a photo from the post doesn't depend on storage, so a
// caption can be fixed while that's down. A new photo can't be added then.
func TestSaveWhileStorageIsDown(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	a, b := e.addPhoto(1200, 900, c), e.addPhoto(1200, 800, c)
	e.do("POST", hostA, "/admin/posts", mosaicForm("trip", "save", []models.Photo{a}), c)
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	at := "/admin/posts/" + itoa(e.bySlug("trip").ID)
	a.Caption, a.W, a.Small = "new", 1, "/media/whatever"
	if rec := e.do("POST", hostA, at, mosaicForm("trip", "save", []models.Photo{a}), c); rec.Code != 303 {
		t.Errorf("caption: %d", rec.Code)
	}
	if p := e.bySlug("trip").Photos[0]; p.Caption != "new" || p.W != 1200 || p.Small == a.Small {
		t.Errorf("saved %+v", p)
	}
	rec := e.do("POST", hostA, at, mosaicForm("trip", "save", []models.Photo{a, b}), c)
	wantPage(t, rec, 200, "the photos couldn&#39;t be checked")
	if strings.Contains(rec.Body.String(), "fire") || len(e.bySlug("trip").Photos) != 1 || len(formPhotos(t, rec)) != 2 {
		t.Errorf("after a failed check: %s", rec.Body.String())
	}
}

// A save that's refused for another reason comes back with the list as it
// was sent.
func TestRefusedSaveKeepsPhotos(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	a, b := e.addPhoto(1200, 900, c), e.addPhoto(600, 400, c)
	a.Caption = "mine"
	want := []models.Photo{b, a}
	e.publish("taken", "Taken", "x")
	rec := e.do("POST", hostA, "/admin/posts", mosaicForm("taken", "save", want), c)
	wantPage(t, rec, 200, "already uses the slug", `value="mosaic" checked`)
	if got := formPhotos(t, rec); !reflect.DeepEqual(got, want) {
		t.Errorf("new post: the list came back as %+v", got)
	}

	p := e.publishMosaic(0, "trip", []models.Photo{a})
	at := "/admin/posts/" + itoa(p.ID)
	rec = e.do("POST", hostA, at, mosaicForm("taken", "save", want), c)
	wantPage(t, rec, 200, "already uses the slug")
	if got := formPhotos(t, rec); !reflect.DeepEqual(got, want) {
		t.Errorf("existing post: the list came back as %+v", got)
	}
	noList := mosaicForm("taken", "save", want)
	noList.Del("photos")
	if got := formPhotos(t, e.do("POST", hostA, at, noList, c)); !reflect.DeepEqual(got, []models.Photo{a}) {
		t.Errorf("a form without a list came back with %+v", got)
	}

	// Someone else saved in the meantime.
	base := editorBase(t, e.do("GET", hostA, at+"/edit", nil, c))
	theirs := e.post(p.ID)
	theirs.Photos[0].Caption = "theirs"
	if err := e.posts.ForSite(e.siteA.ID).UpdateContent(theirs); err != nil {
		t.Fatal(err)
	}
	form := mosaicForm("trip", "save", want)
	form.Set("base", base)
	rec = e.do("POST", hostA, at, form, c)
	if got := formPhotos(t, rec); rec.Code != 409 || !reflect.DeepEqual(got, want) {
		t.Errorf("conflict: %d with %+v", rec.Code, got)
	}
	if got := e.post(p.ID).Photos[0].Caption; got != "theirs" {
		t.Errorf("the caption is %q", got)
	}
	if got := e.do("POST", hostA, at, url.Values{"base": {base}, "slug": {"trip"}, "title": {"T"}, "action": {"save"}}, c); got.Code != 409 || formPhotos(t, got)[0].Caption != "theirs" {
		t.Errorf("conflict without a list: %d with %+v", got.Code, formPhotos(t, got))
	}
	// A damaged list must not count as having seen their change.
	form.Set("photos", "[{")
	rec = e.do("POST", hostA, at, form, c)
	if got := editorBase(t, rec); got != base {
		t.Errorf("the editor's version moved from %s to %s", base, got)
	}
}

func TestPendingMosaic(t *testing.T) {
	e := newEnv(t)
	u := e.member("w@x.io", models.RoleContributor, false)
	c := e.sessionFor(u)
	a := e.addPhoto(1200, 900, c)
	p := &models.Post{Kind: models.KindMosaic, Slug: "trip", Title: "Trip", Photos: []models.Photo{a}, Published: true, AuthorID: &u.ID}
	if err := e.posts.ForSite(e.siteA.ID).Create(p); err != nil {
		t.Fatal(err)
	}
	at := "/admin/posts/" + itoa(p.ID)
	base := editorBase(t, e.do("GET", hostA, at+"/edit", nil, c))

	frame := media.Frame{X: 0, Y: 0, W: 0.5, H: 1}
	cut := readReply(t, e.crop(hostA, a.URL, frame, c)).photo()
	cut.Original = &models.Original{URL: a.URL, Small: a.Small, W: a.W, H: a.H, Crop: frame}
	b := e.addPhoto(600, 400, c)
	want := []models.Photo{b, cut}
	form := mosaicForm("trip", "save", want)
	form.Set("base", base)
	if rec := e.do("POST", hostA, at, form, c); rec.Code != 303 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.post(p.ID).Photos; !reflect.DeepEqual(got, []models.Photo{a}) {
		t.Errorf("the post changed before its review: %+v", got)
	}
	rec := e.do("GET", hostA, at+"/edit", nil, c)
	if got := formPhotos(t, rec); !reflect.DeepEqual(got, want) {
		t.Errorf("the contributor's editor has %+v, want their changes", got)
	}
	// What their changes added is known too, storage or not.
	store := e.h.d.Media
	e.h.d.Media = brokenStore{err: errors.New("down")}
	want[0].Caption = "more"
	form = mosaicForm("trip", "save", want)
	form.Set("base", base)
	if rec := e.do("POST", hostA, at, form, c); rec.Code != 303 {
		t.Errorf("saving again: %d %s", rec.Code, rec.Body.String())
	}
	e.h.d.Media = store
	// A damaged list comes back with the version they started from.
	form.Set("photos", "[{")
	rec = e.do("POST", hostA, at, form, c)
	if !strings.Contains(rec.Body.String(), "the list of photos was damaged") || editorBase(t, rec) != base {
		t.Errorf("damaged: %d, base %s", rec.Code, editorBase(t, rec))
	}
	rev, err := e.posts.ForSite(e.siteA.ID).GetPending(p.ID)
	if err != nil || !reflect.DeepEqual(rev.Photos, want) {
		t.Fatalf("pending %+v, %v", rev, err)
	}
	if err := e.posts.ForSite(e.siteA.ID).PublishPending(p.ID, rev.UpdatedAt, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := e.post(p.ID).Photos; !reflect.DeepEqual(got, want) {
		t.Errorf("published %+v", got)
	}
}

// countingStore counts the files asked for.
type countingStore struct {
	media.Store
	opened atomic.Int64
}

func (s *countingStore) Open(ctx context.Context, key string) (*media.Object, error) {
	s.opened.Add(1)
	return s.Store.Open(ctx, key)
}

// Too long a list is refused before storage is asked about every entry, and
// a photo that's in it many times is looked up once.
func TestPhotoListLookups(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	a := e.addPhoto(1200, 900, c)
	store := &countingStore{Store: e.media}
	e.h.d.Media = store
	photos := make([]models.Photo, models.MaxPhotos+1)
	for i := range photos {
		photos[i] = a
	}
	rec := e.do("POST", hostA, "/admin/posts", mosaicForm("long", "save", photos), c)
	if n := store.opened.Load(); n != 0 || rec.Code != 200 || !strings.Contains(rec.Body.String(), "at most 500 photos") {
		t.Errorf("too many: %d, %d lookups", rec.Code, n)
	}
	rec = e.do("POST", hostA, "/admin/posts", mosaicForm("long", "save", photos[1:]), c)
	if n := store.opened.Load(); n != 2 || rec.Code != 303 {
		t.Errorf("as many as allowed: %d, %d lookups, want the photo's and its small copy's", rec.Code, n)
	}
}

// A list can be long: every caption at its limit still fits.
func TestLongPhotoList(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	a := e.addPhoto(600, 400, c)
	a.Caption = strings.Repeat("漢", models.MaxCaption)
	photos := make([]models.Photo, models.MaxPhotos)
	for i := range photos {
		photos[i] = a
	}
	if rec := e.do("POST", hostA, "/admin/posts", mosaicForm("long", "save", photos), c); rec.Code != 303 {
		t.Fatalf("%d", rec.Code)
	}
	if p := e.bySlug("long"); len(p.Photos) != models.MaxPhotos {
		t.Errorf("%d photos", len(p.Photos))
	}
}

// Articles' editor is as it was.
func TestArticleEditorHasNoPhotos(t *testing.T) {
	e := newEnv(t)
	c := e.siteAdminCookie()
	p := e.publish("text", "Text", "words")
	body := e.do("GET", hostA, "/admin/posts/"+itoa(p.ID)+"/edit", nil, c).Body.String()
	for _, s := range []string{"photos", "mosaic", `name="kind"`} {
		if strings.Contains(body, s) {
			t.Errorf("an article's editor has %q", s)
		}
	}
}
