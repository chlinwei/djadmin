-- name: GetManagedAlertDraft :one
SELECT rules FROM monitor_managed_alert_draft WHERE id = 1;

-- name: LockManagedAlertDraft :one
SELECT rules FROM monitor_managed_alert_draft WHERE id = 1 FOR UPDATE;

-- name: UpdateManagedAlertDraft :exec
UPDATE monitor_managed_alert_draft SET rules = sqlc.arg(rules) WHERE id = 1;

-- name: CreateManagedAlertRelease :exec
INSERT INTO monitor_managed_alert_release (version, rules, rules_yaml)
VALUES (sqlc.arg(version), sqlc.arg(rules), sqlc.arg(rules_yaml));

-- name: GetActiveManagedAlertRelease :one
SELECT version, rules, rules_yaml FROM monitor_managed_alert_release ORDER BY id DESC LIMIT 1;

-- name: GetManagedAlertReleaseRules :one
SELECT rules FROM monitor_managed_alert_release WHERE version = sqlc.arg(version);
