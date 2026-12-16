package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// What one member can make the server do, on purpose or not.

// live serves e over a real connection, with the server's own time limits.
func (e *env) live() *httptest.Server {
	s := httptest.NewUnstartedServer(e.router)
	s.Config.ReadTimeout, s.Config.WriteTimeout = 5*time.Second, 10*time.Second // as in server.New
	s.Start()
	e.t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

// uploadBody is a form with data as its file.
func uploadBody(data []byte) (contentType string, body []byte) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	w, _ := mw.CreateFormFile("file", "photo.jpg")
	w.Write(data)
	mw.Close()
	return mw.FormDataContentType(), b.Bytes()
}

// request starts a POST by hand, so that a test can leave it unfinished.
func (e *env) request(s *httptest.Server, path, contentType string, length int, c *http.Cookie) net.Conn {
	e.t.Helper()
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "POST %s%s HTTP/1.1\r\nHost: %s\r\nCookie: %s=%s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", e.base(hostA), path, hostA, c.Name, c.Value, contentType, length)
	return conn
}

// A list of nothing takes 80 times its size in memory once it's read.
func TestHugePhotoList(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	for _, item := range []string{"0", "{}", `{"original":{}}`} {
		list := "[" + strings.Repeat(item+",", 4<<20/(len(item)+1)) + item + "]"
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		rec := e.do("POST", hostA, e.base(hostA)+"/admin/posts", mosaicForm("t", "save", list), c)
		runtime.ReadMemStats(&after)
		if rec.Code != http.StatusOK || e.bySlug("t") != nil {
			t.Errorf("%s…: %d", item, rec.Code)
		}
		// The form itself is copied a few times on its way.
		if took := after.TotalAlloc - before.TotalAlloc; took > 100<<20 {
			t.Errorf("%s…: took %d MB", item, took>>20)
		}
	}
}

func TestPhotoListSyntax(t *testing.T) {
	for _, c := range []struct {
		raw string
		n   int // -1: refused
	}{
		{"[]", 0},
		{` [ {"url":"a"} , {"url":"b"} ] `, 2},
		{"null", -1},
		{"{}", -1},
		{"[", -1},
		{`[{"url":"a"}`, -1},
		{`[{"url":"a"}] x`, -1},
		{"[1]", -1},
		{"[" + strings.Repeat("{},", 5000) + "{}]", shownPhotos},
	} {
		photos, err := readPhotoList(c.raw)
		if c.n < 0 && err == nil || c.n >= 0 && (err != nil || photos == nil || len(photos) != c.n) {
			t.Errorf("%.40s: %d photos, %v", c.raw, len(photos), err)
		}
	}
}

// Forms have an end, whatever their encoding.
func TestEndlessForms(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	p := e.addPhoto(1200, 900, c)
	post := e.publish("p", "P", "x")
	for _, path := range []string{"/admin/photos/crop", "/admin/posts", "/admin/posts/" + itoa(post.ID)} {
		body := &endless{start: []byte("--x\r\nContent-Disposition: form-data; name=\"url\"\r\n\r\n" + p.URL + "\r\n--x\r\nContent-Disposition: form-data; name=\"f\"; filename=\"f\"\r\n\r\n")}
		r := httptest.NewRequest("POST", e.base(hostA)+path, body)
		r.Host = hostA
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		r.AddCookie(c)
		e.router.ServeHTTP(httptest.NewRecorder(), r)
		if body.read > 12<<20 {
			t.Errorf("%s: read %d MB", path, body.read>>20)
		}
	}
}

// endless is start and then nothing but zeros, for 64 MB.
type endless struct {
	start []byte
	read  int
}

func (b *endless) Read(p []byte) (int, error) {
	if b.read > 64<<20 {
		return 0, io.EOF
	}
	n := len(p)
	if len(b.start) > 0 {
		n = copy(p, b.start)
		b.start = b.start[n:]
	} else {
		clear(p)
	}
	b.read += n
	return n, nil
}

// One person's photos can't take all the places in the queue: the third has
// to wait outside until one of the others is done.
func TestTwoImagesAtATimeEach(t *testing.T) {
	e := newEnv(t)
	s := e.live()
	c := e.contributor()
	other := e.sessionFor(e.member("other@example.com", models.RoleContributor, false))
	photo := e.addPhoto(1200, 900, c)
	contentType, body := uploadBody(testJPEG(t, 30, 20))

	var slow []net.Conn
	for _, path := range []string{"/admin/photos", "/admin/media"} {
		conn := e.request(s, path, contentType, len(body), c)
		conn.Write(body[:len(body)/2])
		slow = append(slow, conn)
	}
	time.Sleep(300 * time.Millisecond)

	send := func(path, contentType string, body []byte, c *http.Cookie) chan int {
		status := make(chan int, 1)
		go func() {
			r, _ := http.NewRequest("POST", s.URL+e.base(hostA)+path, bytes.NewReader(body))
			r.Host = hostA
			r.Header.Set("Content-Type", contentType)
			r.AddCookie(c)
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
		return status
	}
	crop := url.Values{"url": {photo.URL}, "x": {"0"}, "y": {"0"}, "w": {"0.5"}, "h": {"0.5"}}
	waiting := []chan int{
		send("/admin/photos", contentType, body, c),
		send("/admin/photos/crop", "application/x-www-form-urlencoded", []byte(crop.Encode()), c),
	}
	select {
	case got := <-send("/admin/photos", contentType, body, other):
		if got != http.StatusCreated {
			t.Errorf("someone else's photo: %d", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("someone else's photo had to wait")
	}
	for i, w := range waiting {
		select {
		case got := <-w:
			t.Errorf("request %d didn't wait: %d", i+3, got)
		default:
		}
	}
	for _, conn := range slow {
		conn.Close()
	}
	for i, w := range waiting {
		select {
		case got := <-w:
			if got != http.StatusCreated {
				t.Errorf("request %d after its wait: %d", i+3, got)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("request %d never had its turn", i+3)
		}
	}
	for range 50 {
		if e.waitingPeople() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("%d people are still in the list", e.waitingPeople())
}

func (e *env) waitingPeople() int {
	e.h.images.mu.Lock()
	defer e.h.images.mu.Unlock()
	return len(e.h.images.lines)
}

// Nobody waits for the answer to an upload whose sender is gone.
func TestUploadOfSomeoneGone(t *testing.T) {
	e := newEnv(t)
	s := e.live()
	c := e.contributor()
	contentType, body := uploadBody(testJPEG(t, 30, 20))

	// Keep the queue busy until the sender is gone.
	busy, done := make(chan bool), make(chan error, 1)
	go func() {
		_, err := media.Crop(t.Context(), func() ([]byte, error) { <-busy; return nil, errors.New("enough") }, media.Frame{W: 1, H: 1})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	before := len(e.stored("a/"))
	// All of the image is there, but not the end of the form.
	conn := e.request(s, "/admin/media", contentType, len(body)+1, c)
	conn.Write(body)
	// And one with all of it.
	whole := e.request(s, "/admin/media", contentType, len(body), c)
	whole.Write(body)
	time.Sleep(300 * time.Millisecond)
	conn.Close()
	whole.Close()
	time.Sleep(300 * time.Millisecond)
	close(busy)
	<-done
	time.Sleep(500 * time.Millisecond)
	if n := len(e.stored("a/")) - before; n != 0 {
		t.Errorf("%d images were stored for nobody", n)
	}
}

// The review page calls a photo cropped if its form says what it's a crop
// of. It has to be true.
func TestOnlyCropsAreCalledCrops(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	a, b := e.addPhoto(1200, 900, c), e.addPhoto(1000, 800, c)
	frame := media.Frame{W: 0.5, H: 0.5}
	cut := readReply(t, e.crop(hostA, a.URL, frame, c)).photo()
	of := func(p models.Photo) *models.Original {
		return &models.Original{URL: p.URL, Small: p.Small, W: p.W, H: p.H, Crop: frame}
	}
	mine, notMine, unrelated := cut, cut, b
	mine.Original, notMine.Original, unrelated.Original = of(a), of(b), of(a)
	list := []models.Photo{mine, notMine, unrelated}
	if rec := e.do("POST", hostA, e.base(hostA)+"/admin/posts", mosaicForm("trip", "save", list), c); rec.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", rec.Code)
	}
	got := e.bySlug("trip").Photos
	if len(got) != 3 || got[0].Original == nil || got[1].Original != nil || got[2].Original != nil {
		t.Errorf("saved %+v", got)
	}
}

// An upload takes about its own size, not several times that while it grows:
// it arrives while another image has the memory.
func TestUploadIsReadInOnePiece(t *testing.T) {
	e := newEnv(t)
	c := e.contributor()
	contentType, body := uploadBody(make([]byte, 10<<20))
	r := httptest.NewRequest("POST", e.base(hostA)+"/admin/photos", bytes.NewReader(body))
	r.Host = hostA
	r.Header.Set("Content-Type", contentType)
	r.AddCookie(c)
	rec := httptest.NewRecorder()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	e.router.ServeHTTP(rec, r)
	runtime.ReadMemStats(&after)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("%d, want 415", rec.Code)
	}
	if took := after.TotalAlloc - before.TotalAlloc; took > 12<<20 {
		t.Errorf("reading 10 MB took %d MB", took>>20)
	}
}
