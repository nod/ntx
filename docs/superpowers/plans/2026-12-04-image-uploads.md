# Image uploads — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Anyone editing a post can drop, paste or pick an image. ntx stores it under the site's folder in a filesystem or S3-compatible store, shrinks large JPEG and PNG images to 2048 px while keeping their metadata, serves it from `/media/<name>` on the site's host, and includes it in `ntx generate` output.

**Architecture:** A new `internal/media` package holds the `Store` interface with filesystem and S3 (minio-go) implementations, key and name rules, and `Prepare`, which sniffs, caps, shrinks and copies metadata. Config gains flat `media_*` keys. `openApp` builds the store and hands it to the handlers as `Deps.Media`. The handlers add `POST /admin/media` (members) and `GET /media/{name}` (site hosts), delete a site's images with the site, and copy them in `Generate`. The editor's drop, paste and pick behaviour lives in `admin.js`.

**Tech Stack:** Go 1.26 and chi v5. New dependencies: `github.com/minio/minio-go/v7`, `golang.org/x/image` (`draw`, `webp`), and `github.com/johannesboyne/gofakes3` (tests only). The admin JS stays plain.

**Spec:** `docs/superpowers/specs/2026-11-30-image-uploads-design.md` (approved 2026-12-04).

## Global Constraints

- **Keys:** a key is `<site key>/<name>`. `<site key>` passes `validate.Key`, and `<name>` matches `^[0-9a-f]{16}-[a-z0-9-]{1,40}\.(jpg|png|gif|webp)$`. Any other key is `media.ErrBadKey` in every store method, and a 404 when served.
- **Allowed types:** `image/jpeg`, `image/png`, `image/gif` and `image/webp`, sniffed with `http.DetectContentType`. The stored name's extension comes from the sniffed type, never from the uploaded file name.
- **Shrinking:**
  - JPEG and PNG whose longest side is over 2048 px are scaled so that side is exactly 2048 px, using `golang.org/x/image/draw` CatmullRom. JPEG is re-encoded at quality 85.
  - At most one shrink runs at a time across the process.
  - Everything else is stored byte-for-byte as uploaded: images of 2048 px or less, GIF, WebP, and APNG (a PNG with an `acTL` chunk).
- **Metadata:**
  - JPEG keeps its `APP1` (EXIF, XMP) and `APP2` `ICC_PROFILE` segments, byte-equal and in their original order, placed right after `SOI`.
  - PNG keeps its `iCCP`, `eXIf`, `tEXt`, `iTXt`, `zTXt`, `pHYs`, `sRGB`, `gAMA` and `cHRM` chunks, byte-equal and before `IDAT`.
- **Limits:** a pixel cap of more than 50,000,000 pixels (width × height) is refused before any full decode. `media_max_upload_mb` defaults to 20 and must be between 1 and 100.
- **Error copy:** the upload endpoint's JSON `{"error": …}` messages, exactly:
  - 413 too big: `That image is larger than N MB.` (N = `MaxUploadBytes >> 20`)
  - 415 wrong type: `Only JPEG, PNG, GIF and WebP images can be uploaded.`
  - 413 too many pixels: `That image is too large (over 50 megapixels).`
  - 400 unreadable image: `That image couldn't be read.`
  - 400 no file: `No image was sent.`
  - 500 storage failure: `The image couldn't be stored.` (logged; the response never includes the storage error's text)
- **Upload success:** 201 with `{"url": "/media/<name>", "alt": "<alt>"}`.
- **Serving headers:** `Cache-Control: public, max-age=31536000, immutable`, with `Content-Type` taken from the extension.
- **Deadlines:** the upload and serve handlers extend both read and write deadlines to 60 s through `http.ResponseController`. An `http.ErrNotSupported` from that call (as in `httptest`) is ignored.
- **Admin pages:** no inline scripts (the CSP). Behaviour goes in `internal/adminui/assets/admin.js`, driven by `data-` attributes.
- **No schema changes.** Images are not in the database.
- **`.gitignore`:** gains `/media/`, anchored so the `internal/media/` package isn't ignored.
- **Done means tests pass in both modes:** each task's tests pass on SQLite with `-race` and on Postgres (`NTX_TEST_POSTGRES_DSN=postgres://postgres:pw@localhost:55432/postgres?sslmode=disable`).
- **Commits:** messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **A corrupt or truncated image** that sniffs as JPEG but won't decode gets a 400 with "That image couldn't be read.", never a 500, and nothing is stored. (Tests: Task 4 `TestPrepareRejectsCorrupt`; Task 5 `TestMediaUploadRejects`.)
2. **A PNG with transparency, shrunk,** stays transparent rather than turning black. (Test: Task 4 `TestPrepareKeepsTransparency`.)
3. **The 2048 boundary:** exactly 2048 px is stored untouched, and 2049 px is shrunk to 2048. (Test: Task 4 `TestPrepareBoundary`.)
4. **Odd file names** produce a valid name and markdown-safe alt text: non-ASCII (`日本.JPG`), no extension, brackets and newlines (`a]b[c\n.png`), a name of 200 characters. (Test: Task 1 `TestNewNameAndAlt`.)
5. **An upload on the platform host** (no site) is a 404 and stores nothing under any prefix. (Test: Task 5 `TestMediaUploadPlatformHost`.)

---

### Task 1: Media keys, names and the filesystem store

**Files:**
- Create: `internal/media/key.go`, `internal/media/store.go`, `internal/media/fs.go`
- Test: `internal/media/key_test.go`, `internal/media/store_test.go` (the shared contract), `internal/media/fs_test.go`
- Modify: `.gitignore` (add `/media/`)

**Interfaces:**
- Produces:
  ```go
  var NameRe = regexp.MustCompile(`^[0-9a-f]{16}-[a-z0-9-]{1,40}\.(jpg|png|gif|webp)$`)
  var ErrNotFound = errors.New("media: not found")
  var ErrBadKey   = errors.New("media: bad key")

  func CheckKey(key string) error       // "<site key>/<name>", else wraps ErrBadKey
  func CheckPrefix(prefix string) error // "<site key>/", else wraps ErrBadKey
  func NewName(filename, ext string) string // "<16 hex>-<stem>.<ext>"
  func AltText(filename string) string

  type Object struct {
      Content io.ReadSeekCloser
      Size    int64
      ModTime time.Time
  }
  type Store interface {
      Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
      Open(ctx context.Context, key string) (*Object, error)
      List(ctx context.Context, prefix string, fn func(key string) error) error
      DeletePrefix(ctx context.Context, prefix string) error
  }
  func NewFS(root string) (*FS, error) // creates root (0755) if missing
  ```
- Test helper (in `store_test.go`, package `media`): `func testStore(t *testing.T, s Store)`.

- [ ] **Step 1: Write the failing tests**

`key_test.go`, `TestNewNameAndAlt`, as a table:
- `NewName("IMG 0042.JPG", "jpg")` matches `NameRe` and ends with `-img-0042.jpg`.
- `NewName("日本.JPG", "jpg")` ends with `-image.jpg`.
- `NewName("noext", "png")` ends with `-noext.png`.
- `NewName(strings.Repeat("a", 200)+".png", "png")` has a stem of exactly 40 `a`s.
- `NewName("--x--.gif", "gif")` ends with `-x.gif`.
- Two calls with the same arguments differ.
- `AltText("My_Cat-photo.jpg") == "My Cat photo"`.
- `AltText("a]b[c\n.png") == "abc"`.
- `AltText("noext") == "noext"`.

`key_test.go`, `TestCheckKey`:
- `a/0123456789abcdef-cat.jpg` is accepted.
- Each of these is rejected, with `errors.Is(err, ErrBadKey)`:
  - `../x/0123456789abcdef-cat.jpg`
  - `a/../b/0123456789abcdef-cat.jpg`
  - `a/cat.jpg`
  - `A/0123456789abcdef-cat.jpg`
  - `a/0123456789abcdef-cat.svg`
  - `a`
  - `a/b/0123456789abcdef-cat.jpg`
  - `a/0123456789abcdef-cat.jpg/`
- `CheckPrefix("a/")` is ok; `""`, `"a"`, `"../"` and `"a/b/"` are `ErrBadKey`.

`store_test.go`, `testStore(t, s)`, with `ctx := context.Background()` and `k := "a/0123456789abcdef-cat.jpg"`:
- `Put(ctx, k, bytes.NewReader([]byte("hello")), 5, "image/jpeg")` succeeds.
- `Open(ctx, k)`: the content reads `"hello"`, `Size == 5`, `ModTime` is non-zero, and after `Seek(1, io.SeekStart)` it reads `"ello"`. Close it.
- `Open(ctx, "a/fedcba9876543210-missing.jpg")` returns `errors.Is(err, ErrNotFound)`.
- `Put` of `"b/0123456789abcdef-dog.png"` succeeds. `List(ctx, "a/", …)` collects exactly `[k]`.
- Every bad key from `TestCheckKey` gives `ErrBadKey` from both `Put` and `Open`. `List(ctx, "../", …)` and `DeletePrefix(ctx, "")` give `ErrBadKey`.
- After `DeletePrefix(ctx, "a/")`:
  - `Open(ctx, k)` is `ErrNotFound`;
  - the `b/` object still opens;
  - `List(ctx, "a/", …)` collects nothing;
  - `DeletePrefix(ctx, "a/")` again succeeds (no error on an empty prefix).

`fs_test.go`:
- `TestFSContract`: `NewFS(filepath.Join(t.TempDir(), "m"))`, then `testStore`.
- `TestFSListSkipsStrayFiles`: a file named `.tmp-123` and a file `notes.txt` in `<root>/a/` are not listed.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/media/`
Expected: a build failure, with undefined `NewName`, `CheckKey`, `NewFS`, and so on.

- [ ] **Step 3: Implement `key.go`, `store.go` and `fs.go`**

- **`NewName`:** 8 random bytes from `crypto/rand`, hex-encoded. The stem is lowercased, runs outside `[a-z0-9]` become `-`, then it's trimmed of `-` and cut to 40 characters (trimming `-` again after the cut). An empty stem becomes `image`.
- **`AltText`:** strip the extension, map `_` and `-` to spaces, and drop `[`, `]`, `\r` and `\n`.
- **FS store:**
  - `Put` writes a temp file (`os.CreateTemp(dir, ".tmp-*")`) in `<root>/<site key>/`, creating that folder at 0755, then renames it into place at 0644.
  - `Open` maps `fs.ErrNotExist` to `ErrNotFound`.
  - `List` reads `<root>/<site key>/` (a missing folder lists nothing) and yields only names that pass `CheckKey`.
  - `DeletePrefix` uses `os.RemoveAll` on the site folder.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/media/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/media .gitignore
git commit -m "Add media keys, names and the filesystem store"
```

### Task 2: S3 store

**Files:**
- Create: `internal/media/s3.go`
- Test: `internal/media/s3_test.go`
- Modify: `go.mod`, `go.sum` (`github.com/minio/minio-go/v7`, `github.com/johannesboyne/gofakes3`)

**Interfaces:**
- Consumes: `Store`, `Object`, `ErrNotFound`, `ErrBadKey`, `CheckKey`, `CheckPrefix` (Task 1), and `testStore` (Task 1).
- Produces:
  ```go
  type S3Config struct {
      Endpoint        string // URL: scheme decides TLS
      Region          string
      Bucket          string
      Prefix          string // prepended to every key, e.g. "ntx/"
      AccessKeyID     string
      SecretAccessKey string
      PathStyle       bool
  }
  func NewS3(cfg S3Config) (*S3, error)
  func (s *S3) Check(ctx context.Context) error // bucket exists and credentials work
  ```

- [ ] **Step 1: Write the failing tests**

Use the helper `fakeS3(t) (endpoint string)`, which starts `gofakes3.New(s3mem.New())` on `httptest.NewServer` and creates the bucket `test`.
- `TestS3Contract`: `NewS3(S3Config{Endpoint: endpoint, Region: "auto", Bucket: "test", AccessKeyID: "k", SecretAccessKey: "s", PathStyle: true})`, then `testStore`.
- `TestS3Prefix`:
  - store `P` uses `Prefix: "ntx/"`, store `Q` uses the same bucket with no prefix;
  - `P.Put("a/0123456789abcdef-cat.jpg")`;
  - `Q.List("a/")` collects nothing, while `P.List("a/")` collects the key without `ntx/`;
  - `Q.Open("a/…")` is `ErrNotFound`.
- `TestS3CheckMissingBucket`: with `Bucket: "nope"`, `Check` returns an error whose text contains `nope`. With `Bucket: "test"`, `Check` returns nil.
- `TestS3RealEndpoint`:
  - Skipped unless `NTX_TEST_S3_ENDPOINT` is set.
  - Reads `NTX_TEST_S3_BUCKET`, `NTX_TEST_S3_ACCESS_KEY_ID` and `NTX_TEST_S3_SECRET_ACCESS_KEY`, with `PathStyle: true` and region `auto`.
  - Uses `Prefix: "ntxtest-<8 random hex>/"`, runs `Check` then `testStore`, and cleans up with `t.Cleanup(DeletePrefix("a/"), DeletePrefix("b/"))`.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/media/ -run S3`
Expected: a build failure, with undefined `NewS3` and `S3Config`.

- [ ] **Step 3: Implement `s3.go`**

- **Client:** `minio.New(host, &minio.Options{Creds: credentials.NewStaticV4(id, secret, ""), Secure: scheme == "https", Region: cfg.Region, BucketLookup: BucketLookupPath if PathStyle else BucketLookupAuto})`. `NewS3` refuses an endpoint whose scheme isn't `http` or `https`, or that has a path other than `/`.
- **Object keys:** `cfg.Prefix + key`. `Put` uses `PutObjectOptions{ContentType: …}` with the given size.
- **`Open`:** `GetObject` followed by `Stat()` on the object. A `NoSuchKey` code (`minio.ToErrorResponse(err).Code`) becomes `ErrNotFound`. The `*minio.Object` is the `Content`.
- **`List`:** `ListObjects` with `Recursive: true`. Strip `cfg.Prefix`, and yield only keys that pass `CheckKey`.
- **`DeletePrefix`:** list the keys, then call `RemoveObjects` and drain its error channel.
- **`Check`:** `BucketExists`. If it returns false, the error is `bucket "<name>" does not exist`.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/media/`
Expected: PASS, with `TestS3RealEndpoint` SKIP.

- [ ] **Step 5: Commit**

```bash
git add internal/media go.mod go.sum
git commit -m "Add the S3-compatible media store"
```

### Task 3: Media settings in config

**Files:**
- Modify: `internal/config/config.go`, `main.go` (`sampleConfig`), `docs/ntx.sample.toml`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Consumes: `media.S3Config` (Task 2).
- Produces:
  ```go
  type MediaConfig struct {
      Store          string // "fs" or "s3"
      Path           string // fs
      MaxUploadBytes int64  // media_max_upload_mb << 20
      S3             media.S3Config
  }
  // Config gains: Media MediaConfig
  ```
  The TOML and env keys are `media_store`, `media_path`, `media_max_upload_mb`, `media_s3_endpoint`, `media_s3_region`, `media_s3_bucket`, `media_s3_prefix`, `media_s3_access_key_id`, `media_s3_secret_access_key` and `media_s3_path_style`. The defaults are `fs`, `./media`, `20` and `auto`; every other key defaults to empty or false. Each key gets a `SetDefault`, so `AutomaticEnv` reaches it.

- [ ] **Step 1: Write the failing tests**

Build each config with `base()` plus raw TOML lines.
- `TestMediaDefaults`: `Store == "fs"`, `Path == "./media"`, `MaxUploadBytes == 20<<20`, and `S3.Region == "auto"`.
- `TestMediaStoreMustBeKnown`: with `media_store = "ftp"`, the error contains `media_store`.
- `TestMediaS3RequiresSettings`: start from `media_store = "s3"` with all four of endpoint (`http://localhost:9000`), bucket, access key ID and secret set. Dropping each one in turn gives an error containing that key's name.
- `TestMediaS3EndpointMustBeURL`: `media_s3_endpoint = "localhost:9000"` gives an error containing `media_s3_endpoint`.
- `TestMediaMaxUploadBounds`: `0` and `101` give errors containing `media_max_upload_mb`. `100` loads with `MaxUploadBytes == 100<<20`.
- `TestMediaS3FromEnv`: the file is just `base()`, and the settings come from env:
  - `NTX_MEDIA_STORE=s3`
  - `NTX_MEDIA_S3_ENDPOINT=http://localhost:9000`
  - `NTX_MEDIA_S3_BUCKET=b`
  - `NTX_MEDIA_S3_ACCESS_KEY_ID=id`
  - `NTX_MEDIA_S3_SECRET_ACCESS_KEY=sec`
  - `NTX_MEDIA_S3_PATH_STYLE=true`
  It loads with those values and `PathStyle == true`.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/config/ -run Media`
Expected: a build failure, with `cfg.Media` undefined.

- [ ] **Step 3: Implement in `config.go`**

Add the keys to `raw`, add the `SetDefault` calls, and validate. Use `url.Parse`: the endpoint needs an `http` or `https` scheme and a host. Wrap each error in a message naming its key.

Then add the commented block from the spec's Configuration section to `sampleConfig` in `main.go` and to `docs/ntx.sample.toml`. Only `media_store` and `media_path` stay uncommented.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/config/ . -count=1`
Expected: PASS, including `TestGenConfigOutputLoads`.

- [ ] **Step 5: Commit**

```bash
git add internal/config main.go docs/ntx.sample.toml
git commit -m "Add media storage settings to config"
```

### Task 4: Preparing images (sniff, cap, shrink, metadata)

**Files:**
- Create: `internal/media/image.go`, plus `internal/media/meta.go` for the JPEG segment and PNG chunk copying (the split is the builder's call)
- Test: `internal/media/image_test.go`
- Modify: `go.mod`, `go.sum` (`golang.org/x/image`)

**Interfaces:**
- Produces:
  ```go
  const MaxSide = 2048
  const MaxPixels = 50_000_000
  var ErrUnsupported   = errors.New("unsupported image type")
  var ErrTooManyPixels = errors.New("image has too many pixels")
  var ErrUnreadable    = errors.New("image could not be read")

  type Prepared struct {
      Data        []byte
      Ext         string // "jpg", "png", "gif", "webp"
      ContentType string
  }
  func Prepare(data []byte) (*Prepared, error)
  ```

- [ ] **Step 1: Write the failing tests**

The test-only fixtures are built with the standard encoders, plus small raw byte helpers. The tests use their own parsers, not the production ones.
- `jpegWith(t, w, h int, segs ...[]byte) []byte`: inserts raw `APPn` segments after `SOI`.
- `jpegSegments(data []byte) [][]byte`: returns the `APP1` and `APP2` segments in order.
- `pngWith(t, img image.Image, chunks ...pngChunk) []byte`: inserts ancillary chunks before the first `IDAT`, with correct CRCs.
- `pngChunkTypes(data []byte) []string`.
- `pngHeaderOnly(w, h uint32) []byte`: signature, `IHDR` and `IEND` only.
- A 1×1 lossless WebP literal: base64 `UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==`.

The tests:
- `TestPrepareShrinksLandscapeJPEG`: a 4000×3000 JPEG gives `ContentType "image/jpeg"`, `Ext "jpg"`, and decoded dimensions of 2048×1536.
- `TestPrepareShrinksPortraitPNG`: a 3000×4000 PNG decodes to 1536×2048, with `Ext "png"`.
- `TestPrepareBoundary`: a 2048×1000 JPEG gives `bytes.Equal(out.Data, in)`. A 2049×1000 JPEG decodes to width 2048.
- `TestPrepareKeepsJPEGMetadata`:
  - The input is 3000×2000, with three segments: an `APP1` `Exif\0\0` (a TIFF header with an IFD0 entry for Orientation = 6 and a GPSInfo pointer to a GPS IFD with `GPSLatitudeRef = "N"`), an `APP1` XMP (`http://ns.adobe.com/xap/1.0/\0<x:xmpmeta/>`) and an `APP2` `ICC_PROFILE\0\x01\x01…`.
  - `jpegSegments(out)` equals `jpegSegments(in)`, byte for byte and in order.
- `TestPrepareKeepsPNGChunks`: a 3000×100 PNG with `iCCP` and `tEXt` chunks gives output whose `iCCP` and `tEXt` chunks are byte-equal to the input's and come before `IDAT`.
- `TestPrepareKeepsTransparency`: a 3000×100 NRGBA PNG that is fully transparent except the right half, which is opaque red. After shrinking, pixel (0,0) has alpha 0 and pixel (2047,50) has alpha 0xffff.
- `TestPreparePassThrough`: each of these comes back with `bytes.Equal(out.Data, in)` and the right `Ext`:
  - an APNG (a 3000×10 PNG with an `acTL` chunk);
  - a 3000×10 GIF;
  - the 1×1 WebP.
- `TestPrepareRejectsTypes`: each of these is `ErrUnsupported`:
  - `<svg xmlns="http://www.w3.org/2000/svg"></svg>`
  - `<html><script>alert(1)</script></html>`
  - `hello`
  - empty input
- `TestPrepareRejectsTooManyPixels`: `pngHeaderOnly(10000, 10000)` is `ErrTooManyPixels`, and `pngHeaderOnly(7000, 7000)` is not.
- `TestPrepareRejectsCorrupt`: the first 2000 bytes of a 4000×3000 JPEG give `ErrUnreadable`.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/media/ -run Prepare`
Expected: a build failure, with `Prepare` undefined.

- [ ] **Step 3: Implement `Prepare`**

1. **Sniff:** sniff the type. Anything not in the allowed four is `ErrUnsupported`.
2. **Read dimensions:** `image.DecodeConfig`; an error is `ErrUnreadable`. Import `golang.org/x/image/webp` for its decoder registration.
3. **Pixel cap:** width × height over `MaxPixels` is `ErrTooManyPixels`.
4. **Pass through:** return the input unchanged if it's GIF, WebP, a PNG with `acTL`, or has a longest side of 2048 or less.
5. **Shrink:** otherwise, take the package semaphore (`chan struct{}` of capacity 1), then decode (an error is `ErrUnreadable`).
6. **Scale:** into an `image.NewNRGBA` (PNG) or `image.NewRGBA` (JPEG) of the target size with `draw.CatmullRom.Scale`. The target is 2048 on the long side, and the short side is `round(short × 2048 / long)`.
7. **Encode and copy metadata:** JPEG at quality 85, then splice the original's `APP1`/`APP2` segments in after `SOI`. For PNG, encode, then splice the listed ancillary chunks in before the first `IDAT`, copied verbatim with their CRCs.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/media/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/media go.mod go.sum
git commit -m "Shrink large JPEG and PNG uploads to 2048 px, keeping metadata"
```

### Task 5: Upload endpoint and wiring

**Files:**
- Create: `internal/handlers/media.go`
- Modify: `internal/handlers/handler.go` (`Deps.Media`, `Deps.MaxUploadBytes`), `internal/handlers/routes.go`, `main.go` (`openApp`)
- Test: `internal/handlers/media_test.go`, `internal/handlers/handler_test.go` (env), `main_test.go`

**Interfaces:**
- Consumes: `media.Store`, `media.NewFS`, `media.NewS3`, `(*media.S3).Check`, `media.Prepare` and its errors, `media.NewName`, `media.AltText`, and `config.MediaConfig`.
- Produces:
  ```go
  // Deps gains:
  Media          media.Store
  MaxUploadBytes int64
  func (h *Handler) MediaUpload(w http.ResponseWriter, r *http.Request) // POST /admin/media, in the RequireMember group
  func openMedia(ctx context.Context, c config.MediaConfig) (media.Store, error) // main.go
  ```
  These test helpers are produced in `media_test.go` for Tasks 6–8:
  - `func (e *env) upload(host, filename string, data []byte, c *http.Cookie) *httptest.ResponseRecorder`, a multipart request with the field `file`;
  - `func testJPEG(t *testing.T, w, h int) []byte`;
  - `type brokenStore struct{ media.Store; err error }`, whose `Put`, `Open`, `List` and `DeletePrefix` all return `err`;
  - `func (e *env) stored(prefix string) []string`.
  `env` gains `media media.Store` (an FS store on `t.TempDir()`), and `newEnv` passes `Media` and `MaxUploadBytes: 20 << 20`.

- [ ] **Step 1: Write the failing tests**

- **`TestMediaUploadStoresUnderSite`:**
  - A contributor without can-publish uploads `My Cat.JPG` (`testJPEG(100,100)`).
  - The response is 201 with `application/json`.
  - `url` matches `^/media/[0-9a-f]{16}-my-cat\.jpg$`, and `alt == "My Cat"`.
  - `e.media.Open("a/<name>")` reads bytes equal to the upload.
- **`TestMediaUploadAuth`:**
  - Signed out: 303 to `/admin/login`.
  - A user added with `e.member` whose membership is then removed with `Memberships.Remove`, still holding their session: anything but 201.
  - In both cases `e.stored("a/")` is empty.
- **`TestMediaUploadRejects`:** each case below gets the status and exact JSON error from Global Constraints, and `e.stored("a/")` stays empty throughout.
  - An SVG is 415.
  - An HTML body named `x.jpg` is 415.
  - With `e.h.d.MaxUploadBytes = 1 << 20`, `testJPEG`'s bytes padded to `1<<20 + 1` (trailing zeros) give 413 `That image is larger than 1 MB.`
  - A form with no `file` field is 400.
  - The first 2000 bytes of `testJPEG(4000,3000)` give 400.
  - A PNG header claiming 10000×10000 gives 413 with the megapixels message.
- **`TestMediaUploadPlatformHost`:** root on `platformHost` gets 404, and `e.stored("a/")` is empty.
- **`TestMediaUploadStorageFailure`:**
  - Set `e.h.d.Media = brokenStore{err: errors.New("bucket on fire")}`.
  - The response is 500, the body contains `The image couldn't be stored.`, and the body does not contain `bucket on fire`.

In `main_test.go`:
- Add the helper `isolate(t)`, which sets `NTX_DB_DSN`, `NTX_THEMES_PATH` and `NTX_MEDIA_PATH` to temp paths. The two existing `openApp` tests use it, so no test writes `./media` in the repo.
- `TestOpenAppCreatesMediaFolder`: `NTX_MEDIA_PATH=<tmp>/m/sub`. After `openApp`, the folder exists.
- `TestOpenAppChecksS3`:
  - Set `NTX_MEDIA_STORE=s3`, `NTX_MEDIA_S3_ENDPOINT=http://127.0.0.1:1`, `NTX_MEDIA_S3_BUCKET=b`, and both keys.
  - `openApp` returns an error containing `media`.
  - It returns in under 15 s.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/handlers/ -run MediaUpload; go test . -run OpenApp`
Expected: a build failure, with `Deps.Media` and `openMedia` undefined.

- [ ] **Step 3: Implement**

`MediaUpload`:
1. Extend the deadlines.
2. Wrap the body in `http.MaxBytesReader(w, r.Body, MaxUploadBytes + 64<<10)`.
3. Walk `r.MultipartReader()` to the part named `file`. A missing part is 400; a body over the `MaxBytesReader` limit is 413.
4. Read the part with `io.LimitReader(part, MaxUploadBytes+1)`. More than `MaxUploadBytes` bytes is 413.
5. Call `media.Prepare`. Map `ErrUnsupported` to 415, `ErrTooManyPixels` to 413 and `ErrUnreadable` to 400.
6. The name is `media.NewName(part.FileName(), p.Ext)`.
7. `Put(ctx, site.Key+"/"+name, …, p.ContentType)`. An error is logged and answered with 500.
8. Respond 201 with JSON.

The handler gets the site through `h.serve`, so the platform host is a 404.

`openMedia`:
- `fs` is `media.NewFS(c.Path)`.
- `s3` is `media.NewS3(c.S3)`, then `Check` under a 10 s timeout.
- Errors are wrapped as `media storage: %w`.
- `openApp` calls it after loading config, and closes the DB on error.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/handlers/ . -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/handlers main.go main_test.go
git commit -m "Add the image upload endpoint and wire media storage into the app"
```

### Task 6: Serving images

**Files:**
- Modify: `internal/handlers/media.go` (`Media`), `internal/handlers/routes.go` (`r.Get("/media/{name}", h.Media)` next to `/static/*`)
- Test: `internal/handlers/media_test.go`

**Interfaces:**
- Consumes: the Task 5 helpers, `media.NameRe` and `media.ErrNotFound`.
- Produces: `func (h *Handler) Media(w http.ResponseWriter, r *http.Request)`.

- [ ] **Step 1: Write the failing tests**

- **`TestMediaServes`:**
  - Upload a JPEG, then `GET` its URL on `hostA` signed out.
  - The response is 200, with `Content-Type: image/jpeg`, the exact `Cache-Control` from Global Constraints, and the uploaded bytes as the body.
  - The same request with `Range: bytes=0-9` is 206 with a 10-byte body.
- **`TestMediaNotFound`:** each of these is 404:
  - a valid but missing name;
  - `/media/..%2F..%2Fetc%2Fpasswd`;
  - `/media/x.jpg`;
  - `/media/0123456789abcdef-cat.svg`;
  - an object put directly at `b/0123456789abcdef-cat.jpg`, requested on `hostA` as `/media/0123456789abcdef-cat.jpg`;
  - an uploaded image's URL requested on `platformHost`.
- **`TestMediaStorageErrorIs502`:** with `brokenStore`, `GET` of a valid name is 502.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/handlers/ -run 'MediaServes|MediaNotFound|MediaStorageError'`
Expected: FAIL, with 404 or 405 where 200 is expected.

- [ ] **Step 3: Implement `Media`**

1. Go through `h.serve`.
2. Check the name against `NameRe`; no match is a 404.
3. Extend the write deadline.
4. `Open(r.Context(), site.Key+"/"+name)`. `ErrNotFound` is 404; any other error is logged and answered with 502.
5. Set `Content-Type` from the extension and `Cache-Control`, then `http.ServeContent(w, r, name, obj.ModTime, obj.Content)`, and close the content.

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/handlers/ -run Media -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/handlers
git commit -m "Serve uploaded images from /media on the site host"
```

### Task 7: Deleting a site deletes its images

**Files:**
- Modify: `internal/handlers/platform.go` (`PlatformDeleteSite`), `internal/adminui/templates/platform_site_delete.html`
- Test: `internal/handlers/media_test.go`

**Interfaces:**
- Consumes: `Deps.Media.DeletePrefix`, `brokenStore`.

- [ ] **Step 1: Write the failing tests**

- **`TestDeleteSiteDeletesImages`:**
  - Put `a/0123456789abcdef-x.jpg` and `b/0123456789abcdef-y.jpg`.
  - Root deletes site `a` on `platformHost` (form `confirm=a`).
  - The response is 303, `a/…` is `ErrNotFound`, and `b/…` still opens.
  - The delete form page (`GET …/sites/a/delete`, made before the delete) contains `sessions and images`.
- **`TestDeleteSiteSurvivesImageDeleteFailure`:** with `brokenStore`, the delete is still 303, and `e.storedSite("a")` is nil.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/handlers/ -run DeleteSite`
Expected: FAIL, with the `a/…` image still present and the copy missing.

- [ ] **Step 3: Implement**

After `Sites.Delete` succeeds, call `h.d.Media.DeletePrefix(r.Context(), site.Key+"/")`. On error, log it and carry on. In the template, change the list to "…, members, invites, sessions and images."

- [ ] **Step 4: Run them to see them pass**

Run: `go test -race ./internal/handlers/ -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/handlers internal/adminui/templates/platform_site_delete.html
git commit -m "Delete a site's images when the site is deleted"
```

### Task 8: Static export copies images

**Files:**
- Modify: `internal/handlers/generate.go` (`generateSite`)
- Test: `internal/handlers/media_test.go`

**Interfaces:**
- Consumes: `Deps.Media.List` and `Open`.

- [ ] **Step 1: Write the failing test**

- **`TestGenerateCopiesImages`:**
  - Put `a/0123456789abcdef-x.jpg` (bytes `"img-a"`) and `b/0123456789abcdef-y.jpg`.
  - After `e.h.Generate(out)`, `out/a/media/0123456789abcdef-x.jpg` reads `"img-a"`, and `out/a/media/0123456789abcdef-y.jpg` does not exist.
- **`TestGenerateFailsOnImageError`:** with `brokenStore`, `Generate` returns an error.

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/handlers/ -run Generate`
Expected: FAIL, with the image file missing.

- [ ] **Step 3: Implement**

After the static copy, `List(ctx, site.Key+"/")`. For each key, `Open` it and copy it to `<out>/media/<name>` (folder 0755, file 0644). Return the first error, wrapped as `copying images: %w`. Use `context.Background()`.

- [ ] **Step 4: Run it to see it pass**

Run: `go test -race ./internal/handlers/ -count=1`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/handlers/generate.go internal/handlers/media_test.go
git commit -m "Copy each site's images into the static export"
```

### Task 9: Editor drop, paste and pick; docs

**Files:**
- Modify: `internal/adminui/templates/editor.html`, `internal/adminui/assets/admin.js`, `internal/adminui/assets/admin.css` (only if the existing `.error` and `.hint` don't suffice), `docs/usage.md`, `docs/ai-context.md`
- Test: `internal/handlers/media_test.go`

**Interfaces:**
- Consumes: `POST /admin/media` and its JSON (Task 5).

- [ ] **Step 1: Write the failing test**

- **`TestEditorOffersImageUpload`:** `GET /admin/posts/new` as a member contains all of these:
  - `data-upload="/admin/media"`;
  - `type="file"`;
  - `accept="image/jpeg,image/png,image/gif,image/webp"`;
  - `id="upload-error"`.

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/handlers/ -run EditorOffersImageUpload`
Expected: FAIL.

- [ ] **Step 3: Implement the template and JS**

The template:
- the body textarea gains `data-upload="/admin/media"`;
- under the body label, add `<p class="error" id="upload-error" hidden></p>`;
- add an "add image" `<button type="button" data-upload-pick>`;
- add a hidden `<input type="file" accept="…" multiple>`.

`admin.js` implements the spec's Editor section:
- **Ways in:** drop anywhere on the page with a `[data-upload]` field (cancel `dragover`/`drop` for files everywhere on that page); paste of image files into the textarea; the pick button.
- **Placeholders:** `![Uploading <name>… #<n>]()` at the cursor, inserted with `setRangeText` and followed by an `input` event. Files upload one at a time in order, via `fetch(url, {method: 'POST', body: FormData, credentials: 'same-origin'})`.
- **On success:** replace the exact placeholder with `![alt](url)`; if the placeholder is gone, insert nothing.
- **On failure:** remove the placeholder and show `error` or `Upload failed.` in `#upload-error`.
- **Saving:** block form submit while uploads are pending, showing `Wait for images to finish uploading.` there.

- [ ] **Step 4: Run it to see it pass, then check in a browser**

Run: `go test -race ./internal/handlers/ ./internal/adminui/ -count=1`
Expected: PASS, including the adminui inline-script check.

Then run `ntx serve` with `dev = true` and a local `media_path`, and check by hand, recording the results for the PR:
- dropping one file, and three at once;
- pasting a screenshot;
- the pick button;
- a `.svg` showing the 415 message;
- typing during an upload keeping the text intact;
- save blocked mid-upload;
- the image showing on the published post;
- a 4000 px photo coming back 2048 px.

- [ ] **Step 5: Write the docs**

- **`docs/usage.md`:** a new "Images" section after "Themes", covering:
  - dropping, pasting and the button;
  - shrinking to 2048 px for JPEG and PNG, and what's left as is;
  - metadata, including location, being kept;
  - uploads being public immediately, with no media library;
  - images deleted with their site;
  - the settings table;
  - an R2 example (`media_s3_endpoint = "https://<account>.r2.cloudflarestorage.com"`, region `auto`);
  - a MinIO example (`http://localhost:9000`, `media_s3_path_style = true`);
  - `generate` writing `media/`.
  Also add the `media_*` rows to the config table.
- **`docs/ai-context.md`:** the `internal/media` package (`Store`, `FS`, `S3`, `Prepare`, key rules), the two routes, `Deps.Media`, and the deadline rule.

- [ ] **Step 6: Full suite on both databases**

Run: `go vet ./... && go test -race -count=1 ./... && NTX_TEST_POSTGRES_DSN='postgres://postgres:pw@localhost:55432/postgres?sslmode=disable' go test -count=1 ./...`
Expected: every package `ok`.

- [ ] **Step 7: Commit**

```bash
git add internal/adminui internal/handlers/media_test.go docs/usage.md docs/ai-context.md
git commit -m "Drop, paste or pick images in the post editor; document image uploads"
```
