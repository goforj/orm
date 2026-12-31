-- name: OnDay :many
SELECT * FROM fixture_reviews WHERE day=sqlc.arg(day) ORDER BY id;

-- name: OnAlternate :many
SELECT * FROM fixture_reviews WHERE alternate=sqlc.narg(alternate) ORDER BY id;

-- name: ChangeDate :execrows
UPDATE fixture_reviews SET alternate=sqlc.narg(alternate) WHERE id=sqlc.arg(id);

-- name: During :many
SELECT * FROM fixture_reviews
WHERE day >= sqlc.arg(start_day) AND day < sqlc.arg(end_day) ORDER BY id;

-- name: Visible :many
SELECT * FROM fixture_reviews WHERE published=sqlc.arg(visible) ORDER BY id;

-- name: ApprovedBy :many
SELECT * FROM fixture_reviews WHERE approved=sqlc.narg(approved) ORDER BY id;

-- name: DayLabel :one
SELECT CAST(day AS TEXT_TYPE) AS day_label FROM fixture_reviews WHERE id=sqlc.arg(id);
