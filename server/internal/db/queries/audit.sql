-- name: InsertAuditEvent :exec
INSERT INTO audit_log (user_id, event, ip, user_agent, detail, created_at)
VALUES (?, ?, ?, ?, ?, ?);
