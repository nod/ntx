package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/nod/ntx/internal/auth"
	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// PhotoUpload stores one photo for a mosaic, with its small copy. If the
// photo had to be shrunk, the upload is kept as well, for sharper crops.
func (h *Handler) PhotoUpload(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		done, err := h.images.take(r.Context(), auth.ActorFrom(r).User.ID)
		if err != nil {
			return // they're gone
		}
		defer done()
		data, filename, uerr := h.receiveUpload(w, r)
		if uerr != nil {
			uerr.write(w)
			return
		}
		p, err := media.PreparePhoto(r.Context(), data)
		if err != nil {
			imageError(site, err).write(w)
			return
		}
		if !p.Shrunk {
			data = nil
		}
		h.storePhoto(w, r, site, media.NewName(filename, p.Large.Ext), p, data)
	})
}

var (
	errPhotoGone = &uploadError{http.StatusNotFound, "That photo isn't stored here any more."}
	errBadFrame  = &uploadError{http.StatusBadRequest, "That part of the photo can't be used."}
	errAnimated  = &uploadError{http.StatusUnsupportedMediaType, "GIFs and animated images can't be cropped."}
)

// PhotoCrop makes a new photo of a part of a stored one. The other stays as
// it is, so that the crop can be changed or undone.
func (h *Handler) PhotoCrop(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		// Reading the form comes before there's more time than usual.
		limitForm(w, r, 64<<10)
		name, ok := photoName(r.FormValue("url"))
		if !ok {
			errPhotoGone.write(w)
			return
		}
		var f media.Frame
		for field, v := range map[string]*float64{"x": &f.X, "y": &f.Y, "w": &f.W, "h": &f.H} {
			var err error
			if *v, err = strconv.ParseFloat(r.FormValue(field), 64); err != nil {
				errBadFrame.write(w)
				return
			}
		}
		extendDeadlines(w, processingDeadline)
		done, err := h.images.take(r.Context(), auth.ActorFrom(r).User.ID)
		if err != nil {
			return // they're gone
		}
		defer done()
		extendDeadlines(w, processingDeadline)
		p, err := media.Crop(r.Context(), func() ([]byte, error) { return h.readOriginal(r.Context(), site, name) }, f)
		switch {
		case errors.Is(err, media.ErrNotFound):
			errPhotoGone.write(w)
		case errors.Is(err, media.ErrBadFrame):
			errBadFrame.write(w)
		case errors.Is(err, media.ErrAnimated):
			errAnimated.write(w)
		case err != nil:
			imageError(site, err).write(w)
		default:
			h.storePhoto(w, r, site, media.CropName(name, p.Large.Ext), p, nil)
		}
	})
}

// photoName is the stored name in a photo's address, /media/<name>.
func photoName(address string) (string, bool) {
	name, ok := strings.CutPrefix(address, "/media/")
	return name, ok && media.IsPhoto(name)
}

// readOriginal reads the best there is of a photo: the upload if it was
// kept, else the photo itself.
func (h *Handler) readOriginal(ctx context.Context, site *models.Site, name string) ([]byte, error) {
	obj, err := h.d.Media.Open(ctx, site.Key+"/"+media.UploadName(name))
	if errors.Is(err, media.ErrNotFound) {
		obj, err = h.d.Media.Open(ctx, site.Key+"/"+name)
	}
	if err != nil {
		return nil, err
	}
	defer obj.Content.Close()
	return readSized(obj.Content, obj.Size)
}

// storePhoto stores a photo's files, the photo itself as name, and answers
// with what the editor needs to list it. upload, if set, is kept for crops. The photo itself goes last,
// so that it's never there without the others.
func (h *Handler) storePhoto(w http.ResponseWriter, r *http.Request, site *models.Site, name string, p *media.Photo, upload []byte) {
	width, height, err := media.Size(bytes.NewReader(p.Large.Data))
	if err != nil {
		imageError(site, err).write(w)
		return
	}
	type file struct {
		name string
		*media.Prepared
	}
	var small string
	var files []file
	if upload != nil {
		files = append(files, file{media.UploadName(name), &media.Prepared{Data: upload, ContentType: p.Large.ContentType}})
	}
	if p.Small != nil {
		files = append(files, file{media.SmallName(name, p.Small.Ext), p.Small})
		small = "/media/" + media.SmallName(name, p.Small.Ext)
	}
	for _, f := range append(files, file{name, p.Large}) {
		if err := h.d.Media.Put(r.Context(), site.Key+"/"+f.name, bytes.NewReader(f.Data), int64(len(f.Data)), f.ContentType); err != nil {
			log.Printf("media: storing %s/%s: %v", site.Key, f.name, err)
			errNotStored.write(w)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"url": "/media/" + name, "small": small, "w": width, "h": height})
}

// errPhotoList: the form's photo list isn't one the editor made.
var errPhotoList = &models.ValidationError{Msg: "the list of photos was damaged on its way here, so nothing was saved; check it and save again"}

// formPhotos reads the photo list of a mosaic's form; existing is the post,
// or nil for a new one. It's nil if the form has none.
//
// The browser decides which photos there are, their order, captions, full
// width and frames. What it says about the files isn't trusted: that comes
// from the post or its pending changes if the photo is in one of them, and
// else from the site's storage, where it must be.
//
// With an error, photos is the list to show in the editor again.
func (h *Handler) formPhotos(w http.ResponseWriter, r *http.Request, site *models.Site, existing *models.Post) (photos []models.Photo, err error) {
	raw := r.FormValue("photos")
	if raw == "" {
		return nil, nil
	}
	if photos, err = readPhotoList(raw); err != nil {
		return nil, errPhotoList
	}
	sent := len(photos)
	if photos = soundPhotos(photos); len(photos) != sent {
		return photos, errPhotoList
	}
	for i := range photos {
		// A blank one would leave the photo without any description.
		photos[i].Caption = strings.TrimSpace(photos[i].Caption)
	}
	if err := models.CheckPhotos(photos); err != nil {
		return photos, err
	}

	known := map[string]photoFile{}
	if existing != nil {
		pending, err := h.posts(site).GetPending(existing.ID)
		if err != nil {
			return photos, err
		}
		learn(known, existing.Photos)
		if pending != nil {
			learn(known, pending.Photos)
		}
	}
	checked, err := h.checkFiles(w, r, site, photos, known)
	if err != nil {
		return photos, err
	}
	return checked, nil
}

// maxPostForm is the most a post's form can have, whatever its encoding: more
// than a long book, or a full mosaic with the longest captions. While it's
// saved it takes several times that in memory.
const maxPostForm = 5 << 20

func limitForm(w http.ResponseWriter, r *http.Request, n int64) {
	r.Body = http.MaxBytesReader(w, r.Body, n)
}

// receivePost reads the form of a post to save, once it's the person's turn.
// If it's ok the caller has to call done.
func (h *Handler) receivePost(w http.ResponseWriter, r *http.Request) (done func(), ok bool) {
	done, err := h.saves.take(r.Context(), auth.ActorFrom(r).User.ID)
	if err != nil {
		return nil, false // they're gone
	}
	extendDeadlines(w, mediaDeadline)
	limitForm(w, r, maxPostForm)
	if err = r.ParseForm(); err == nil {
		err = r.ParseMultipartForm(maxPostForm)
	}
	if errors.As(err, new(*http.MaxBytesError)) {
		done()
		h.message(w, r, http.StatusRequestEntityTooLarge, "too long", fmt.Sprintf("That post is larger than %d MB, so nothing was saved. Go back in your browser to shorten it.", maxPostForm>>20), "/admin/posts", "back to posts")
		return nil, false
	}
	return done, true // any other fault shows as an empty field
}

// shownPhotos is how many photos of a list that's too long the editor shows
// again. A form has room for millions of empty ones.
const shownPhotos = 4 * models.MaxPhotos

// readPhotoList decodes the first shownPhotos of a photo list, one at a time.
func readPhotoList(raw string) ([]models.Photo, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return nil, errPhotoList
	}
	photos := []models.Photo{}
	for dec.More() {
		if len(photos) == shownPhotos {
			return photos, nil
		}
		var p models.Photo
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		photos = append(photos, p)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errPhotoList
	}
	return photos, nil
}

// soundPhotos leaves out photos whose addresses can't be a photo's or whose
// frame can't be a crop's, and small copies and originals that can't belong
// to them.
func soundPhotos(photos []models.Photo) []models.Photo {
	ok := func(address string, small *string) bool {
		name, ok := photoName(address)
		if ok && !media.IsSmallOf(strings.TrimPrefix(*small, "/media/"), name) {
			*small = ""
		}
		return ok
	}
	sound := []models.Photo{}
	for _, p := range photos {
		if !ok(p.URL, &p.Small) {
			continue
		}
		if o := p.Original; o != nil {
			o := *o
			if !ok(o.URL, &o.Small) || !o.Crop.Valid() {
				continue
			}
			if p.Original = &o; !isCropOf(p.URL, o.URL) {
				p.Original = nil
			}
		}
		sound = append(sound, p)
	}
	return sound
}

// isCropOf reports whether PhotoCrop made the photo at address from the one
// at original.
func isCropOf(address, original string) bool {
	name, _ := photoName(address)
	from, _ := photoName(original)
	return media.IsCropOf(name, from)
}

// photoFile is what the server knows about a photo's files.
type photoFile struct {
	small string
	w, h  int
}

func learn(known map[string]photoFile, photos []models.Photo) {
	for _, p := range photos {
		known[p.URL] = photoFile{p.Small, p.W, p.H}
		if o := p.Original; o != nil {
			known[o.URL] = photoFile{o.Small, o.W, o.H}
		}
	}
}

// checkFiles returns photos with what the server knows about their files,
// asking the site's storage, several at a time, about those not in known.
func (h *Handler) checkFiles(w http.ResponseWriter, r *http.Request, site *models.Site, photos []models.Photo, known map[string]photoFile) ([]models.Photo, error) {
	type job struct {
		n              int // the photo it's for, from 1
		address, small string
		file           photoFile
		err            error
	}
	var jobs []*job
	asked := map[string]bool{}
	ask := func(n int, address, small string) {
		if _, ok := known[address]; !ok && !asked[address] {
			asked[address] = true
			jobs = append(jobs, &job{n: n, address: address, small: small})
		}
	}
	for i, p := range photos {
		ask(i+1, p.URL, p.Small)
		if p.Original != nil {
			ask(i+1, p.Original.URL, p.Original.Small)
		}
	}
	if len(jobs) > 0 {
		extendDeadlines(w, mediaDeadline)
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, j := range jobs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			j.file, j.err = h.lookUp(r.Context(), site, j.address, j.small)
		})
	}
	wg.Wait()
	for _, j := range jobs {
		switch {
		case j.err == nil:
			known[j.address] = j.file
		case errors.Is(j.err, media.ErrNotFound):
			return nil, &models.ValidationError{Msg: "photo " + strconv.Itoa(j.n) + " isn't stored here any more; remove it and save again"}
		case errors.Is(j.err, media.ErrUnreadable), errors.Is(j.err, media.ErrUnsupported), errors.Is(j.err, media.ErrTooManyPixels):
			return nil, &models.ValidationError{Msg: "photo " + strconv.Itoa(j.n) + " can't be read; remove it and save again"}
		default:
			log.Printf("media: checking %s for site %q: %v", j.address, site.Key, j.err)
			return nil, &models.ValidationError{Msg: "the photos couldn't be checked, so nothing was saved; try again in a moment"}
		}
	}

	out := make([]models.Photo, len(photos))
	for i, p := range photos {
		f := known[p.URL]
		p.Small, p.W, p.H = f.small, f.w, f.h
		if p.Original != nil {
			o, f := *p.Original, known[p.Original.URL]
			o.Small, o.W, o.H = f.small, f.w, f.h
			p.Original = &o
		}
		out[i] = p
	}
	return out, nil
}

// lookUp reads a photo's size from its file, and finds out whether it has
// the small copy the browser mentioned.
func (h *Handler) lookUp(ctx context.Context, site *models.Site, address, small string) (photoFile, error) {
	open := func(address string) (*media.Object, error) {
		return h.d.Media.Open(ctx, site.Key+"/"+strings.TrimPrefix(address, "/media/"))
	}
	obj, err := open(address)
	if err != nil {
		return photoFile{}, err
	}
	defer obj.Content.Close()
	width, height, err := media.Size(obj.Content)
	if err != nil {
		return photoFile{}, err
	}
	if small != "" {
		switch obj, err := open(small); {
		case err == nil:
			obj.Content.Close()
		case errors.Is(err, media.ErrNotFound):
			small = ""
		default:
			return photoFile{}, err
		}
	}
	return photoFile{small, width, height}, nil
}

// photosJSON is a photo list as the editor's form has it.
func photosJSON(photos []models.Photo) string {
	if len(photos) == 0 {
		return "[]"
	}
	b, err := json.Marshal(photos)
	if err != nil { // only numbers that aren't; those are never stored
		log.Printf("photos: %v", err)
		return "[]"
	}
	return string(b)
}
