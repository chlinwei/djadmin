-- Refuse rollback if retained sessions refer to hosts that have been deleted.
ALTER TABLE assets_webssh_session_log
  ADD CONSTRAINT assets_webssh_session_log_host_id_71c2140d_fk_assets_host_id FOREIGN KEY (host_id) REFERENCES assets_host(id);

ALTER TABLE assets_webssh_session_log
  DROP FOREIGN KEY webssh_protected_host_fk,
  DROP INDEX webssh_protected_host_idx,
  DROP COLUMN protected_host_id,
  DROP COLUMN host_name_snapshot,
  DROP COLUMN host_ip_snapshot;
