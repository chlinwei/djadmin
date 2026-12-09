-- 本文件由 make derive 从 db/queries/mysql/linux_audit.sql 派生，禁止手改。
-- 修改请改 MySQL 源后重新派生；规则见 internal/platform/database/derive 与
-- docs/architecture/SQL_DESIGN.md §4.6。

-- name: CountLinuxAuditRules :one
SELECT COUNT(*) FROM linux_audit_rule;

-- name: ListLinuxAuditRules :many
SELECT r.id, r.archived, v.version, v.audit_key, v.name, v.path, v.permissions, r.archive_tier, v.rule_type, v.rule_config
FROM linux_audit_rule r JOIN linux_audit_version v ON v.rule_id = r.id
WHERE v.version = (SELECT MAX(prior.version) FROM linux_audit_version prior WHERE prior.rule_id = r.id)
ORDER BY r.archived, r.id DESC
LIMIT $1 OFFSET $2;

-- name: GetLinuxAuditRule :one
SELECT r.id, r.archived, v.version, v.audit_key, v.name, v.path, v.permissions, r.archive_tier, v.rule_type, v.rule_config
FROM linux_audit_rule r JOIN linux_audit_version v ON v.rule_id = r.id
WHERE r.id = sqlc.arg(id)
ORDER BY v.version DESC LIMIT 1;

-- name: LockLinuxAuditRule :one
SELECT id FROM linux_audit_rule WHERE id = sqlc.arg(id) FOR UPDATE;

-- name: CreateLinuxAuditRule :one
INSERT INTO linux_audit_rule (archived) VALUES (FALSE)
RETURNING id;

-- name: SetLinuxAuditRuleArchiveTier :exec
UPDATE linux_audit_rule SET archive_tier = sqlc.arg(archive_tier) WHERE id = sqlc.arg(id);

-- name: GetEnabledLinuxAuditArchiveTier :one
SELECT code FROM monitor_log_retention_tier WHERE code = sqlc.arg(code) AND enabled = TRUE;

-- name: CreateLinuxAuditVersion :exec
INSERT INTO linux_audit_version (rule_id, version, audit_key, name, path, permissions, rule_type, rule_config)
VALUES (sqlc.arg(rule_id), sqlc.arg(version), sqlc.arg(audit_key), sqlc.arg(name), sqlc.arg(path), sqlc.arg(permissions), sqlc.arg(rule_type), sqlc.arg(rule_config));

-- name: ListLinuxAuditRulePurgeStreams :many
SELECT cluster_id, stream, environment_id
FROM linux_audit_rule_archive_stream WHERE rule_id = sqlc.arg(rule_id)
ORDER BY cluster_id, stream;

-- name: ListLinuxAuditRuleLegacyPurgeRoutes :many
SELECT DISTINCT ar.cluster_id, ar.stream, t.host_id
FROM linux_audit_task t
JOIN linux_audit_archive_route ar ON ar.host_id = t.host_id AND ar.rule_id = 0
WHERE t.rule_id = sqlc.arg(rule_id) AND t.action = 'apply'
ORDER BY ar.cluster_id, ar.stream, t.host_id;

-- name: ListLinuxAuditRuleVersionKeys :many
SELECT audit_key FROM linux_audit_version WHERE rule_id = sqlc.arg(rule_id) ORDER BY version;

-- name: CountLinuxAuditUnownedPurgeRoutes :one
SELECT COUNT(*) FROM linux_audit_archive_route ar
WHERE ar.rule_id = sqlc.arg(rule_id) AND NOT EXISTS (
  SELECT 1 FROM linux_audit_rule_archive_stream s
  WHERE s.rule_id = ar.rule_id AND s.cluster_id = ar.cluster_id AND s.stream = ar.stream
);

-- name: DeleteLinuxAuditRuleArchiveRoutes :exec
DELETE FROM linux_audit_archive_route WHERE rule_id = sqlc.arg(rule_id);

-- name: DeleteLinuxAuditRuleArchiveStreams :exec
DELETE FROM linux_audit_rule_archive_stream WHERE rule_id = sqlc.arg(rule_id);

-- name: DeleteLinuxAuditRuleTasks :exec
DELETE FROM linux_audit_task WHERE rule_id = sqlc.arg(rule_id);

-- name: DeleteLinuxAuditRuleVersions :exec
DELETE FROM linux_audit_version WHERE rule_id = sqlc.arg(rule_id);

-- name: DeleteLinuxAuditRule :exec
DELETE FROM linux_audit_rule WHERE id = sqlc.arg(id);

-- name: CountLinuxAuditAssignments :one
SELECT COUNT(*) FROM linux_audit_assignment WHERE rule_id = sqlc.arg(rule_id);

-- name: ListLinuxAuditAssignedHosts :many
SELECT a.rule_id, a.host_id, a.instance_name, h.ip, a.archive_sync_status
FROM linux_audit_assignment a
LEFT JOIN assets_host h ON h.id = a.host_id AND h.instance_name = a.instance_name
WHERE a.rule_id = ANY(sqlc.arg(rule_ids)::bigint[])
ORDER BY a.rule_id, a.instance_name, a.host_id;

-- name: SetLinuxAuditAssignmentArchiveSyncStatus :exec
UPDATE linux_audit_assignment
SET archive_sync_status = sqlc.arg(status)
WHERE linux_audit_assignment.rule_id = sqlc.arg(rule_id)
  AND linux_audit_assignment.host_id = sqlc.arg(host_id)
  AND linux_audit_assignment.instance_name = sqlc.arg(instance_name)
  AND NOT EXISTS (
    SELECT 1 FROM linux_audit_task t
    WHERE t.rule_id = linux_audit_assignment.rule_id AND t.host_id = linux_audit_assignment.host_id
      AND t.started_at >= sqlc.arg(sync_started_at)
  );

-- name: GetLinuxAuditAssignment :one
SELECT * FROM linux_audit_assignment
WHERE rule_id = sqlc.arg(rule_id) AND host_id = sqlc.arg(host_id);

-- name: CreateLinuxAuditAssignment :exec
INSERT INTO linux_audit_assignment (rule_id, host_id, instance_name)
VALUES (sqlc.arg(rule_id), sqlc.arg(host_id), sqlc.arg(instance_name));

-- name: DeleteLinuxAuditAssignment :exec
DELETE FROM linux_audit_assignment WHERE rule_id = sqlc.arg(rule_id) AND host_id = sqlc.arg(host_id);

-- name: CreateLinuxAuditTask :one
INSERT INTO linux_audit_task (rule_id, version, host_id, host_name, action, status, actor, started_at)
VALUES (sqlc.arg(rule_id), sqlc.arg(version), sqlc.arg(host_id), sqlc.arg(host_name), sqlc.arg(action), 'running',
        sqlc.arg(actor), sqlc.arg(started_at))
RETURNING id;

-- name: FinishLinuxAuditTask :exec
UPDATE linux_audit_task SET status = sqlc.arg(status), error_message = sqlc.arg(error_message), finished_at = sqlc.arg(finished_at)
WHERE id = sqlc.arg(id);

-- name: GetLatestLinuxAuditTask :one
SELECT * FROM linux_audit_task WHERE rule_id = sqlc.arg(rule_id) AND host_id = sqlc.arg(host_id) ORDER BY id DESC LIMIT 1;

-- name: ListLinuxAuditTasks :many
SELECT t.host_id, t.host_name, v.audit_key, t.action, t.status, t.error_message, t.started_at, t.finished_at
FROM linux_audit_task t JOIN linux_audit_version v ON v.rule_id = t.rule_id AND v.version = t.version
WHERE t.rule_id = sqlc.arg(rule_id) ORDER BY t.id DESC LIMIT 200;

-- name: GetLinuxAuditEventRuleType :one
SELECT v.rule_type, v.rule_config, v.permissions FROM linux_audit_version v
WHERE v.audit_key = sqlc.arg(audit_key) AND EXISTS (
  SELECT 1 FROM linux_audit_task t
  WHERE t.rule_id = v.rule_id AND t.version = v.version AND t.host_id = sqlc.arg(host_id)
    AND t.host_name = sqlc.arg(host_name) AND t.action = 'apply'
);

-- name: GetLinuxAuditArchiveRuleType :one
SELECT v.rule_type, v.rule_config FROM linux_audit_version v
WHERE v.audit_key = sqlc.arg(audit_key) AND EXISTS (
  SELECT 1 FROM linux_audit_task t
  WHERE t.rule_id = v.rule_id AND t.version = v.version AND t.host_id = sqlc.arg(host_id)
    AND t.action = 'apply'
);

-- name: RecordLinuxAuditArchiveRoute :exec
-- conflict: host_id, cluster_id, stream
INSERT INTO linux_audit_archive_route (host_id, cluster_id, stream, rule_id)
VALUES (sqlc.arg(host_id), sqlc.arg(cluster_id), sqlc.arg(stream), sqlc.arg(rule_id))
ON CONFLICT (host_id, cluster_id, stream) DO UPDATE SET stream = EXCLUDED.stream;

-- name: ListLinuxAuditArchiveRoutes :many
SELECT cluster_id, stream, rule_id FROM linux_audit_archive_route
WHERE host_id = sqlc.arg(host_id)
  AND (rule_id = 0 OR rule_id = (SELECT v.rule_id FROM linux_audit_version v WHERE v.audit_key = sqlc.arg(audit_key)))
ORDER BY cluster_id, stream;

-- name: ListLinuxAuditArchiveHosts :many
SELECT h.id, h.instance_name
FROM assets_host h
WHERE h.instance_name IS NOT NULL AND h.instance_name <> ''
  AND (EXISTS (SELECT 1 FROM linux_audit_archive_route ar WHERE ar.host_id = h.id)
       OR EXISTS (
         SELECT 1 FROM linux_audit_assignment a JOIN linux_audit_rule r ON r.id = a.rule_id
         WHERE a.host_id = h.id AND a.instance_name = h.instance_name
           AND r.archived = FALSE AND r.archive_tier <> ''
       ))
ORDER BY h.id;

-- name: ListDesiredLinuxAuditArchives :many
SELECT a.rule_id, initial.name, v.audit_key, e.id AS environment_id, e.code AS environment_code,
       tier.code AS tier_code, tier.retention_value, tier.retention_unit, tier.daily_size_gb, tier.rollover_min_index_age,
       a.instance_name AS assigned_instance, h.instance_name AS current_instance, r.archive_tier AS selected_tier,
       v.rule_type, v.rule_config, v.path, v.permissions
FROM linux_audit_assignment a
JOIN assets_host h ON h.id = a.host_id AND h.instance_name = a.instance_name
JOIN assets_business_environment e ON e.id = h.environment_id
JOIN linux_audit_rule r ON r.id = a.rule_id
JOIN linux_audit_version initial ON initial.rule_id = r.id AND initial.version = 1
JOIN linux_audit_version v ON v.rule_id = r.id
JOIN monitor_log_retention_tier tier ON tier.code = r.archive_tier AND tier.enabled = TRUE
WHERE a.host_id = sqlc.arg(host_id) AND a.instance_name = sqlc.arg(instance_name)
  AND h.is_deleted_in_cloud = FALSE AND r.archived = FALSE AND r.archive_tier <> ''
  AND v.rule_type IN ('file', 'directory', 'command', 'permission', 'syscall')
  AND v.version = (SELECT MAX(prior.version) FROM linux_audit_version prior WHERE prior.rule_id = r.id)
  AND EXISTS (
    SELECT 1 FROM linux_audit_task t
    WHERE t.rule_id = r.id AND t.version = v.version AND t.host_id = a.host_id
      AND t.host_name = a.instance_name AND t.action = 'apply' AND t.status IN ('applied', 'applied_runtime')
  )
  AND (v.rule_type = 'file' OR EXISTS (
    SELECT 1 FROM linux_audit_task t
    WHERE t.id = (SELECT MAX(last.id) FROM linux_audit_task last
                  WHERE last.rule_id = r.id AND last.version = v.version
                    AND last.host_id = a.host_id AND last.host_name = a.instance_name)
      AND t.action = 'apply' AND t.status = 'applied_runtime'
  ))
ORDER BY a.rule_id;

-- name: GetLinuxAuditRuleArchiveStream :one
SELECT stream FROM linux_audit_rule_archive_stream
WHERE rule_id = sqlc.arg(rule_id) AND environment_id = sqlc.arg(environment_id) AND cluster_id = sqlc.arg(cluster_id);

-- name: RecordLinuxAuditRuleArchiveStream :exec
-- conflict: rule_id, environment_id, cluster_id
INSERT INTO linux_audit_rule_archive_stream (rule_id, environment_id, cluster_id, stream)
VALUES (sqlc.arg(rule_id), sqlc.arg(environment_id), sqlc.arg(cluster_id), sqlc.arg(stream))
ON CONFLICT (rule_id, environment_id, cluster_id) DO UPDATE SET rule_id = linux_audit_rule_archive_stream.rule_id;

-- name: ListLinuxAuditArchivePolicies :many
SELECT s.cluster_id, s.stream, s.rule_id, s.environment_id, tier.code AS tier_code, r.archive_tier AS selected_tier,
       tier.retention_value, tier.retention_unit, tier.daily_size_gb, tier.rollover_min_index_age
FROM linux_audit_rule_archive_stream s
JOIN linux_audit_rule r ON r.id = s.rule_id
JOIN monitor_log_retention_tier tier ON tier.code = r.archive_tier AND tier.enabled = TRUE
WHERE r.archived = FALSE AND r.archive_tier <> ''
  AND EXISTS (SELECT 1 FROM linux_audit_archive_route ar
              WHERE ar.cluster_id = s.cluster_id AND ar.stream = s.stream AND ar.rule_id = s.rule_id)
ORDER BY s.cluster_id, s.stream;
