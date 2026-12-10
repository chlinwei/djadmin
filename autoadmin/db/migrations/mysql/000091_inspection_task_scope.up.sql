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

-- Duplicate the first offending task ID so MySQL reports it before any permanent DDL.
CREATE TEMPORARY TABLE inspection_task_scope_requires_manual_review_091 (task_id BIGINT PRIMARY KEY);
INSERT INTO inspection_task_scope_requires_manual_review_091 (task_id)
SELECT t.id
FROM inspection_task t LEFT JOIN inspection_task_scope_091 scope ON scope.task_id = t.id
CROSS JOIN (SELECT 1 AS copy UNION ALL SELECT 2) copies
WHERE scope.task_id IS NULL ORDER BY t.id LIMIT 2;
DROP TEMPORARY TABLE inspection_task_scope_requires_manual_review_091;

ALTER TABLE inspection_task ADD COLUMN project_id BIGINT NULL, ADD COLUMN environment_id BIGINT NULL;
UPDATE inspection_task t JOIN inspection_task_scope_091 scope ON scope.task_id = t.id
SET t.project_id = scope.project_id, t.environment_id = scope.environment_id;
ALTER TABLE inspection_task MODIFY COLUMN project_id BIGINT NOT NULL, MODIFY COLUMN environment_id BIGINT NOT NULL;
DROP TEMPORARY TABLE inspection_task_scope_091;
