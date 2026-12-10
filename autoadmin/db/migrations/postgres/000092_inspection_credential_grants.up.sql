ALTER TABLE inspection_task_group ADD COLUMN credential_grant jsonb DEFAULT NULL;

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, create_time, update_time, remark, location, is_expanded)
SELECT '巡检应用密码授权', NULL, p.id, 92, '', NULL, 'F', 'inspection:credentials:authorize',
       CURRENT_DATE, CURRENT_DATE, 'migration:000092:inspection_credential_grants', p.location, FALSE
FROM sys_menu p
WHERE p.menu_type = 'C' AND p.perms = 'inspection:view'
  AND NOT EXISTS (SELECT 1 FROM sys_menu m WHERE m.perms = 'inspection:credentials:authorize')
ORDER BY p.id LIMIT 1;
