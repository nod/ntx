-- +goose Up
-- Places a site's posts can be in besides its first namespace, which has no
-- row: a post whose namespace_id is NULL is in it. It is at the site's path,
-- or /blog, and posts_name is its name ('' until someone gives it one).
CREATE TABLE namespaces (
    id         BIGSERIAL   PRIMARY KEY,
    site_id    BIGINT      NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    name       TEXT        NOT NULL,
    route      TEXT        NOT NULL,       -- '/projects', from the top of the domain
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (site_id, route)
);

ALTER TABLE sites ADD COLUMN posts_name TEXT NOT NULL DEFAULT '';

-- No ON DELETE: ntx moves the posts before it deletes a namespace, and a
-- namespace that still has some must not be deletable.
ALTER TABLE posts ADD COLUMN namespace_id BIGINT REFERENCES namespaces(id);
-- The post its namespace's route shows instead of the list.
ALTER TABLE posts ADD COLUMN is_landing BOOLEAN NOT NULL DEFAULT FALSE;
CREATE UNIQUE INDEX posts_one_landing ON posts(site_id, COALESCE(namespace_id, 0)) WHERE is_landing;

-- SET NULL here, so that deleting a site works in whatever order it reaches
-- its tables: Postgres gets to these rows last, through the posts.
ALTER TABLE post_revisions ADD COLUMN namespace_id BIGINT REFERENCES namespaces(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE post_revisions DROP COLUMN namespace_id;
DROP INDEX posts_one_landing;
ALTER TABLE posts DROP COLUMN is_landing;
ALTER TABLE posts DROP COLUMN namespace_id;
ALTER TABLE sites DROP COLUMN posts_name;
DROP TABLE namespaces;
