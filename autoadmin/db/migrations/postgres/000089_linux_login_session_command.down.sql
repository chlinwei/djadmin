DELETE FROM sys_role_menu WHERE menu_id IN (SELECT id FROM sys_menu WHERE remark = 'migration:000089:linux_login_session_command');
DELETE FROM sys_menu WHERE remark = 'migration:000089:linux_login_session_command';
