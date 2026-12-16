package handlers

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// postMultipart sends a multipart POST to /admin/media on host; build
// writes the form's parts.
func (e *env) postMultipart(host string, build func(*multipart.Writer), c *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.postMultipartTo(host, "/admin/media", build, c)
}

func (e *env) postMultipartTo(host, path string, build func(*multipart.Writer), c *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	build(mw)
	if err := mw.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, e.base(host)+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Host = host
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// upload sends data as the form's "file" field, named filename.
func (e *env) upload(host, filename string, data []byte, c *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.postMultipart(host, func(mw *multipart.Writer) {
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			e.t.Fatal(err)
		}
		fw.Write(data)
	}, c)
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngClaiming is a PNG whose header claims an RGBA w×h at the given bit
// depth, with no image data.
func pngClaiming(w, h uint32, depth byte) []byte {
	chunk := func(typ string, data []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
		b = append(append(b, typ...), data...)
		return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
	}
	ihdr := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, w), h)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, chunk("IHDR", append(ihdr, depth, 6, 0, 0, 0))...)
	return append(out, chunk("IEND", nil)...)
}

// brokenStore fails every call with err.
type brokenStore struct {
	media.Store
	err error
}

func (b brokenStore) Put(context.Context, string, io.Reader, int64, string) error { return b.err }
func (b brokenStore) Open(context.Context, string) (*media.Object, error)         { return nil, b.err }
func (b brokenStore) List(context.Context, string, func(string) error) error      { return b.err }
func (b brokenStore) DeletePrefix(context.Context, string) error                  { return b.err }

// stored lists the keys in the env's media store under prefix.
func (e *env) stored(prefix string) []string {
	e.t.Helper()
	var keys []string
	if err := e.media.List(context.Background(), prefix, func(k string) error {
		keys = append(keys, k)
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	return keys
}

// readStored returns the bytes stored at key.
func (e *env) readStored(key string) []byte {
	e.t.Helper()
	obj, err := e.media.Open(context.Background(), key)
	if err != nil {
		e.t.Fatalf("opening %s: %v", key, err)
	}
	defer obj.Content.Close()
	b, err := io.ReadAll(obj.Content)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

type uploadReply struct {
	URL   string `json:"url"`
	Alt   string `json:"alt"`
	Error string `json:"error"`
}

func decodeReply(t *testing.T, rec *httptest.ResponseRecorder) uploadReply {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var r uploadReply
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
	return r
}

// contributor is a site A contributor without can-publish, signed in.
func (e *env) contributor() *http.Cookie {
	e.t.Helper()
	return e.sessionFor(e.member("writer@example.com", models.RoleContributor, false))
}

func TestMediaUploadStoresUnderSite(t *testing.T) {
	e := newEnv(t)
	img := testJPEG(t, 100, 100)
	rec := e.upload(hostA, "My Cat.JPG", img, e.contributor())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	r := decodeReply(t, rec)
	if !regexp.MustCompile(`^/media/[0-9a-f]{16}-my-cat\.jpg$`).MatchString(r.URL) {
		t.Errorf("url = %q", r.URL)
	}
	if r.Alt != "My Cat" {
		t.Errorf("alt = %q, want \"My Cat\"", r.Alt)
	}
	if got := e.readStored("a/" + strings.TrimPrefix(r.URL, "/media/")); !bytes.Equal(got, img) {
		t.Error("stored bytes differ from the upload")
	}
}

func TestMediaUploadAuth(t *testing.T) {
	e := newEnv(t)
	img := testJPEG(t, 10, 10)

	rec := e.upload(hostA, "x.jpg", img, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("signed out: %d to %q, want 303 to /admin/login", rec.Code, rec.Header().Get("Location"))
	}

	u := e.member("gone@example.com", models.RoleContributor, true)
	c := e.sessionFor(u)
	if err := e.mems.Remove(u.ID, e.siteA.ID); err != nil {
		t.Fatal(err)
	}
	if rec := e.upload(hostA, "x.jpg", img, c); rec.Code == http.StatusCreated {
		t.Error("a removed member could still upload")
	}
	if keys := e.stored("a/"); len(keys) != 0 {
		t.Errorf("stored %q", keys)
	}
}

func TestMediaUploadRejects(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	check := func(name string, rec *httptest.ResponseRecorder, status int, msg string) {
		t.Helper()
		if rec.Code != status {
			t.Errorf("%s: status %d, want %d (body %s)", name, rec.Code, status, rec.Body.String())
			return
		}
		if r := decodeReply(t, rec); r.Error != msg {
			t.Errorf("%s: error %q, want %q", name, r.Error, msg)
		}
	}
	const wrongType = "Only JPEG, PNG, GIF and WebP images can be uploaded."

	check("svg", e.upload(hostA, "x.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), c),
		http.StatusUnsupportedMediaType, wrongType)
	check("html named .jpg", e.upload(hostA, "x.jpg", []byte(`<html><script>alert(1)</script></html>`), c),
		http.StatusUnsupportedMediaType, wrongType)
	check("text", e.upload(hostA, "x.png", []byte("hello"), c),
		http.StatusUnsupportedMediaType, wrongType)

	e.h.d.MaxUploadBytes = 1 << 20
	big := append(testJPEG(t, 10, 10), make([]byte, 1<<20)...)[:1<<20+1]
	check("too big", e.upload(hostA, "big.jpg", big, c),
		http.StatusRequestEntityTooLarge, "That image is larger than 1 MB.")
	e.h.d.MaxUploadBytes = 20 << 20

	check("no file", e.postMultipart(hostA, func(mw *multipart.Writer) { mw.WriteField("other", "x") }, c),
		http.StatusBadRequest, "No image was sent.")
	check("truncated", e.upload(hostA, "cut.jpg", testJPEG(t, 4000, 3000)[:2000], c),
		http.StatusBadRequest, "That image couldn't be read.")
	check("truncated small", e.upload(hostA, "cut-small.jpg", testJPEG(t, 1000, 1000)[:2000], c),
		http.StatusBadRequest, "That image couldn't be read.")
	check("too costly to decode", e.upload(hostA, "deep.png", pngClaiming(7000, 7000, 16), c),
		http.StatusRequestEntityTooLarge, "That image is too large to process. Try a smaller copy of it.")
	check("too many pixels", e.upload(hostA, "huge.png", pngClaiming(10000, 10000, 8), c),
		http.StatusRequestEntityTooLarge, "That image is too large (over 80 megapixels).")

	if keys := e.stored("a/"); len(keys) != 0 {
		t.Errorf("stored %q", keys)
	}
}

// Review Focus 5: the platform host has no site, so nothing can be stored.
func TestMediaUploadPlatformHost(t *testing.T) {
	e := newEnv(t)
	rec := e.upload(platformHost, "x.jpg", testJPEG(t, 10, 10), e.login(platformHost))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
	entries, err := os.ReadDir(e.mediaRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("media root holds %d entries, want none", len(entries))
	}
}

func TestMediaUploadStorageFailure(t *testing.T) {
	e := newEnv(t)
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	rec := e.upload(hostA, "x.jpg", testJPEG(t, 10, 10), e.contributor())
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "The image couldn't be stored.") || strings.Contains(body, "bucket on fire") {
		t.Errorf("body %q", body)
	}
}

// get sends a GET on host with extra headers.
func (e *env) get(host, path string, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// put stores data at key directly in the env's media store.
func (e *env) put(key string, data []byte) {
	e.t.Helper()
	if err := e.media.Put(context.Background(), key, bytes.NewReader(data), int64(len(data)), "image/jpeg"); err != nil {
		e.t.Fatal(err)
	}
}

// uploaded uploads a small JPEG to site A and returns its URL and bytes.
func (e *env) uploaded() (string, []byte) {
	e.t.Helper()
	img := testJPEG(e.t, 40, 30)
	rec := e.upload(hostA, "cat.jpg", img, e.contributor())
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	return decodeReply(e.t, rec).URL, img
}

func TestMediaServes(t *testing.T) {
	e := newEnv(t)
	url, img := e.uploaded()

	rec := e.get(hostA, url, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), img) {
		t.Error("body differs from the upload")
	}

	rec = e.get(hostA, url, map[string]string{"Range": "bytes=0-9"})
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 10 {
		t.Errorf("range: status %d, %d bytes; want 206 and 10", rec.Code, rec.Body.Len())
	}
}

func TestMediaNotFound(t *testing.T) {
	e := newEnv(t)
	url, _ := e.uploaded()
	e.put("b/0123456789abcdef-cat.jpg", []byte("site b's"))

	for _, c := range []struct{ host, path string }{
		{hostA, "/media/0123456789abcdef-missing.jpg"},
		{hostA, "/media/..%2F..%2Fetc%2Fpasswd"},
		{hostA, "/media/x.jpg"},
		{hostA, "/media/0123456789abcdef-cat.svg"},
		{hostA, "/media/0123456789abcdef-cat.jpg"}, // only site b has it
		{platformHost, url},
	} {
		if rec := e.get(c.host, c.path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s%s: status %d, want 404", c.host, c.path, rec.Code)
		}
	}
}

func TestMediaStorageErrorIs502(t *testing.T) {
	e := newEnv(t)
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	rec := e.get(hostA, "/media/0123456789abcdef-cat.jpg", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "bucket on fire") {
		t.Error("the storage error reached the response")
	}
}

func TestDeleteSiteDeletesImages(t *testing.T) {
	e := newEnv(t)
	e.put("a/0123456789abcdef-x.jpg", []byte("a's"))
	e.put("b/0123456789abcdef-y.jpg", []byte("b's"))
	c := e.login(platformHost)

	form := e.do(http.MethodGet, platformHost, "/admin/platform/sites/a/delete", nil, c)
	if !strings.Contains(form.Body.String(), "sessions and images") {
		t.Error("the delete page doesn't say images are deleted too")
	}

	rec := e.do(http.MethodPost, platformHost, "/admin/platform/sites/a/delete", url.Values{"confirm": {"a"}}, c)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("delete: status %d, body %s", rec.Code, rec.Body.String())
	}
	if _, err := e.media.Open(context.Background(), "a/0123456789abcdef-x.jpg"); !errors.Is(err, media.ErrNotFound) {
		t.Errorf("site a's image after delete: %v, want ErrNotFound", err)
	}
	if got := e.readStored("b/0123456789abcdef-y.jpg"); string(got) != "b's" {
		t.Errorf("site b's image = %q", got)
	}
}

func TestDeleteSiteSurvivesImageDeleteFailure(t *testing.T) {
	e := newEnv(t)
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	rec := e.do(http.MethodPost, platformHost, "/admin/platform/sites/a/delete", url.Values{"confirm": {"a"}}, e.login(platformHost))
	if rec.Code != http.StatusSeeOther {
		t.Errorf("status %d, want 303", rec.Code)
	}
	if e.storedSite("a") != nil {
		t.Error("site a still exists")
	}
}

func TestGenerateCopiesImages(t *testing.T) {
	e := newEnv(t)
	e.put("a/0123456789abcdef-x.jpg", []byte("img-a"))
	e.put("b/0123456789abcdef-y.jpg", []byte("img-b"))
	out := t.TempDir()
	if err := e.h.Generate(out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, "a", "media", "0123456789abcdef-x.jpg"))
	if err != nil || string(got) != "img-a" {
		t.Errorf("a's image in the export: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(out, "a", "media", "0123456789abcdef-y.jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("b's image leaked into a's export: %v", err)
	}
}

func TestEditorOffersImageUpload(t *testing.T) {
	e := newEnv(t)
	rec := e.do(http.MethodGet, hostA, "/admin/posts/new", nil, e.contributor())
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-upload="/admin/media"`,
		`type="file"`,
		`accept="image/jpeg,image/png,image/gif,image/webp"`,
		`id="upload-error"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("editor lacks %s", want)
		}
	}
}

func TestGenerateFailsOnImageError(t *testing.T) {
	e := newEnv(t)
	e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}
	if err := e.h.Generate(t.TempDir()); err == nil {
		t.Error("Generate succeeded with a broken image store")
	}
}
