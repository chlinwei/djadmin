-- 本文件由 make derive 从 db/queries/mysql/ssh_login.sql 派生，禁止手改。
-- 修改请改 MySQL 源后重新派生；规则见 internal/platform/database/derive 与
-- docs/architecture/SQL_DESIGN.md §4.6。

-- name: ListSSHLoginSettings :many
SELECT s.host_id, s.cluster_id, s.index_prefix, s.source, s.tier_id, s.enabled, s.applied,
       COALESCE(NULLIF(h.instance_name, ''), h.ip, '') AS host_name
FROM ssh_login_settings s JOIN assets_host h ON h.id = s.host_id
ORDER BY s.host_id;

-- name: ListEnabledSSHLoginHosts :many
SELECT s.host_id, COALESCE(NULLIF(h.instance_name, ''), h.ip, '') AS host_name,
       COALESCE(h.ip, '') AS host_ip
FROM ssh_login_settings s JOIN assets_host h ON h.id = s.host_id
WHERE s.enabled = TRUE AND s.applied = TRUE
ORDER BY host_name, s.host_id;

-- name: GetSSHLoginSetting :one
SELECT * FROM ssh_login_settings WHERE host_id = $1;

-- name: LockSSHLoginHost :one
SELECT id FROM assets_host WHERE id = $1 FOR UPDATE;

-- name: CreateSSHLoginSetting :exec
INSERT INTO ssh_login_settings (host_id, protected_host_id, cluster_id, index_prefix, source, tier_id, enabled, applied, pending_until)
VALUES ($1, $2, $3, $4, $5, $6, $7, FALSE, $8);

-- name: UpdateSSHLoginSetting :exec
UPDATE ssh_login_settings SET source = $1, tier_id = $2, enabled = $3, applied = FALSE, pending_until = $4, protected_host_id = host_id
WHERE host_id = $5;

-- name: ConfirmSSHLoginSetting :execrows
UPDATE ssh_login_settings SET applied = TRUE, pending_until = 0, protected_host_id = CASE WHEN enabled THEN host_id ELSE NULL END
WHERE host_id = $1 AND pending_until = $2;

-- name: ListSSHLoginTiers :many
SELECT id, code, retention_value, retention_unit, daily_size_gb, rollover_min_index_age
FROM monitor_log_retention_tier WHERE enabled = TRUE ORDER BY retention_value, id;
