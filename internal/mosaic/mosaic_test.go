package mosaic

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/nod/ntx/internal/models"
)

func photo(id string, w, h int) models.Photo {
	return models.Photo{URL: "/media/" + id + "-x.jpg", Small: "/media/" + id + "--small.jpg", W: w, H: h}
}

// tags is every tag called name in html, with its attributes.
func tags(html, name string) []string {
	return regexp.MustCompile(`<`+name+`\b[^>]*>`).FindAllString(html, -1)
}

func lacks(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Errorf("%q is in\n%s", p, s)
		}
	}
}

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q isn't in\n%s", p, s)
		}
	}
}

func TestHTML(t *testing.T) {
	a, b, c, d := photo("aaaaaaaaaaaaaaaa", 2048, 1536), photo("bbbbbbbbbbbbbbbb", 1000, 1500), photo("cccccccccccccccc", 4096, 1000), photo("dddddddddddddddd", 600, 400)
	b.Caption = `A "dog" & <b>cat</b>`
	b.Original = &models.Original{URL: "/media/eeeeeeeeeeeeeeee-secret.jpg", Small: "/media/eeeeeeeeeeeeeeee--small.jpg", W: 1, H: 1}
	c.Full = true
	d.Small = ""
	got := string(HTML([]models.Photo{a, b, c, d}, "/posts"))

	figures := strings.Split(got, "<figure")[1:]
	if len(figures) != 4 {
		t.Fatalf("%d figures in\n%s", len(figures), got)
	}
	// Nobody described the first one: no alt text, but the link has a name.
	has(t, figures[0], ` class="ntx-photo"`, `--r:1.3333`, `<a href="/posts/media/aaaaaaaaaaaaaaaa-x.jpg" aria-label="Photo 1 of 4">`,
		`src="/posts/media/aaaaaaaaaaaaaaaa--small.jpg"`, `width="2048" height="1536"`, `alt=""`)
	lacks(t, figures[0], "figcaption", "srcset", "lazy") // it's at the top
	// A caption is the link's name, so it's hidden where it would repeat it.
	const caption = `A &#34;dog&#34; &amp; &lt;b&gt;cat&lt;/b&gt;`
	has(t, figures[1], `alt="`+caption+`"`, `<figcaption aria-hidden="true"><span>`+caption+`</span></figcaption>`, `loading="lazy"`)
	lacks(t, figures[1], "aria-label", "srcset")
	// Only as wide as the page is the small one too small.
	has(t, figures[2], `class="ntx-photo ntx-full"`, `srcset="/posts/media/cccccccccccccccc--small.jpg 2621w, /posts/media/cccccccccccccccc-x.jpg 4096w"`, `sizes="auto, 100vw"`)
	has(t, figures[3], `src="/posts/media/dddddddddddddddd-x.jpg"`)

	lacks(t, got, "eeeeeeeeeeeeeeee", "secret")
	has(t, got, `<link rel="stylesheet" href="/posts/media/mosaic.css?v=`, `<script src="/posts/media/mosaic.js?v=`, `defer`)
	if n := len(tags(got, "img")); n != 4 {
		t.Errorf("%d images", n)
	}
	lacks(t, string(HTML([]models.Photo{a}, "")), "/posts")
}

// With nothing to show there's nothing to load.
func TestHTMLWithoutPhotos(t *testing.T) {
	for _, photos := range [][]models.Photo{nil, {}} {
		if got := HTML(photos, ""); got != "" {
			t.Errorf("HTML of no photos = %q", got)
		}
	}
}

func TestHTMLFullWidthFirst(t *testing.T) {
	a := photo("aaaaaaaaaaaaaaaa", 4096, 1000)
	a.Full = true
	// "auto" only works on an image that's loaded later.
	got := string(HTML([]models.Photo{a}, ""))
	has(t, got, `sizes="100vw"`)
	lacks(t, got, "lazy", "auto")
	// Without a small copy there's nothing to choose from.
	a.Small = ""
	lacks(t, string(HTML([]models.Photo{a}, "")), "srcset")
}

// On phones, two neighbours share a row if both stay large enough, and
// their shares of it make them equally high.
func TestPhoneRows(t *testing.T) {
	for _, c := range []struct {
		name   string
		ratios []float64
		full   int // this one is full width; -1: none
		want   string
	}{
		{"landscape and portrait", []float64{1.4, 0.7}, -1, "0.6666 0.3333"},
		{"two landscapes", []float64{1.5, 1.5}, -1, "- -"},
		{"three portraits", []float64{0.75, 0.75, 0.75}, -1, "0.5000 0.5000 -"},
		{"alone, then two", []float64{2, 1, 1}, -1, "- 0.5000 0.5000"},
		{"two, then alone", []float64{1, 1, 2}, -1, "0.5000 0.5000 -"},
		{"full width between", []float64{1, 1, 1}, 1, "- - -"},
		{"full width first", []float64{1, 1, 1}, 0, "- 0.5000 0.5000"},
		{"narrow enough to be higher than the screen", []float64{0.25, 0.25}, -1, "- -"},
		{"just not", []float64{0.3, 0.3}, -1, "0.5000 0.5000"},
	} {
		photos := make([]models.Photo, len(c.ratios))
		for i, r := range c.ratios {
			photos[i] = photo("aaaaaaaaaaaaaaaa", int(r*1000), 1000)
			photos[i].Full = i == c.full
		}
		var got []string
		for _, f := range tags(string(HTML(photos, "")), "figure") {
			if m := regexp.MustCompile(`--p:([0-9.]+)`).FindStringSubmatch(f); m != nil {
				got = append(got, m[1])
			} else {
				got = append(got, "-")
			}
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %s, want %s", c.name, s, c.want)
		}
	}
}

// What a theme's own template gets.
func TestPhotos(t *testing.T) {
	a, b := photo("aaaaaaaaaaaaaaaa", 2048, 1536), photo("bbbbbbbbbbbbbbbb", 600, 400)
	a.Caption, a.Full, b.Small = "c", true, ""
	got := Photos([]models.Photo{a, b}, "/posts")
	want := []Photo{
		{URL: "/posts/media/aaaaaaaaaaaaaaaa-x.jpg", Small: "/posts/media/aaaaaaaaaaaaaaaa--small.jpg", Width: 2048, Height: 1536, Caption: "c", Full: true},
		{URL: "/posts/media/bbbbbbbbbbbbbbbb-x.jpg", Small: "/posts/media/bbbbbbbbbbbbbbbb-x.jpg", Width: 600, Height: 400},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

func TestAssets(t *testing.T) {
	page := string(HTML([]models.Photo{photo("aaaaaaaaaaaaaaaa", 3, 2)}, ""))
	for name, ct := range map[string]string{"mosaic.css": "text/css; charset=utf-8", "mosaic.js": "text/javascript; charset=utf-8"} {
		a, ok := Asset(name)
		if !ok || len(a.Data) == 0 || a.Type != ct {
			t.Errorf("%s: %v, %d bytes of %q", name, ok, len(a.Data), a.Type)
		}
		has(t, page, "/media/"+name+"?v="+a.Version+`"`)
	}
	for _, name := range []string{"", "mosaic.go", "mosaic_test.go", "../mosaic.css"} {
		if _, ok := Asset(name); ok {
			t.Errorf("%q is served", name)
		}
	}
}
