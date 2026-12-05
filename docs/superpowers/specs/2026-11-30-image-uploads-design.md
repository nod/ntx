# Image uploads: design

Date: 2026-11-30
Status: draft, awaiting owner approval

## Intent

Writing a post in ntx today means writing markdown with no way to add an image short of hosting it somewhere else and pasting a link. This design lets anyone writing a post drop an image onto the editor. ntx stores it, and a markdown image appears in the text, pointing at a URL on the site's own hostname.

Images are stored either in a folder on the server or in an S3-compatible bucket, chosen in `ntx.toml`. The likely buckets are Cloudflare R2 and MinIO, but nothing is specific to either.

## Goals

1. **Drop to insert.** In the post editor, dragging an image file onto the page uploads it. A placeholder appears in the markdown body at once and becomes `![alt](/media/<name>)` when the upload finishes.
2. **Configured storage.** One storage location for the whole server, set in `ntx.toml`: a folder on disk (the default) or an S3-compatible bucket.
3. **Per-site folders.** Each site's images live in their own folder inside the storage location, named after the site's key: `<storage>/<site key>/<name>`. On S3 that folder is a key prefix.
4. **Served by the site.** Readers always load images from the site's hostname (`https://<site>/media/<name>`). With S3, ntx fetches from the bucket and serves the bytes itself. The bucket can stay private, and its address never appears in a post.
5. **Shrunk, metadata kept.** JPEG and PNG images larger than 2048 px on their longest side are scaled down to 2048 px on that side. Their metadata (EXIF, including GPS location and orientation, plus colour profiles) is carried over to the shrunk file. Everything else is stored exactly as uploaded.
6. **Static export includes images.** `ntx generate` copies each site's images into its output so a static site still shows them.

## Non-goals

- **No media library.** There is no list of a site's images, no delete, and no picking an existing image to reuse. Uploads are drop and forget. Unused images stay in storage.
- **No hiding images under review.** An uploaded image is public at its URL as soon as the upload finishes, including one uploaded by a contributor whose post is still waiting for a site admin. The owner chose this explicitly.
- **No originals.** Only the stored (possibly shrunk) file is kept.
- **No multiple sizes.** No thumbnails, no `srcset`, no responsive variants.
- **No other formats.** No HEIC or AVIF, no conversion between formats, and no files that aren't images (PDFs and the like).
- **No metadata stripping.** Location data stays in published photos. This is the owner's call.
- **No per-site storage settings.**
- **Nothing provider-specific.** No R2- or MinIO-only features.

## Anti-goals (failures even if everything "works")

- **Bucket addresses in posts.** A post's markdown containing a bucket or CDN URL instead of `/media/…` on the site.
- **Executable uploads.** An upload that can run script on the site's origin: SVG, HTML, or anything served with a type the browser will execute. Types are checked by content, never by file name or the browser's claimed type.
- **Escaping the site's folder.** An upload or a `/media/` request that reads or writes outside the site's own folder: path traversal, another site's key, or the platform host.
- **Taking the server down.** A single upload that can exhaust memory (a decompression bomb), or a stalled upload that holds a connection forever.
- **Losing a post's text.** Saving a post while an upload is in flight must not store a dangling placeholder silently. Dropping an image must never replace or lose text the person typed.
- **Stale metadata.** A shrunk phone photo that displays sideways because its orientation flag was dropped, or with washed-out colour because its colour profile was dropped.

## Who can upload

Anyone who can open the post editor on a site: site admins and all contributors, with or without **can publish**. Platform admins can upload too, through their membership on the site, as with posts. The upload endpoint uses the existing `RequireMember` gate. There is no per-post check, because an upload is not tied to a post.

## Configuration

These are new flat keys, matching the style of the existing `ntx.toml`. Each can be set from the environment as `NTX_<KEY>`. The keys aren't in the file by default, so viper's `AutomaticEnv` only picks them up through explicit `BindEnv`/`SetDefault` calls.

```toml
media_store              = "fs"        # "fs" (default) or "s3"
media_path               = "./media"   # fs only: the storage folder
media_max_upload_mb      = 20          # per upload; default 20

# s3 only
media_s3_endpoint        = ""          # e.g. "https://<account>.r2.cloudflarestorage.com", "http://localhost:9000"
media_s3_region          = "auto"      # default "auto" (R2); MinIO accepts any
media_s3_bucket          = ""
media_s3_prefix          = ""          # optional key prefix inside the bucket, e.g. "ntx/"
media_s3_access_key_id   = ""
media_s3_secret_access_key = ""        # prefer NTX_MEDIA_S3_SECRET_ACCESS_KEY
media_s3_path_style      = false       # true for MinIO and most self-hosted servers
```

`config.Load` validates the settings:
- **Store:** `media_store` must be `fs` or `s3`.
- **S3 settings:** with `s3`, the endpoint (an `http` or `https` URL), bucket, access key ID and secret are required. A missing or malformed one fails startup with a message naming the key.
- **Upload limit:** `media_max_upload_mb` must be between 1 and 100.

`gen-config` and `docs/ntx.sample.toml` gain the block above, commented out except `media_store` and `media_path`.

On startup with `fs`, ntx creates `media_path` if it doesn't exist and fails if it can't. With `s3`, ntx checks once at startup that the bucket exists and the credentials work (a `HEAD` on the bucket or a one-item list). If that check fails, startup fails with the store's error. Better to find a typo at boot than at the first upload.

## Storage

A small interface in a new package `internal/media`, with two implementations:

```go
type Store interface {
    // Put stores r at key. Keys are "<site key>/<name>".
    Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
    // Open returns the object for serving: content, size, mod time.
    Open(ctx context.Context, key string) (Object, error) // ErrNotFound if missing
    // List calls fn for every key under prefix "<site key>/".
    List(ctx context.Context, prefix string, fn func(key string) error) error
    // DeletePrefix removes every object under prefix "<site key>/".
    DeletePrefix(ctx context.Context, prefix string) error
}
```

`Object` exposes an `io.ReadSeekCloser`, size, mod time and content type, so the handler can use `http.ServeContent` (ranges, `If-Modified-Since`) for both stores.

`openApp` in `main.go` builds the store from config and passes it to the handlers as `Deps.Media`, along with `Deps.MaxUploadBytes`. `serve` and `generate` both go through `openApp`, so both get it. Handler tests use the filesystem store on a `t.TempDir()`.

**Filesystem store.**
- **Writes:** a temp file in the destination folder, then a rename, so a reader never sees half a file.
- **Permissions:** folders `0755`, files `0644`.
- **Keys:** every key is checked to have the form `<site key>/<name>` before it's joined to the root.

**S3 store.**
- **Client:** `github.com/minio/minio-go/v7` (my call). It is a generic S3 client and handles path-style versus virtual-host addressing with one option. It also avoids the default request-checksum behaviour of recent AWS SDK releases, which several S3-compatible services reject.
- **Objects:** stored at `<media_s3_prefix><site key>/<name>`, with `Content-Type` set on put.
- **Serving:** `Open` uses `GetObject`, whose result is seekable.

## Upload

`POST /admin/media`, inside the `RequireMember` group. It is same-origin `fetch` from the editor, so the existing `CrossOriginProtection` applies unchanged. The request is `multipart/form-data` with one file field, `file`.

1. **Deadlines.** Extend the connection's read and write deadlines for this request through `http.ResponseController`: read to 60 s, write to 60 s from now. The server-wide `ReadTimeout` is 5 s, which a 20 MB upload on an ordinary connection won't meet.
2. **Size limit.** Wrap the body in `http.MaxBytesReader` at `media_max_upload_mb` plus a small allowance for multipart framing. Over the limit gives **413** with "That image is larger than N MB."
3. **Type check.** Sniff the type from the first 512 bytes (`http.DetectContentType`). The allowed types are `image/jpeg`, `image/png`, `image/gif` and `image/webp`. Anything else gives **415** with "Only JPEG, PNG, GIF and WebP images can be uploaded." The extension of the stored name comes from the sniffed type, never from the uploaded file name.
4. **Pixel cap.** Read the dimensions with `image.DecodeConfig` before any full decode. If width × height exceeds 50 megapixels, reject with **413** and "That image is too large (over 50 megapixels)." This bounds decode memory to about 200 MB.
5. **Shrinking.** Shrink when the image is a JPEG or PNG whose longest side exceeds 2048 px (see [Shrinking](#shrinking)). At most one image is shrunk at a time across the server (a semaphore of 1), so concurrent uploads can't multiply that memory. Otherwise store the bytes unchanged.
6. **Naming.** The name is `<16 random hex chars>-<stem>.<ext>`. `<stem>` is the uploaded file name without its extension, lowercased, with runs of anything outside `[a-z0-9]` collapsed to `-`, trimmed of `-`, and cut to 40 characters. An empty stem becomes `image`. Example: `IMG 0042.JPG` becomes `3f9c0a7d12be4e88-img-0042.jpg`. Names are never reused, and stored files never change.
7. **Storing.** `Put` at `<site key>/<name>`.
8. **Response.** Respond **201** with JSON `{"url": "/media/<name>", "alt": "<alt>"}`. `alt` is the uploaded file name without its extension, with `_` and `-` turned into spaces and with `[`, `]` and newlines removed so it can't break the markdown.

Errors are JSON `{"error": "<message>"}`, with the status codes above, or **400** for a missing `file` field and **500** (logged) for storage failures. The response never includes the storage error's text.

## Shrinking

- **Size:** scale so the longest side is exactly 2048 px, keeping the aspect ratio, using `golang.org/x/image/draw` with Catmull-Rom.
- **JPEG:**
  - **Encoding:** re-encode with `image/jpeg` at quality 85.
  - **Metadata:** copy the original's `APP1` segments (EXIF and XMP) and `APP2` `ICC_PROFILE` segments, in order, into the output right after `SOI`.
  - **Orientation:** the EXIF orientation tag is copied unchanged. Go's decoder ignores it, so the pixels keep the original's raw orientation and the copied tag still applies.
  - **Stale fields:** the EXIF thumbnail and pixel-dimension fields will be stale. Browsers ignore them, so they're acceptable.
- **PNG:** re-encode with `image/png`, and copy the original's `iCCP`, `eXIf`, `tEXt`, `iTXt`, `zTXt`, `pHYs`, `sRGB`, `gAMA` and `cHRM` chunks into the output before `IDAT`.
- **Animated PNG:** a PNG with an `acTL` chunk (APNG) is stored unchanged, since shrinking would drop the animation.
- **GIF and WebP:** stored unchanged at any size up to the upload limit. Shrinking animated GIFs is out of scope, and Go has no WebP encoder.
- **Not smaller:** if shrinking produces a file no smaller than the original (rare, e.g. a heavily pre-compressed JPEG), keep the shrunk one anyway. The 2048 px rule wins.

## Serving

`GET /media/{name}` on a site host, mounted next to `/static/*`. It answers 404 on the platform host, like other public routes.

- **Name check:** `{name}` must match `^[0-9a-f]{16}-[a-z0-9-]{1,40}\.(jpg|png|gif|webp)$`. Anything else is 404 without touching storage.
- **Response:** `Open` the key `<site key>/<name>`, then call `http.ServeContent` with:
  - `Content-Type` from the extension (`image/jpeg`, `image/png`, `image/gif`, `image/webp`);
  - `Cache-Control: public, max-age=31536000, immutable`.
  `X-Content-Type-Options: nosniff` is already set globally.
- **Errors:** `ErrNotFound` gives 404. Any other storage error gives 502, logged, so a broken bucket is visible in the logs.
- **Deadline:** extend the write deadline for this request to 60 s, so a 20 MB GIF on a slow connection isn't cut off at 10 s.

The CSP's `img-src 'self'` already allows these images, because they come from the page's own origin.

## Editor

All behaviour goes in `internal/adminui/assets/admin.js`, driven by data attributes, because the CSP forbids inline scripts. The editor's body `<textarea>` gains `data-upload="/admin/media"`. A small "add image" button with a hidden `<input type="file" accept="image/jpeg,image/png,image/gif,image/webp" multiple>` sits under the body label.

- **Ways in:**
  - dropping image files anywhere on the editor page;
  - pasting image files from the clipboard into the body;
  - choosing files with the button.
  Dropping a file anywhere else on the page must not make the browser navigate to it, so the page cancels `dragover`/`drop` for files.
- **Placeholder:** for each file, insert `![Uploading <file name>… #<n>]()` at the body's text cursor. `<n>` is a per-page counter, so two uploads of the same file name have distinct placeholders. Textareas don't report where in the text a drop landed, so the placeholder goes where the cursor was; this is my call. Several files go in one after another, each on its own line, and upload one at a time in order.
- **On success:** replace that exact placeholder text with `![<alt>](<url>)`, wherever it has moved to as the person kept typing. If the person deleted the placeholder meanwhile, insert nothing.
- **On failure:** remove the placeholder and show the server's error message, or "Upload failed." if there isn't one, in a notice above the body. A new upload clears the notice.
- **Saving while uploading:** while any upload is in flight, the form's submit buttons are blocked. A click shows "Wait for images to finish uploading." and doesn't submit.
- **Editing:** text edits use `setRangeText` (or an equivalent that keeps the cursor and undo history working) and fire an `input` event.

## Site deletion

Deleting a site in the platform views also deletes its images: `DeletePrefix("<site key>/")` after the database delete succeeds. Site keys can be reused after deletion, and a new site must not inherit the old one's images. A failure there is logged and does not fail the delete, since the site is already gone. The delete confirmation page says images are deleted too.

## Static export

`ntx generate` copies every object under `<site key>/` into `<out>/<site key>/media/<name>`, after rendering pages, using `List` and `Open`. A failure fails the site's generate. Since post bodies reference `/media/<name>`, the static output's links work as-is when the output folder is served at the site's root.

## Testing

- **Stores:** both stores pass one shared contract test: put and open round trip, `ErrNotFound`, `List` scoped to its prefix, `DeletePrefix` leaving other sites alone, and keys that would escape rejected.
  - **Filesystem store:** runs in the default `go test`.
  - **S3 store:** runs in the default `go test` against an in-process fake S3 server, with no network and no Docker. When `NTX_TEST_S3_ENDPOINT` (plus bucket and keys) is set, it also runs against that real endpoint, MinIO locally, mirroring `NTX_TEST_POSTGRES_DSN`.
- **Upload handler:**
  - **Auth:** members get 201; a signed-out request redirects; a non-member gets 403.
  - **Responses:** the JSON shape, the stored key under the right site's folder, and 413 for size.
  - **Content type:** 415 for an SVG, an HTML file named `.jpg`, and a text file.
  - **Pixel cap:** 413 for the pixel cap, tested with a small PNG whose header claims huge dimensions.
  - **Naming:** the name format and the stem sanitising.
- **Shrinking:**
  - **Sizes:** a 4000×3000 JPEG comes back 2048×1536; a 3000×4000 one comes back 1536×2048; a 2048×1000 image is byte-identical.
  - **JPEG metadata:** the shrunk JPEG still has the original's EXIF orientation and GPS tags and its ICC profile.
  - **PNG metadata:** the shrunk PNG still has its `iCCP` and `tEXt` chunks.
  - **Pass-through:** an APNG, a large GIF and a WebP are stored byte-identical.
- **Serving:**
  - **Success:** 200 with the right type and `Cache-Control`.
  - **Not found:** 404 for a missing name, a malformed name (including `..` and `%2F`), another site's image requested on this site's host, and the platform host.
  - **Ranges:** `Range` requests work.
- **Site deletion:** deleting site A removes A's images and leaves B's.
- **Generate:** the output contains `media/<name>` for each image.
- **Config:** defaults, `s3` missing each required key, a bad `media_store` value, and env overrides for the S3 secret.
- **Editor JS:** there is no JS test harness in the repo, and this design doesn't add one. The builder checks drop, paste, button, multi-file, failure, and blocked-save in a browser and says so in the PR.

## Docs

- **`docs/usage.md`:** a "Images" section covering dropping, pasting and the button, what gets shrunk, that metadata including location is kept, that uploads are public immediately, and the storage settings with R2 and MinIO examples.
- **`docs/ai-context.md`:** the media package, the routes, and the rules above.
- **Sample configs:** `docs/ntx.sample.toml` and `gen-config` gain the settings block.

## Left to the builder

- **Fake S3:** which in-process fake to use (e.g. `gofakes3`), as long as the S3 contract test runs offline in the default `go test`.
- **Layout:** exact package layout inside `internal/media` (store, shrink, naming).
- **Error and alert styling:** in the editor, using existing admin CSS classes where possible.
