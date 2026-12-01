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

-- name: ListAlertServiceGroupBindings :many
SELECT b.service_id, b.group_id, s.application_id
FROM monitor_alert_service_group b JOIN assets_application_service s ON s.id = b.service_id
ORDER BY b.service_id, b.group_id;

-- name: ListServiceAlertGroupIDs :many
SELECT group_id FROM monitor_alert_service_group WHERE service_id = sqlc.arg(service_id) ORDER BY group_id;

-- name: CountAlertGroupBindings :one
SELECT COUNT(*) FROM monitor_alert_service_group WHERE group_id = sqlc.arg(group_id);

-- name: DeleteServiceAlertGroups :exec
DELETE FROM monitor_alert_service_group WHERE service_id = sqlc.arg(service_id);

-- name: AddServiceAlertGroup :exec
INSERT INTO monitor_alert_service_group (service_id, group_id) VALUES (sqlc.arg(service_id), sqlc.arg(group_id));
