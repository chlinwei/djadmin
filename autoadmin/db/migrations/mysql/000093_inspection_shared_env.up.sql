-- Refuse to widen command-specific environments to other commands in the same check.
CREATE TEMPORARY TABLE inspection_env_scope_guard (safe INT NOT NULL CHECK (safe = 1));
INSERT INTO inspection_env_scope_guard
SELECT 0
FROM inspection_check c
JOIN JSON_TABLE(COALESCE(c.config->'$.input_commands', JSON_ARRAY()), '$[*]'
     COLUMNS (position FOR ORDINALITY)) cmd
WHERE NOT (COALESCE(JSON_EXTRACT(c.config, CONCAT('$.input_commands[', cmd.position - 1, '].env')), JSON_OBJECT())
           <=> COALESCE(c.config->'$.input_commands[0].env', JSON_OBJECT()))
   OR NOT (COALESCE(JSON_EXTRACT(c.config, CONCAT('$.input_commands[', cmd.position - 1, '].credential_env')), JSON_ARRAY())
           <=> COALESCE(c.config->'$.input_commands[0].credential_env', JSON_ARRAY()))
LIMIT 1;
DROP TEMPORARY TABLE inspection_env_scope_guard;

ALTER TABLE inspection_group ADD COLUMN shared_env JSON NOT NULL DEFAULT (JSON_ARRAY());

UPDATE inspection_group g
JOIN (
    SELECT group_id, JSON_ARRAYAGG(JSON_OBJECT('name', CONVERT(name USING utf8mb4), 'credential', CAST('true' AS JSON))) AS env
    FROM (
        SELECT DISTINCT c.group_id, CAST(refs.name AS BINARY) AS name
        FROM inspection_check c
        JOIN JSON_TABLE(COALESCE(c.config->'$.input_commands[0].credential_env', JSON_ARRAY()), '$[*]'
             COLUMNS (name VARCHAR(255) PATH '$')) refs
    ) slots GROUP BY group_id
) migrated ON migrated.group_id = g.id
SET g.shared_env = migrated.env;

UPDATE inspection_check c
JOIN (
    SELECT existing.id,
           (SELECT JSON_ARRAYAGG(JSON_REMOVE(JSON_EXTRACT(existing.config, CONCAT('$.input_commands[', cmd.position - 1, ']')),
                   '$.env', '$.credential_env')) OVER (ORDER BY cmd.position ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)
            FROM JSON_TABLE(existing.config->'$.input_commands', '$[*]' COLUMNS (position FOR ORDINALITY)) cmd
            LIMIT 1
           ) AS commands,
           COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT('name', refs.name, 'shared', CAST('true' AS JSON)))
            FROM JSON_TABLE(COALESCE(existing.config->'$.input_commands[0].credential_env', JSON_ARRAY()), '$[*]'
                 COLUMNS (name VARCHAR(255) PATH '$')) refs), JSON_ARRAY()) AS refs,
           COALESCE((SELECT JSON_ARRAYAGG(JSON_OBJECT('name', names.name, 'value',
                JSON_UNQUOTE(JSON_EXTRACT(existing.config->'$.input_commands[0].env', CONCAT('$.', JSON_QUOTE(names.name))))))
            FROM JSON_TABLE(COALESCE(JSON_KEYS(existing.config->'$.input_commands[0].env'), JSON_ARRAY()), '$[*]'
                 COLUMNS (name VARCHAR(255) PATH '$')) names), JSON_ARRAY()) AS literals
    FROM inspection_check existing
    WHERE JSON_CONTAINS_PATH(existing.config, 'one', '$.input_commands[*].env', '$.input_commands[*].credential_env')
    LIMIT 18446744073709551615
) migrated ON migrated.id = c.id
SET c.config = JSON_SET(c.config, '$.input_commands', CAST(migrated.commands AS JSON),
                        '$.environment', JSON_MERGE_PRESERVE(migrated.literals, migrated.refs));
