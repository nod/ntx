// Package mosaic is what visitors see of a mosaic: its HTML, and the style
// sheet and script that go with it. Every theme shows them the same way, so
// they're ntx's own rather than the theme's.
package mosaic

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"math"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

//go:embed mosaic.css mosaic.js
var files embed.FS

// File is one of the mosaic's two assets.
type File struct {
	Name, Type string
	Data       []byte
	// Version changes when Data does. Pages ask for the asset with ?v= and
	// this, so browsers can keep it for good.
	Version string
}

// Assets is the style sheet and the script, served as /media/<name>:
// /media/ is ntx's own wherever a site is, and no image can have these
// names.
var Assets = []File{load("mosaic.css", "text/css; charset=utf-8"), load("mosaic.js", "text/javascript; charset=utf-8")}

func load(name, typ string) File {
	data, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(data)
	return File{Name: name, Type: typ, Data: data, Version: hex.EncodeToString(sum[:6])}
}

// Asset is the asset with this name.
func Asset(name string) (File, bool) {
	for _, f := range Assets {
		if f.Name == name {
			return f, true
		}
	}
	return File{}, false
}

// Photo is one photo as a theme's own template gets it. Its addresses are
// ready to use. What it was cropped from isn't here, so a theme can't give
// that away.
type Photo struct {
	URL string
	// Small is for showing the photo among others. It's URL if the photo
	// has no small copy.
	Small         string
	Width, Height int // of URL; Small has the same shape
	Caption       string
	Full          bool
}

// Photos is a post's photos for a theme's template, on a site served under
// base.
func Photos(photos []models.Photo, base string) []Photo {
	out := make([]Photo, len(photos))
	for i, p := range photos {
		out[i] = Photo{URL: base + p.URL, Small: base + p.Thumb(), Width: p.W, Height: p.H, Caption: p.Caption, Full: p.Full}
	}
	return out
}

// tile is a Photo with what its HTML needs.
type tile struct {
	Photo
	N, Of int
	Style template.CSS
	// SmallWidth is Small's width if the browser should choose between the
	// two copies, else 0.
	SmallWidth int
}

// The images come with their size, so nothing moves while they load. The
// first one is likely visible at once; the others wait until they nearly
// are.
var page = template.Must(template.New("").Parse(`<link rel="stylesheet" href="{{.CSS}}">
<div class="ntx-mosaic">
{{- range .Tiles}}
<figure class="ntx-photo{{if .Full}} ntx-full{{end}}" style="{{.Style}}"><a href="{{.URL}}"{{if not .Caption}} aria-label="Photo {{.N}} of {{.Of}}"{{end}}><img src="{{.Small}}"
{{- if .SmallWidth}} srcset="{{.Small}} {{.SmallWidth}}w, {{.URL}} {{.Width}}w" sizes="{{if gt .N 1}}auto, {{end}}100vw"{{end}} width="{{.Width}}" height="{{.Height}}" alt="{{.Caption}}"{{if gt .N 1}} loading="lazy"{{end}}></a>
{{- if .Caption}}<figcaption aria-hidden="true"><span>{{.Caption}}</span></figcaption>{{end}}</figure>
{{- end}}
</div>
<script src="{{.JS}}" defer></script>
`))

// HTML is the photos of a mosaic on a site served under base, with the
// assets they need. It's empty if there are none.
func HTML(photos []models.Photo, base string) template.HTML {
	if len(photos) == 0 {
		return ""
	}
	tiles := make([]tile, len(photos))
	shares := phoneShares(photos)
	for i, p := range Photos(photos, base) {
		t := tile{Photo: p, N: i + 1, Of: len(photos)}
		style := fmt.Sprintf("--r:%.4f", ratio(photos[i]))
		if shares[i] != 0 {
			style += fmt.Sprintf(";--p:%.4f", shares[i])
		}
		t.Style = template.CSS(style)
		if p.Full && p.Small != p.URL {
			t.SmallWidth = p.Width * media.SmallHeight / p.Height
		}
		tiles[i] = t
	}
	address := func(a File) string { return base + "/media/" + a.Name + "?v=" + a.Version }
	var buf bytes.Buffer
	err := page.Execute(&buf, map[string]any{"CSS": address(Assets[0]), "JS": address(Assets[1]), "Tiles": tiles})
	if err != nil { // only if the template is wrong
		panic(err)
	}
	return template.HTML(buf.String())
}

// ratio is a photo's width over its height.
func ratio(p models.Photo) float64 {
	if p.W <= 0 || p.H <= 0 {
		return 1
	}
	return float64(p.W) / float64(p.H)
}

// maxPhonePair is how wide two photos of the same height may be together, in
// heights, to share a row on a phone. At 2.2 they're about 175 px high on a
// 390 px screen.
const maxPhonePair = 2.2

// minPhonePair is how narrow they may be together. Below that, the two would
// be higher than the screen, while alone they're kept within it.
const minPhonePair = 0.6

// phoneShares decides the rows on phones: each photo's share of its row's
// width, or 0 if it has one to itself. Style sheets can't look at a
// neighbour's shape, so this can't be left to them.
func phoneShares(photos []models.Photo) []float64 {
	shares := make([]float64, len(photos))
	for i := 0; i+1 < len(photos); i++ {
		a, b := photos[i], photos[i+1]
		sum := ratio(a) + ratio(b)
		if a.Full || b.Full || sum > maxPhonePair || sum < minPhonePair {
			continue
		}
		// Rounded down, or the two could be a hair too wide for the row.
		share := func(p models.Photo) float64 { return math.Floor(ratio(p)/sum*1e4) / 1e4 }
		shares[i], shares[i+1] = share(a), share(b)
		i++
	}
	return shares
}
