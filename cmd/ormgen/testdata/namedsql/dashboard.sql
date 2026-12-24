-- orm:queries
-- name: Ranked :many
WITH ranked AS (
    SELECT id, CAST(ROW_NUMBER() OVER (ORDER BY id DESC) AS RANK_TYPE) AS pos
    FROM fixture_people
)
SELECT id, pos FROM ranked ORDER BY pos;

-- name: Directory :many
SELECT p.name,t.title
FROM fixture_people p LEFT JOIN fixture_teams t ON p.team_id=t.id
ORDER BY p.id;
