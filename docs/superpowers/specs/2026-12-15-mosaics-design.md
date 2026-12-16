# Mosaic posts: design

Date: 2026-12-15
Status: approved (what it does); the details below are the builder's

## Intent

Some posts are mostly photos. Today their author uploads images one by one into Markdown, and the page shows them in a single column at full weight. A **mosaic** is a second type of post for these: a title, a short intro and an ordered list of photos, which ntx lays out in rows.

## What it does

- A new post is an **article**, as today, or a **mosaic**. The type can't change once the post is saved.
- A mosaic has a title, slug, tags, namespace, an intro in Markdown and an ordered list of photos. It can be a landing page, and contributors' edits to it wait for review, like any post's.
- A photo can have a caption, be set to full width, and be cropped. Photos are reordered by dragging or with buttons.
- The page shows the photos in rows of equal height that fill the width. Nothing is cropped unless the author crops it. A phone gets one or two in a row.
- A caption shows on hover, and always on touch screens. It's also the photo's text for screen readers.
- Clicking a photo enlarges it, and the arrow keys go through them. Without JavaScript the photo opens by itself.
- Post lists can show a mosaic's first photo as its cover.

**Not included:** video, text between photos, a media library, albums.

## Data

Migration `103_mosaics.sql`:

| | |
|---|---|
| `posts.kind` | `article` (the default) or `mosaic` |
| `posts.photos` | the photo list as JSON; `''` for an article |
| `post_revisions.photos` | the same for pending changes; `''` means the changes don't say, and publishing them leaves the post's photos alone |

The intro is the post's `body`. A photo in the list:

```json
{"url": "/media/<name>", "small": "/media/<name>", "w": 2048, "h": 1536,
 "caption": "…", "full": true,
 "original": {"url": "/media/<name>", "small": "/media/<name>", "w": 2048, "h": 1536,
              "crop": {"x": 0.1, "y": 0, "w": 0.5, "h": 0.8}}}
```

`url` is what the page shows and `w`×`h` its size the way it's displayed. `small` is missing if there's no small copy. `original` is only there on a cropped photo: what it was cut from, and where, as fractions of it. The editor needs it to change or undo the crop. It never reaches a public page.

As in post bodies, addresses are stored without the site's path, which is added when they're shown.

A change to the photo list is a content change: it moves `content_updated_at`, so open editors and pending changes notice.

**What the browser sends isn't trusted.** The form has the list as JSON. For a photo the post (or its pending changes) already has, ntx uses the addresses and size it stored. A new one has to be in this site's storage: ntx opens it and reads the size from the file. A small copy has to belong to its photo, which the names show. So nobody can show a reviewer one picture and readers another, and a photo can't take up space it doesn't have. Up to 500 photos, and 1,000 characters a caption.

## Files in storage

A photo uploaded to a mosaic is up to three files. All have the same random ID:

| Name | What | Served |
|---|---|---|
| `<id>-<stem>.jpg` | what opens when the photo is clicked, limited as below | yes |
| `<id>--small.jpg` | 640 px high, for the rows and covers | yes |
| `<id>--upload.jpg` | the file as uploaded, kept only if ntx shrank it | never |

`NewName` never makes a stem that starts with `-`, so the last two can't clash with an upload's name.

Half of a crop's ID is random. The other half is a hash of that and its original's ID. So the server can tell that two photos belong together, and nobody can pass one off as a crop of another on the review page. Nobody can work out the original's address from it either.

**Why keep the upload.** A crop of the 2048 px copy would be soft: half of it is 1024 px wide, where the photo itself has 2016. It costs disk space, a few megabytes a photo. `/media/` answers 404 for these, and `ntx generate` leaves them out. Images in articles have no crop, so nothing extra is kept for them.

**The small copy** is as high for every photo, because the rows are. It's a JPEG, or a PNG if it has transparency. It has the photo's colour profile and rotation, and no other metadata: with an embedded thumbnail and maker notes, 40 of those could weigh as much as the pictures. There is none for a photo up to 640 px high, an animation, a GIF, or a WebP that would take too much memory to decode. Those show the photo itself.

## Limits

- **80 megapixels**, up from 50, if decoding still fits in the 200 MB ntx allows. A normal JPEG of that size takes 120 MB. A progressive one takes five times as much, so those are still refused above 28 megapixels. The exact limit is 81,000,000 pixels, because cameras sold as 80 megapixels make slightly more: 10368 × 7776 is 80.6 million.
- **4096 px** instead of 2048 for an image more than twice as wide as it is high, the way it's displayed.

Both also apply to images in articles.

**Memory.** Decoding, shrinking and cropping already happen one at a time for the whole server, and cropping joins that queue. A crop reads its photo from storage only when its turn comes, so waiting costs nothing. After a large image ntx gives the memory back before the next one starts; otherwise Go may keep the last one's while it makes the next. Measured on the real server: two people cropping 80 megapixel photos at once peak at about 200 MB, where one needs 180; two uploading at once at 203 MB; the heaviest ordinary image the limit accepts, of any kind, at 245 MB, with a second one waiting; one made to be as heavy as possible, with a 16 MB colour profile, at 317 MB. Go's memory limit is set to 300 MB, so that garbage doesn't add to this. All of it passed with the process capped at 350 MB.

**The estimate must be right.** The 200 MB are checked before decoding, from the file's header. Anyone who may upload can write any header, and a few hundred KB can ask for 2 GB. So the estimate reads the file the way Go's decoder does, junk included, and counts what each kind of JPEG, PNG and WebP takes: colour channels, 16-bit samples, coefficients, interlacing, transparency, Huffman tables. A test compares it with real allocations.

**Time.** An 80 megapixel photo takes 8 s on a fast machine and a few times that on a small server, and it may wait for others first. So once the upload has arrived, the connection's deadline moves to 5 minutes. A request whose browser has gone leaves the queue, and stops if it was being decoded. A JPEG may go over its pixels 200 times at most, where real ones need about ten, and decoding ends after 15 s plus 0.6 s per megapixel: a tiny file could otherwise keep everyone waiting for hours.

**Fairness.** Each person has at most two uploads or crops under way, and two saves. The next one isn't even read before one of them is done. A post's form can be 5 MB.

## Cropping

`POST /admin/photos/crop` takes a photo's address and a frame, as fractions of the photo as displayed, and answers with a new image, its size and its small copy. The frame is turned to match the file's own rotation, and the pixels come from the upload if there is one. The result follows the same size limits. Cropping again always starts from the original.

**What's cut out must not stay in the file.** Cameras put a small copy of the whole picture into the metadata. A crop keeps the colour profile and the EXIF data, location included, without its thumbnail, maker notes or any value over 1 KB. XMP and PNG text are dropped, since either can contain previews.

A WebP becomes a JPEG, or a PNG if it has transparency: Go can't write WebP. GIFs and animations can't be cropped.

The uncropped photo stays in storage, and whoever has its address can still open it. The crop dialog says so.

## The page

ntx writes the mosaic's HTML after the intro, and themes get both as `.Rendered`. So existing themes show mosaics without changes.

```html
<div class="ntx-mosaic">
  <figure class="ntx-photo" style="--r:1.3333;--p:0.6400">
    <a href="/media/…"><img src="/media/…--small.jpg" width="2048" height="1536" alt="caption" loading="lazy"></a>
    <figcaption aria-hidden="true">caption</figcaption>
  </figure>
```

- **Rows.** `--r` is the photo's width over its height. Each photo asks for `r` times the row height, which is 330 px or 26% of the mosaic's width if that's less, and grows in proportion to `r`, so every photo in a row ends up equally high. The browser decides how many fit. A row with too few photos, such as a single last one, stops growing at 1.7 times the row height and is centred. Otherwise one photo could be a whole screen high.
- **Phones** (up to 640 px): ntx pairs two neighbours if they're narrow enough together (`r` adds up to 2.2 at most), and gives each its share of the row in `--p`. All others have a row to themselves.
- **Full width** has a row to itself at any size. Only these offer the browser the large image too (`srcset`), because the small one would be soft.
- **Enlarging.** A script opens a `<dialog>` with the small copy at once and the large one when it has loaded. Nothing large is loaded before a photo is opened.
- **Assets.** `/media/mosaic.css` and `/media/mosaic.js` are ntx's own. `/media/` already belongs to ntx under every path and proxy setup, and image names start with an ID, so there's no clash. They satisfy the content security policy as it is.

**Themes.** A theme can have `blog/mosaic.html` (or `namespaces/<route>/mosaic.html`), with `.Intro`, `.Mosaic` and `.Photos` besides `.Rendered`. Without one, `post.html` is used. `--mosaic-row`, `--mosaic-gap` and `--mosaic-margin` change the layout from a theme's own CSS. The shipped themes let the photos fill the page instead of the text column, and show covers in their lists.

`ntx generate` writes mosaics like other posts, and the two assets if the site has any.

## Editor and review

The new post form starts with the type. For a mosaic, the body is the intro, and below it is the photo list: each photo with its caption, full width, move, crop and remove. Photos are uploaded one after the other, each with its own progress. One that fails says why and can be tried again or removed, while the others carry on. Saving waits for uploads, and doesn't go ahead while a failed one is in the list.

The crop dialog has a frame to drag and resize, free or at a fixed shape. It works from the keyboard too.

The review page shows both photo lists with what changed: added, removed, moved, caption, crop, full width. A photo counts as the same one if it comes from the same upload, whatever its crop. As few photos as possible count as moved: bringing the last one to the front is one move, not a move of all the others.

## Testing

Test photos are made in code. Besides the usual handler and store tests, on both databases:

- **Images:** one over 50 megapixels, one wider than 2:1, rotated ones, what a crop's metadata contains, frames on all eight rotations, two crops at once.
- **Hostile files and requests:** headers that mislead the estimate, EXIF directories that point at each other, endless scans, endless forms, huge photo lists, someone filling the queue.
- **The browser's list:** photos from another site, made-up sizes, small copies of other photos, broken JSON.
- **Articles:** the same requests to `main` and this branch, compared.
- **In a browser:** the editor and the page at desktop and phone size, 40 photos, the page's weight before and after opening them, `ntx generate`.
