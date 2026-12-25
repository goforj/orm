-- orm:queries

-- name: Find :one
SELECT id, name, parent_id, status FROM nodes WHERE id = ?;
-- name: Children :many
SELECT id, name, parent_id, status FROM nodes WHERE parent_id IN (SELECT CAST(value AS INTEGER) FROM json_each(CAST(sqlc.arg(payload) AS TEXT))) ORDER BY id;
-- name: Projection :many
SELECT id, name FROM nodes WHERE parent_id = ? ORDER BY id;
-- name: InsertKeys :many
INSERT INTO nodes (name, parent_id, status)
SELECT CAST(json_extract(value, '$.name') AS TEXT), CAST(json_extract(value, '$.parent_id') AS INTEGER), CAST(json_extract(value, '$.status') AS TEXT) FROM json_each(CAST(sqlc.arg(payload) AS TEXT)) RETURNING id, name;
-- name: InsertNoKeys :exec
INSERT INTO nodes (name, parent_id, status)
SELECT CAST(json_extract(value, '$.name') AS TEXT), CAST(json_extract(value, '$.parent_id') AS INTEGER), CAST(json_extract(value, '$.status') AS TEXT) FROM json_each(CAST(sqlc.arg(payload) AS TEXT));
-- name: Upsert :exec
INSERT INTO nodes (name, parent_id, status)
SELECT CAST(json_extract(value, '$.name') AS TEXT), CAST(json_extract(value, '$.parent_id') AS INTEGER), CAST(json_extract(value, '$.status') AS TEXT) FROM json_each(CAST(sqlc.arg(payload) AS TEXT)) WHERE true
ON CONFLICT(name) DO UPDATE SET status = excluded.status;
-- name: UpdateBatch :execrows
UPDATE nodes SET status = ? WHERE id BETWEEN ? AND ?;
-- name: Roots :many
SELECT id,name,parent_id,status FROM nodes WHERE id BETWEEN ? AND ? ORDER BY id;
-- name: ManyTargets :many
SELECT links.source_id,nodes.id,nodes.name,nodes.parent_id,nodes.status FROM links JOIN nodes ON nodes.id=links.target_id WHERE links.source_id BETWEEN ? AND ? ORDER BY links.source_id,nodes.id;
