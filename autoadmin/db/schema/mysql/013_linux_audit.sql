CREATE TABLE linux_audit_rule (
  `id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  `archived` BOOLEAN NOT NULL DEFAULT FALSE,
  `archive_tier` VARCHAR(32) NOT NULL DEFAULT ''
);
CREATE TABLE linux_audit_version (
  `rule_id` BIGINT NOT NULL,
  `version` BIGINT NOT NULL,
  `audit_key` VARCHAR(26) NOT NULL UNIQUE,
  `name` VARCHAR(120) NOT NULL,
  `path` VARCHAR(512) NOT NULL,
  `permissions` VARCHAR(2) NOT NULL,
  `rule_type` VARCHAR(16) NOT NULL DEFAULT 'file',
  `rule_config` VARCHAR(2048) NOT NULL DEFAULT '{}',
  PRIMARY KEY (rule_id, version),
  CONSTRAINT linux_audit_version_rule_fk FOREIGN KEY (rule_id) REFERENCES linux_audit_rule(id)
);
CREATE TABLE linux_audit_assignment (
  `rule_id` BIGINT NOT NULL,
  `host_id` BIGINT NOT NULL,
  `instance_name` VARCHAR(255) NOT NULL,
  `archive_sync_status` VARCHAR(16) NOT NULL DEFAULT '',
  PRIMARY KEY (rule_id, host_id),
  CONSTRAINT linux_audit_assignment_rule_fk FOREIGN KEY (rule_id) REFERENCES linux_audit_rule(id),
  CONSTRAINT linux_audit_assignment_host_fk FOREIGN KEY (host_id) REFERENCES assets_host(id)
);
CREATE TABLE linux_audit_task (
  `id` BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  `rule_id` BIGINT NOT NULL,
  `version` BIGINT NOT NULL,
  `host_id` BIGINT NOT NULL,
  `host_name` VARCHAR(255) NOT NULL,
  `action` VARCHAR(8) NOT NULL,
  `status` VARCHAR(16) NOT NULL,
  `error_message` VARCHAR(512) NOT NULL DEFAULT '',
  `actor` VARCHAR(255) NOT NULL,
  `started_at` DATETIME(6) NOT NULL,
  `finished_at` DATETIME(6) DEFAULT NULL,
  KEY linux_audit_task_host (rule_id, host_id, id),
  CONSTRAINT linux_audit_task_version_fk FOREIGN KEY (rule_id, version) REFERENCES linux_audit_version(rule_id, version)
);
CREATE TABLE linux_audit_archive_route (
  `host_id` BIGINT NOT NULL,
  `cluster_id` BIGINT NOT NULL,
  `stream` VARCHAR(200) NOT NULL,
  `rule_id` BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (host_id, cluster_id, stream),
  KEY linux_audit_archive_route_rule (cluster_id, stream, rule_id)
);
CREATE TABLE linux_audit_rule_archive_stream (
  `rule_id` BIGINT NOT NULL,
  `environment_id` BIGINT NOT NULL,
  `cluster_id` BIGINT NOT NULL,
  `stream` VARCHAR(200) NOT NULL,
  PRIMARY KEY (rule_id, environment_id, cluster_id),
  UNIQUE KEY linux_audit_rule_archive_stream_name (cluster_id, stream)
);
CREATE TABLE ssh_login_settings (
  `host_id` BIGINT NOT NULL PRIMARY KEY,
  `protected_host_id` BIGINT NULL,
  `cluster_id` BIGINT NOT NULL,
  `index_prefix` VARCHAR(150) NOT NULL,
  `source` VARCHAR(8) NOT NULL,
  `tier_id` BIGINT NOT NULL,
  `enabled` BOOLEAN NOT NULL,
  `applied` BOOLEAN NOT NULL,
  `pending_until` BIGINT NOT NULL,
  CONSTRAINT ssh_login_host_fk FOREIGN KEY (protected_host_id) REFERENCES assets_host(id) ON DELETE RESTRICT
);
