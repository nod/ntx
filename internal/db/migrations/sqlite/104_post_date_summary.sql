-- +goose Up
-- The day a post is dated, '2019-05-02'; '' is the day it was made. It's
-- text so that no time zone can turn it into another day.
ALTER TABLE posts ADD COLUMN post_date TEXT NOT NULL DEFAULT '';
-- One line of plain text saying what the post is about; '' if it has none.
ALTER TABLE posts ADD COLUMN summary TEXT NOT NULL DEFAULT '';
ALTER TABLE post_revisions ADD COLUMN post_date TEXT NOT NULL DEFAULT '';
ALTER TABLE post_revisions ADD COLUMN summary TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE post_revisions DROP COLUMN summary;
ALTER TABLE post_revisions DROP COLUMN post_date;
ALTER TABLE posts DROP COLUMN summary;
ALTER TABLE posts DROP COLUMN post_date;
