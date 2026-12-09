INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT '查看会话当前命令', '', id, 2, '', '', 'F', 'security:linux-login:session-command', location, FALSE,
       CURRENT_DATE, CURRENT_DATE, 'migration:000089:linux_login_session_command'
FROM sys_menu WHERE perms = 'security:linux-login:view' AND menu_type = 'C';
