DELETE FROM sys_role_menu WHERE menu_id IN (SELECT id FROM sys_menu WHERE remark = 'migration:000083:ssh_login');
DELETE FROM sys_menu WHERE remark = 'migration:000083:ssh_login' AND menu_type = 'F';
DELETE FROM sys_menu WHERE remark = 'migration:000083:ssh_login' AND menu_type = 'C';
DROP TABLE ssh_login_settings;
