# Serving a site under a path — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A site can be served under a path (`https://example.com/posts`), with everything ntx serves for it under that path and a plain 404 outside it.

**Architecture:** `models.Site` gains `Path`. `Handler.Mount` builds a root route table and an under-a-path one that share all but the post routes, and cuts the path off before routing. Links are built from one value, `BasePath`, in the admin templates, the redirect helper, `externalURL`, the cookies and the theme data. Image links in posts are prefixed while rendering.

**Tech Stack:** Go, chi v5, gorm, goose, goldmark. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-15-serving-path-design.md`

## Global Constraints

- **Root sites don't change.** With an empty path, every URL, page, cookie and generated file is what it is on `main`.
- **`Path`** is `""` or `/seg[/seg…]`, each segment passing `validate.Segment`, with no trailing slash.
- **Reserved post slugs** under a path: `admin`, `auth`, `invite`, `media`, `static`, and `about` unless the site's about slug is `about`.
- **Outside the path** is `http.NotFound`.
- **Stored bodies** keep `/media/<name>`. The upload reply keeps `"url": "/media/<name>"`.
- **Both databases:** tests open theirs with `dbtest.Open`, and race tests use `whileOpen`.
- **Public repo:** `example.com` only.
- **Commits** end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **`/posts/` with a trailing slash** serves the list, with no redirect. (Task 3 `TestPathRoutes`.)
2. **A sibling that shares the prefix** (`/postscript`, `/posts2/x`) is a 404. (Task 3 `TestOutsidePathIs404`.)
3. **A default site with an `about` post** can be given a path, and `/posts/about` is the post, not a redirect loop. (Task 2 `TestPathAllowsAboutPost`, Task 3 `TestAboutUnderPath`.)
4. **Root changes the path of the site they're signed in on:** the redirect, or the form shown again after a refused provider, uses the new path. (Task 4 `TestEditingOwnSitesPath`.)
5. **An old invite link after a path change** is a 404 whose token isn't logged. (Task 4 `TestRequestLogRedactsUnderAnyPath`.)

---

### Task 1: The setting

**Files:**
- Create: `internal/db/migrations/{sqlite,postgres}/101_site_path.sql`
- Modify: `internal/validate/validate.go`, `internal/models/site.go`
- Test: `internal/validate/validate_test.go`, `internal/models/site_path_test.go`, `internal/db/db_test.go`

**Interfaces:**
- Produces: `validate.Path(p string) error` (accepts `""`), `models.NormalizePath(s string) string`, `models.Site.Path string`.

- [ ] **Step 1: Failing tests**
  - `TestPath`: accepts `""`, `/posts`, `/a/b`, `/a.b_c-1`; refuses `posts`, `/`, `/posts/`, `//posts`, `/a//b`, `/..`, `/a/../b`, `/a b`, `/a?b`, `/https://example.com`.
  - `TestNormalizePath`: `" /posts/ "` → `/posts`, `posts` → `/posts`, `/` → `""`, `""` → `""`.
  - `TestSitePathSavedAndLoaded`: `Create` with `Path: "posts/"`, then `List` gives `/posts`; `Update` to `""` gives `""`; `Update` to `/a b` is a `*ValidationError` and changes nothing.
  - `TestPathChangeEndsSessions`: `Update` with another path deletes the site's sessions; `Update` with the same path keeps them.
  - `TestUpgradeAddsSitePath` (`internal/db`): a database migrated only to 100, holding a site, opens, and the site's `path` is `''`.
- [ ] **Step 2: Run them.** Expected: they fail to compile or fail on the missing column.
- [ ] **Step 3: Implement.** The migration is `ALTER TABLE sites ADD COLUMN path TEXT NOT NULL DEFAULT '';` (down: `DROP COLUMN path`). `normalizeSite` tidies and checks `Path`. `updateSite` reads the current row `FOR UPDATE` inside its transaction and deletes sessions when the hostname or the path changes.
- [ ] **Step 4: Run** `go test ./internal/validate ./internal/models ./internal/db`. Expected: PASS.
- [ ] **Step 5: Commit** "Store a serving path per site".

### Task 2: Reserved post slugs

**Files:**
- Modify: `internal/validate/validate.go`, `internal/models/site.go`, `internal/models/post.go`
- Test: `internal/models/site_path_test.go`

**Interfaces:**
- Produces: `validate.ReservedPostSlugs(aboutSlug string) []string`; `(*PostStore).checkSlug(tx *gorm.DB, slug string) error`.

- [ ] **Step 1: Failing tests**
  - `TestReservedSlugsUnderPath`: with a path, `Create`, `Update`, `UpdateContent` and `UpdateDraft` refuse each reserved slug with a `*ValidationError`, and accept `blog`. At the root all are accepted.
  - `TestSettingPathRefusedByPosts`: a root site with a draft `admin` and a published `static`: setting the path is a `*ValidationError` naming both, and the stored path stays `""`.
  - `TestPathAllowsAboutPost`: a site with the default about slug and a post `about` accepts a path; changing the about slug to `me` through `SaveSettings` is then refused, naming `about`.
  - `TestSettingPathWaitsForPostWrite` and `TestPostWriteWaitsForSettingPath`: each holds the other write open with `whileOpen`; the later one is refused.
- [ ] **Step 2: Run them.** Expected: FAIL, nothing is refused.
- [ ] **Step 3: Implement.** `checkSlug` reads the site row under `FOR KEY SHARE`. `Create` runs it and the insert in one transaction; `writePost` runs it after its draft and conflict checks. `normalizeSite` looks up the site's posts with a reserved slug when `Path` isn't empty.
- [ ] **Step 4: Run** `go test ./internal/models` on SQLite and Postgres. Expected: PASS.
- [ ] **Step 5: Commit** "Refuse post slugs that ntx's own pages use on a site with a path".

### Task 3: Routing

**Files:**
- Modify: `internal/handlers/routes.go`, `internal/handlers/home.go`, `internal/handlers/blog.go`
- Test: `internal/handlers/path_test.go`

**Interfaces:**
- Produces: `(h *Handler) routes(underPath bool) chi.Router`, `(h *Handler) showPost(w, r, site, slug)`. Test helper `(e *env) setPath(path string)`, which saves the path and reloads the registry and `e.siteA`.

- [ ] **Step 1: Failing tests**, each run for `""` and `/posts` (and `/a/b` for `TestPathRoutes`)
  - `TestPathRoutes`: list (with and without a trailing slash under a path), `?tag=`, post, draft 404, static file, image, section page, `/admin/login`, `/admin/assets/admin.css`, invite page, `/auth/start`.
  - `TestOutsidePathIs404`: `/`, `/blog`, `/blog/hello`, `/admin/login`, `/static/css/x.css`, `/postscript`, `/posts2/x`, `/po%73ts/hello` are 404 with the body `404 page not found`; so is `/posts/blog/hello`.
  - `TestAboutUnderPath`: about slug `about` serves the post at `/posts/about`; `me` redirects to `/posts/me`; at the root it redirects to `/blog/<slug>`.
  - `TestReservedSlugsCoverRoutes`: walks `routes(true)`; every fixed first segment is in `ReservedPostSlugs("x")`.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement.** `Mount` registers one `/*` handler that picks the table from `sitectx.From(r).Path` and cuts `URL.Path` and `URL.RawPath`.
- [ ] **Step 4: Run** `go test ./internal/handlers ./internal/server`. Expected: PASS.
- [ ] **Step 5: Commit** "Route a site under its path".

### Task 4: Links, redirects, cookies and the log

**Files:**
- Modify: every admin template with a URL; `internal/handlers/{handler,admin,pending,members,settings,platform,users,signin}.go`, `internal/auth/auth.go`, `internal/server/server.go`
- Test: `internal/handlers/path_test.go`, `internal/auth/auth_test.go`, `internal/server/server_test.go`

**Interfaces:**
- Produces: `basePath(r *http.Request) string`; `(h *Handler) redirect(w, r, to string)` (303, adds the base path); `(h *Handler) withFreshSite(r) *http.Request`; `(*auth.Manager).Login(w, user, site *models.Site) error`; `(*auth.Manager).Logout(w, r, site *models.Site) error`. Admin pages get `BasePath`. The site form has the field `path`.

- [ ] **Step 1: Failing tests**
  - `TestAdminLinksStayUnderPath`: as root, for `""` and `/posts`, fetch every admin page; each `href`, `src`, `action`, `formaction`, `data-upload` and meta refresh URL that starts with `/` starts with `<path>/admin/` or `<path>/auth/`.
  - `TestAdminRedirectsUnderPath`: anonymous, sign-in, sign-out, creating a post, saving settings and adding a member all redirect under the path.
  - `TestSignInUnderPath`: the provider gets `redirect_uri=https://a.example.com/posts/auth/callback`; the flow cookie has `Path=/posts/auth`, the session cookie `Path=/posts`; the interstitial goes to `/posts/admin/posts`. The same at the root with `/auth` and `/`.
  - `TestExternalURLsUnderPath`: the invite link and the site form's callback URL include the path.
  - `TestSiteFormSavesPath`: posting `path=posts/` saves `/posts`; the sites list shows `a.example.com/posts`; a clash re-shows the form with the error; saving the settings page keeps the path.
  - `TestEditingOwnSitesPath`: see Review Focus 4.
  - `TestRequestLogRedactsUnderAnyPath` (`internal/server`): secrets in `/posts/invite/…`, `/posts/auth/callback?…`, `/posts/auth/start?…` and, with the path set, the old `/invite/…` don't reach the log.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** "Keep admin links, redirects and cookies under the site's path".

### Task 5: Images in posts

**Files:**
- Modify: `internal/handlers/blog.go`, `internal/handlers/generate.go`
- Test: `internal/handlers/path_test.go`

**Interfaces:**
- Produces: `renderMarkdown(src, basePath string) (template.HTML, error)`.

- [ ] **Step 1: Failing test** `TestImageLinksFollowPath`: images, linked images, reference-style images and `#fragment` links to `/media/<valid name>` gain the path; `/media/logo.png`, `https://example.com/media/<valid name>`, `/blog/x` and code spans don't. With `""` the output is the same as plain goldmark's.
- [ ] **Step 2: Run it.** Expected: FAIL.
- [ ] **Step 3: Implement** by parsing, walking the tree for `*ast.Image` and `*ast.Link`, then rendering.
- [ ] **Step 4: Run** `go test ./internal/handlers`. Expected: PASS.
- [ ] **Step 5: Commit** "Point images in posts at the site's path when rendering".

### Task 6: Themes and static generation

**Files:**
- Modify: `internal/handlers/handler.go` (`siteData`), `internal/handlers/generate.go`, `themes/*/templates/**`
- Test: `internal/handlers/path_test.go`

**Interfaces:**
- Produces: `blogPath(site *models.Site) string`; theme data `BasePath`, `BlogPath`.

- [ ] **Step 1: Failing tests**
  - `TestShippedThemesUnderPath`: for each theme in `themes/`, the list, a tag page and a post on a site at `/posts` contain no root-relative URL outside `/posts`, and the stylesheet they link to loads.
  - `TestShippedThemesAtRoot`: the same pages plus home link to `/blog`, `/static/css/main.css` and `/about`.
  - `TestGenerateUnderPath`: `out/a/posts/index.html`, `out/a/posts/hello/index.html`, `out/a/posts/projects/one/index.html`, `out/a/posts/static/css/x.css` and `out/a/posts/media/<name>` exist; `out/a/index.html` and `out/a/blog` don't; the post's image link names a file in the tree.
- [ ] **Step 2: Run them.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** "Give themes the site's path and generate under it".

### Task 7: Docs

**Files:**
- Modify: `docs/usage.md`, `docs/ai-context.md`, `README.md`

- [ ] **Step 1:** Document the setting, the reserved slugs, the theme fields, the generated tree and the nginx setup. The nginx example uses `location = /posts` and `location /posts/` with a `proxy_pass` that has no URI part.
- [ ] **Step 2:** Run the nginx example against the built binary in a container.
- [ ] **Step 3: Commit** "Document serving a site under a path".

### Task 8: Verify and open the PR

- [ ] `go vet ./...`, `go test -race ./...`, and `go test -count=1 ./...` with `NTX_TEST_POSTGRES_DSN`.
- [ ] Run the binary with one site at the root and one under `/posts`, and go through both with curl.
- [ ] Compare a root site's pages and `ntx generate` output with those from a binary built from `main`.
- [ ] Push, open the PR, and fix whatever CI reports.
