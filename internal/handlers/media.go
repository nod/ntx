package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"path"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nod/ntx/internal/auth"
	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/mosaic"
)

// mediaDeadline replaces the server's read and write timeouts (5 s and
// 10 s, sized for pages) for an image upload or download, so a 20 MB image
// on a slow connection isn't cut off.
const mediaDeadline = 60 * time.Second

// multipartAllowance is room for the multipart framing around the file.
const multipartAllowance = 64 << 10

// processingDeadline replaces mediaDeadline once an upload has arrived. An
// 80 megapixel photo can take half a minute on a small server, and images
// are processed one at a time, so it may have to wait for others first.
const processingDeadline = 5 * time.Minute

func extendDeadlines(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	at := time.Now().Add(d)
	for _, err := range []error{rc.SetReadDeadline(at), rc.SetWriteDeadline(at)} {
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			log.Printf("media: extending deadline: %v", err)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// uploadError is an upload refused with a status and a message for the
// person who dropped the image.
type uploadError struct {
	status int
	msg    string
}

func (h *Handler) tooBig() *uploadError {
	return &uploadError{http.StatusRequestEntityTooLarge, fmt.Sprintf("That image is larger than %d MB.", h.d.MaxUploadBytes>>20)}
}

func (e *uploadError) write(w http.ResponseWriter) {
	writeJSON(w, e.status, map[string]string{"error": e.msg})
}

var (
	errNoFile    = &uploadError{http.StatusBadRequest, "No image was sent."}
	errNotStored = &uploadError{http.StatusInternalServerError, "The image couldn't be stored."}
)

// receiveUpload reads an uploaded image within the upload limit, and leaves
// time to process it. The caller has the person's turn.
func (h *Handler) receiveUpload(w http.ResponseWriter, r *http.Request) ([]byte, string, *uploadError) {
	extendDeadlines(w, mediaDeadline)
	r.Body = http.MaxBytesReader(w, r.Body, h.d.MaxUploadBytes+multipartAllowance)
	data, filename, uerr := h.readUpload(r)
	if uerr == nil {
		extendDeadlines(w, processingDeadline)
	}
	return data, filename, uerr
}

// MediaUpload stores one image from the editor under the site's folder and
// answers with the markdown pieces to insert.
func (h *Handler) MediaUpload(w http.ResponseWriter, r *http.Request) {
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
		p, err := media.Prepare(r.Context(), data)
		if err != nil {
			imageError(site, err).write(w)
			return
		}
		name := media.NewName(filename, p.Ext)
		if err := h.d.Media.Put(r.Context(), site.Key+"/"+name, bytes.NewReader(p.Data), int64(len(p.Data)), p.ContentType); err != nil {
			log.Printf("media: storing %s/%s: %v", site.Key, name, err)
			errNotStored.write(w)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"url": "/media/" + name, "alt": media.AltText(filename)})
	})
}

// imageError is what to tell someone whose image couldn't be prepared.
func imageError(site *models.Site, err error) *uploadError {
	switch {
	case errors.Is(err, media.ErrUnsupported):
		return &uploadError{http.StatusUnsupportedMediaType, "Only JPEG, PNG, GIF and WebP images can be uploaded."}
	case errors.Is(err, media.ErrTooManyPixels):
		return &uploadError{http.StatusRequestEntityTooLarge, "That image is too large (over 80 megapixels)."}
	case errors.Is(err, media.ErrTooCostly):
		return &uploadError{http.StatusRequestEntityTooLarge, "That image is too large to process. Try a smaller copy of it."}
	case errors.Is(err, media.ErrUnreadable):
		return &uploadError{http.StatusBadRequest, "That image couldn't be read."}
	}
	log.Printf("media: preparing an image for site %q: %v", site.Key, err)
	return errNotStored
}

// mediaTypes gives each stored extension its Content-Type.
var mediaTypes = map[string]string{
	".jpg":  "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// foreverCache is for what never changes under the same address.
const foreverCache = "public, max-age=31536000, immutable"

// Media serves an uploaded image from the site's own folder, or one of the
// files every mosaic needs. A photo's kept upload is for crops only: it's as
// if it didn't exist.
func (h *Handler) Media(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		name := chi.URLParam(r, "name")
		if a, ok := mosaic.Asset(name); ok {
			w.Header().Set("Content-Type", a.Type)
			w.Header().Set("ETag", `"`+a.Version+`"`)
			w.Header().Set("Cache-Control", "no-cache")
			if r.URL.Query().Get("v") == a.Version {
				w.Header().Set("Cache-Control", foreverCache)
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(a.Data))
			return
		}
		if !media.NameRe.MatchString(name) || media.IsUpload(name) {
			h.notFound(w)
			return
		}
		extendDeadlines(w, mediaDeadline)
		obj, err := h.d.Media.Open(r.Context(), site.Key+"/"+name)
		if errors.Is(err, media.ErrNotFound) {
			h.notFound(w)
			return
		}
		if err != nil {
			log.Printf("media: opening %s/%s: %v", site.Key, name, err)
			http.Error(w, "The image couldn't be loaded.", http.StatusBadGateway)
			return
		}
		defer obj.Content.Close()
		w.Header().Set("Content-Type", mediaTypes[path.Ext(name)])
		w.Header().Set("Cache-Control", foreverCache)
		http.ServeContent(w, r, name, obj.ModTime, obj.Content)
	})
}

// readSized reads all of r, which has about size bytes. Unlike io.ReadAll it
// doesn't leave several times that behind as garbage: that would add to what
// the image being processed takes. A size below 0 is unknown.
func readSized(r io.Reader, size int64) ([]byte, error) {
	buf := bytes.NewBuffer(make([]byte, 0, max(size, 0)+bytes.MinRead))
	_, err := buf.ReadFrom(r)
	return buf.Bytes(), err
}

// readUpload returns the bytes and file name of the form's "file" part.
func (h *Handler) readUpload(r *http.Request) ([]byte, string, *uploadError) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", errNoFile
	}
	var part *multipart.Part
	for {
		part, err = mr.NextPart()
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			return nil, "", h.tooBig()
		case err != nil:
			return nil, "", errNoFile
		}
		if part.FormName() == "file" {
			break
		}
	}
	limit := h.d.MaxUploadBytes + 1
	data, err := readSized(io.LimitReader(part, limit), min(r.ContentLength, limit))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || int64(len(data)) > h.d.MaxUploadBytes:
		return nil, "", h.tooBig()
	case err != nil:
		return nil, "", errNoFile
	}
	filename := part.FileName()
	// Only once all of the request is read does the server notice that the
	// person left, and give up.
	if _, err := io.Copy(io.Discard, r.Body); errors.As(err, &tooBig) {
		return nil, "", h.tooBig()
	} else if err != nil {
		return nil, "", errNoFile
	}
	return data, filename, nil
}
