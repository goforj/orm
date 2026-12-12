-- name: AccountSummary :one
SELECT a.id, a.name, COUNT(t.id) AS tag_count
FROM accounts AS a
LEFT JOIN memberships AS m ON m.account_id = a.id
LEFT JOIN tags AS t ON t.id = m.tag_id AND t.tenant_id = a.tenant_id
WHERE a.id = ? AND a.tenant_id = ? AND a.deleted_at IS NULL
GROUP BY a.id, a.name;

-- name: RenameAccount :execrows
UPDATE accounts SET name = ?
WHERE id = ? AND tenant_id = ? AND deleted_at IS NULL;
