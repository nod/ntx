-- +goose Up
-- What a post is: 'article', or 'mosaic', a post of photos. Set when the
-- post is created, never changed.
ALTER TABLE posts ADD COLUMN kind TEXT NOT NULL DEFAULT 'article';
-- A mosaic's photos in order, as a JSON array ('[]' if it has none); '' for
-- an article. Its body is the text above them.
ALTER TABLE posts ADD COLUMN photos TEXT NOT NULL DEFAULT '';
-- '' if the changes say nothing about photos: publishing them then leaves
-- the post's as they are.
ALTER TABLE post_revisions ADD COLUMN photos TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE post_revisions DROP COLUMN photos;
ALTER TABLE posts DROP COLUMN photos;
ALTER TABLE posts DROP COLUMN kind;
