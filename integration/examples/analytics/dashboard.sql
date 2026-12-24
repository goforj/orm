-- orm:queries

-- name: ByTag :many
SELECT t.label, COUNT(a.id) AS accounts
FROM tags AS t
LEFT JOIN memberships AS m ON m.tag_id = t.id
LEFT JOIN accounts AS a ON a.id = m.account_id
    AND a.tenant_id = t.tenant_id
    AND a.deleted_at IS NULL
WHERE t.tenant_id = ?
GROUP BY t.label
ORDER BY accounts DESC, t.label;
