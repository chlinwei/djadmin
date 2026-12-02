DELETE FROM sys_role_menu WHERE menu_id IN (SELECT id FROM sys_menu WHERE remark = 'migration:000079:linux_audit');
DELETE FROM sys_menu WHERE remark = 'migration:000079:linux_audit' AND menu_type = 'F';
DELETE FROM sys_menu WHERE remark = 'migration:000079:linux_audit';
DROP TABLE linux_audit_task;
DROP TABLE linux_audit_assignment;
DROP TABLE linux_audit_version;
DROP TABLE linux_audit_rule;
