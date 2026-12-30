-- name: Summary :one
SELECT a.id, a.name, COUNT(t.id) AS tag_count
FROM accounts AS a
LEFT JOIN memberships AS m ON m.account_id = a.id
LEFT JOIN tags AS t ON t.id = m.tag_id AND t.tenant_id = a.tenant_id
WHERE a.id = ? AND a.tenant_id = ? AND a.deleted_at IS NULL
GROUP BY a.id, a.name;

-- name: Tagged :many
SELECT a.*
FROM accounts AS a
JOIN memberships AS m ON m.account_id = a.id
JOIN tags AS t ON t.id = m.tag_id
              AND t.tenant_id = a.tenant_id
WHERE a.tenant_id = ?
  AND t.label = ?
  AND a.deleted_at IS NULL
ORDER BY a.id;

-- name: Rename :execrows
UPDATE accounts SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
    AND deleted_at IS NULL;

-- name: BumpVersion :one
UPDATE accounts SET version = version + 1
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
    AND deleted_at IS NULL
RETURNING id, version;
