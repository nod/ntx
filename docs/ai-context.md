# ntx — AI context reference

This document describes the ntx codebase for AI assistants. It covers architecture, conventions, data flow, and the constraints that govern extension work. Read this before touching any file.

## What ntx is

A self-hosted site server written in Go: one binary that serves blogs, content sections and an admin UI for one or more sites. The site that runs on nerdtx.net is one deployment of ntx.

**ntx is multi-tenant, and sites are managed in the browser.** `ntx.toml` holds only server settings. Sites, their sections, posts, tags and sessions live in the database. A request is matched to a site by its `Host` header (lowercased, port stripped) against each site's `hostname`, or to the configured `platform_hostname`, where root signs in before any site exists. Any code touching content must stay inside the resolved site's scope; that is the invariant this codebase exists to protect.

The design for roles and SSO is `docs/superpowers/specs/2026-11-07-roles-and-sso-design.md`. All three phases are built: 1 (sites in the database, root, platform views, themes), 2 (people, memberships, invites, Google/Auth0 SSO, platform admins) and 3 (pending revisions for contributors without `can_publish`).

## Module and Go version

```
module github.com/nod/ntx
go 1.26.4
```

## Directory layout

```
main.go                        # CLI entrypoint (cobra); openApp wires everything for serve/generate
internal/
  validate/validate.go         # naming rules: Key, Hostname, Path, Route, Segment, SectionSlug, OwnPage, ReservedSectionSlugs, ReservedPostSlugs
  config/config.go             # server-only Config; rejects legacy [[site]]-era keys
  db/db.go                     # SQLite/Postgres open, goose migrations, legacy-schema refusal
  db/migrations/{sqlite,postgres}/   # 100_initial.sql, then one file per schema change
  db/dbtest/dbtest.go          # tests' database: in-memory SQLite, or a fresh Postgres schema
  models/site.go               # SiteStore: sites + sections CRUD with validation; ValidationError
  models/namespace.go          # Namespace, its SiteStore writes, checkAddresses (nothing shares an address)
  models/user.go               # UserStore: root bootstrap, people by email, edits (root-guarded)
  models/membership.go         # MembershipStore: role + can_publish per (user, site)
  models/identity.go           # IdentityStore: provider logins, reassigned-account guard
  models/invite.go             # InviteStore: hashed tokens, transactional Accept
  models/session.go            # SessionStore: DB-backed sessions (token hash, host-bound)
  models/post.go               # PostStore: site-scoped posts and tags (ForSite), authors
  models/unique.go             # isDuplicate, retryOnDuplicate: unique-value races become form errors
  models/label.go              # a post's date and summary: Post.Date, what's accepted, the order of lists
  models/revision.go           # PostStore pending revisions: save, publish (stale check), discard
  models/photo.go              # a mosaic's photo list: Photo, its JSON, CheckPhotos, Post.Cover
  secretbox/secretbox.go       # AES-256-GCM for provider client secrets
  sso/                         # OIDC client (go-oidc), signed ntx_oauth flow state; ssotest = fake provider
  people/people.go             # sign-in policy (invite → identity → email match → membership), AddMember/AddMembership (also cancel the pending invite)
  authz/authz.go               # the role table: every permission check
  clientip/clientip.go         # real client IP / scheme, believing X-Forwarded-* only from trusted_proxies
  auth/auth.go                 # Manager (Login/Logout/Middleware), Actor, RootDigest, bcrypt helpers
  auth/limiter.go              # failure-only sign-in limiter, per client IP
  themes/themes.go             # List and Dir: safe theme lookup under themes_path
  media/                       # uploaded images: Store (FS, S3), key/name rules, Prepare (sniff, cap, shrink, metadata), PreparePhoto and Crop for mosaics
  mosaic/                      # a mosaic's public HTML, and its CSS and JS (served as /media/mosaic.*)
  adminui/                     # embedded admin templates + assets (not themed)
  sitereg/registry.go          # in-memory hostname → site map, reloaded after site writes
  sitectx/sitectx.go           # request context: resolved *models.Site, or the platform-host flag
  handlers/handler.go          # Deps, Handler, TemplateCache (per theme), serve, render, Require*
  handlers/routes.go           # Mount: the route tables (at the root, under a path), basePath
  handlers/{home,blog,section,admin,settings,platform,generate}.go
  handlers/namespace.go        # which namespace a request is for; its list, post and landing pages
  handlers/namespaces.go       # /admin/namespaces
  handlers/signin.go           # /auth/start, /auth/callback, /invite/{token}
  handlers/members.go          # /admin/members, /admin/invites
  handlers/users.go            # /admin/platform/users
  handlers/media.go            # POST /admin/media (upload), GET /media/{name} (serve)
  handlers/photos.go           # POST /admin/photos (upload), /admin/photos/crop; checks the photo list a form sends
  handlers/photodiff.go        # what pending changes do to a mosaic's photos, for the review page
  server/server.go             # middleware stack and host resolution around Mount
themes/{default,blog,nerdtx}/  # shipped themes: templates/ and static/
docs/                          # documentation
```

## Config (`internal/config/config.go`)

Loaded by viper from `ntx.toml`, then `NTX_*` env vars, then defaults.

```go
type Config struct {
    BindAddr         string         // "" = localhost only
    Port             int            // default 8080
    DBDSN            string         // default sqlite://./ntx.db
    Dev              bool           // cookies without Secure; external URLs use the request's scheme and port
    TrustedProxies   []netip.Prefix // trusted_proxies (CIDRs); default none
    SessionSecret    string         // required, ≥32 chars
    EncryptionKey    []byte         // encryption_key, base64 → exactly 32 bytes; seals provider client secrets
    ThemesPath       string         // default ./themes
    PlatformHostname string         // required, bare host, lowercased
    RootPasswordHash string         // required, valid bcrypt
    Media            MediaConfig    // media_* keys
}

type MediaConfig struct {
    Store          string         // media_store: "fs" (default) or "s3"
    Path           string         // media_path, default ./media
    MaxUploadBytes int64          // media_max_upload_mb (1–100, default 20) << 20
    S3             media.S3Config // media_s3_*: endpoint, region (default "auto"), bucket, prefix, keys, path_style
}
```

Every `media_*` key has a `SetDefault`, which is what lets `AutomaticEnv` reach it (`NTX_MEDIA_S3_SECRET_ACCESS_KEY`). A new key needs one too. `Load` rejects the legacy keys `site`, `global_admin_password_hash`, `template_path` and `static_path`, naming the key and pointing to `docs/usage.md`. Don't add fallbacks for the required secrets.

## Data model

Goose migrations, one set per dialect with the same version numbers. `100_initial.sql` creates every table: `users`, `identities`, `sites`, `memberships`, `invites`, `sessions`, `posts`, `post_revisions`, `tags`, `post_tags`, `sections` and `section_pages`. `101_site_path.sql` adds `sites.path`. `102_namespaces.sql` adds `namespaces`, `sites.posts_name`, and `namespace_id` and `is_landing` on posts. `103_mosaics.sql` adds `posts.kind`, `posts.photos` and `post_revisions.photos`. `104_post_date_summary.sql` adds `post_date` and `summary` to both. Deployed databases have these applied, so never edit one: a schema change is a new file in both folders. `db.Open` returns `ErrLegacySchema` for a database that recorded any goose version below 100: there is no upgrade path. SQLite turns foreign keys on through the DSN (`_pragma=foreign_keys(1)`), and deletes cascade: deleting a site removes its posts, tags, namespaces, sections and sessions.

- **Sites** (`models.Site`): `Key` is immutable after creation and names the generate output folder. `Hostname` is lowercase, unique, and never equal to `platform_hostname`. `Path` is where on the hostname the site is served: `""` for the root, or `/posts` (see [Serving under a path](#serving-under-a-path)). Changing either deletes the site's sessions. `Theme` is a theme name. Sections and pages are stored in their own tables with `vars` as JSON objects; `SiteStore.SetSections` validates the whole set before writing, so a rejected set changes nothing. The settings page saves through `SiteStore.SaveSettings`, which writes the site's name, description, about slug and sections in one transaction (either refused, neither changes; hostname, path and theme stay as stored, even if they changed while the save was on its way), and rejects any text after the sections JSON list.
- **Namespaces** (`models.Namespace`, `Site.Namespaces`): see [Namespaces](#namespaces). Where a site's posts can be: a name, a route, and maybe a landing page.
- **Users** (`models.User`): root (created by `EnsureRoot`; NULL email; a partial unique index allows one `is_root` row) and people, keyed by lowercase email. Every store write that would give root an email, identity, membership or name, or change or delete it, returns `ErrRootProtected`. Emails go through `models.NormalizeEmail`.
- **Memberships**: one per (user, site), role `admin` or `contributor`, plus `can_publish` (meaningful for contributors only).
- **Identities**: (configured issuer, subject) → user. `Link` refuses a second subject from the same issuer for one user (`ErrIdentityConflict`, the reassigned-account guard).
- **Invites**: sha256 of the token, 7-day expiry, one unused row per (site, email). `Accept` is one transaction: conditional `used_at` update, find-or-create the user, link the identity, add the membership.
- **Sessions** (`models.Session`): the cookie holds a random token, and the DB stores its sha256. `SiteID` is the site the session was issued on, or nil for root on the platform host. Root sessions store `RootDigest(root_password_hash)`. `last_seen_at` is written at most once a minute. `serve` sweeps every 10 minutes (`app.sweepEvery` in `main.go`): `SessionStore.DeleteExpired` removes expired rows, and `Limiter.Sweep` forgets IPs with no failures left in the window.
- **Posts** (`models.PostStore`): every query is scoped by `ForSite(siteID)`, with the site condition written as SQL; GORM drops zero-valued struct fields from a struct-based Where. `FirstPublishedAt` is set on the first publish and never cleared. `Listed(ns, tag)` is what a namespace lists, `AllTags(ns)` the tags of those posts: both feed public pages, so only published posts count. `Stats` counts every tag. `UpdateContent` saves content without touching the published state (the editor's Save uses it); `Update` also writes `published`. The three post writes share `writePost`, which holds the post's row lock; when `p.ContentUpdatedAt` is set (the handler fills it from the editor's `base`), a post whose content changed since returns `ErrEditConflict`, and the editor comes back (409) with the person's text and the current version as its base. `UpdateDraft` and `DeleteDraft` are for people who may only touch never-published drafts: the "never published" check is part of the write, so a post an admin publishes at the same moment is left alone (`ErrLiveOnce`).
- **Date and summary** (`models/label.go`): `PostDate` is text, `"2019-05-02"` or `""`, so no time zone can move it to another day. Show `Date()`, which falls back to the day of `CreatedAt`; never show or sort by `CreatedAt`. The list queries sort by `created_at`, and `toList` then puts the days in order in Go (`newestFirst`, stable), because which day a `created_at` falls on differs between SQLite (the zone it was written in) and Postgres (the server's). A new list of posts has to go through `toList`, and one with a `LIMIT` would need the order in SQL. `checkLabels` tidies and checks both in every write (`prepare` and `SavePending` call it). Both are content: they move `ContentUpdatedAt` and are part of a revision.
- **Pending revisions** (`models.Revision`, `post_revisions`, methods on `PostStore`): at most one per post, only on live-once posts (`ErrNotLiveOnce`). Title, body, date, summary, tags, photos and namespace, never slug. `BaseUpdatedAt` is the post's `ContentUpdatedAt` (the `content_updated_at` column, moved only when the title, body, date, summary, tags, photos or namespace actually change, never by publishing, unpublishing or a slug change) when the contributor opened the editor (sent back in the form's hidden `base` field), kept on later saves; `Stale(post)` compares the two. The revision's `UpdatedAt` is its version: `PublishPending` and `DiscardPending` take the version the admin was shown and return `ErrRevisionChanged` if it moved, and `PublishPending` returns `ErrStale` unless its `overwrite` argument is the post's current `ContentUpdatedAt` (the "publish anyway" form sends the version the page showed, so a later edit is never overwritten unseen). Revision timestamps are written truncated to microseconds, so SQLite and Postgres store exactly what Go holds; compare only values read back from the database, with `Equal`. Every revision write first locks the post row (`lockPostInSite`, `SELECT ... FOR UPDATE` on Postgres), so writes to one post's revision run one at a time and a direct edit can't slip between a publish's stale check and its copy; publish and discard delete only the version they checked. Lock order is person, site, post: `lockPostInSite` first takes a key-share lock on the site row (`keyShare`), and `SavePending` on its author's user row before that, so deleting a site or a person waits for an in-flight post write instead of deadlocking with it (a delete locks the parent row, then cascades to the post). A new write under the post lock that adds a row pointing at a user or site must take that parent's key-share lock first, in this order. `revision_race_test.go` holds another request's writes open to test this; only Postgres runs the requests side by side, since SQLite runs them one after another.

Store methods return `*models.ValidationError` for problems with user input. Handlers show its message on the form; any other error is a 500.

## Request flow (`internal/server/server.go`)

Middleware, outermost first:

1. `http.CrossOriginProtection`, on the whole router: it rejects cross-origin state-changing requests. `SameSite=Strict` alone treats sibling subdomains as same-site.
2. `clientip.Middleware(cfg.TrustedProxies)`.
3. Logger, Recoverer, security headers. The CSP is `default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:`, so no inline scripts.
4. `resolveHost`: a site from `sitereg.Registry.ByHost`, otherwise the platform flag if the host equals `platform_hostname`, otherwise a bare 404.
5. `auth.Manager.Middleware`: attaches an `*auth.Actor` if the cookie's session is valid **for this host**. It never redirects.

Then `(*handlers.Handler).Mount` routes it (`internal/handlers/routes.go`). This is the table for a site at the root; [a site with a path](#serving-under-a-path) has the same one below its path, except for posts:

| Route | Notes |
|---|---|
| `GET /`, `/about`, `/blog`, `/blog/{slug}`, `/static/*` | public, from the site's theme |
| `GET <route>`, `<route>/{slug}` | public: every other [namespace](#namespaces), looked for before this table |
| `GET /media/{name}` | an uploaded image from the site's folder; 404 for a name not matching `media.NameRe` and for a kept upload, 502 (logged) for a storage error |
| `GET /media/mosaic.css`, `/media/mosaic.js` | built in (`internal/mosaic`) |
| `GET /{section}/{page}` | registered last; static segments win in chi |
| `/admin/assets/*` | embedded CSS/JS |
| `GET/POST /admin/login`, `POST /admin/logout` | root sign-in on any site host or the platform host; the provider button on sites that have one |
| `/auth/start`, `/auth/callback`, `/invite/{token}` | SSO and invites; site hosts only |
| `/admin/posts...` | `RequireMember`, then per-action `authz` checks |
| `POST /admin/media` | `RequireMember`; image upload from the editor, JSON in and out |
| `POST /admin/photos`, `/admin/photos/crop` | `RequireMember`; a photo for a mosaic, or a crop of one, JSON out |
| `/admin/namespaces...`, `/admin/members...`, `/admin/invites/...`, `/admin/settings` | `RequireSiteAdmin`: needs a site, otherwise 404 (e.g. on the platform host) |
| `/admin/platform/sites...`, `/admin/platform/users...` | `RequirePlatform`: root and platform admins, on any host they're signed in on |

Each handler that needs a site goes through `h.serve(w, r, func(w, r, site *models.Site))`, the single place an unresolved site becomes a 404. Theme templates render through `h.render(w, site, name, data)`, which merges `SiteName`, `SiteURL` (the hostname), `SiteDescription`, `PageDescription` (a post's summary on its own page, otherwise whatever `SiteDescription` is once a section page's variables are in), `BasePath`, `BlogPath` and `Namespaces`. Admin pages render through `h.admin(w, r, page, data)`, which adds `Actor`, `Site`, `BasePath` and `Error` and uses `adminui`.

A new field in the editor needs a place in `keepUnsent`: an editor opened before an upgrade doesn't send it, and saving from there mustn't empty it.

After any write to sites, sections or namespaces, call `Registry.Reload()`. ntx is single-instance, so the in-memory registry is the cache.

### Serving under a path

The design is `docs/superpowers/specs/2026-12-15-serving-path-design.md`. `Site.Path` is `""` or a path like `/posts`, tidied by `models.NormalizePath` and checked by `validate.Path`.

- **Routing.** `Mount` builds two tables with `h.routes(underPath)`. They differ only in posts: `/`, `/blog` and `/blog/{slug}` at the root; `/` (the list) and `/{slug}` under a path. `cutBase` takes the path off the request before routing, so route patterns and `r.URL.Path` in handlers never include it. Outside the path is `http.NotFound`, unless it's another namespace's route. `/posts` and `/posts/` both serve the list; don't redirect between them (nginx may do the opposite, and it would loop).
- **Every URL ntx hands out starts with the base path.** Never write a bare `"/admin/..."` into a response:
  - redirects: `h.redirect(w, r, "/admin/posts")`, which adds it; `h.message`'s link too;
  - admin templates: `{{$.BasePath}}/admin/...`;
  - themes: `{{$.BasePath}}/...`, and a namespace's `.Path` for posts;
  - absolute URLs (callback, invite): `h.externalURL`;
  - cookies: `ntx_session` has `Path=<path>` (`/` at the root), `ntx_oauth` has `<path>/auth`.

  When the site's path may have changed since the request came in (this request changed it, or it waited for a sign-in provider), use `h.withFreshSite(r)` first. `TestAdminLinksStayUnderPath` crawls the admin and fails on a link that forgets.
- **Referer.** Under a path, every response has `Referrer-Policy: strict-origin`: browsers ask the hostname's root, which is another server, for `/favicon.ico`, and the Referer would otherwise carry invite tokens and provider codes. `no-referrer` would also send `Origin: null` on form posts, which the cross-origin check refuses when a browser sends no `Sec-Fetch-Site`.
- **Reserved post slugs.** Under a path, posts sit next to ntx's own first segments, so `validate.ReservedPostSlugs` are refused as slugs, in the first namespace, when a post is written (`PostStore.checkPlace`) and when a site update would hide an existing post (`checkAddresses`). `about` is reserved only if the about slug is something else; otherwise `/posts/about` is that post, served by `About` directly. `updateSite` locks the site row `FOR UPDATE` before it looks at posts, and `checkPlace` reads the site under a key-share lock, so neither can miss the other.
- **Images** are stored in bodies as `/media/<name>` whatever the path. `renderMarkdown(src, basePath)` adds the path to image and link destinations that match `media.NameRe`, and to nothing else.
- **The request log** redacts `/invite/<token>` and drops the query of `/auth/callback` and `/auth/start` under any path, including ones no site has (an old invite link's token still works at the new URL).

### Mosaics

The design is `docs/superpowers/specs/2026-12-15-mosaics-design.md`. A post's `Kind` is `article` or `mosaic` and never changes after `Create`. A mosaic's `Body` is its intro, and `Photos` is stored as JSON in `posts.photos`.

- **nil and empty differ.** `Photos == nil` on a write or a revision means "not said": the stored list stays. An empty list removes the photos.
- **The list comes from the browser, so it isn't trusted.** `formPhotos` takes addresses and sizes from what the post (or its pending changes) already has, and looks up anything new in the site's storage. `CheckPhotos` in the store refuses what can't be right. A new field on `Photo` needs a decision in both.
- **Limits on the list.** `readPhotoList` decodes it photo by photo, and `limitForm` caps the form: a few MB of `{}` would otherwise take gigabytes.
- **Files.** `<id>-<stem>.jpg` is shown, `<id>--small.jpg` is the small copy and `<id>--upload.jpg` the kept upload. The last is never served and never generated (`media.IsUpload`). `Photo.Original` is for the editor: keep it out of anything public. Half of a crop's ID comes from its original's (`media.CropName`), and `soundPhotos` drops an `Original` that doesn't fit, so the review page can't call an unrelated photo a crop.
- **Memory.** Everything that decodes an image runs inside `turn`, one at a time, which gives the memory back at the end. Load the file inside the turn, and decode with `file.decode`, which checks `decodeCost` and stops after a while. Don't add a second way to decode. Anything outside the turn, like `Size`, must not hold the file. `serve` sets Go's memory limit to 300 MB (`memoryLimit`), so that garbage doesn't come on top.
- **People.** `Handler.images` (`perPerson`) lets each person have two uploads or crops under way, and `Handler.saves` two saves of posts. Take a place before reading the body.
- **Crops** must not carry the picture they were cut from: `scrubTIFF` drops the EXIF thumbnail, maker notes and large values, and XMP and PNG text aren't copied.
- **Page.** `internal/mosaic` writes the HTML, so themes need nothing. A theme may have its own `blog/mosaic.html` or `namespaces/<route>/mosaic.html`; otherwise `post.html` is used. Its CSS has to win over a theme's `.post-body img` and the like, which is why its selectors repeat a class.

### Namespaces

The design is `docs/superpowers/specs/2026-12-15-namespaces-design.md`.

- **The first namespace has no row.** Its ID is 0, its route is `Site.PostsRoute()` (the path, or `/blog`), its name is `sites.posts_name`, and its posts have `namespace_id` NULL. So a site that never adds another needs no data, and SQL filters with `COALESCE(namespace_id, 0)`. `Site.Namespaces` always starts with it; the rest have rows in `namespaces`. `Name` is `""` until someone names the first one: admin pages show `Label()`, and themes pick their own word.
- **Routes count from the top of the domain,** not from the site's path. `Mount` asks `routedNamespace` first (the longest match wins, the site's path included), and serves what follows the route from `namespaceRoutes`. The first namespace's pages are in the ordinary tables. `namespaceOf(r, site)` tells handlers which one they're in.
- **One address, one thing.** `checkAddresses` refuses any state in which a namespace shares an address with another one, a section, ntx's own pages or a post. Every write that could cause it runs it under `lockSite`: the namespace writes, `SaveSettings`, `SetSections`, site updates. A post write makes the same check for its own post in `checkPlace`, under the key-share lock. Something new that takes an address needs to be in both.
- **Moving a post** is a content change: it moves `content_updated_at`, so open editors and pending changes notice. A post has one address; `showPost` redirects (302: posts can move back) from any other.
- **Locks.** A namespace write that changes several posts first locks their authors (key share), then the site, then the posts: deleting a person writes to all of their posts.
- **Landing pages** are `posts.is_landing`, at most one per namespace (a partial unique index). `SiteStore.UpdateNamespace` sets it. Whatever unpublishes or moves the post clears it in the same write, so the route goes back to the list by itself. It is read on every request, not cached in the registry. The landing page isn't in `Listed`, nor are its tags in `AllTags`. `<route>/_all` (`models.AllSlug`, not a valid slug or route) is the full list while there's a landing page; `BlogPost` answers it.
- **Deleting one** (`DeleteNamespace`) moves its posts and the pending changes that point at it, without touching the posts' versions. `posts.namespace_id` has no `ON DELETE`, so a namespace with posts can't go any other way.

## Images (`internal/media`, `internal/handlers/media.go`)

The design is `docs/superpowers/specs/2026-11-30-image-uploads-design.md`.

- **Store.** `media.Store` has `Put`, `Open` (an `*Object`: `io.ReadSeekCloser`, size, mod time), `List` and `DeletePrefix`. It has two implementations: `FS` (`<media_path>/<key>/<name>`, written to a temp file and renamed) and `S3` (minio-go, `<media_s3_prefix><key>/<name>`). `openMedia` in `main.go` builds the configured one; with S3 it runs `Check` (the bucket exists, the credentials work) under a 10 s timeout, so a bad bucket fails startup. Handlers get it as `Deps.Media`; tests use `FS` on a temp dir. `TestS3Contract` runs the shared contract (`testStore`) against an in-process gofakes3; set `NTX_TEST_S3_ENDPOINT`, `NTX_TEST_S3_BUCKET`, `NTX_TEST_S3_ACCESS_KEY_ID` and `NTX_TEST_S3_SECRET_ACCESS_KEY` to run it against a real server too.
- **Keys.** A key is `<site key>/<name>`: the site key passes `validate.Key`, and the name matches `media.NameRe` (`^[0-9a-f]{16}-[a-z0-9-]{1,40}\.(jpg|png|gif|webp)$`). Every store method refuses anything else with `ErrBadKey`, and `List` yields only keys of that form. A key always comes from the resolved site and a checked name, never from the request directly.
- **Upload.** `MediaUpload` reads the multipart `file` part (`MaxBytesReader` at `MaxUploadBytes` plus 64 KB for framing), then `media.Prepare`. `Prepare` sniffs the type (`http.DetectContentType`: JPEG, PNG, GIF and WebP only, so no SVG), refuses more than 81,000,000 pixels from `image.DecodeConfig` before any decode, refuses (`ErrTooCostly`) anything `decodeCost` estimates at over 200 MB to decode, then decodes every JPEG and PNG in full so a corrupt one is refused (`ErrUnreadable`) whatever its size. Decoding runs one at a time across the process (a semaphore). A JPEG or PNG whose longest side is over 2048 px (4096 px if it's more than twice as wide as high) is shrunk: it resamples with `draw.CatmullRom.Transform` (not `Scale`, whose scratch buffer is about 200 MB for a 12 MP photo), and copies the original's JPEG `APP1` and `APP2 ICC_PROFILE` segments, or its PNG `iCCP`/`eXIf`/`tEXt`/`iTXt`/`zTXt`/`pHYs`/`sRGB`/`gAMA`/`cHRM` chunks, into the output verbatim. GIF, WebP (header-checked only), animated PNG and anything 2048 px or smaller are stored byte for byte. The stored name is `media.NewName` (random hex plus a sanitised stem, with the extension from the sniffed type), and the reply is `201 {"url": "/media/<name>", "alt": media.AltText(filename)}`. Errors are `{"error": "..."}` with 400/413/415/500; storage errors are logged and never echoed.
- **The estimate** (`cost.go`) is all that keeps a small file from taking gigabytes, so it follows what Go's decoders allocate, kind by kind, and `readJPEG` finds segments the way `image/jpeg` does. `TestDecodeCostIsEnough` compares the two, and `Size` with `inspect`. `quick` converts the kinds of image that `x/image/draw` is slow with. After updating Go or `golang.org/x/image`, or when adding a format, look at that test first. `hostile_test.go` has the files made to do harm.
- **Deadlines.** The upload and serve handlers move the connection's read and write deadlines to 60 s with `http.ResponseController` (`extendDeadlines`); the server-wide 5 s/10 s timeouts would cut off a large image. Once an upload has arrived, processing it, waiting included, gets 5 minutes.
- **Tests of large images** call `heavy`, which skips them under the race detector. CI runs the suite without it as well.
- **Site delete.** `PlatformDeleteSite` calls `DeletePrefix("<key>/")` after the database delete; a failure is logged, not shown. Site keys can be reused, so this is what keeps a new site from inheriting the old one's images.

## Auth (`internal/auth`)

- **Root sign-in.** `POST /admin/login` takes username `root` and checks the password against `RootPasswordHash` from config.
- **Rate limiting.** The `Limiter` counts **failures only**: 5 per 15 minutes per `clientip.IP`, shared across all hosts.
- **Sessions.** `Manager.Login(w, user, siteID)` issues a session bound to the current host. The cookie is `ntx_session`: HttpOnly, `SameSite=Strict`, `Secure` unless dev, no Domain, `Path` limited to the site's path.
- **Session validity.** A session is valid only if:
  - its `SiteID` matches the resolved site (or is nil on the platform host);
  - the user still exists;
  - for root, its stored digest matches the current hash.

  - for everyone else, a non-nil site and a **current membership** on it (platform admins included), attached as `Actor.Membership`. User, flag and membership are re-read every request, so revocations are immediate.
- **`Actor`.** `IsRoot()` and `IsPlatform()` are nil-safe. Every other permission is an `authz` function.
- **SSO.** `/auth/start` (GET, or POST from an invite page; the invite token is read only from the POST body, and the request log drops this path's query) sets the signed `ntx_oauth` cookie (state, nonce, PKCE verifier, site ID, invite; 10 min, `SameSite=Lax`, `Path=<site path>/auth`) and redirects to the provider. `/auth/callback` checks the cookie's site and state, exchanges the code, verifies the ID token and `email_verified`, then `people.SignIn`, then `Auth.Login`, and ends on an interstitial page (meta refresh) because the session cookie is `SameSite=Strict`. The callback URL is `https://<hostname><site path>/auth/callback` (dev: request scheme and port). Tests use `sso/ssotest` and `Deps.IssuerFor`.

### Authorization

`internal/authz` is the role table. Handlers call it (`SiteAdmin`, `SiteMember`, `CanSeePost`, `CanEditPost`, `SavesAsPending`, `CanReviewChanges`, `CanPublishPost`, `CanDeletePost`, `CanManageMember`, `CanChangeUser`, …) and never compare roles themselves. `CanEditPost` means edits apply directly; `SavesAsPending` (never true together with it) means they become the post's pending revision. The review routes are `/admin/posts/{id}/pending` (GET), `.../pending/publish` and `.../pending/discard` (POST), in the `RequireMember` group, gated by `CanReviewChanges`. Route groups: `RequireMember` (posts), `RequireSiteAdmin` (namespaces, members, settings), `RequirePlatform` (platform views). A post a contributor can't see is a 404.

## Themes and templates

A theme is `themes_path/<name>/templates/` plus `themes_path/<name>/static/`. Names follow `validate.Key`, and `themes.Dir` refuses anything that isn't a single existing folder, so the browser never supplies a path. Template caches are keyed by theme name. `Handler.templates` re-checks `themes.Dir` on every call. `TemplateCache` stamps `templates/` on every lookup (each `.html` file's path, size and mtime, taken under its mutex before parsing) and reparses the whole theme when the stamp changes. A parse error is returned, not cached. Dev mode does not affect templates. `Has` returns `(bool, error)`, so a broken theme is a 500, not a 404. Handler tests run with `Dev: false`.

Theme layout:
- `base.html` must exist; every page is parsed with it.
- `home.html` (not used by a site with a path), `blog/index.html` and `blog/post.html`, and optionally `blog/landing.html`.
- `namespaces/<route>/{index,post,landing}.html` for one namespace, each optional. `nsTemplate` looks there, then in `blog/`; a landing page without a landing template is shown as a post.
- List, post and landing pages get `.Namespace` (`Name`, `Path`, `First`); list and landing pages also `.ListPath`. `base.html` runs on pages without them, so it needs `{{with}}`.
- Section pages live at `sections/{section}/{page}/index.html`. A missing section template is a 404 when served, and is skipped with a warning by generate.

One template function is registered: `join` (wraps `strings.Join`).

Admin templates live in `internal/adminui/templates/` (embedded) and are **not** part of themes. Their JS is `assets/admin.js`, and `assets/photos.js` for a mosaic's photos. `admin.js` is driven by `data-` attributes (`data-slug-source`, `data-filter-list`, `data-confirm`, and the editor's `data-upload`, `data-upload-pick` and `data-upload-input`), because the CSP forbids inline scripts. The upload code has no automated test; check drop, paste, the button, a refused file and save-while-uploading in a browser after changing it.

## Static site generation (`internal/handlers/generate.go`)

`h.Generate(outDir)` walks `Registry.All()` in key order and stops at the first failing site. For each site, under `{outDir}/{key}/` (plus the site's path, if it has one: the tree is meant for the hostname's root), it writes:
1. home, unless the site has a path;
2. for each namespace, at its route from the top of the domain: its landing page, if it has one, and its list (published posts, unfiltered; at `<route>/_all` if the landing page has the route);
3. each post it lists;
4. each section page;
5. a copy of the theme's `static/`;
6. every image under the site's media prefix, into `media/<name>` (`List` then `Open`; any error fails the site), except the uploads kept for crops;
7. the two files every mosaic needs, if the site has one, next to the images (`mosaic.Assets`).

Admin routes and the `/about` redirect are not generated. Tag filtering isn't static-compatible.

## CLI commands (`main.go`)

| Command | Notes |
|---|---|
| `serve` | `openApp` (config → DB → EnsureRoot → registry → auth → handlers), then `server.New` |
| `generate` | `openApp`, then `Generate(--out)` |
| `hash-password` | bcrypt hash for `root_password_hash`; reads one line from stdin when not a terminal |
| `gen-config` | sample config with generated `session_secret` and `encryption_key`; `-p` prompts for the root password |
| `version` | build version |

## How to add a new public route

1. Add an exported method on `*Handler` whose body is `h.serve(w, r, func(w http.ResponseWriter, r *http.Request, site *models.Site) { ... })`.
2. Register it in `routes` in `handlers/routes.go` before the `/{section}/{page}` catch-all. Add its first path segment to `validate.ReservedSectionSlugs` and `validate.ReservedPostSlugs`, so no section or post can clash with it. A site with a path may already have a post with that slug, and any site a namespace at that route, which the new route would hide, so think about upgrades.
3. Render with `h.render(w, site, "path/to/template.html", data)`.

Don't add a route for content that fits sections; define a section in the site's settings instead.

## Key constraints

- **No CGo.** SQLite is `modernc.org/sqlite` via `glebarez/sqlite`.
- **Tenant isolation.** Every content query goes through `PostStore.ForSite` or a site ID taken from `sitectx`. Never trust an ID from the request without scoping it to the resolved site.
- **Host-bound sessions.** Never accept a session on a host other than the one it was issued for.
- **No path from the browser.** Theme names, site keys, section and page slugs, and image names are validated (`internal/validate`, `media.CheckKey`) before they touch the filesystem or a bucket.
- **Images are public and immutable.** An uploaded image is public as soon as it's stored, and a stored file never changes (it's served with a one-year `immutable` cache). Never overwrite a key; a new upload always gets a new name.
- **Markdown safety.** Post bodies render through goldmark, which drops raw HTML by default. Don't enable unsafe rendering.
- **Single instance.** The registry and the limiter are in memory. Running several processes against one database isn't supported.
- **Unique fields.** A write to a unique value (email, membership, identity, site key and hostname, sections, invite, tag) runs its pre-check and the write inside `retryOnDuplicate`: if another request took the value after the check, the write is retried once in a fresh savepoint, and the check then returns its usual form error (or finds the row). Post slugs have no pre-check; `slugTaken` turns the unique index's error into a form error. Never let a unique-constraint error reach a handler as a 500. Tags are resolved in sorted order, so two transactions creating the same new tags can't deadlock.
- **Both databases.** Tests open their database with `dbtest.Open(t)`, never `db.Open` directly. With `NTX_TEST_POSTGRES_DSN` set (any database on a Postgres server), each test gets its own schema there; CI runs the suite on SQLite and again on Postgres. Raw SQL in tests and code must work on both: `TRUE`/`FALSE`, not `1`/`0`. Race tests hold another request's write open in a transaction, start the call, then `dbtest.AwaitBlocked(t, tx)` (or `AwaitBlockedN` for several calls, counting ones queued behind another) before ending it: on Postgres that waits until the call is really stuck behind the transaction (and fails if it never is), so a slow runner can't make the test pass without exercising the race. Never use a sleep for this.

## Dependencies worth knowing

| Package | Role |
|---|---|
| `github.com/go-chi/chi/v5` | HTTP router |
| `gorm.io/gorm` (+ `glebarez/sqlite`, `gorm.io/driver/postgres`) | database access |
| `github.com/pressly/goose/v3` | migrations |
| `github.com/spf13/viper` | config loading (TOML + env) |
| `github.com/yuin/goldmark` | Markdown rendering |
| `golang.org/x/crypto` | bcrypt |
| `github.com/spf13/cobra` | CLI commands |
| `github.com/minio/minio-go/v7` | S3-compatible image storage |
| `golang.org/x/image` | Catmull-Rom resampling (`draw`), WebP decoding |
| `github.com/johannesboyne/gofakes3` | tests only: in-process S3 server |
