# ntx — usage guide

`ntx` is a self-hosted site server for one or more sites: blog, content sections, admin UI. Sites are created and managed in the browser; their look comes from themes you supply.

## Requirements

- Go 1.21+
- No CGo required (SQLite is pure-Go via `modernc.org/sqlite`)

## Quick start

```bash
# 1. Generate a config: prompts for the root password, generates the secrets
ntx gen-config -p > ntx.toml

# 2. Start the server
ntx serve

# 3. Sign in as root on the platform hostname (localhost by default)
open http://localhost:8080/admin/login
```

Then, in the admin:

1. Under **sites**, choose **new site**. Give it a key (e.g. `mysite`), the
   hostname it answers on (e.g. `mysite.localhost` locally, your domain in
   production) and a theme.
2. Visit `http://<hostname>:8080/admin/login` and sign in as root there to write
   posts and edit that site's settings and sections.

Sessions are bound to the hostname they were created on, so you sign in
separately on the platform hostname and on each site.

## Configuration

`ntx.toml` holds only server settings. Sites, sections, posts and people live in
the database and are managed in the browser.

Config is resolved in this order (later wins):

1. `--config <file>` flag (explicit path)
2. `NTX_*` environment variables (e.g. `NTX_PORT=9000`)
3. `./ntx.toml` in the working directory
4. Built-in defaults

| Setting | Notes |
|---|---|
| `bind_addr` | empty = localhost only; `"0.0.0.0"` for all interfaces |
| `port` | default 8080 |
| `db_dsn` | `sqlite://./ntx.db` (default) or a `postgres://` URL; one database for every site |
| `dev` | cookies without `Secure`; sign-in URLs use the request's scheme and port |
| `trusted_proxies` | CIDRs allowed to set `X-Forwarded-For` / `X-Forwarded-Proto` (your reverse proxy); default none |
| `session_secret` | required, min 32 chars |
| `encryption_key` | required, 32 random bytes base64-encoded; encrypts stored secrets |
| `themes_path` | folder of themes, default `./themes` |
| `platform_hostname` | required; bare hostname where root signs in before any site exists. No site may use it |
| `root_password_hash` | required; bcrypt hash of root's password |
| `media_store` | where uploaded images go: `"fs"` (default) or `"s3"`; see [Images](#images) |
| `media_path` | `fs` only: the storage folder, default `./media`; created at startup |
| `media_max_upload_mb` | largest upload, 1 to 100, default 20 |
| `media_s3_endpoint` | `s3` only, required: an `http://` or `https://` URL with no path |
| `media_s3_region` | `s3` only: default `auto` (what R2 expects; MinIO accepts any) |
| `media_s3_bucket` | `s3` only, required |
| `media_s3_prefix` | `s3` only: optional key prefix inside the bucket, e.g. `ntx/` |
| `media_s3_access_key_id` | `s3` only, required |
| `media_s3_secret_access_key` | `s3` only, required; better set as `NTX_MEDIA_S3_SECRET_ACCESS_KEY` |
| `media_s3_path_style` | `s3` only: `true` for MinIO and most self-hosted servers |

`gen-config` writes all of these with comments, generating `session_secret` and
`encryption_key`. `ntx hash-password` prints a hash for `root_password_hash`
(it reads one line from stdin when not on a terminal:
`echo "$PW" | ntx hash-password`).

### Coming from an earlier release

There is no upgrade path. A config that still has `[[site]]`,
`global_admin_password_hash`, `template_path` or `static_path` fails to load,
naming the key. A database created by an earlier release fails to open with a
message saying to delete it: delete `ntx.db` (and any `ntx.db-wal`/`ntx.db-shm`)
and start fresh.

## Root and the platform views

`root` is the one built-in account. Its password lives only in config: it can't
be changed, deleted or locked out from the browser. To change it, put a new
`root_password_hash` in `ntx.toml` and restart; every existing root session ends.

The request log never shows invite tokens (`/invite/[redacted]`) or the
provider's code (`/auth/callback` and `/auth/start` are logged without their
query), whatever path a site is served under. An invite is accepted only through the invite page's form, never from
a token in a link to `/auth/start`.

Sign-in failures are rate-limited per client IP (5 per 15 minutes, shared across
all hostnames). Successful sign-ins don't count, and behind a reverse proxy the
client IP comes from `X-Forwarded-For` only when the proxy is in
`trusted_proxies`, so one attacker can't lock root out for everyone.

The platform views (**sites**) list every site and create, edit and delete
them. Deleting a site asks you to type its key and permanently removes its
posts, tags, sections and sessions. Changing a site's hostname or path signs
everyone out of it.

## People and roles

Everyone except root signs in through a site's provider, and only if they hold
a membership on that site. A Google or Auth0 login on its own grants nothing.

| Role | Where | Can |
|---|---|---|
| root | everywhere | everything; password in config, can't be changed or deleted from the web |
| platform admin | the site they sign in on, plus the platform views | everything root can, except change root |
| site admin | one site | posts (anyone's), [namespaces](#namespaces), members, settings |
| contributor | one site | their own posts; publishing only with **can publish** |

- **Contributors without can publish** write drafts and edit or delete their own
  drafts, but can't publish. Once a site admin has published one of their posts,
  they can still edit it, but their changes wait for review (see below). They
  can't change its slug, unpublish it or delete it.
- **Contributors with can publish** publish, unpublish, edit and delete their own posts.
- **Contributors** see only their own posts in the admin.
- **Platform admins** sign in through the provider of a site where they are a member,
  and from there use **sites** and **users** like root. Revoking the flag, removing
  the membership or deleting the person takes effect on their next request.

### Pending changes

When a contributor without **can publish** saves an edit to a post that has
been published, the post doesn't change. The edit is stored as the post's
**pending changes**, and readers, `ntx generate` and the public tag list don't
see it. Saving again replaces the pending changes; there is only ever one set
per post.

Site admins see a **pending changes** badge on the post in **posts**, and a
**review** link to a page showing the current post and the pending changes side
by side. For a [mosaic](#mosaics) it also shows both lists of photos, and says which
ones were added, removed, moved, cropped or captioned. From there:

- **Publish changes** copies the pending title, body, [date, summary](#date-and-summary),
  tags, photos and [namespace](#namespaces) onto the post. It doesn't publish or unpublish it: an
  unpublished post gets the new content and stays unpublished.
- **Discard** throws the pending changes away.

If someone edited the post's title, body, date, summary, tags or photos, or moved it to another
namespace, after the contributor started editing, the page warns that publishing will overwrite those edits (publishing,
unpublishing or renaming the slug doesn't count), and the button becomes
**publish anyway**. If the contributor saves again while you have the page open,
or someone edits the post again, publishing stops and shows you the newer
version instead, so you never publish over, or publish, text you haven't seen.

### Setting up a site's sign-in provider

Root or a platform admin edits the site under **sites** and picks a provider:

- **Google:** in the Google Cloud console, create an OAuth client ID (type
  "Web application"). Add the callback URL shown on the site's page
  (`https://<hostname>/auth/callback`, or `https://<hostname>/posts/auth/callback`
  for a site [served under `/posts`](#serving-a-site-under-a-path)) as an
  authorised redirect URI. Enter the client ID and secret.
- **Auth0:** create a "Regular Web Application". Add the callback URL to
  *Allowed Callback URLs*. Enter the tenant domain (e.g. `acme.us.auth0.com`),
  the client ID and the client secret.

ntx asks for the `openid email profile` scopes and only accepts emails the
provider has verified. The client secret is encrypted with `encryption_key` and
never shown again; the form says whether one is stored. Changing the provider,
domain or client ID requires entering the secret again. If you change
`encryption_key`, re-enter every site's client secret.

If sign-in fails with "rejected this site's client ID or secret", the provider
answered but refused the credentials: check the client ID and re-enter the
secret. "Couldn't reach the sign-in provider" means it didn't answer usefully
at all. A code the provider refuses (expired, or the callback page reloaded)
just shows "Your sign-in expired" and the person signs in again.

### Members and invites

On a site, **members** lists its people and pending invites. Site admins (and
root and platform admins) can:

- **Add** someone by email: they get access straight away and are matched by
  that email the first time they sign in.
- **Invite** someone: ntx shows a link once, for you to copy and send. It works
  for 7 days, on that site only, and only for someone signing in with the invited
  email. **New link** replaces it; **cancel** withdraws it.
- Change a member's role or **can publish**, or remove them. Their posts stay.

Site admins can't change or remove a platform admin's membership.

### Platform users

**users** (root and platform admins) lists everyone across all sites. A
person's page can grant or revoke platform admin, change their email, add or
remove site memberships, unlink a sign-in identity (their next sign-in matches
by email again), sign them out everywhere, or delete them. Deleted people's
posts stay, shown as by a "former member". Root has no controls there.

A person who already has a login at a provider can't be linked to a second,
different login from the same provider (a reused or reassigned mailbox). They
get "You don't have access to this site" until a platform admin unlinks the old
identity.

## Sites

Requests are routed by matching the HTTP `Host` header (case-insensitive, port
ignored) against each site's hostname. An unmatched host gets a plain 404,
indistinguishable from a missing page. Behind a reverse proxy, forward the
original host (`proxy_set_header Host $host;`), or nothing will resolve.

A site has:

| Field | Notes |
|---|---|
| key | lowercase letters, digits, `-`, `_`; set once at creation; names its `ntx generate` output folder |
| hostname | bare hostname (no scheme, port or path), unique |
| path | where on the hostname the site is served, e.g. `/posts`; empty for the root. See [below](#serving-a-site-under-a-path) |
| name, description | template variables |
| about slug | `/about` redirects to `/blog/<about slug>`; a post slug (lowercase letters, digits, single hyphens), `about` if empty |
| theme | one of the folders in `themes_path` |

Posts and tags are scoped per site, so two sites may use the same post slug or
tag name independently.

### Serving a site under a path

A site normally has its whole hostname. Give it a **path** to make it one part of
a domain instead, with another web server answering everything else. With the
path `/posts` on `example.com`:

| URL | What it is |
|---|---|
| `https://example.com/posts` | the post list |
| `https://example.com/posts/my-post` | a post; there's no `/blog` |
| `https://example.com/posts/about` | the about page |
| `https://example.com/posts/<section>/<page>` | a section page |
| `https://example.com/posts/static/...`, `/posts/media/...` | the theme's static files, uploaded images |
| `https://example.com/posts/admin/login` | sign-in; the whole admin is under `/posts/admin` |

Posts can also be at routes next to the path, such as `/projects`: see
[Namespaces](#namespaces). Anything else outside the path that still reaches ntx
is a 404. A path can have more
than one segment (`/notes/daily`), each of letters, digits, `.`, `-` and `_`,
starting with a letter or digit. No segment can be `admin` or `index.html`. The site has no home
page of its own: the theme's `home.html` isn't used.

Root or a platform admin sets the path under **sites**. The proxy must pass the
full path through, without stripping it; see
[Sharing a hostname](#sharing-a-hostname-with-another-server) for the nginx setup.

**Before you set, change or remove a path:**

- Everyone is signed out of the site.
- Register the new callback URL (shown on the site's page) with the sign-in
  provider, and send outstanding invites a new link: the old URLs stop working.
- The theme has to build its links from `.BasePath` and `.BlogPath` (see
  [Template data](#template-data)). The themes shipped with ntx do; copies of them
  from an earlier release need updating.
- Links you typed into posts yourself, such as `/blog/other-post`, aren't
  changed. Uploaded images are: they keep working whatever the path is.
- Only the first [namespace](#namespaces) moves with the path. The others stay at
  their own routes.

**Post slugs.** Posts sit right next to ntx's own pages, so on a site with a path
no post can have the slug `admin`, `auth`, `invite`, `media` or `static`. If the
site already has one, even as a draft, setting the path is refused until you
change its slug. `about` is fine as long as it's the site's about slug, which
it is by default: `/posts/about` is then that post. If the about slug names
another post, `/posts/about` redirects there and `about` is refused as well.

**Cookies.** ntx's cookies are limited to the path, so the other server isn't sent
them. That isn't a security boundary, though: to a browser, everything on one
hostname is the same origin, and a script on the other server's pages can act
on ntx as whoever is signed in. Only share a hostname with something you trust.

## Themes

A theme is a folder under `themes_path`:

```
themes/
  default/
    templates/
      base.html              # layout: nav, footer, <head>
      home.html              # /
      blog/
        index.html           # /blog  (tag filter, post list)
        post.html            # /blog/<slug>
        landing.html         # optional: a namespace's landing page
        mosaic.html          # optional: a mosaic, instead of post.html
      namespaces/            # optional: one namespace's own templates
        projects/
          index.html         # the list at /projects
      sections/              # content sections (see below)
        projects/
          one/
            index.html       # /projects/one
    static/                  # served at /static/
      css/main.css
      assets/logo.svg
```

Theme names follow the same rule as site keys. The list in the site form shows
every folder under `themes_path` that has a `templates/` folder; the browser
never supplies a path. Sites on the same theme share one parsed template cache.

Theme edits show without a restart. Before each page, ntx checks the theme's
`templates/` folder (each `.html` file's name, size and modification time) and
reparses the theme if anything changed. That covers edited, added and deleted
templates, and a deleted theme folder. A template that fails to parse makes
that theme's pages a server error (logged) until the file is fixed.

Admin pages (sign-in, posts, settings, sites) are built into the binary and are
not themed, so they work even if a site's theme is missing or broken.

### Template data

Every theme template receives:

| Field | Source | Example |
|---|---|---|
| `.SiteName` | the resolved site's name | `"nerdtx"` |
| `.SiteURL` | the resolved site's hostname | `"nerdtx.net"` |
| `.SiteDescription` | the resolved site's description | `"technical projects from deep in texas"` |
| `.PageDescription` | a post's [summary](#date-and-summary) on its own page; otherwise the site's description | `"How we got the roof dry."` |
| `.BasePath` | the resolved site's path | `""`, or `"/posts"` |
| `.BlogPath` | the first [namespace](#namespaces)'s route | `"/blog"`, or `"/posts"` |
| `.Namespaces` | every namespace, the first one first | each has `.Name`, `.Path` and `.First` |

Page-specific fields are merged in alongside these:

| Page | Fields |
|---|---|
| list of posts | `.Namespace`, `.Posts`, `.AllTags`, `.ActiveTag`, `.ListPath` |
| post | `.Namespace`, `.Post`, `.Rendered` |
| landing page | all of the above; `.Posts` is the namespace's other posts |
| [mosaic](#mosaics) | those of a post or landing page, and `.Intro`, `.Mosaic`, `.Photos` |

- `.Namespace` is the one being shown, with the same fields as in `.Namespaces`. Its
  `.Path` is the route (`"/projects"`). Its `.Name` is empty for a first namespace
  nobody has named, so the theme can use its own word: `{{or .Namespace.Name "blog"}}`.
- `.ListPath` is where the namespace's full list is. That's the route, or
  `/projects/_all` when a landing page has the route.
- A post, as `.Post` or in `.Posts`, has `.Title`, `.Slug`, `.Tags`, and the two described under
  [Dates and summaries in a theme](#dates-and-summaries-in-a-theme): `.Date` and `.Summary`.
- `.AllTags` lists only tags on published posts in the namespace, without its landing
  page's.
- `base.html` is used for every page, and the home page and section pages have no
  `.Namespace`. There, write `{{with .Namespace}}...{{end}}`.

Start every link with one of these paths, and the theme works for a site at the
root, for one [under a path](#serving-a-site-under-a-path), and for every namespace:

```html
<link rel="stylesheet" href="{{.BasePath}}/static/css/main.css">
<a href="{{or .BasePath "/"}}">{{.SiteName}}</a>
{{range .Namespaces}}<a href="{{.Path}}">{{or .Name "blog"}}</a>{{end}}
<a href="{{.BasePath}}/about">about</a>

<!-- in a list or post template -->
<a href="{{.ListPath}}">all</a>
{{range .AllTags}}<a href="{{$.Namespace.Path}}?tag={{.}}">{{.}}</a>{{end}}
{{range .Posts}}<a href="{{$.Namespace.Path}}/{{.Slug}}">{{.Title}}</a>{{end}}
```

A theme that writes `/blog` or `/static/...` itself works only at the root. One
that uses `.BlogPath` in its list and post templates, like the shipped themes
before namespaces, is fine on a site with one namespace. With more, its links to
posts still arrive, by a redirect, but its tag links go to the first namespace.

### Dates and summaries in a theme

```html
<!-- in base.html -->
{{if .PageDescription}}<meta name="description" content="{{.PageDescription}}">{{end}}

<!-- in a list, inside {{range .Posts}}; on a post's page it's .Post.Date and .Post.Summary -->
<time>{{.Date.Format "2 Jan 2006"}}</time>
{{with .Summary}}<p class="summary">{{.}}</p>{{end}}
```

- `.Date` is the post's [date](#date-and-summary), or the day it was made if it has none. It's a
  day: the time in it is always midnight UTC. `.Posts` is in order of it, newest first.
- `.Summary` is plain text, and empty if the post has none. Templates escape it.
- `.CreatedAt` is still when the post was made, with the time.

**A theme of your own** from before ntx had these keeps working. It shows the day each post was made,
though, while the lists are in order of `.Date`. So change `.CreatedAt` to `.Date` in its templates,
and add the summary and the description if you want them. Update ntx first: an older one can't
show a template that uses `.Date`.

### Templates for one namespace

`blog/index.html` and `blog/post.html` show every namespace. To make one look
different, give it its own in `namespaces/<route>/`: for a namespace at `/projects`,
`namespaces/projects/index.html` is its list. `post.html` and `landing.html` work the
same way, and whichever is missing comes from `blog/`. The folder is named after the
route, so rename it if you change the route.

A landing page uses `landing.html`. A theme without one shows it like any other post,
with `post.html`, and then nothing on it leads to the namespace's other posts: give
your theme a `landing.html` with the list, or at least a link to `.ListPath`. The
shipped themes have one to copy.

### Mosaics in a theme

A theme needs nothing for [mosaics](#mosaics): `.Rendered` in `post.html` holds the
intro and the photos, with everything they need. To change how they look, set these in
the theme's CSS, on the element around `.Rendered` or any other above it:

| Property | Default | |
|---|---|---|
| `--mosaic-row` | `min(330px, 26%)` | how high a row is at least; a percentage is one of the mosaic's width |
| `--mosaic-gap` | `8px` | between photos |
| `--mosaic-margin` | `1.5rem 0` | around the mosaic |

By default the photos are as wide as the text. The shipped themes let them fill the
page, from a centred column:

```css
.post-body { --mosaic-margin: 2rem calc(50% - 50vw + 12px); }
```

In a list of posts, `.Cover` is a mosaic's first photo. It's empty for an article and
for a mosaic without photos:

```html
{{range .Posts}}
  {{if .Cover}}<img src="{{$.BasePath}}{{.Cover.Thumb}}" width="{{.Cover.W}}" height="{{.Cover.H}}" alt="">{{end}}
  <a href="{{$.Namespace.Path}}/{{.Slug}}">{{.Title}}</a>
{{end}}
```

For a page of its own, add `blog/mosaic.html`, or `namespaces/<route>/mosaic.html`. It
gets what `post.html` gets, and the parts of `.Rendered` separately: `.Intro` (the text)
and `.Mosaic` (the photos as ntx shows them). To write the photos' HTML yourself, use
`.Photos`. Each has `.URL`, `.Small`, `.Width`, `.Height`, `.Caption` and `.Full`, and
the addresses include the site's path. A namespace's landing page uses `landing.html`
if there is one, also when it's a mosaic.

### Replacing the logo

The shipped themes reference `/static/assets/logo.svg`. Drop your own SVG into
the theme's `static/assets/`, or change the `src` in `base.html` and `home.html`.

## Blog posts

Posts are written in Markdown (CommonMark + GitHub Flavored Markdown). Raw HTML
in post bodies is stripped for safety. Sign in on a site's hostname and use
**posts**; each site's admin shows only its own posts.

If someone else changes a post's title, body, date, summary, tags or namespace while you have it open
(another editor, or pending changes being published), your save is refused
instead of silently replacing their work. The editor comes back with your
version and nothing saved; saving again from that page replaces their changes
with yours.

### Date and summary

Both are optional, for articles and mosaics.

- **Date.** The day shown on the post. Lists, tag pages and landing pages go by it, newest first; posts
  of the same day are in the order they were made. Leave it empty for the day the post was made, and
  clear it to go back to that. It's a day without a time, and stays the day you picked whatever time
  zone the server is in.

  It's only a label. A date in the future doesn't hold a post back: it's public as soon as it's published.
- **Summary.** One line saying what the post is about, at most 200 characters. It's plain text, not
  Markdown, and line breaks become spaces. The shipped themes show it under the title, in lists and on
  the post. On the post's own page it's also the description search engines get, in place of the
  site's.

### Mosaics

A **mosaic** is a post made of photos: a title, a short intro in Markdown, and the
photos in rows that fill the width. Choose **mosaic** at the top of the new post form.
A post's type can't change once it's saved. Slug, tags, date, summary, namespaces, landing pages
and [pending changes](#pending-changes) work as for an article.

Drop photos anywhere on the page or use **choose photos**. They upload one at a time, each
with its own progress. If one fails, the editor says why, and you can try it again or
remove it. Saving waits until that's settled. For each photo:

- **Order.** Drag it by its picture, or use the arrow buttons, which also work from the
  keyboard.
- **Caption.** Readers see it when they point at the photo, always on a touch screen, and
  under the enlarged photo. Screen readers read it as the photo's description.
- **Full width** gives the photo a row of its own.
- **Crop.** Drag a frame over the photo, freely or in a fixed shape: square, 4:3, 3:2,
  16:9, or the last three upright. The crop shows everywhere, enlarged too. Open **crop**
  again to change or undo it. GIFs and animated images can't be cropped.

Nothing is cropped unless you do it. The photos in a row are equally high, and a phone
shows one or two in each. The page loads small copies. The large one is only loaded
when a reader opens a photo, or if it's full width. Opened photos can be browsed with the
arrow keys. Without JavaScript, a photo opens by itself.

> **A crop doesn't hide anything.** It's a new image, and the original stays in storage.
> No page links to it, but anyone who has its address can still open it. If part of a
> photo must not be seen, cut it out before uploading.

A mosaic can have 500 photos, and a caption 1,000 characters. A post of either type can have 500
tags, and 5 MB in all. What's accepted and how it's
stored is described under [Images](#images).

## Namespaces

A namespace is a place for posts, with a name and an address of its own: Projects,
at `/projects`, has a list of its posts there, and each of them at
`/projects/<slug>`. Every site starts with one, where its posts have always been:
at `/blog`, or at the [path](#serving-a-site-under-a-path) of a site that has one.
A site that never adds another has nothing to do.

Site admins manage them under **namespaces**:

- **Name.** Shown in the admin and by the theme, in its menu and over the list.
- **Route.** Counted from the top of the domain, so on a site under `/posts` it's still
  `/projects`, not `/posts/projects`. The rules are the same as for a path, and
  nothing else can have the address: if another namespace, a section, a post or
  one of ntx's own pages does, the form says which. The same goes for a section, a
  post or a path you add later.
- **Landing page.** What the route shows: the list of posts, or one published post
  of the namespace.

The first namespace is where new posts start. It can have a name and a landing page,
but its route follows the site's path, and it can't be deleted.

**Before you change a route,** know that links to the old one, and to every post under
it, stop working. On a shared hostname, the other web server has to send the new
route to ntx as well; see
[Sharing a hostname](#sharing-a-hostname-with-another-server).

**Deleting a namespace** asks which one its posts should go to. Pending changes that
would have moved a post there go to the same place.

### Moving a post

With several namespaces, the post editor has a **namespace** dropdown. Picking another
moves the post when you save. Slugs are unique across the site, so the old address
redirects to the new one for as long as the old namespace is there. A move is an edit
like any other: from a contributor without **can publish**, on a post that has been
published, it [waits for review](#pending-changes).

### Landing pages

With a landing page at `/projects`:

| URL | What it is |
|---|---|
| `/projects` | the landing page |
| `/projects?tag=go` | the list of posts with that tag |
| `/projects/_all` | the list of all posts |
| `/projects/<its slug>` | redirects to `/projects` |

The landing page isn't in the namespace's list of posts. If it's unpublished, deleted
or moved, the route shows the list again; its editor says so. Publishing it again
doesn't bring it back: pick it under **namespaces**.

## Images

Anyone who can open the post editor can add images: site admins and every
contributor, with or without **can publish**. Drop image files anywhere on the
editor page, paste one into the body (a screenshot, say), or use **add image**.
Each file gets a placeholder on its own line at the cursor,
`![Uploading photo.jpg… #1]()`, which becomes `![photo](/media/<name>)` once
the upload finishes, even if you've kept typing. Several files upload one at a
time, in order. If an upload is refused, its placeholder is removed and the
reason shows above the body. Saving waits until every upload has finished.

- **Types.** JPEG, PNG, GIF and WebP, checked by their content, not their file
  name. SVG isn't accepted.
- **Size.** Up to `media_max_upload_mb` (20 MB by default) and 80 megapixels.
  A few kinds of image take far more memory to process than their pixel count
  suggests, and are refused if processing one would take more than about 200 MB.
  Those are progressive JPEGs above about 28 megapixels (14 if they keep their full
  colour resolution), and CMYK JPEGs and 16-bit PNGs above about 26. Saving the photo
  as a standard ("baseline") RGB JPEG helps. A JPEG or PNG that can't be read in full
  (a truncated file, say) is refused at any size.
- **Shrinking.** A JPEG or PNG longer than 2048 px on either side is scaled
  down so its longest side is 2048 px. Panoramas, more than twice as wide as they're
  high, keep 4096 px. GIFs, WebP images and animated PNGs are
  stored exactly as uploaded, at any size.
- **Large WebP images.** A lossless one above roughly 8 to 25 megapixels, depending on
  its file size, can't be cropped in a mosaic, and has no small copy there.
- **Copies for mosaics.** A photo uploaded to a [mosaic](#mosaics) also gets a small copy,
  640 px high. If ntx shrank the photo, it keeps the file you uploaded as well, so that
  a crop is sharp. That file is never served. Count on the size of your own files in
  storage, a few megabytes a photo.
- **Metadata is kept.** EXIF (including **GPS location** and orientation), XMP
  and colour profiles stay in the stored image, shrunk or not. Remove location
  from a photo before uploading it if you don't want it published. A crop keeps the
  location too, but not what could show the part cut away: the camera's embedded preview,
  its private notes, XMP, and text in a PNG.
- **Public immediately.** An image is public at its URL as soon as it uploads,
  even if the post it's in is a draft or waiting for review. There is no media
  library: images can't be listed, reused or deleted from the browser, and
  ones a post no longer uses stay in storage.
- **Served by the site.** Images load from the site's own hostname at
  `/media/<name>`, whichever storage is configured, and are cached for a year
  (stored images never change). On a site
  [under a path](#serving-a-site-under-a-path) the body still says
  `/media/<name>`; the path is added when the post is shown.
- **Deleted with the site.** Deleting a site deletes its images.

Each site's images are kept in a folder named after its key: `<media_path>/<key>/`
on disk, or `<media_s3_prefix><key>/` in a bucket. Behind a reverse proxy, raise
its upload limit to match (nginx's default is 1 MB; see
[Reverse proxy](#reverse-proxy-nginx)).

### Memory and time for large photos

ntx works on one image at a time, for all sites together. Others wait their turn, so
several people uploading or cropping at once takes longer, not more memory. While ntx
works on one of the largest images it accepts, it uses about **260 MB** (320 MB if the file
is made to be as heavy as possible), and goes back to about 50 MB afterwards. Add `media_max_upload_mb` for every further upload that may arrive at
the same moment, since a waiting upload is held in memory. Waiting crops aren't. Nobody can
fill the line alone: ntx takes two images at a time from each person, and reads the next one
when one of those is done.

- **512 MB of memory** is enough for ntx itself. Don't share such a server with a
  database that needs the rest, or add some swap.
- **If you cap the service** (`MemoryMax=` in systemd, or a container's limit), allow at
  least 400 MB. With less, the system may kill ntx in the middle of a large photo. ntx tells
  Go to stay around 300 MB; the environment variable `GOMEMLIMIT` changes that.
- **With less memory than that,** a lower `media_max_upload_mb` helps against waiting
  uploads, but not against a single large photo: that depends on its pixels, not its
  file size.

An 80 megapixel photo takes about 8 seconds on a fast machine and can take a few times that on a
small server; a 12 megapixel one takes a sixth. ntx allows 5 minutes, waiting included. It gives
up on an image that takes longer to read than 15 seconds plus 0.6 for each megapixel: that's
a file made to keep a server busy. A reverse proxy has its own limit, often 60 seconds: see [Reverse proxy](#reverse-proxy-nginx).

### Storing images in a bucket

Any S3-compatible service works. ntx checks the bucket at startup and refuses
to start if it can't reach it. The bucket can stay private: readers never see
its address.

Cloudflare R2:

```toml
media_store              = "s3"
media_s3_endpoint        = "https://<account id>.r2.cloudflarestorage.com"
media_s3_region          = "auto"
media_s3_bucket          = "ntx-images"
media_s3_access_key_id   = "<R2 access key id>"
# media_s3_secret_access_key: set NTX_MEDIA_S3_SECRET_ACCESS_KEY instead
```

MinIO:

```toml
media_store              = "s3"
media_s3_endpoint        = "http://localhost:9000"
media_s3_bucket          = "ntx-images"
media_s3_access_key_id   = "<access key>"
media_s3_path_style      = true
```

## Content sections

Sections are groups of pages backed by theme templates. Each section maps a slug
to a set of named pages; there is no index route. (For a group of posts, with a
list of them, use a [namespace](#namespaces).) Edit a site's sections under
**settings**, as a JSON list:

```json
[
  {
    "slug": "projects",
    "title": "Projects",
    "vars": {"banner": "hero.png"},
    "pages": [
      {"slug": "one", "title": "Project One", "vars": {"year": "2024"}},
      {"slug": "two", "title": "Project Two"}
    ]
  }
]
```

This serves, on that site's hostname:
- `GET /projects/one` → the theme's `templates/sections/projects/one/index.html`
- `GET /projects/two` → `templates/sections/projects/two/index.html`

Section and page slugs must each be a single path segment (letters, digits,
`.`, `-`, `_`). The section slugs `blog`, `static`, `admin`, `about`, `auth`,
`invite` and `media` are reserved for built-in routes. On a site
[under a path](#serving-a-site-under-a-path), section pages are under it too:
`/posts/projects/one`. A save with invalid JSON or an invalid
slug is rejected and changes nothing, and so is a section at the route of a
[namespace](#namespaces). A page whose template is missing from the
theme 404s.

Section pages receive:

| Field | Source |
|---|---|
| `.Title` | page `title` |
| `.SectionTitle` | section `title` |
| any `vars` key | section `vars`, then page `vars` (page wins on conflict) |

## Static site generation

`ntx generate` renders all public pages to disk as plain HTML files and copies static assets. The output can be served by any static host (nginx, S3, Cloudflare Pages, etc.).

```bash
ntx generate                        # writes to ./out
ntx generate --out /var/www/html    # custom output dir
ntx generate --config prod.toml --out ./dist
```

### What gets generated

Every site in the database is generated, in key order, each into its own
subdirectory named after its key:

| URL | Output file |
|---|---|
| `/` | `out/<key>/index.html` |
| `/blog` | `out/<key>/blog/index.html` |
| `/blog/<slug>` | `out/<key>/blog/<slug>/index.html` |
| `/projects`, `/projects/<slug>` (another [namespace](#namespaces)) | `out/<key>/projects/index.html`, `out/<key>/projects/<slug>/index.html` |
| `/projects/_all` (if it has a landing page) | `out/<key>/projects/_all/index.html` |
| `/<section>/<page>` | `out/<key>/<section>/<page>/index.html` |
| `static/**` | `out/<key>/static/**` (copied verbatim) |
| `/media/<name>` | `out/<key>/media/<name>` (every image the site has uploaded) |
| `/media/mosaic.css`, `/media/mosaic.js` | the same in `out/<key>/media/`, if the site has a published [mosaic](#mosaics) |

So a site with key `mysite` gets its deployable tree at `out/mysite/`, and
each site is published independently. Only published posts, and only their
tags, are included. `static/` comes from the site's theme. `media/` holds the
site's uploaded images, read from whichever storage is configured, so the
posts' `/media/...` links work when the tree is served at the site's root. If
an image can't be read, that site's generate fails. The large files ntx keeps for
cropping [mosaics](#mosaics) are left out. Photos that were cropped are included uncropped
too, like every image no page uses: delete them from the tree if they shouldn't be public.

The tree for a site [under a path](#serving-a-site-under-a-path) is also meant for
the hostname's root, so everything is in a folder named after the path:

| URL | Output file |
|---|---|
| `/posts` | `out/<key>/posts/index.html` |
| `/posts/<slug>` | `out/<key>/posts/<slug>/index.html` |
| `/posts/<section>/<page>` | `out/<key>/posts/<section>/<page>/index.html` |
| `/posts/static/**`, `/posts/media/<name>` | `out/<key>/posts/static/**`, `out/<key>/posts/media/<name>` |

Its other namespaces are next to that folder, at their own routes:
`out/<key>/projects/`.

`generate` doesn't delete files from earlier runs, so start with an empty output
folder after changing a site's path, or a namespace's route or landing page.

Some hosts skip folders whose name starts with `_`. GitHub Pages does unless the tree
has a file called `.nojekyll` at its top; without it, `/projects/_all` is missing.

Admin routes are not generated. The `/about` redirect belongs in your web server config, not the static output.

Section pages whose templates don't exist are warned and skipped — the rest of the build continues.

### Blog tag filtering

Tag filter links (`?tag=X`) in a list of posts won't work in a static deploy without JavaScript or pre-generating one page per tag. For now, `generate` produces only the unfiltered lists. If you need per-tag pages, either handle them client-side or avoid tag filter links in your static template.

### Static nginx config

```nginx
server {
    listen 443 ssl;
    server_name mysite.com;

    root /var/www/out/mysite;   # one site's generated tree
    index index.html;

    location /about {
        return 302 /blog/about-slug;
    }

    location / {
        try_files $uri $uri/ =404;
    }
}
```

## Deployment

### Minimal systemd unit

```ini
[Unit]
Description=ntx site server
After=network.target

[Service]
ExecStart=/usr/local/bin/ntx serve --config /etc/ntx/ntx.toml
Restart=on-failure
User=www-data

[Install]
WantedBy=multi-user.target
```

### Reverse proxy (nginx)

`proxy_set_header Host $host;` is not optional: ntx picks the site from the
`Host` header, so a proxy that rewrites it will make every request 404. Also
forward the client address and scheme, and list the proxy's address in
`trusted_proxies` (the default covers a proxy on the same machine). Raise
`client_max_body_size` on site blocks to at least `media_max_upload_mb` plus a
little, or image uploads over nginx's 1 MB default fail. Raise `proxy_read_timeout`
too: nginx gives up after 60 seconds, and [large photos](#memory-and-time-for-large-photos)
can take longer on a small server. Add one `server` block
per site, plus one for `platform_hostname`, all proxying to the same ntx port:

```nginx
server {
    listen 443 ssl;
    server_name mysite.com;
    client_max_body_size 21m;   # media_max_upload_mb + room for the form

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_read_timeout 5m;      # for large photos
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}

server {
    listen 443 ssl;
    server_name admin.example.com;   # platform_hostname

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

### Sharing a hostname with another server

For a site [served under a path](#serving-a-site-under-a-path), send ntx that path,
the route of every other [namespace](#namespaces), and nothing else:

```nginx
server {
    listen 443 ssl;
    server_name example.com;

    # ntx: the site's path is /posts, and it has a namespace at /projects
    location ~ ^/(posts|projects)(/|$) {
        client_max_body_size 21m;   # media_max_upload_mb + room for the form
        proxy_pass http://127.0.0.1:8080;
        proxy_read_timeout 5m;      # for large photos
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # everything else on example.com
    location / {
        proxy_pass http://127.0.0.1:3000;
        proxy_set_header Host $host;
    }
}
```

- **List every route.** A namespace you add in ntx is a 404 from the other server until
  its route is here too. For one namespace, it's `^/posts(/|$)`.
- **Keep the `(/|$)`.** Without it, ntx also gets `/postscript` and anything else starting
  with those letters.
- **Put it above other `location ~` blocks.** nginx uses the first one that matches, so a
  rule for `\.(jpg|png)$`, say, would otherwise take ntx's images.
- **Don't strip the path.** ntx expects to see `/posts/my-post`, not `/my-post`.
  Write `proxy_pass http://127.0.0.1:8080;` with nothing after the port.

### File locations (recommended)

```
/usr/local/bin/ntx          # binary
/etc/ntx/ntx.toml           # config (mode 600, owned by service user)
/var/lib/ntx/ntx.db         # database — shared by every site
/var/lib/ntx/themes/        # themes        → themes_path
/var/lib/ntx/media/         # images (fs)   → media_path
```

## Dev mode

Set `dev = true` (or `NTX_DEV=true`) to run over plain `http://localhost`: dev
mode drops the `Secure` flag from cookies, and sign-in callback and invite URLs
use the request's scheme and port instead of `https://<hostname>`. Theme edits
show without a restart in either mode (see [Themes](#themes)).
