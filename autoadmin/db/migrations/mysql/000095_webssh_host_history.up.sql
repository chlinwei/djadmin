ALTER TABLE assets_webssh_session_log
  ADD COLUMN protected_host_id BIGINT NULL,
  ADD COLUMN host_name_snapshot VARCHAR(255) NOT NULL DEFAULT '',
  ADD COLUMN host_ip_snapshot VARCHAR(64) NOT NULL DEFAULT '',
  ADD INDEX webssh_protected_host_idx (protected_host_id),
  ADD CONSTRAINT webssh_protected_host_fk FOREIGN KEY (protected_host_id) REFERENCES assets_host(id);

UPDATE assets_webssh_session_log SET protected_host_id = host_id;

ALTER TABLE assets_webssh_session_log
  DROP FOREIGN KEY assets_webssh_session_log_host_id_71c2140d_fk_assets_host_id;
