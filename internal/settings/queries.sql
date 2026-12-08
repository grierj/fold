-- name: ListExcept :many
SELECT key, value
FROM settings
WHERE key <> ?;

-- name: Upsert :exec
INSERT INTO settings (key, value, updated_at)
VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE
SET value = excluded.value,
    updated_at = excluded.updated_at;

-- name: GetLogo :one
SELECT
    CAST(coalesce((SELECT s1.value FROM settings s1 WHERE s1.key = sqlc.arg(logo_key)), '') AS TEXT) AS encoded,
    CAST(coalesce((SELECT s2.value FROM settings s2 WHERE s2.key = sqlc.arg(hash_key)), '') AS TEXT) AS hash;
