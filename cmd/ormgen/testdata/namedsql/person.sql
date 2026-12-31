-- name: Details :many
SELECT sqlc.embed(p), sqlc.embed(t)
FROM fixture_people p
LEFT JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;

-- name: TeamSecrets :many
SELECT p.id, t.secret, t.labels, t.profile, t.badges, t.address, t.metadata, t.office
FROM fixture_people p
LEFT JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;

-- name: Assigned :many
SELECT sqlc.embed(t), p.name
FROM fixture_people p
JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;

-- name: Peers :many
SELECT p.* FROM fixture_people p JOIN fixture_people other ON p.id <> other.id ORDER BY p.id;

-- name: PeerNames :one
SELECT p.id, other.name AS peer_name
FROM fixture_people p LEFT JOIN fixture_people other ON other.id=3
WHERE p.id=1;

-- name: Everyone :many
SELECT * FROM fixture_people ORDER BY id;

-- name: Directory :many
SELECT p.id, p.name AS display_name FROM fixture_people p WHERE p.id=sqlc.arg(person_id)
UNION ALL
SELECT q.id, t.title FROM fixture_people q LEFT JOIN fixture_teams t ON t.id=q.team_id WHERE q.id=sqlc.arg(other_id)
ORDER BY id;

-- name: MissingName :many
SELECT id, name AS display_name FROM fixture_people WHERE id=1
UNION ALL SELECT id, NULL FROM fixture_people WHERE id=2
ORDER BY id;

-- name: RequiredNames :many
SELECT id, name AS display_name FROM fixture_people WHERE id=1
UNION ALL SELECT id, name FROM fixture_people WHERE id=2
ORDER BY id;

-- name: OptionalCodes :many
SELECT id, id AS code FROM fixture_people WHERE id=1
UNION ALL SELECT id, 1 + NULL FROM fixture_people WHERE id=2
ORDER BY id;

-- name: MaskedNames :many
SELECT id, (CAST(NULLIF(name, 'Bob') AS TEXT_TYPE)) AS display_name
FROM fixture_people ORDER BY id;

-- name: WithUnassigned :many
SELECT p.* FROM fixture_people p WHERE p.id=1
UNION ALL
SELECT q.* FROM fixture_people q LEFT JOIN fixture_teams t ON t.id=q.team_id WHERE t.id IS NULL
ORDER BY id;

-- name: Named :one
SELECT * FROM fixture_people WHERE name=sqlc.arg(name);

-- name: ByToken :many
SELECT p.* FROM fixture_people p JOIN fixture_tokens t ON t.person_id = p.id
WHERE t.token = sqlc.arg(token) AND p.id = sqlc.narg(person_id);

-- name: Verified :one
SELECT p.* FROM fixture_people p JOIN fixture_tokens t ON t.person_id = p.id
WHERE t.extra = sqlc.narg(extra) AND t.token = sqlc.arg(token) AND p.id = sqlc.narg(person_id);

-- name: ReadPayload :one
SELECT payload FROM fixture_people WHERE id=sqlc.arg(id);

-- name: ChangePayload :execrows
UPDATE fixture_people SET payload=sqlc.arg(payload) WHERE id=sqlc.arg(id);

-- name: Rename :exec
UPDATE fixture_people SET name=sqlc.arg(err) WHERE id=sqlc.arg(id);
