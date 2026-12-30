-- name: Details :many
SELECT sqlc.embed(p), sqlc.embed(t)
FROM fixture_people p
LEFT JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;

-- name: Everyone :many
SELECT * FROM fixture_people ORDER BY id;

-- name: Named :one
SELECT * FROM fixture_people WHERE name=sqlc.arg(name);

-- name: ReadPayload :one
SELECT payload FROM fixture_people WHERE id=sqlc.arg(id);

-- name: ChangePayload :execrows
UPDATE fixture_people SET payload=sqlc.arg(payload) WHERE id=sqlc.arg(id);

-- name: Rename :exec
UPDATE fixture_people SET name=sqlc.arg(name) WHERE id=sqlc.arg(id);
