# Namespaces — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A site's posts can live in several namespaces, each with a name, a route and an optional landing page.

**Architecture:** The first namespace is implied (`namespace_id` null, ID 0 in Go); others are rows. `models.Site.Namespaces` carries them through the registry, so `Mount` can pick the namespace with the longest matching route before the site's own routes. The landing page is a flag on the post, read per request. One function checks a site's addresses for clashes, under the site's row lock.

**Tech Stack:** Go, chi v5, gorm, goose, goldmark. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-15-namespaces-design.md`

## Global Constraints

- **One namespace, no landing page:** every public response, admin page (except the new menu link) and generated file is what it is on `main`.
- **First namespace:** ID 0, `posts.namespace_id` null, route = the site's path or `/blog`, never deleted.
- **Route:** `validate.Route`, the same rules as `validate.Path`, not empty, from the top of the domain.
- **Landing post:** published, in that namespace, at most one; cleared by unpublish, move and delete.
- **Full list:** `<route>/_all`. **Redirects to a post's address** are 302.
- **Lock order:** person, site, post. Namespace writes start with `lockSite`.
- **Form errors** are `*models.ValidationError`; unique-constraint errors never reach a handler.
- **Both databases:** `dbtest.Open`, and `whileOpen` for races.
- **Public repo:** `example.com` only. Commits end with the `Co-Authored-By` line.

## Review Focus

1. **An editor opened before a second namespace existed** (no `namespace` field) must not move the post. (Task 5.)
2. **A namespace deleted while a post editor has it selected:** a form error with the text kept, not a 500. (Task 5.)
3. **A site's path set or cleared** so that the first namespace lands on another's route, or a route lands on ntx's own pages. (Task 2.)
4. **Landing post unpublished and published again:** the route is a list; the post has its own address again. (Task 3, Task 4.)
5. **A namespace's route that contains the site's path** (`/a` and `/a/b`): the site's admin still answers. (Task 4.)

---

### Task 1: Schema and the namespaces on a site

**Files:** create `internal/db/migrations/{sqlite,postgres}/102_namespaces.sql`, `internal/models/namespace.go`, `internal/models/namespace_test.go`; modify `internal/models/site.go`, `internal/sitereg/registry.go`, `internal/validate/validate.go`; tests beside them and in `internal/db/db_test.go`.

**Produces:**
- `validate.Route(s string) error`
- `type Namespace struct { ID int64; Name, Route string }`, `(Namespace) First() bool`, `(Namespace) Label() string`
- `Site.Namespaces []Namespace`, `(*Site) PostsRoute() string`, `(*Site) Namespace(id int64) *Namespace`

- [ ] Tests: `TestUpgradeAddsNamespaces` (a v101 database with a post and a revision opens; both are in the first namespace), `TestFirstNamespace` (route and label at the root and under paths), `TestRoute`, registry copies don't share the slice.
- [ ] See them fail, implement, see them pass on both databases, commit.

### Task 2: Namespace writes and address checks

**Files:** `internal/models/namespace.go`, `internal/models/site.go`, `internal/models/post.go`; tests `namespace_test.go`.

**Produces:**
- `(*SiteStore) CreateNamespace(siteID int64, n *Namespace) error`
- `(*SiteStore) UpdateNamespace(siteID int64, n Namespace, landingID int64) error`
- `(*SiteStore) DeleteNamespace(siteID, id, moveTo int64) error`
- `checkAddresses(tx *gorm.DB, site *dbSite) error`

- [ ] Tests: a table of clashes, each tried from both sides (namespace/namespace, section, own page, post slug, site path), at the root and under a path; allowed neighbours; names required and unique (first's label included), except the first's; delete moves posts and pending changes, clears the landing page, and refuses when a moved post would be hidden; another site's namespace is never touched.
- [ ] Race tests: a post created while a namespace takes its address, and the reverse; a post created in a namespace being deleted; two namespaces with one route.
- [ ] See them fail, implement, pass on both databases, commit.

### Task 3: Posts in namespaces

**Files:** `internal/models/post.go`, `internal/models/revision.go`; tests `namespace_test.go`, existing post tests.

**Produces:**
- `Post.NamespaceID int64`, `Post.Landing bool`, `Revision.NamespaceID int64`
- `(*PostStore) Listed(ns int64, tag string) ([]Post, error)`, `AllTags(ns int64)`, `LandingPost(ns int64) (*Post, error)`, `LandingPosts() (map[int64]Post, error)`, `NamespaceCounts() (map[int64]int, error)`
- `SavePending` takes the edit as a `*Post`.

- [ ] Tests: lists, tags and landing are per namespace; a move bumps `ContentUpdatedAt` and makes older pending changes stale; unpublish, move, delete and a published pending move clear the landing page, a plain save doesn't; unknown or foreign namespace is a `ValidationError`.
- [ ] See them fail, implement, pass on both databases, commit.

### Task 4: Public pages

**Files:** `internal/handlers/{routes,blog,home,handler}.go`; tests `internal/handlers/namespace_test.go`.

**Produces:** `postPath(site, post) string`; theme data `Namespaces`, `Namespace`, `ListPath`; `nsTemplate` lookup.

- [ ] Tests: the spec's request table, at the root and under a path, for the first and for another namespace; longest match; theme lookup and fallbacks; one-namespace site has no `/_all`.
- [ ] See them fail, implement, pass, commit.

### Task 5: The editor, posts list and review page

**Files:** `internal/handlers/{admin,pending}.go`, `internal/adminui/templates/{editor,posts,pending}.html`.

- [ ] Tests: dropdown only with several; choice saved on create, edit and as pending; missing field keeps the namespace; deleted namespace comes back as a form error; landing notices; publishing a pending move that would clash shows the reason.
- [ ] See them fail, implement, pass, commit.

### Task 6: Admin > namespaces

**Files:** create `internal/handlers/namespaces.go`, `internal/adminui/templates/{namespaces,namespace_form,namespace_delete}.html`; modify `routes.go`, `layout.html`, `adminui.go`.

- [ ] Tests: site admins only; add, edit, delete, errors shown on the form with what was typed; first can't be deleted or rerouted; the admin crawl covers the new pages.
- [ ] See them fail, implement, pass, commit.

### Task 7: Themes and `ntx generate`

**Files:** `themes/*/templates/{base,blog/index,blog/post,blog/landing}.html`, `internal/handlers/generate.go`.

- [ ] Tests: shipped themes' output with one namespace is unchanged; with several, every link on every page works; `generate` writes every namespace, landing pages and `_all`.
- [ ] See them fail, implement, pass, commit.

### Task 8: Docs

`docs/usage.md` (namespaces, theme data, sections, generate, nginx), `docs/ai-context.md`, `README.md`. Run the nginx example.

### Task 9: Verify

`go vet`, `go test -race`, Postgres, the real binary by hand, one-namespace comparison with `main`, independent review, PR, CI.
