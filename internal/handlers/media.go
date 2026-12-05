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

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/models"
)

// mediaDeadline replaces the server's read and write timeouts (5 s and
// 10 s, sized for pages) for an image upload or download, so a 20 MB image
// on a slow connection isn't cut off.
const mediaDeadline = 60 * time.Second

// multipartAllowance is room for the multipart framing around the file.
const multipartAllowance = 64 << 10

func extendDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	at := time.Now().Add(mediaDeadline)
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

var errNoFile = &uploadError{http.StatusBadRequest, "No image was sent."}

// MediaUpload stores one image from the editor under the site's folder and
// answers with the markdown pieces to insert.
func (h *Handler) MediaUpload(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		extendDeadlines(w)
		r.Body = http.MaxBytesReader(w, r.Body, h.d.MaxUploadBytes+multipartAllowance)
		data, filename, uerr := h.readUpload(r)
		if uerr != nil {
			writeJSON(w, uerr.status, map[string]string{"error": uerr.msg})
			return
		}
		p, err := media.Prepare(data)
		if err != nil {
			uerr := &uploadError{http.StatusInternalServerError, "The image couldn't be stored."}
			switch {
			case errors.Is(err, media.ErrUnsupported):
				uerr = &uploadError{http.StatusUnsupportedMediaType, "Only JPEG, PNG, GIF and WebP images can be uploaded."}
			case errors.Is(err, media.ErrTooManyPixels):
				uerr = &uploadError{http.StatusRequestEntityTooLarge, "That image is too large (over 50 megapixels)."}
			case errors.Is(err, media.ErrTooCostly):
				uerr = &uploadError{http.StatusRequestEntityTooLarge, "That image is too large to process. Try a smaller copy of it."}
			case errors.Is(err, media.ErrUnreadable):
				uerr = &uploadError{http.StatusBadRequest, "That image couldn't be read."}
			default:
				log.Printf("media: preparing upload for site %q: %v", site.Key, err)
			}
			writeJSON(w, uerr.status, map[string]string{"error": uerr.msg})
			return
		}
		name := media.NewName(filename, p.Ext)
		if err := h.d.Media.Put(r.Context(), site.Key+"/"+name, bytes.NewReader(p.Data), int64(len(p.Data)), p.ContentType); err != nil {
			log.Printf("media: storing %s/%s: %v", site.Key, name, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The image couldn't be stored."})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"url": "/media/" + name, "alt": media.AltText(filename)})
	})
}

// mediaTypes gives each stored extension its Content-Type.
var mediaTypes = map[string]string{
	".jpg":  "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// Media serves an uploaded image from the site's own folder. Stored files
// never change, so they're cached for a year.
func (h *Handler) Media(w http.ResponseWriter, r *http.Request) {
	h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) {
		name := chi.URLParam(r, "name")
		if !media.NameRe.MatchString(name) {
			h.notFound(w)
			return
		}
		extendDeadlines(w)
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
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.ServeContent(w, r, name, obj.ModTime, obj.Content)
	})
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
	data, err := io.ReadAll(io.LimitReader(part, h.d.MaxUploadBytes+1))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || int64(len(data)) > h.d.MaxUploadBytes:
		return nil, "", h.tooBig()
	case err != nil:
		return nil, "", errNoFile
	}
	return data, part.FileName(), nil
}
