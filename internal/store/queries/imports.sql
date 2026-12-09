-- name: ReadNamingConfig :one
SELECT id, revision, movie_rename, movie_file, movie_folder
FROM file_naming_config
WHERE id = 1;
