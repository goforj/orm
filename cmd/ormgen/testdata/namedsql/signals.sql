-- orm:queries
-- name: Matching :many
SELECT id FROM fixture_signals WHERE active=sqlc.arg('false') ORDER BY id;

-- name: Earliest :one
SELECT id FROM fixture_signals WHERE active=sqlc.arg('true') ORDER BY id LIMIT 1;
