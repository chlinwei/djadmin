ALTER TABLE linux_audit_archive_route ADD COLUMN rule_id BIGINT NOT NULL DEFAULT 0;
CREATE INDEX linux_audit_archive_route_rule ON linux_audit_archive_route (cluster_id, stream, rule_id);

CREATE TABLE linux_audit_rule_archive_stream (
  rule_id BIGINT NOT NULL,
  environment_id BIGINT NOT NULL,
  cluster_id BIGINT NOT NULL,
  stream VARCHAR(200) NOT NULL,
  PRIMARY KEY (rule_id, environment_id, cluster_id),
  CONSTRAINT linux_audit_rule_archive_stream_name UNIQUE (cluster_id, stream)
);
