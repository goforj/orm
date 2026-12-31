-- name: ByCheckStatus :many
SELECT DISTINCT m.*
FROM monitors AS m
JOIN checks AS c ON c.monitor_id = m.id
WHERE m.enabled = TRUE AND c.status = ?
ORDER BY m.name;
