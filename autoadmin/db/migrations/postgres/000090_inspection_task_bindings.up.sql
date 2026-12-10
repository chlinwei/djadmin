ALTER TABLE inspection_task_group DROP CONSTRAINT unique_inspection_task_group;
CREATE INDEX idx_inspection_task_binding_task ON inspection_task_group (task_id);
CREATE INDEX idx_inspection_task_binding_group ON inspection_task_group (group_id);
ALTER TABLE inspection_result ADD COLUMN binding_id bigint DEFAULT NULL;
