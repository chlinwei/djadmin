-- Down is supported only when the new configuration is unused.
CREATE TEMPORARY TABLE inspection_env_scope_guard (safe INT NOT NULL CHECK (safe = 1));
INSERT INTO inspection_env_scope_guard
SELECT 0 FROM inspection_group WHERE JSON_LENGTH(shared_env) > 0 LIMIT 1;
INSERT INTO inspection_env_scope_guard
SELECT 0 FROM inspection_check WHERE JSON_LENGTH(config->'$.environment') > 0 LIMIT 1;
DROP TEMPORARY TABLE inspection_env_scope_guard;
ALTER TABLE inspection_group DROP COLUMN shared_env;
