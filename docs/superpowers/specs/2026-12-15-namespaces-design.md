# Namespaces: design

Date: 2026-12-15
Status: approved by the owner

## Intent

Posts live in one place today: `/blog`, or the site's path. This design lets a site put posts in several places. A **namespace** has a name and a route, and each post is in one: an essay at `/essays/my-essay`, a project at `/projects/my-project`. Both are ordinary posts, written in the same editor by the same people.

## Goals

1. **A namespace is a name and a route.** The route is counted from the top of the domain, so it can be next to the site's own path. `<route>/<slug>` is a post.
2. **A landing page.** A namespace can name one of its posts as its landing page, and the route then shows that post. Without one, the route lists the namespace's posts.
3. **Nothing changes until a second one is added.** Every site starts with one namespace, at the address its posts already have.
4. **Posts can move.** The editor has a namespace dropdown, and a post's old address redirects to its new one.
5. **Site admins manage them** under **namespaces** in the admin.

## Non-goals

- Mosaic posts. They will use the same dropdown later.
- Redirects from a namespace's old route after it changes. The page says that links will break.
- Moving anything but posts: admin, sign-in, images, static files, sections and `/about` stay under the site's own path.

## The first namespace

A site's first namespace is where its posts are today: `/blog`, or the site's path. It always exists, can't be deleted, and its route changes only with the site's path.

It is not a row in the database. `posts.namespace_id` is null for a post in it, and its only setting, a name, is `sites.posts_name`. So the migration has no data to convert, creating a site needs no second write, and posts written by an older ntx between a downgrade and an upgrade are simply in it. In Go there is no difference: `Site.Namespaces` always starts with it, with ID 0.

It has no name until someone gives it one, and the themes then keep using their own word for it ("blog", "writing"). Admin pages label an unnamed one after its address: `/essays` is "Essays".

## Data

Migration `102_namespaces.sql`:

| | |
|---|---|
| `namespaces` | `id`, `site_id` (cascades), `name`, `route`, timestamps; `UNIQUE (site_id, route)` |
| `sites.posts_name` | the first namespace's name, `''` by default |
| `posts.namespace_id` | null: the first. No `ON DELETE`: a namespace's posts are moved before it's deleted, and one that still has posts can't be |
| `posts.is_landing` | this post is its namespace's landing page; a partial unique index allows one per namespace |
| `post_revisions.namespace_id` | where a contributor's pending edit puts the post |

The landing page is a mark on the post rather than a setting of the namespace. Unpublishing, moving or deleting the post clears it in the same write, with no second row to update or lock.

## Addresses

A route follows the rules of a site's path: `/seg[/seg…]`, no segment `admin`. Two things can't have the same address. One function, `checkAddresses`, looks at the site as it would be after a change, and refuses it if:

- two namespaces have the same route;
- a namespace's route is one of ntx's own pages, or under one (`/media`, `/posts/static/x`);
- a namespace's route is a section, or under one: the section's pages are there;
- a post's own address is another namespace's route (`/essays/talks` with a namespace at `/essays/talks`), or, under a path, one of ntx's own pages (`/posts/admin`, as before).

It runs when a namespace is added, changed or deleted, when sections are saved, and when the site's path or about slug changes. A post write makes the last check for its own slug. Every message names both sides.

All of these lock the site's row (`FOR UPDATE`), and a post write holds a key-share lock on it, so two changes can't each miss the other. A namespace write that changes several posts locks their authors before the site: deleting a person writes to all of that person's posts, and the two could otherwise deadlock.

No part of a route or a site's path can be `index.html`: `ntx generate` would need it to be both a file and a folder.

A route may be under another one, and the site's path may be under a route. The longest match wins, so `/a/b/admin` is the admin of a site at `/a/b` even with a namespace at `/a`.

## Public pages

For a namespace at `/projects`:

| Request | Answer |
|---|---|
| `/projects`, `/projects/` | the landing page, or the list of published posts |
| `/projects?tag=x` | the list, filtered, landing page or not |
| `/projects/_all` | the full list, when there's a landing page; otherwise a redirect to `/projects` |
| `/projects/my-project` | the post |
| `/projects/<landing post>` | redirect to `/projects` |
| `/projects/<post in another namespace>` | redirect to where it is |
| `/projects/x/y` | 404 |

- Post slugs can't start with `_`, and neither can a route's segment, so nothing can take `/_all`. It is a path rather than a query so that `ntx generate` can write it.
- The landing post is left out of its namespace's lists, and a tag that only it has is left out of the tag filter.
- The redirects are 302s: posts can move back, and browsers keep a 301 for good.
- On a site with one namespace and no landing page, `/blog/_all` stays a 404, as before.
- `/about` is unchanged. If the about post has moved, its old address redirects.

## Editing

- **Dropdown.** Shown when there are several namespaces. A form without it (one namespace, or a page opened before the second was added) leaves the post where it is.
- **A move is an edit.** It counts as a content change (`content_updated_at`), so it takes part in the "someone else changed this post" check and makes older pending changes stale.
- **Contributors without publish rights** choose a namespace too. On a post that has been live, the move waits for review with the rest of the edit, and the review page shows it.
- **The landing page.** Its editor says that unpublishing, deleting or moving it turns the route back into a list. So does the review page when the pending edit moves it. Publishing it again doesn't make it the landing page again.

## Admin > namespaces

For site admins. The list shows name, route, landing page and number of posts. The edit form has the name, the route (read-only for the first) with a warning that changing it breaks links, and the landing page: "list of posts" or one of its published posts. Deleting asks where the posts should go, if it has any; pending changes that would put a post there go to the same place.

## Themes

| Field | Where | What |
|---|---|---|
| `.Namespaces` | every page | all of them, the first one first, then by name; each has `.Name`, `.Path` and `.First` |
| `.Namespace` | list, post and landing pages | the one being shown |
| `.ListPath` | list and landing pages | the full list: the route, or `<route>/_all` with a landing page |
| `.BlogPath` | every page | the first namespace's list, as before |

`.Name` is empty for an unnamed first namespace: `{{or .Namespace.Name "blog"}}`.

A theme that only knows `.BlogPath` still works for other namespaces' posts, because the links it makes redirect, but its tag links go to the first namespace. Lists and posts should use `.Namespace.Path`.

Templates are looked up in this order, for a namespace at `/projects`:

| Page | Templates |
|---|---|
| list | `namespaces/projects/index.html`, `blog/index.html` |
| post | `namespaces/projects/post.html`, `blog/post.html` |
| landing | `namespaces/projects/landing.html`, `blog/landing.html`, then the post's |

A landing template gets what a post does, plus what a list does. The shipped themes get a `blog/landing.html` with the posts under the text. They list the namespaces in the menu once there are several.

## Static generation

Every namespace is written: the list or landing page at `<route>/index.html`, `<route>/_all/index.html` when there's a landing page, and each other post at `<route>/<slug>/index.html`. Redirects aren't files, so moved posts' old addresses aren't written.

## Serving

Each route has to reach ntx. The session cookie stays limited to the site's path, so pages in namespaces outside it don't know who is signed in, and don't need to.

## Testing

Public pages run on a site at the root and under a path, with one namespace and with several, with and without a landing page. The address checks run in both directions, and their races, on SQLite and Postgres. A site with one namespace is compared with `main`, response by response.
