package models

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/nod/ntx/internal/validate"
)

var slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Post is the public type. Tags are []string for template/handler compatibility.
type Post struct {
	ID int64
	// Kind is KindArticle or KindMosaic. Set on Create ("" is an article),
	// never changed by Update.
	Kind  string
	Slug  string
	Title string
	Body  string // of a mosaic: the text above the photos
	// PostDate is the day the post is dated, "2019-05-02"; "" is the day it
	// was made. Date is what to show.
	PostDate string
	// Summary is one line of plain text saying what the post is about.
	Summary   string
	Published bool
	Tags      []string
	// Photos is a mosaic's photos in order; nil for an article. Saving a
	// mosaic with nil leaves its photos as they are.
	Photos []Photo
	// NamespaceID is where the post is; 0 is the site's first namespace.
	NamespaceID int64
	// Landing: the post is its namespace's landing page. Read-only: set by
	// SiteStore.UpdateNamespace, and cleared here when the post is
	// unpublished or moved.
	Landing bool
	// AuthorID is who wrote the post; nil once the author's account is
	// deleted. Set on Create, never changed by Update.
	AuthorID *int64
	// FirstPublishedAt is set the first time the post is published and
	// never cleared: it is what "has ever been live" means.
	FirstPublishedAt *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	// ContentUpdatedAt is when the title, body, date, summary, photos, tags or
	// namespace last changed: the version pending changes are compared against. Publishing,
	// unpublishing, a slug change or a save without changes leave it alone.
	ContentUpdatedAt time.Time
}

// dbPost is the internal GORM model. TableName ensures GORM uses "posts".
type dbPost struct {
	ID        uint    `gorm:"primarykey;autoIncrement"`
	SiteID    int64   `gorm:"not null;uniqueIndex:idx_posts_site_slug"`
	Slug      string  `gorm:"not null;uniqueIndex:idx_posts_site_slug"`
	Title     string  `gorm:"not null"`
	Body      string  `gorm:"not null"`
	PostDate  string  `gorm:"not null"` // see checkDate
	Summary   string  `gorm:"not null"`
	Kind      string  `gorm:"not null"`
	Photos    string  `gorm:"not null"` // JSON; see encodePhotos
	Published bool    `gorm:"default:false"`
	Tags      []dbTag `gorm:"many2many:post_tags;joinForeignKey:post_id;joinReferences:tag_id"`
	// NamespaceID is nil for the first namespace.
	NamespaceID *int64
	IsLanding   bool
	AuthorID    *int64
	// FirstPublishedAt is written only through SQL (see Create and Update).
	FirstPublishedAt *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	ContentUpdatedAt time.Time
}

func (dbPost) TableName() string { return "posts" }

// dbTag is the internal GORM model for tags. TableName ensures GORM uses "tags".
type dbTag struct {
	ID     uint   `gorm:"primarykey"`
	SiteID int64  `gorm:"not null;uniqueIndex:idx_tags_site_name"`
	Name   string `gorm:"not null;uniqueIndex:idx_tags_site_name"`
}

func (dbTag) TableName() string { return "tags" }

// PostStore is scoped to one site once ForSite is called. Persisted site
// ids start at 1, so an unscoped store (siteID still 0) matches no real
// site's rows -- but only because every query below spells its site_id
// condition out as SQL. GORM drops zero-valued fields from a struct-based
// Where, so Where(dbTag{SiteID: 0, Name: name}) would emit "name = ?"
// alone and happily return another site's row; see resolveTags.
type PostStore struct {
	db     *gorm.DB
	siteID int64
}

func NewPostStore(db *gorm.DB) *PostStore {
	return &PostStore{db: db}
}

// ForSite returns a copy of the store scoped to siteID. Every query and
// write made through the returned store is confined to that site's rows.
func (s *PostStore) ForSite(siteID int64) *PostStore {
	return &PostStore{db: s.db, siteID: siteID}
}

func (s *PostStore) List(publishedOnly bool) ([]Post, error) {
	var records []dbPost
	q := s.db.Preload("Tags", "site_id = ?", s.siteID).Where("site_id = ?", s.siteID).Order("created_at desc")
	if publishedOnly {
		q = q.Where("published = ?", true)
	}
	if err := q.Find(&records).Error; err != nil {
		return nil, err
	}
	return toList(records)
}

// LiveOnce reports whether the post has ever been published.
func (p *Post) LiveOnce() bool { return p.FirstPublishedAt != nil }

// ListByAuthor returns one author's posts on this site, drafts included,
// newest first.
func (s *PostStore) ListByAuthor(authorID int64) ([]Post, error) {
	var records []dbPost
	err := s.db.Preload("Tags", "site_id = ?", s.siteID).
		Where("site_id = ? AND author_id = ?", s.siteID, authorID).
		Order("created_at desc").Find(&records).Error
	if err != nil {
		return nil, err
	}
	return toList(records)
}

// inNamespace confines a query on posts to this site's namespace ns.
func (s *PostStore) inNamespace(q *gorm.DB, ns int64) *gorm.DB {
	return q.Where("posts.site_id = ? AND COALESCE(posts.namespace_id, 0) = ?", s.siteID, ns)
}

// Listed is what namespace ns lists: its published posts, newest first,
// except its landing page. tag, if set, keeps only posts with that tag.
func (s *PostStore) Listed(ns int64, tag string) ([]Post, error) {
	q := s.inNamespace(s.db, ns).Preload("Tags", "site_id = ?", s.siteID).
		Where("posts.published = ? AND posts.is_landing = ?", true, false).
		Order("posts.created_at desc")
	if tag != "" {
		q = q.Joins("JOIN post_tags ON post_tags.post_id = posts.id").
			Joins("JOIN tags ON tags.id = post_tags.tag_id AND tags.name = ? AND tags.site_id = ?", tag, s.siteID)
	}
	var records []dbPost
	if err := q.Find(&records).Error; err != nil {
		return nil, err
	}
	return toList(records)
}

// LandingPost is the post namespace ns shows at its route, or nil if it
// shows the list.
func (s *PostStore) LandingPost(ns int64) (*Post, error) {
	var r dbPost
	err := s.inNamespace(s.db, ns).Preload("Tags", "site_id = ?", s.siteID).
		Where("posts.is_landing = ? AND posts.published = ?", true, true).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toPost(r)
}

// LandingPosts is every landing page of the site, by namespace.
func (s *PostStore) LandingPosts() (map[int64]Post, error) {
	var records []dbPost
	if err := s.db.Where("site_id = ? AND is_landing = ? AND published = ?", s.siteID, true, true).Find(&records).Error; err != nil {
		return nil, err
	}
	m := make(map[int64]Post, len(records))
	for _, r := range records {
		p, err := toPost(r)
		if err != nil {
			return nil, err
		}
		m[p.NamespaceID] = *p
	}
	return m, nil
}

// NamespaceCounts is how many posts each namespace has, drafts included.
// One without posts has no entry.
func (s *PostStore) NamespaceCounts() (map[int64]int, error) {
	var rows []struct {
		Ns int64
		N  int
	}
	err := s.db.Model(&dbPost{}).Select("COALESCE(namespace_id, 0) AS ns, COUNT(*) AS n").
		Where("site_id = ?", s.siteID).Group("COALESCE(namespace_id, 0)").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	m := make(map[int64]int, len(rows))
	for _, r := range rows {
		m[r.Ns] = r.N
	}
	return m, nil
}

func (s *PostStore) GetBySlug(slug string) (*Post, error) {
	var r dbPost
	err := s.db.Preload("Tags", "site_id = ?", s.siteID).Where("site_id = ? AND slug = ?", s.siteID, slug).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toPost(r)
}

func (s *PostStore) GetByID(id int64) (*Post, error) {
	var r dbPost
	err := s.db.Preload("Tags", "site_id = ?", s.siteID).Where("site_id = ?", s.siteID).First(&r, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toPost(r)
}

func (s *PostStore) Create(p *Post) error {
	if !slugRe.MatchString(p.Slug) {
		return fmt.Errorf("invalid slug %q: must match %s", p.Slug, slugRe)
	}
	tags, err := s.resolveTags(p.Tags)
	if err != nil {
		return err
	}
	date, summary, err := checkLabels(p)
	if err != nil {
		return err
	}
	kind, photos := p.Kind, ""
	switch kind {
	case "":
		kind = KindArticle
	case KindArticle:
	case KindMosaic:
		if photos, err = encodePhotos(append([]Photo{}, p.Photos...)); err != nil {
			return err
		}
	default:
		return invalid("there is no type of post called %q", kind)
	}
	r := dbPost{
		SiteID:    s.siteID,
		Kind:      kind,
		Photos:    photos,
		Slug:      p.Slug,
		Title:     p.Title,
		Body:      p.Body,
		PostDate:  date,
		Summary:   summary,
		Published: p.Published,
		Tags:      tags,
		AuthorID:  p.AuthorID,

		NamespaceID:      nsRef(p.NamespaceID),
		ContentUpdatedAt: dbNow(),
	}
	if p.Published {
		now := time.Now()
		r.FirstPublishedAt = &now
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := s.checkPlace(tx, p.NamespaceID, p.Slug); err != nil {
			return err
		}
		return tx.Create(&r).Error
	})
	if err != nil {
		return s.slugTaken(err, p.Slug)
	}
	p.ID, p.Kind = int64(r.ID), kind
	p.FirstPublishedAt = r.FirstPublishedAt
	p.CreatedAt = r.CreatedAt
	p.UpdatedAt = r.UpdatedAt
	p.ContentUpdatedAt = r.ContentUpdatedAt
	return nil
}

func (s *PostStore) Update(p *Post) error {
	if !slugRe.MatchString(p.Slug) {
		return fmt.Errorf("invalid slug %q: must match %s", p.Slug, slugRe)
	}
	tags, err := s.resolveTags(p.Tags)
	if err != nil {
		return err
	}
	fields := map[string]any{"published": p.Published}
	if p.Published {
		// Set once, on the first publish; later publishes keep it.
		fields["first_published_at"] = gorm.Expr("COALESCE(first_published_at, ?)", time.Now())
	}
	return s.writePost(p, tags, fields, false)
}

// ErrLiveOnce: UpdateDraft found the post already published once.
var ErrLiveOnce = errors.New("post has been published")

// ErrEditConflict: the post's content changed since the edit started (see
// writePost).
var ErrEditConflict = errors.New("post was changed since the edit started")

// UpdateContent saves a post's slug and content (see writePost), leaving its published state alone: a plain save must never publish or unpublish,
// whatever the caller read earlier.
func (s *PostStore) UpdateContent(p *Post) error { return s.updateContent(p, false) }

// UpdateDraft is UpdateContent for someone who may only edit
// never-published drafts. The check is made under the post's row lock, so
// a post published a moment earlier is left alone (ErrLiveOnce).
func (s *PostStore) UpdateDraft(p *Post) error { return s.updateContent(p, true) }

func (s *PostStore) updateContent(p *Post, draftOnly bool) error {
	if !slugRe.MatchString(p.Slug) {
		return fmt.Errorf("invalid slug %q: must match %s", p.Slug, slugRe)
	}
	tags, err := s.resolveTags(p.Tags)
	if err != nil {
		return err
	}
	return s.writePost(p, tags, map[string]any{}, draftOnly)
}

// writePost saves p's slug, title, body, date, summary, photos, tags and
// namespace, plus fields, in one transaction holding the post's row lock. content_updated_at moves
// only if something besides the slug actually changes. A landing page that
// is moved or unpublished stops being one. draftOnly refuses a post
// that has been live (ErrLiveOnce). If p.ContentUpdatedAt is set, it is
// the content version the edit started from: if the post's content has
// changed since, nothing is written (ErrEditConflict). Zero skips the
// check. On success p.ContentUpdatedAt is the post's new content version.
func (s *PostStore) writePost(p *Post, tags []dbTag, fields map[string]any, draftOnly bool) error {
	date, summary, err := checkLabels(p)
	if err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		cur, err := s.lockPostInSite(tx, p.ID)
		if err != nil {
			return err
		}
		if draftOnly && cur.FirstPublishedAt != nil {
			return ErrLiveOnce
		}
		if !p.ContentUpdatedAt.IsZero() && !cur.ContentUpdatedAt.Equal(p.ContentUpdatedAt) {
			return ErrEditConflict
		}
		if err := s.checkPlace(tx, p.NamespaceID, p.Slug); err != nil {
			return err
		}
		moved := nsID(cur.NamespaceID) != p.NamespaceID
		version := cur.ContentUpdatedAt
		var curTags []dbTag
		if err := tx.Model(cur).Association("Tags").Find(&curTags); err != nil {
			return err
		}
		photos, err := cur.newPhotos(p.Photos)
		if err != nil {
			return err
		}
		fields["slug"], fields["title"], fields["body"], fields["photos"] = p.Slug, p.Title, p.Body, photos
		fields["post_date"], fields["summary"] = date, summary
		fields["namespace_id"] = nsRef(p.NamespaceID)
		// Publishing clears it too: an unpublished post still has it if a
		// release from before namespaces unpublished it.
		if published, ok := fields["published"].(bool); moved || ok && !(published && cur.Published) {
			fields["is_landing"] = false
		}
		if moved || cur.Title != p.Title || cur.Body != p.Body || cur.PostDate != date || cur.Summary != summary ||
			cur.Photos != photos || !sameTags(curTags, tags) {
			version = dbNow()
			fields["content_updated_at"] = version
		}
		target := dbPost{ID: cur.ID}
		if err := tx.Model(&target).Updates(fields).Error; err != nil {
			return s.slugTaken(err, p.Slug)
		}
		if err := tx.Model(&target).Association("Tags").Replace(tags); err != nil {
			return err
		}
		p.ContentUpdatedAt = version
		return nil
	})
}

// newPhotos is the photos column after saving these on r: what it was if r is
// an article, or if photos is nil.
func (r *dbPost) newPhotos(photos []Photo) (string, error) {
	if r.Kind != KindMosaic || photos == nil {
		return r.Photos, nil
	}
	return encodePhotos(photos)
}

// sameTags reports whether a and b hold the same tags, in any order.
func sameTags(a, b []dbTag) bool {
	ids := func(ts []dbTag) []uint {
		out := make([]uint, len(ts))
		for i, t := range ts {
			out[i] = t.ID
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(ids(a), ids(b))
}

func (s *PostStore) Delete(id int64) error {
	// Matches Update's contract: a cross-site id deletes nothing, and that
	// has to be an error rather than a silent no-op.
	res := s.db.Where("site_id = ?", s.siteID).Delete(&dbPost{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("post %d not found in site %d", id, s.siteID)
	}
	return nil
}

// DeleteDraft is Delete for someone who may only delete never-published
// drafts. The check is part of the DELETE, so a post published a moment
// earlier is left alone (ErrLiveOnce): on Postgres the statement waits for
// the publish to commit and then re-checks the row.
func (s *PostStore) DeleteDraft(id int64) error {
	res := s.db.Where("site_id = ? AND first_published_at IS NULL", s.siteID).Delete(&dbPost{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		var n int64
		if err := s.db.Model(&dbPost{}).Where("site_id = ? AND id = ?", s.siteID, id).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrLiveOnce
		}
		return fmt.Errorf("post %d not found in site %d", id, s.siteID)
	}
	return nil
}

// AllTags lists the tags of the posts namespace ns lists (see Listed). It
// feeds public pages, so a draft's tags must never appear here; admin views
// count every tag through Stats.
func (s *PostStore) AllTags(ns int64) ([]string, error) {
	var names []string
	err := s.inNamespace(s.db.Model(&dbTag{}), ns).
		Distinct("tags.name").
		Joins("JOIN post_tags ON post_tags.tag_id = tags.id").
		Joins("JOIN posts ON posts.id = post_tags.post_id AND posts.published = ? AND posts.is_landing = ?", true, false).
		Where("tags.site_id = ?", s.siteID).
		Order("tags.name").
		Pluck("tags.name", &names).Error
	if err != nil {
		return nil, err
	}
	return names, nil
}

func (s *PostStore) Stats() (total, published, drafts, tagCount int, err error) {
	var t, p, tc int64
	if err = s.db.Model(&dbPost{}).Where("site_id = ?", s.siteID).Count(&t).Error; err != nil {
		return
	}
	if err = s.db.Model(&dbPost{}).Where("site_id = ? AND published = ?", s.siteID, true).Count(&p).Error; err != nil {
		return
	}
	if err = s.db.Model(&dbTag{}).Where("site_id = ?", s.siteID).Count(&tc).Error; err != nil {
		return
	}
	total = int(t)
	published = int(p)
	drafts = total - published
	tagCount = int(tc)
	return
}

// MaxTags is the most tags a post can have. Each of them costs a query.
const MaxTags = 500

func checkTags(names []string) error {
	if len(names) > MaxTags {
		return invalid("a post can have at most %d tags", MaxTags)
	}
	return nil
}

// resolveTags finds or creates each tag by name (scoped to this site) and
// returns the dbTag slice.
//
// The site_id condition is written as explicit SQL rather than as a
// struct-based Where: GORM omits zero-valued struct fields from the
// generated WHERE clause, so an unscoped store would look up tags by name
// alone and attach another site's tag row to this site's post.
func (s *PostStore) resolveTags(names []string) ([]dbTag, error) {
	if err := checkTags(names); err != nil {
		return nil, err
	}
	return s.resolveTagsOn(s.db, names)
}

// resolveTagsOn is resolveTags through db, which may be a transaction.
// Tags are taken in sorted order: inside a transaction each new tag stays
// locked until commit, and two transactions creating the same new tags in
// opposite orders would deadlock.
func (s *PostStore) resolveTagsOn(db *gorm.DB, names []string) ([]dbTag, error) {
	clean := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			clean = append(clean, name)
		}
	}
	slices.Sort(clean)
	clean = slices.Compact(clean)
	var tags []dbTag
	for _, name := range clean {
		var t dbTag
		err := retryOnDuplicate(db, func(tx *gorm.DB) error {
			t = dbTag{}
			return tx.Where("site_id = ? AND name = ?", s.siteID, name).
				Attrs(dbTag{SiteID: s.siteID, Name: name}).
				FirstOrCreate(&t).Error
		})
		if err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// nsRef is a namespace ID as posts.namespace_id has it: nil for the first.
func nsRef(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

func nsID(ref *int64) int64 {
	if ref == nil {
		return 0
	}
	return *ref
}

// checkPlace refuses to put a post with this slug in namespace ns if there
// is no such namespace on the site, or if something else has the post's
// address: another namespace, or ntx's own pages (see
// validate.ReservedPostSlugs). It reads the site under a key-share lock held
// until tx ends, so a path set or a namespace changed at the same moment
// waits for this post and then sees it (checkAddresses has the other half).
func (s *PostStore) checkPlace(tx *gorm.DB, ns int64, slug string) error {
	var site dbSite
	err := tx.Clauses(clause.Locking{Strength: "KEY SHARE"}).
		Select("id", "path", "about_slug", "posts_name").First(&site, "id = ?", s.siteID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("site %d not found", s.siteID)
	}
	if err != nil {
		return err
	}
	namespaces, err := loadNamespaces(tx, &site)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(namespaces, func(n Namespace) bool { return n.ID == ns })
	if i < 0 {
		return invalid("the namespace you picked no longer exists; pick another")
	}
	if ns == 0 && site.Path != "" && slices.Contains(validate.ReservedPostSlugs(site.AboutSlug), slug) {
		return invalid("the slug %q is used by ntx's own pages on this site; pick another", slug)
	}
	for _, other := range namespaces {
		if at, ok := postSlugAt(namespaces[i], other.Route); ok && at == slug {
			return invalid("a post with the slug %q in %q would be at %s, where the namespace %q is", slug, namespaces[i].Label(), other.Route, other.Label())
		}
	}
	return nil
}

// slugTaken turns a unique-constraint failure writing a post row into a
// form error. (site_id, slug) is the only unique key such a write can break:
// posts_one_landing is the other one, and post writes only ever clear
// is_landing. The index is the only check, so two requests can't both take
// a slug.
func (s *PostStore) slugTaken(err error, slug string) error {
	if isDuplicate(s.db, err) {
		return invalid("another post on this site already uses the slug %q", slug)
	}
	return err
}

// toList is records, sorted by created_at, as a list of posts: newest first.
func toList(records []dbPost) ([]Post, error) {
	posts := make([]Post, len(records))
	for i, r := range records {
		p, err := toPost(r)
		if err != nil {
			return nil, err
		}
		posts[i] = *p
	}
	newestFirst(posts)
	return posts, nil
}

func toPost(r dbPost) (*Post, error) {
	photos, err := decodePhotos(r.Photos)
	if err != nil {
		return nil, fmt.Errorf("post %d: %w", r.ID, err)
	}
	p := &Post{
		ID:        int64(r.ID),
		Kind:      r.Kind,
		Photos:    photos,
		Slug:      r.Slug,
		Title:     r.Title,
		Body:      r.Body,
		PostDate:  r.PostDate,
		Summary:   r.Summary,
		Published: r.Published,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,

		ContentUpdatedAt: r.ContentUpdatedAt,

		FirstPublishedAt: r.FirstPublishedAt,
		AuthorID:         r.AuthorID,

		NamespaceID: nsID(r.NamespaceID),
		Landing:     r.IsLanding,
	}
	for _, t := range r.Tags {
		p.Tags = append(p.Tags, t.Name)
	}
	return p, nil
}
