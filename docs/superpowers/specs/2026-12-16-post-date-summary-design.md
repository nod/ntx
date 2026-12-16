# A date and a summary for posts

Two optional fields, for articles and mosaics.

- **Date.** ntx dates a post by the day it's made. A site that moves to ntx with years of
  older posts would show them all with the day of the import.
- **Summary.** Lists show a title and tags, with no line saying what a post is about.

## What they do

| | Date | Summary |
|---|---|---|
| Editor | a date box | a one-line box |
| Empty | the day the post was made, as before | nothing shows, and no space is left |
| Accepts | a day from year 1000 to 9999, no time | plain text, 200 characters; line breaks become spaces |
| Shown | where the post's day was shown before | under the title, in lists and on the post |
| Also | lists go by it, newest first | the `description` meta tag of the post's own page |

The date is only a label. A day in the future schedules nothing: a published post is public.

Both are content. They move `content_updated_at`, so a save over someone else's change to them is
refused, contributors' changes to them wait for review, and the review page shows them.

Not included: scheduling, times of day, filling in a summary from the text, RSS, archives by year,
showing when a post was last changed.

## Decisions

**Text columns.** `post_date` and `summary`, on `posts` and `post_revisions`, `TEXT NOT NULL DEFAULT ''`.
The date is stored as it was typed, `2019-05-02`. A date or time column would come back as a moment in
some time zone, and a moment can land on another day when the server's zone changes. Existing rows need
no data.

**`Post.Date()` is a day.** It's midnight UTC of the day in `PostDate`, or of the day `CreatedAt` was
shown as before. Themes format it like any time. `CreatedAt` still says when the post was made.

**Sorted in Go.** The day of a post without a date depends on the time zone its `created_at` is read in,
and the two databases treat that differently. The list queries read every post anyway, so they still sort
by `created_at`, and `newestFirst` then puts the days in order without disturbing posts of the same day.
Without dates, that changes nothing. The admin's list of posts goes by the same order, and shows the date
of a post that has one.

**A form without the fields changes nothing.** An editor opened before the upgrade doesn't send them, so
the post (or the contributor's earlier changes) keeps what it has, as with namespaces.

**`PageDescription` for themes.** It's the post's summary on the post's own page, landing pages included,
and `SiteDescription` everywhere else, also when a section page sets that itself. `base.html` needs one line then, and templates for mosaics
and single namespaces need none. Section pages can set variables of their own, so the name has to be one
that nobody is likely to have used: `.Description` or a check on `.Post` could change or break such a page.

**The summary's limit counts characters.** A browser's `maxlength` counts an emoji as two and silently cuts
off the rest of a paste. A `pattern` counts like the server, and says so instead.

**Years start at 1000.** Someone who types `19` for the year gets `0019`, which is a valid date and never
what they meant.

## For themes

`.Date` and `.Summary` are on every post a template gets. The shipped themes use both. A theme of one's own
keeps working without changes, but it shows the day a post was made while the list is in order of `.Date`,
so it should move from `.CreatedAt` to `.Date`.
