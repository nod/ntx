package handlers

import (
	"strconv"

	"github.com/nod/ntx/internal/models"
)

// namespaceLabel is what admin pages call the site's namespace with this ID.
func namespaceLabel(site *models.Site, id int64) string {
	if ns := site.Namespace(id); ns != nil {
		return ns.Label()
	}
	return "unknown"
}

// choice is one line of a dropdown. Value is "" for a line that can't be
// saved, shown when what was chosen doesn't exist.
type choice struct {
	Value, Label string
	Selected     bool
}

// namespaceChoices is the editor's dropdown, or nil if the site has only
// one namespace.
func namespaceChoices(site *models.Site, selected int64) []choice {
	if len(site.Namespaces) == 1 {
		return nil
	}
	var out []choice
	if site.Namespace(selected) == nil {
		out = append(out, choice{Label: "pick a namespace", Selected: true})
	}
	for _, ns := range site.Namespaces {
		out = append(out, choice{strconv.FormatInt(ns.ID, 10), ns.Label(), ns.ID == selected})
	}
	return out
}

// landingOf is the namespace whose landing page is the post with this ID,
// or nil.
func (h *Handler) landingOf(site *models.Site, postID int64) (*models.Namespace, error) {
	all, err := h.posts(site).LandingPosts()
	if err != nil {
		return nil, err
	}
	for ns, p := range all {
		if p.ID == postID {
			return site.Namespace(ns), nil
		}
	}
	return nil, nil
}
