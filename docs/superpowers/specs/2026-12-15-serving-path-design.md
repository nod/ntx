# Serving a site under a path: design

Date: 2026-12-15
Status: approved by the owner

## Intent

Today an ntx site owns its whole hostname. This design lets ntx be one part of a domain: `https://example.com/posts` is ntx, and everything else on `example.com` belongs to another web server behind the same nginx.

## Goals

1. **A per-site path.** Each site has a path, stored in the database and edited on the site form. Empty means "at the root", and such a site behaves exactly as it does today.
2. **Posts at the path itself.** With the path `/posts`, `/posts` is the post list and `/posts/my-post` is a post. There is no `/blog` segment.
3. **Everything moves.** Admin, sign-in start and callback, invites, about, images, static files and section pages (`/posts/<section>/<page>`) are all served under the path. Anything else on the hostname gets ntx's plain 404.
4. **No stripping.** The proxy passes the full path through.

## Non-goals

- Two sites on one hostname. The hostname stays unique.
- Rewriting links people typed into posts by hand (`/blog/other-post`). Only uploaded images are handled.
- Redirects from a site's old URLs after its path changes.
- A home page for a site with a path. `/posts` is the post list, so the theme's `home.html` isn't used.

## The setting

`sites.path`, `TEXT NOT NULL DEFAULT ''`, added by a new migration (`101_site_path.sql`) so existing databases upgrade in place. `models.Site.Path` holds `""` or a path such as `/posts`: a leading slash, no trailing slash, and one or more segments that each pass `validate.Segment` and aren't `admin` (after a move from `/a/admin` to `/a`, browsers would send the old site's dead session cookie first on every admin page). What someone types is tidied first (spaces and trailing slashes dropped, a missing leading slash added, so `posts/` becomes `/posts` and `/` becomes empty), then checked.

Only the platform site form edits it. The site's own settings page leaves it alone, like the hostname, even when a save was already on its way as the path changed.

**Changing the path signs everyone out of the site**, as changing the hostname does. Cookies are limited to the path, so a session from the old path either wouldn't be sent any more or, coming from the root, would still be sent to every other app on the hostname.

## Routing

`Handler.Mount` builds two route tables that share everything except the post routes:

| | at the root | under a path (relative to it) |
|---|---|---|
| home | `GET /` | none |
| post list | `GET /blog` | `GET /` |
| post | `GET /blog/{slug}` | `GET /{slug}` |
| everything else | the same | the same |

For a site with a path, the request's path is cut at the prefix before routing, so handlers and route patterns don't know about it. A request outside the path is `http.NotFound`, the same answer as any unknown URL. `/posts` and `/posts/` both serve the list: nginx redirects one to the other in some configurations, and a redirect from ntx could then loop. `/postscript` is not under `/posts`.

The platform hostname has no site, so it always uses the root table.

### The about page

`/about` redirects to the post named by the site's about slug, `about` by default. Under a path, posts sit next to ntx's own pages, so `/posts/about` would redirect to itself. There, when the about slug is `about`, `/posts/about` **is** that post. With any other about slug it redirects to `/posts/<about slug>` as usual.

## Reserved post slugs

On a site with a path, `/posts/admin` can't be both the admin and a post. These slugs are refused: `admin`, `auth`, `invite`, `media`, `static`, and `about` unless it is the about slug (see above).

- **Saving a post** (create or edit, on a site with a path) with one of them is a form error.
- **Setting a path, or changing the about slug,** on a site that already has such a post, published or not, is a form error naming the posts.

The two checks can't miss each other: a site update locks the site row (`FOR UPDATE`) before looking at posts, and a post write reads the site under a key-share lock before writing. Section slugs need no new rule, because `/posts/projects` (a post) and `/posts/projects/one` (a section page) don't collide.

## Links, redirects and cookies

- **Admin:** every admin page gets `.BasePath` (`""` or `/posts`), and every link, form action, asset and upload URL in the templates starts with it. Handlers redirect through one helper that adds it. `admin.js` has no URLs of its own; it uses the template's `data-upload`.
- **External URLs:** the callback and invite URLs include the path.
- **Cookies:** `ntx_session` gets `Path=/posts`, and `ntx_oauth` gets `Path=/posts/auth`. At the root they stay `/` and `/auth`. A sign-in that was under way when the path changed gets a cookie for the new path.
- **Referer:** responses under a path have `Referrer-Policy: strict-origin`. Browsers ask the hostname's root for `/favicon.ico`, so the other server would otherwise see invite tokens and provider codes in the Referer.
- **Request log:** `/invite/<token>` is redacted wherever it appears in a path, and the query is dropped for any path ending in `/auth/callback` or `/auth/start`. The log deliberately doesn't look up the site's path: an invite link from before a path change is a 404, but its token still works at the new URL.

## Images in posts

Uploads are stored in bodies as `/media/<name>`, and stay that way. Rendering adds the site's path to the destination of any markdown image or link of exactly that form, with `<name>` matching `media.NameRe`, so other `/media/` URLs on the hostname are left alone. Setting, changing or removing the path needs no change to posts.

## Themes

Every theme template gets two more fields:

| Field | At the root | Path `/posts` | Use |
|---|---|---|---|
| `.BasePath` | `""` | `/posts` | prefix for static files, about, sections: `{{.BasePath}}/static/css/main.css` |
| `.BlogPath` | `/blog` | `/posts` | the post list; a post is `{{.BlogPath}}/{{.Slug}}` |

The three shipped themes use them, and their output for a site at the root doesn't change. A theme that ignores them works at the root only.

## Static generation

`ntx generate` writes a tree to serve at the domain's root: for the path `/posts`, the list goes to `out/<key>/posts/index.html`, and posts, sections, `static/` and `media/` go under `out/<key>/posts/`. No home page is written. Sites at the root are unchanged.

## Security

Limiting cookies to the path keeps ntx's session out of the other app's requests, but it isn't a wall. Browsers treat everything on a hostname as one origin, so a script running in the other app can make requests to ntx as the signed-in person. The docs say to share a hostname only with something you trust.

## Testing

Each route group is tested on a site with a path and on one without. A crawl of every admin page and shipped theme checks that each link stays under the path. The migration, both slug checks and their races run on SQLite and Postgres.
