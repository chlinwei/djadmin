DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM inspection_check c
        CROSS JOIN LATERAL jsonb_array_elements(COALESCE(c.config->'input_commands', '[]')) AS cmd(value)
        WHERE COALESCE(cmd.value->'env', '{}') <> COALESCE(c.config->'input_commands'->0->'env', '{}')
           OR COALESCE(cmd.value->'credential_env', '[]') <> COALESCE(c.config->'input_commands'->0->'credential_env', '[]')
    ) THEN
        RAISE EXCEPTION 'Inspection check has command-specific environments; split affected checks before migrating';
    END IF;
END $$;

ALTER TABLE inspection_group ADD COLUMN shared_env jsonb NOT NULL DEFAULT '[]'::jsonb;

UPDATE inspection_group g
SET shared_env = migrated.env
FROM (
    SELECT group_id, jsonb_agg(jsonb_build_object('name', name, 'credential', true) ORDER BY name) AS env
    FROM (
        SELECT DISTINCT c.group_id, refs.name
        FROM inspection_check c
        CROSS JOIN LATERAL jsonb_array_elements_text(COALESCE(c.config->'input_commands'->0->'credential_env', '[]')) refs(name)
    ) slots GROUP BY group_id
) migrated WHERE migrated.group_id = g.id;

UPDATE inspection_check c
SET config = c.config || jsonb_build_object(
    'input_commands', (SELECT jsonb_agg(cmd.value - 'env' - 'credential_env' ORDER BY cmd.position)
         FROM jsonb_array_elements(c.config->'input_commands') WITH ORDINALITY AS cmd(value, position)),
    'environment', COALESCE((SELECT jsonb_agg(jsonb_build_object('name', key, 'value', value) ORDER BY key)
         FROM jsonb_each(COALESCE(c.config->'input_commands'->0->'env', '{}'))), '[]') ||
         COALESCE((SELECT jsonb_agg(jsonb_build_object('name', name, 'shared', true) ORDER BY name)
         FROM jsonb_array_elements_text(COALESCE(c.config->'input_commands'->0->'credential_env', '[]')) refs(name)), '[]'))
WHERE EXISTS (
    SELECT 1 FROM jsonb_array_elements(COALESCE(c.config->'input_commands', '[]')) AS cmd(value)
    WHERE cmd.value ?| ARRAY['env', 'credential_env']
);
