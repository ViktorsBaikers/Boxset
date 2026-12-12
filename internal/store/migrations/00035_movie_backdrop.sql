-- +goose Up
-- The movie backdrop representation beside poster_path (00013 added the
-- poster projection to the canonical title table). Empty means the provider
-- stated no backdrop; backdrop publication is never derived from poster_path.

ALTER TABLE title ADD COLUMN backdrop_path TEXT NOT NULL DEFAULT '';

-- +goose Down
-- Forward-only: the backdrop projection stays admitted.
