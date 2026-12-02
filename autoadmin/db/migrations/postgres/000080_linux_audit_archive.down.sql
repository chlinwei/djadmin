DELETE FROM sys_role_menu WHERE menu_id IN (SELECT id FROM sys_menu WHERE remark = 'migration:000080:linux_audit_archive');
DELETE FROM sys_menu WHERE remark = 'migration:000080:linux_audit_archive';
DROP TABLE linux_audit_archive_route;
