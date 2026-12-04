ALTER TABLE linux_audit_version
  ADD COLUMN rule_type VARCHAR(16) NOT NULL DEFAULT 'file',
  ADD COLUMN rule_config VARCHAR(2048) NOT NULL DEFAULT '{}';
