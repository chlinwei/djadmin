CREATE TEMPORARY TABLE inspection_task_scope_091 AS
SELECT tg.task_id,
       MIN(p.id) AS project_id, MIN(e.id) AS environment_id
FROM inspection_task_group tg
LEFT JOIN assets_application_service s ON s.id = tg.service_id AND tg.mount_type = 'service'
LEFT JOIN assets_business_system b ON b.id = CASE WHEN tg.mount_type = 'service' THEN s.business_system_id ELSE tg.business_system_id END
LEFT JOIN assets_project p ON p.id = CASE WHEN tg.mount_type = 'environment' THEN tg.project_id ELSE b.project_id END
LEFT JOIN assets_business_environment e ON e.id = CASE WHEN tg.mount_type = 'service' THEN s.environment_id ELSE tg.environment_id END
GROUP BY tg.task_id
HAVING COUNT(*) = COUNT(p.id) AND COUNT(*) = COUNT(e.id)
   AND SUM(CASE WHEN tg.mount_type IN ('environment', 'business', 'service') THEN 1 ELSE 0 END) = COUNT(*)
   AND COUNT(DISTINCT p.id) = 1 AND COUNT(DISTINCT e.id) = 1;

DO $$
DECLARE
    invalid_ids text;
BEGIN
    SELECT string_agg(t.id::text, ', ' ORDER BY t.id) INTO invalid_ids
    FROM inspection_task t LEFT JOIN inspection_task_scope_091 scope ON scope.task_id = t.id
    WHERE scope.task_id IS NULL;
    IF invalid_ids IS NOT NULL THEN
        RAISE EXCEPTION 'Inspection tasks require manual scope review: %', invalid_ids;
    END IF;
END $$;

ALTER TABLE inspection_task ADD COLUMN project_id BIGINT, ADD COLUMN environment_id BIGINT;
UPDATE inspection_task t SET project_id = scope.project_id, environment_id = scope.environment_id
FROM inspection_task_scope_091 scope WHERE scope.task_id = t.id;
ALTER TABLE inspection_task ALTER COLUMN project_id SET NOT NULL, ALTER COLUMN environment_id SET NOT NULL;
DROP TABLE inspection_task_scope_091;
