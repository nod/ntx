package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"

	"github.com/nod/ntx/internal/db"
	"github.com/nod/ntx/internal/db/dbtest"
)

func exec(t *testing.T, d *gorm.DB, q string, args ...any) error {
	t.Helper()
	return d.Exec(q, args...).Error
}

func count(t *testing.T, d *gorm.DB, table string) int64 {
	t.Helper()
	var n int64
	if err := d.Raw("SELECT COUNT(*) FROM " + table).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFreshSchemaHasAllTables(t *testing.T) {
	d := dbtest.Open(t)
	for _, table := range []string{
		"users", "identities", "sites", "memberships", "invites", "sessions",
		"posts", "post_revisions", "tags", "post_tags", "sections", "section_pages",
	} {
		if !d.Migrator().HasTable(table) {
			t.Errorf("table %q missing from the fresh schema", table)
		}
	}
}

// A database migrated by an earlier ntx has goose versions 1-3 recorded. A
// rewritten schema would be skipped silently on it, so Open must refuse.
func TestRefusesLegacyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY, version_id INTEGER, is_applied INTEGER, tstamp TEXT)",
		"INSERT INTO goose_db_version (version_id, is_applied, tstamp) VALUES (3, 1, '2026-01-01')",
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	d, err := db.Open("sqlite://" + path)
	if err == nil {
		s, _ := d.DB()
		s.Close()
		t.Fatal("expected Open to refuse a pre-100 database")
	}
	if !errors.Is(err, db.ErrLegacySchema) || !strings.Contains(err.Error(), "delete") {
		t.Errorf("expected ErrLegacySchema telling the operator to delete the database, got: %v", err)
	}
}

// Foreign keys must be on for every connection, or deleting a site would
// leave its posts and sessions behind.
func TestDeletingSiteCascades(t *testing.T) {
	d := dbtest.Open(t)
	must := func(q string, args ...any) {
		t.Helper()
		if err := exec(t, d, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must("INSERT INTO users (id, name, is_root, is_platform_admin, created_at) VALUES (1, 'root', TRUE, FALSE, CURRENT_TIMESTAMP)")
	must("INSERT INTO sites (id, key, hostname, name, description, about_slug, theme, created_at, updated_at) VALUES (1, 'a', 'a.example.com', 'A', '', 'about', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)")
	must("INSERT INTO posts (site_id, slug, title, body, published, created_at, updated_at, content_updated_at) VALUES (1, 'p', 'P', '.', FALSE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)")
	must("INSERT INTO sessions (token_hash, user_id, site_id, created_at, expires_at, last_seen_at) VALUES ('h', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)")
	must("DELETE FROM sites WHERE id = 1")
	if n := count(t, d, "posts"); n != 0 {
		t.Errorf("posts should cascade with their site, %d left", n)
	}
	if n := count(t, d, "sessions"); n != 0 {
		t.Errorf("sessions should cascade with their site, %d left", n)
	}
}

func TestOnlyOneRootUser(t *testing.T) {
	d := dbtest.Open(t)
	if err := exec(t, d, "INSERT INTO users (name, is_root, is_platform_admin, created_at) VALUES ('root', TRUE, FALSE, CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	if err := exec(t, d, "INSERT INTO users (name, is_root, is_platform_admin, created_at) VALUES ('root2', TRUE, FALSE, CURRENT_TIMESTAMP)"); err == nil {
		t.Error("a second is_root user must be rejected")
	}
	if err := exec(t, d, "INSERT INTO users (email, name, is_root, is_platform_admin, created_at) VALUES ('a@x.com', 'a', FALSE, FALSE, CURRENT_TIMESTAMP)"); err != nil {
		t.Errorf("ordinary users must be allowed: %v", err)
	}
}

func TestOnePendingInvitePerSiteEmail(t *testing.T) {
	d := dbtest.Open(t)
	if err := exec(t, d, "INSERT INTO sites (id, key, hostname, name, description, about_slug, theme, created_at, updated_at) VALUES (1, 'a', 'a.example.com', 'A', '', 'about', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	ins := func(hash string, usedAt any) error {
		return exec(t, d, "INSERT INTO invites (site_id, email, role, can_publish, token_hash, expires_at, used_at, created_at) VALUES (1, 'b@x.com', 'contributor', FALSE, ?, CURRENT_TIMESTAMP, ?, CURRENT_TIMESTAMP)", hash, usedAt)
	}
	if err := ins("t1", nil); err != nil {
		t.Fatal(err)
	}
	if err := ins("t2", nil); err == nil {
		t.Error("a second pending invite for the same site and email must be rejected")
	}
	if err := ins("t3", "2026-01-01 00:00:00"); err != nil {
		t.Errorf("a used invite alongside a pending one must be allowed: %v", err)
	}
}

// A database from before sites had a path upgrades in place, with every
// site at the root.
func TestUpgradeAddsSitePath(t *testing.T) {
	raw, open := databaseAt(t, 100)
	if _, err := raw.Exec("INSERT INTO sites (key, hostname, name, theme, created_at, updated_at) VALUES ('a', 'a.example.com', 'A', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	path := "unset"
	if err := open().Raw("SELECT path FROM sites WHERE key = 'a'").Scan(&path).Error; err != nil {
		t.Fatal(err)
	}
	if path != "" {
		t.Errorf("an existing site's path = %q, want empty", path)
	}
}

// Posts and pending changes from before namespaces are in the first one.
func TestUpgradeAddsNamespaces(t *testing.T) {
	raw, open := databaseAt(t, 101)
	for _, q := range []string{
		"INSERT INTO sites (id, key, hostname, name, theme, created_at, updated_at) VALUES (1, 'a', 'a.example.com', 'A', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO posts (id, site_id, slug, title, body, published, created_at, updated_at, content_updated_at) VALUES (1, 1, 'p', 'P', '.', TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO post_revisions (post_id, title, body, base_updated_at, created_at, updated_at) VALUES (1, 'P', '.', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := open()
	for q, want := range map[string]int{
		"SELECT COUNT(*) FROM sites WHERE posts_name = ''":                             1,
		"SELECT COUNT(*) FROM posts WHERE namespace_id IS NULL AND is_landing = FALSE": 1,
		"SELECT COUNT(*) FROM post_revisions WHERE namespace_id IS NULL":               1,
		"SELECT COUNT(*) FROM namespaces":                                              0,
	} {
		var n int
		if err := d.Raw(q).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
}

// Everything from before mosaics is an article, and pending changes from
// then record no photos.
func TestUpgradeAddsMosaics(t *testing.T) {
	raw, open := databaseAt(t, 102)
	for _, q := range []string{
		"INSERT INTO sites (id, key, hostname, name, theme, created_at, updated_at) VALUES (1, 'a', 'a.example.com', 'A', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO posts (id, site_id, slug, title, body, published, created_at, updated_at, content_updated_at) VALUES (1, 1, 'p', 'P', '.', TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO post_revisions (post_id, title, body, base_updated_at, created_at, updated_at) VALUES (1, 'P', '.', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := open()
	for _, q := range []string{
		"SELECT COUNT(*) FROM posts WHERE kind = 'article' AND photos = ''",
		"SELECT COUNT(*) FROM post_revisions WHERE photos = ''",
	} {
		var n int
		if err := d.Raw(q).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s = %d, want 1", q, n)
		}
	}
}

// Posts and pending changes from before dates and summaries have neither.
func TestUpgradeAddsDatesAndSummaries(t *testing.T) {
	raw, open := databaseAt(t, 103)
	for _, q := range []string{
		"INSERT INTO sites (id, key, hostname, name, theme, created_at, updated_at) VALUES (1, 'a', 'a.example.com', 'A', 'default', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO posts (id, site_id, slug, title, body, published, created_at, updated_at, content_updated_at) VALUES (1, 1, 'p', 'P', '.', TRUE, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
		"INSERT INTO post_revisions (post_id, title, body, base_updated_at, created_at, updated_at) VALUES (1, 'P', '.', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)",
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d := open()
	for _, table := range []string{"posts", "post_revisions"} {
		var n int
		if err := d.Raw("SELECT COUNT(*) FROM " + table + " WHERE post_date = '' AND summary = ''").Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s: %d rows with neither, want 1", table, n)
		}
	}
}

// Every migration can be undone: nothing in ntx does it, but someone
// going back a release by hand would.
func TestMigrationsGoDown(t *testing.T) {
	raw, open := databaseAt(t, 101)
	open()
	dialect, dir := goose.DialectSQLite3, "migrations/sqlite"
	if os.Getenv(dbtest.EnvDSN) != "" {
		dialect, dir = goose.DialectPostgres, "migrations/postgres"
	}
	p, err := goose.NewProvider(dialect, raw, os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

// databaseAt creates a database as a release with the given schema version
// left it. open then opens it with this one.
func databaseAt(t *testing.T, version int64) (raw *sql.DB, open func() *gorm.DB) {
	t.Helper()
	dsn, driver, source := "", "sqlite", filepath.Join(t.TempDir(), "old.db")
	dialect, dir := goose.DialectSQLite3, "migrations/sqlite"
	if os.Getenv(dbtest.EnvDSN) != "" {
		source = dbtest.Schema(t)
		dsn, driver, dialect, dir = source, "pgx", goose.DialectPostgres, "migrations/postgres"
	} else {
		dsn = "sqlite://" + source
	}
	raw, err := sql.Open(driver, source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	old, err := goose.NewProvider(dialect, raw, os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.UpTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
	return raw, func() *gorm.DB {
		t.Helper()
		d, err := db.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			s, _ := d.DB()
			s.Close()
		})
		return d
	}
}
