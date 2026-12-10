DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM inspection_group WHERE jsonb_array_length(shared_env) > 0)
       OR EXISTS (SELECT 1 FROM inspection_check WHERE jsonb_array_length(config->'environment') > 0) THEN
        RAISE EXCEPTION 'Remove inspection environment configuration before downgrading';
    END IF;
END $$;
ALTER TABLE inspection_group DROP COLUMN shared_env;
