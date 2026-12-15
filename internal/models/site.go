package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/nod/ntx/internal/validate"
)

// Site is one tenant, as managed in the platform views.
type Site struct {
	ID               int64
	Key              string // immutable after creation; names the generate output dir
	Hostname         string // lowercase; the Host routing key
	Path             string // "/posts" when served under a path, "" at the root
	Name             string
	Description      string
	AboutSlug        string
	Theme            string
	ProviderType     string // '', ProviderGoogle or ProviderAuth0
	ProviderClientID string
	ProviderDomain   string
	// ProviderSecretSet reports whether a client secret is stored. The
	// secret itself never leaves the store except through ProviderSecret.
	ProviderSecretSet bool
	Sections          []Section
	// Namespaces are where the site's posts can be. The first is always
	// there, at PostsRoute; the rest follow by name.
	Namespaces []Namespace
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Section is a group of pages (/<slug>/<page>) backed by theme templates.
type Section struct {
	Slug  string         `json:"slug"`
	Title string         `json:"title,omitempty"`
	Vars  map[string]any `json:"vars,omitempty"`
	Pages []SectionPage  `json:"pages,omitempty"`
}

type SectionPage struct {
	Slug  string         `json:"slug"`
	Title string         `json:"title,omitempty"`
	Vars  map[string]any `json:"vars,omitempty"`
}

// ValidationError is a problem with what someone entered. Handlers show
// its message on the form; any other error is a server error.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

type dbSite struct {
	ID               uint `gorm:"primarykey"`
	Key              string
	Hostname         string
	Path             string
	Name             string
	Description      string
	AboutSlug        string
	Theme            string
	PostsName        string // the first namespace's name
	ProviderType     string
	ProviderClientID string
	ProviderDomain   string
	// ProviderClientSecretEnc is sealed by secretbox; models never sees
	// the plaintext.
	ProviderClientSecretEnc []byte
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

func (dbSite) TableName() string { return "sites" }

type dbSection struct {
	ID       uint `gorm:"primarykey"`
	SiteID   int64
	Slug     string
	Title    string
	Vars     string
	Position int
}

func (dbSection) TableName() string { return "sections" }

type dbSectionPage struct {
	ID        uint `gorm:"primarykey"`
	SectionID uint
	Slug      string
	Title     string
	Vars      string
	Position  int
}

func (dbSectionPage) TableName() string { return "section_pages" }

type SiteStore struct{ db *gorm.DB }

func NewSiteStore(db *gorm.DB) *SiteStore { return &SiteStore{db: db} }

// List returns every site ordered by key, with namespaces, and sections and
// pages in position order.
func (s *SiteStore) List() ([]Site, error) {
	var rows []dbSite
	if err := s.db.Order("key").Find(&rows).Error; err != nil {
		return nil, err
	}
	var secRows []dbSection
	if err := s.db.Order("site_id, position").Find(&secRows).Error; err != nil {
		return nil, err
	}
	var pageRows []dbSectionPage
	if err := s.db.Order("section_id, position").Find(&pageRows).Error; err != nil {
		return nil, err
	}

	pagesBySection := map[uint][]SectionPage{}
	for _, p := range pageRows {
		vars, err := decodeVars(p.Vars)
		if err != nil {
			return nil, fmt.Errorf("section page %d vars: %w", p.ID, err)
		}
		pagesBySection[p.SectionID] = append(pagesBySection[p.SectionID], SectionPage{Slug: p.Slug, Title: p.Title, Vars: vars})
	}
	secsBySite := map[int64][]Section{}
	for _, r := range secRows {
		vars, err := decodeVars(r.Vars)
		if err != nil {
			return nil, fmt.Errorf("section %d vars: %w", r.ID, err)
		}
		secsBySite[r.SiteID] = append(secsBySite[r.SiteID], Section{Slug: r.Slug, Title: r.Title, Vars: vars, Pages: pagesBySection[r.ID]})
	}

	namespaces, err := namespacesBySite(s.db)
	if err != nil {
		return nil, err
	}

	sites := make([]Site, len(rows))
	for i, r := range rows {
		sites[i] = Site{
			ID: int64(r.ID), Key: r.Key, Hostname: r.Hostname, Path: r.Path, Name: r.Name,
			Description: r.Description, AboutSlug: r.AboutSlug, Theme: r.Theme,
			ProviderType: r.ProviderType, ProviderClientID: r.ProviderClientID, ProviderDomain: r.ProviderDomain,
			ProviderSecretSet: len(r.ProviderClientSecretEnc) > 0,
			Sections:          secsBySite[int64(r.ID)], Namespaces: siteNamespaces(&r, namespaces[int64(r.ID)]),
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
	}
	return sites, nil
}

// NormalizePath tidies a site path as someone typed it: no spaces around
// it, a slash in front, none at the end, and "" for the root. The result
// still has to pass validate.Path.
func NormalizePath(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if s != "" && !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return s
}

// normalize lowercases the hostname, fills defaults, and validates the
// fields every site write shares. excludeID is the site being updated (0
// on create), so a site doesn't conflict with itself; d is the database or
// transaction to check against.
func normalizeSite(d *gorm.DB, site *Site, platformHostname string, excludeID int64) error {
	site.Hostname = strings.ToLower(strings.TrimSpace(site.Hostname))
	site.Path = NormalizePath(site.Path)
	site.Name = strings.TrimSpace(site.Name)
	if site.Name == "" {
		site.Name = site.Key
	}
	site.AboutSlug = strings.TrimSpace(site.AboutSlug)
	if site.AboutSlug == "" {
		site.AboutSlug = "about"
	}
	// /about redirects to /blog/<about slug>: it names a post.
	if !slugRe.MatchString(site.AboutSlug) {
		return invalid("about page %q must be a post slug: lowercase letters and digits, words joined by single hyphens", site.AboutSlug)
	}
	if err := validate.Hostname(site.Hostname); err != nil {
		return invalid("%s", err)
	}
	if err := validate.Path(site.Path); err != nil {
		return invalid("%s", err)
	}
	if site.Hostname == strings.ToLower(platformHostname) {
		return invalid("hostname %q is the platform hostname and can't be used by a site", site.Hostname)
	}
	if err := validate.Key(site.Theme); err != nil {
		return invalid("theme: %s", err)
	}
	var n int64
	if err := d.Model(&dbSite{}).Where("hostname = ? AND id <> ?", site.Hostname, excludeID).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return invalid("hostname %q is already used by another site", site.Hostname)
	}
	return nil
}

// Create validates and inserts site, setting its ID.
func (s *SiteStore) Create(site *Site, platformHostname string) error {
	site.Key = strings.TrimSpace(site.Key)
	if err := validate.Key(site.Key); err != nil {
		return invalid("key: %s", err)
	}
	var r dbSite
	err := retryOnDuplicate(s.db, func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&dbSite{}).Where("key = ?", site.Key).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return invalid("a site with key %q already exists", site.Key)
		}
		if err := normalizeSite(tx, site, platformHostname, 0); err != nil {
			return err
		}
		r = dbSite{
			Key: site.Key, Hostname: site.Hostname, Path: site.Path, Name: site.Name, Description: site.Description,
			AboutSlug: site.AboutSlug, Theme: site.Theme,
		}
		return tx.Create(&r).Error
	})
	if err != nil {
		return err
	}
	site.ID = int64(r.ID)
	site.CreatedAt, site.UpdatedAt = r.CreatedAt, r.UpdatedAt
	return nil
}

// Update saves the editable fields of the site with site.ID. The key is
// immutable and site.Key is ignored. Changing the hostname or the path
// deletes the site's sessions: cookies are bound to the old host and path
// anyway, except that one from the root would still be sent to every other
// app on the hostname.
func (s *SiteStore) Update(site *Site, platformHostname string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := updateSite(tx, site, platformHostname); err != nil {
			return err
		}
		return checkSite(tx, site.ID)
	})
}

// SaveSettings saves the fields a site's own settings page edits (name,
// description, about slug) and replaces its sections (as SetSections) in
// one transaction: if either is refused, neither changes. Where the site is
// served and its theme stay as stored, whatever site says: a platform admin
// may have changed them since it was read.
func (s *SiteStore) SaveSettings(site *Site, secs []Section, platformHostname string) error {
	if err := validateSections(secs); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		cur, err := lockSite(tx, site.ID)
		if err != nil {
			return err
		}
		site.Hostname, site.Path, site.Theme = cur.Hostname, cur.Path, cur.Theme
		if err := updateSite(tx, site, platformHostname); err != nil {
			return err
		}
		if err := replaceSections(tx, site.ID, secs); err != nil {
			return err
		}
		return checkSite(tx, site.ID)
	})
}

// checkSite is checkAddresses on the site as tx has left it. It comes after
// the writes, so that only what's about to be committed counts. The caller
// holds the site's row lock.
func checkSite(tx *gorm.DB, id int64) error {
	var site dbSite
	if err := tx.First(&site, id).Error; err != nil {
		return err
	}
	namespaces, err := loadNamespaces(tx, &site)
	if err != nil {
		return err
	}
	return checkAddresses(tx, &site, namespaces)
}

// lockSite reads a site's row and locks it until tx ends.
func lockSite(tx *gorm.DB, id int64) (*dbSite, error) {
	var cur dbSite
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cur, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, invalid("site %d does not exist", id)
	}
	return &cur, err
}

// updateSite writes site's fields. The caller runs checkSite before it
// commits.
func updateSite(d *gorm.DB, site *Site, platformHostname string) error {
	return retryOnDuplicate(d, func(tx *gorm.DB) error {
		// Locked before checkSite looks at the site's posts: a post
		// being written (PostStore.checkPlace) is waited for and seen, and
		// one that comes later waits and sees the new path.
		cur, err := lockSite(tx, site.ID)
		if err != nil {
			return err
		}
		site.Key = cur.Key
		if err := normalizeSite(tx, site, platformHostname, site.ID); err != nil {
			return err
		}
		if err := tx.Model(&dbSite{ID: cur.ID}).Updates(map[string]any{
			"hostname":    site.Hostname,
			"path":        site.Path,
			"name":        site.Name,
			"description": site.Description,
			"about_slug":  site.AboutSlug,
			"theme":       site.Theme,
			"updated_at":  time.Now(),
		}).Error; err != nil {
			return err
		}
		if site.Hostname != cur.Hostname || site.Path != cur.Path {
			return tx.Exec("DELETE FROM sessions WHERE site_id = ?", site.ID).Error
		}
		return nil
	})
}

// Delete removes a site; the schema cascades to everything it owns.
func (s *SiteStore) Delete(id int64) error {
	res := s.db.Delete(&dbSite{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return invalid("site %d does not exist", id)
	}
	return nil
}

// SetSections replaces a site's sections and pages. It validates everything
// before writing, so a rejected set leaves the stored sections untouched.
func (s *SiteStore) SetSections(siteID int64, secs []Section) error {
	if err := validateSections(secs); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSite(tx, siteID); err != nil {
			return err
		}
		if err := replaceSections(tx, siteID, secs); err != nil {
			return err
		}
		return checkSite(tx, siteID)
	})
}

func validateSections(secs []Section) error {
	seen := map[string]bool{}
	for _, sec := range secs {
		if err := validate.SectionSlug(sec.Slug); err != nil {
			return invalid("%s", err)
		}
		if seen[sec.Slug] {
			return invalid("section slug %q is used twice", sec.Slug)
		}
		seen[sec.Slug] = true
		pageSeen := map[string]bool{}
		for _, pg := range sec.Pages {
			if err := validate.Segment(pg.Slug); err != nil {
				return invalid("section %q page %s", sec.Slug, err)
			}
			if pageSeen[pg.Slug] {
				return invalid("section %q has page slug %q twice", sec.Slug, pg.Slug)
			}
			pageSeen[pg.Slug] = true
		}
	}
	return nil
}

// replaceSections writes already-validated sections over the site's.
func replaceSections(d *gorm.DB, siteID int64, secs []Section) error {
	// A double-submitted save: the retry's delete sees the other request's
	// sections and replaces them, so the later save wins.
	return retryOnDuplicate(d, func(tx *gorm.DB) error {
		// section_pages cascade with their sections.
		if err := tx.Where("site_id = ?", siteID).Delete(&dbSection{}).Error; err != nil {
			return err
		}
		for i, sec := range secs {
			vars, err := encodeVars(sec.Vars)
			if err != nil {
				return err
			}
			row := dbSection{SiteID: siteID, Slug: sec.Slug, Title: sec.Title, Vars: vars, Position: i}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			for j, pg := range sec.Pages {
				pv, err := encodeVars(pg.Vars)
				if err != nil {
					return err
				}
				if err := tx.Create(&dbSectionPage{SectionID: row.ID, Slug: pg.Slug, Title: pg.Title, Vars: pv, Position: j}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

const (
	ProviderGoogle = "google"
	ProviderAuth0  = "auth0"
)

// ProviderSettings is a site's sign-in provider, minus the secret.
type ProviderSettings struct {
	Type     string // "", ProviderGoogle or ProviderAuth0
	Domain   string // Auth0 only
	ClientID string
}

// SetProvider saves a site's provider. sealedSecret is the new client
// secret, already sealed, or nil to keep the stored one -- which is allowed
// only when the type, domain and client ID are all unchanged, so a changed
// domain can never be sent the old secret. Type "" removes the provider.
func (s *SiteStore) SetProvider(siteID int64, p ProviderSettings, sealedSecret []byte) error {
	var cur dbSite
	if err := s.db.First(&cur, siteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalid("site %d does not exist", siteID)
		}
		return err
	}
	p.Type = strings.TrimSpace(p.Type)
	p.Domain = strings.ToLower(strings.TrimSpace(p.Domain))
	p.ClientID = strings.TrimSpace(p.ClientID)

	fields := map[string]any{"updated_at": time.Now()}
	switch p.Type {
	case "":
		fields["provider_type"], fields["provider_domain"], fields["provider_client_id"] = "", "", ""
		fields["provider_client_secret_enc"] = nil
		return s.db.Model(&cur).Updates(fields).Error
	case ProviderGoogle:
		p.Domain = ""
	case ProviderAuth0:
		if p.Domain == "" {
			return invalid("an Auth0 domain is required (e.g. acme.us.auth0.com)")
		}
		if err := validate.Hostname(p.Domain); err != nil {
			return invalid("Auth0 domain: %s", err)
		}
	default:
		return invalid("provider must be Google or Auth0")
	}
	if p.ClientID == "" {
		return invalid("a client ID is required")
	}

	if sealedSecret == nil {
		unchanged := p.Type == cur.ProviderType && p.Domain == cur.ProviderDomain && p.ClientID == cur.ProviderClientID
		switch {
		case len(cur.ProviderClientSecretEnc) == 0:
			return invalid("a client secret is required")
		case !unchanged:
			return invalid("enter the client secret again: the provider, domain or client ID changed")
		}
	} else {
		fields["provider_client_secret_enc"] = sealedSecret
	}
	fields["provider_type"], fields["provider_domain"], fields["provider_client_id"] = p.Type, p.Domain, p.ClientID
	return s.db.Model(&cur).Updates(fields).Error
}

// ProviderSecret returns the site's sealed client secret, or nil if none is
// stored.
func (s *SiteStore) ProviderSecret(siteID int64) ([]byte, error) {
	var r dbSite
	if err := s.db.Select("id", "provider_client_secret_enc").First(&r, siteID).Error; err != nil {
		return nil, err
	}
	if len(r.ProviderClientSecretEnc) == 0 {
		return nil, nil
	}
	return r.ProviderClientSecretEnc, nil
}

func encodeVars(v map[string]any) (string, error) {
	if v == nil {
		return "{}", nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func decodeVars(s string) (map[string]any, error) {
	if s == "" || s == "{}" {
		return nil, nil
	}
	var v map[string]any
	err := json.Unmarshal([]byte(s), &v)
	return v, err
}
