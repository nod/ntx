-- +goose Up
-- The path a site is served under, e.g. '/posts'; '' is the root.
ALTER TABLE sites ADD COLUMN path TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE sites DROP COLUMN path;
