DELETE FROM sys_role_menu WHERE menu_id IN (
    SELECT id FROM sys_menu WHERE remark = 'migration:000092:inspection_credential_grants'
);
DELETE FROM sys_menu WHERE remark = 'migration:000092:inspection_credential_grants';
ALTER TABLE inspection_task_group DROP COLUMN credential_grant;
