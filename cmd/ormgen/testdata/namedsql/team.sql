-- name: ReadLabels :one
SELECT labels FROM fixture_teams WHERE id = sqlc.arg(id);

-- name: ChangeLabels :execrows
UPDATE fixture_teams SET labels = sqlc.arg(labels) WHERE id = sqlc.arg(id);
