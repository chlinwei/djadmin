-- Refuse rollback while a task still reuses the same group.
ALTER TABLE inspection_task_group
  ADD UNIQUE INDEX unique_inspection_task_group (task_id, group_id),
  DROP INDEX idx_inspection_task_binding_task,
  DROP INDEX idx_inspection_task_binding_group;

ALTER TABLE inspection_result DROP COLUMN binding_id;
