-- 本文件由 make derive 从 db/queries/mysql/managed_alert_rules.sql 派生，禁止手改。
-- 修改请改 MySQL 源后重新派生；规则见 internal/platform/database/derive 与
-- docs/architecture/SQL_DESIGN.md §4.6。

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
