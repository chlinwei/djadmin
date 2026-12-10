ALTER TABLE inspection_task_group
  DROP INDEX unique_inspection_task_group,
  ADD INDEX idx_inspection_task_binding_task (task_id),
  ADD INDEX idx_inspection_task_binding_group (group_id);

ALTER TABLE inspection_result ADD COLUMN binding_id bigint DEFAULT NULL;
