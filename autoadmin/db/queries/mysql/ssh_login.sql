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
SELECT * FROM ssh_login_settings WHERE host_id = ?;

-- name: LockSSHLoginHost :one
SELECT id FROM assets_host WHERE id = ? FOR UPDATE;

-- name: CreateSSHLoginSetting :exec
INSERT INTO ssh_login_settings (host_id, protected_host_id, cluster_id, index_prefix, source, tier_id, enabled, applied, pending_until)
VALUES (?, ?, ?, ?, ?, ?, ?, FALSE, ?);

-- name: UpdateSSHLoginSetting :exec
UPDATE ssh_login_settings SET source = ?, tier_id = ?, enabled = ?, applied = FALSE, pending_until = ?, protected_host_id = host_id
WHERE host_id = ?;

-- name: ConfirmSSHLoginSetting :execrows
UPDATE ssh_login_settings SET applied = TRUE, pending_until = 0, protected_host_id = CASE WHEN enabled THEN host_id ELSE NULL END
WHERE host_id = ? AND pending_until = ?;

-- name: ListSSHLoginTiers :many
SELECT id, code, retention_value, retention_unit, daily_size_gb, rollover_min_index_age
FROM monitor_log_retention_tier WHERE enabled = TRUE ORDER BY retention_value, id;
