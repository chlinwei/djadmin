CREATE TABLE ssh_login_settings (
  host_id BIGINT NOT NULL PRIMARY KEY,
  protected_host_id BIGINT NULL,
  cluster_id BIGINT NOT NULL,
  index_prefix VARCHAR(150) NOT NULL,
  source VARCHAR(8) NOT NULL,
  tier_id BIGINT NOT NULL,
  enabled BOOLEAN NOT NULL,
  applied BOOLEAN NOT NULL,
  pending_until BIGINT NOT NULL,
  CONSTRAINT ssh_login_host_fk FOREIGN KEY (protected_host_id) REFERENCES assets_host(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT 'Linux 登录审计', 'fa-shield-halved', id, 4, '/sys/security/linux-login', 'security/linux-login/index', 'C', 'security:linux-login:view',
       location, FALSE, CURRENT_DATE, CURRENT_DATE, 'migration:000083:ssh_login'
FROM sys_menu WHERE name = '安全中心' AND menu_type = 'M';

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT '配置登录采集', '', id, 1, '', '', 'F', 'security:linux-login:configure', location, FALSE,
       CURRENT_DATE, CURRENT_DATE, 'migration:000083:ssh_login'
FROM sys_menu WHERE perms = 'security:linux-login:view' AND menu_type = 'C';

INSERT INTO sys_role_menu (role_id, menu_id)
SELECT r.id, m.id FROM sys_role r JOIN sys_menu m ON m.remark = 'migration:000083:ssh_login' WHERE r.code = 'admin';
