# Post date and summary: plan

**Spec:** `docs/superpowers/specs/2026-12-16-post-date-summary-design.md`

Each step starts with its tests, seen failing. The handler tests are the slowest in CI, so most of what can
be tested in `models` is tested there.

1. **Schema.** `104_post_date_summary.sql` for both databases. Tests: an upgrade from 103 leaves both empty,
   and every migration goes down again.
2. **Posts** (`internal/models/label.go`, `post.go`). `Post.PostDate`, `Post.Summary`, `Post.Date()`,
   `checkDate`, `cleanSummary`, `newestFirst`. Tests: what's accepted, refused and tidied; the same day in
   every time zone; the order of `List`, `ListByAuthor` and `Listed`; a change to either is a conflict for
   an older edit, and saving the same values isn't.
3. **Pending changes** (`revision.go`). Tests: both wait on the revision, publishing copies them or clears
   them, and a change to the post makes the revision stale.
4. **Admin.** The editor's boxes, a form without them, the refusal messages, the review page, the list.
   A refused save keeps the version the editor opened, so that the next save still notices someone else's
   change.
5. **Themes.** `.Date`, `.Summary` and `.PageDescription` in the three shipped themes, with `ntx generate`.
6. **Docs**, then a comparison with `main` for posts that have neither, a look in a browser on both screen
   sizes, and a review of the branch.
