package handlers

import (
	"fmt"
	"strings"

	"github.com/nod/ntx/internal/models"
	"github.com/nod/ntx/internal/mosaic"
)

// photoRow is one photo in the review page's lists.
type photoRow struct {
	mosaic.Photo
	N       int // its place in the list, from 1
	Changes []string
}

// photoDiff is a mosaic's photos as they are and as pending changes make
// them, each with what's different about it.
type photoDiff struct {
	Summary          string
	Current, Pending []photoRow
}

// diffPhotos compares two lists of photos. A photo is the same in both if it
// comes from the same upload, whatever the crop.
func diffPhotos(was, is []models.Photo, base string) photoDiff {
	d := photoDiff{Current: photoRows(was, base), Pending: photoRows(is, base)}
	from := matchPhotos(was, is)
	stayed := longestRun(from)
	added, moved, changed := 0, 0, 0
	kept := make([]bool, len(was))
	for i, j := range from {
		row := &d.Pending[i]
		if j < 0 {
			row.Changes = []string{"added"}
			added++
			continue
		}
		kept[j] = true
		if !stayed[i] {
			d.Current[j].Changes = []string{fmt.Sprintf("moved to %d", i+1)}
			row.Changes = []string{fmt.Sprintf("moved from %d", j+1)}
			moved++
		}
		if c := photoChanges(was[j], is[i]); len(c) > 0 {
			row.Changes = append(row.Changes, c...)
			changed++
		}
	}
	removed := 0
	for j := range was {
		if !kept[j] {
			d.Current[j].Changes = []string{"removed"}
			removed++
		}
	}
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{added, "added"}, {removed, "removed"}, {moved, "moved"}, {changed, "changed"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}
	if d.Summary = strings.Join(parts, ", "); d.Summary == "" {
		d.Summary = "no changes"
	}
	return d
}

func photoRows(photos []models.Photo, base string) []photoRow {
	rows := make([]photoRow, len(photos))
	for i, p := range mosaic.Photos(photos, base) {
		rows[i] = photoRow{Photo: p, N: i + 1}
	}
	return rows
}

// photoChanges is what's different about one photo, besides its place.
func photoChanges(was, is models.Photo) []string {
	var c []string
	switch {
	case was.Original == nil && is.Original != nil:
		c = append(c, "cropped")
	case was.Original != nil && is.Original == nil:
		c = append(c, "crop undone")
	case was.URL != is.URL:
		c = append(c, "crop changed")
	}
	if was.Caption != is.Caption {
		c = append(c, "caption")
	}
	if is.Full && !was.Full {
		c = append(c, "full width")
	} else if was.Full && !is.Full {
		c = append(c, "no longer full width")
	}
	return c
}

// matchPhotos says for each photo of is where it was, or -1. If a photo is
// in a list more than once, the first goes with the first, and so on.
func matchPhotos(was, is []models.Photo) []int {
	source := func(p models.Photo) string {
		if p.Original != nil {
			return p.Original.URL
		}
		return p.URL
	}
	places := map[string][]int{}
	for j, p := range was {
		places[source(p)] = append(places[source(p)], j)
	}
	from := make([]int, len(is))
	for i, p := range is {
		from[i] = -1
		if at := places[source(p)]; len(at) > 0 {
			from[i], places[source(p)] = at[0], at[1:]
		}
	}
	return from
}

// longestRun picks the most photos whose order is unchanged: the longest
// increasing part of from, leaving out -1. The others have moved.
func longestRun(from []int) []bool {
	length, before := make([]int, len(from)), make([]int, len(from))
	best := -1
	for i, f := range from {
		if f < 0 {
			continue
		}
		length[i], before[i] = 1, -1
		for j := range i {
			if from[j] >= 0 && from[j] < f && length[j] >= length[i] {
				length[i], before[i] = length[j]+1, j
			}
		}
		if best < 0 || length[i] > length[best] {
			best = i
		}
	}
	in := make([]bool, len(from))
	for i := best; i >= 0; i = before[i] {
		in[i] = true
	}
	return in
}
