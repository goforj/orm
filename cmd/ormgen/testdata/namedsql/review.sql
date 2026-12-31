-- name: OnDay :many
SELECT * FROM fixture_reviews WHERE day=sqlc.arg(day) ORDER BY id;

-- name: OnAlternate :many
SELECT * FROM fixture_reviews WHERE alternate=sqlc.narg(alternate) ORDER BY id;

-- name: ChangeDate :execrows
UPDATE fixture_reviews SET alternate=sqlc.narg(alternate) WHERE id=sqlc.arg(id);

-- name: During :many
SELECT * FROM fixture_reviews
WHERE day >= sqlc.arg(start_day) AND day < sqlc.arg(end_day) ORDER BY id;
