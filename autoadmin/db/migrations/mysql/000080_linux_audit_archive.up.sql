CREATE TABLE linux_audit_archive_route (
  host_id BIGINT NOT NULL,
  cluster_id BIGINT NOT NULL,
  stream VARCHAR(200) NOT NULL,
  PRIMARY KEY (host_id, cluster_id, stream)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT '配置审计归档', '', id, 6, '', '', 'F', 'security:linux-audit:archive', location, FALSE,
       CURRENT_DATE, CURRENT_DATE, 'migration:000080:linux_audit_archive'
FROM sys_menu WHERE perms = 'security:linux-audit:view' AND menu_type = 'C';

INSERT INTO sys_role_menu (role_id, menu_id)
SELECT r.id, m.id FROM sys_role r JOIN sys_menu m ON m.remark = 'migration:000080:linux_audit_archive' WHERE r.code = 'admin';
