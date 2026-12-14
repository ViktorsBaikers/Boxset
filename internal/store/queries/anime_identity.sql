-- name: GetAnimeLibraryDefault :one
SELECT * FROM anime_library_default WHERE library_id = ?;

-- name: GetAnimeTitleProperty :one
SELECT * FROM anime_title_property WHERE title_id = ?;

-- name: ListAnimeCrossIDsByTitle :many
SELECT * FROM anime_cross_id WHERE title_id = ? ORDER BY id;

-- name: ListAnimeAliasProvenanceByTitle :many
SELECT * FROM anime_alias_provenance WHERE title_id = ? ORDER BY id;

-- name: CountAnimeSourceRows :one
SELECT (SELECT COUNT(*) FROM anime_cross_id) + (SELECT COUNT(*) FROM anime_alias_provenance) AS n;
