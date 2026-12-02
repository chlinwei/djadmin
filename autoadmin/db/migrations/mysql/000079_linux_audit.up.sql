CREATE TABLE linux_audit_rule (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  archived BOOLEAN NOT NULL DEFAULT FALSE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE linux_audit_version (
  rule_id BIGINT NOT NULL,
  version BIGINT NOT NULL,
  audit_key VARCHAR(26) NOT NULL UNIQUE,
  name VARCHAR(120) NOT NULL,
  path VARCHAR(512) NOT NULL,
  permissions VARCHAR(2) NOT NULL,
  PRIMARY KEY (rule_id, version),
  CONSTRAINT linux_audit_version_rule_fk FOREIGN KEY (rule_id) REFERENCES linux_audit_rule(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE linux_audit_assignment (
  rule_id BIGINT NOT NULL,
  host_id BIGINT NOT NULL,
  instance_name VARCHAR(255) NOT NULL,
  PRIMARY KEY (rule_id, host_id),
  CONSTRAINT linux_audit_assignment_rule_fk FOREIGN KEY (rule_id) REFERENCES linux_audit_rule(id),
  CONSTRAINT linux_audit_assignment_host_fk FOREIGN KEY (host_id) REFERENCES assets_host(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE linux_audit_task (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  rule_id BIGINT NOT NULL,
  version BIGINT NOT NULL,
  host_id BIGINT NOT NULL,
  host_name VARCHAR(255) NOT NULL,
  action VARCHAR(8) NOT NULL,
  status VARCHAR(16) NOT NULL,
  error_message VARCHAR(512) NOT NULL DEFAULT '',
  actor VARCHAR(255) NOT NULL,
  started_at DATETIME(6) NOT NULL,
  finished_at DATETIME(6) DEFAULT NULL,
  KEY linux_audit_task_host (rule_id, host_id, id),
  CONSTRAINT linux_audit_task_version_fk FOREIGN KEY (rule_id, version) REFERENCES linux_audit_version(rule_id, version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT 'Linux 审计', 'fa-shield-halved', id, 3, '/sys/security/linux-audit', 'security/linux-audit/index', 'C', 'security:linux-audit:view',
       location, FALSE, CURRENT_DATE, CURRENT_DATE, 'migration:000079:linux_audit'
FROM sys_menu WHERE name = '安全中心' AND menu_type = 'M';

INSERT INTO sys_menu (name, icon, parent_id, order_num, path, component, menu_type, perms, location, is_expanded, create_time, update_time, remark)
SELECT actions.name, '', page.id, actions.order_num, '', '', 'F', CONCAT('security:linux-audit:', actions.perm),
       page.location, FALSE, CURRENT_DATE, CURRENT_DATE, 'migration:000079:linux_audit'
FROM sys_menu page CROSS JOIN (
  SELECT '新增规则' AS name, 'create' AS perm, 1 AS order_num UNION ALL
  SELECT '编辑规则', 'update', 2 UNION ALL
  SELECT '删除规则', 'delete', 3 UNION ALL
  SELECT '下发与撤销规则', 'deploy', 4 UNION ALL
  SELECT '查看审计事件', 'events', 5
) actions WHERE page.perms = 'security:linux-audit:view' AND page.menu_type = 'C';

INSERT INTO sys_role_menu (role_id, menu_id)
SELECT r.id, m.id FROM sys_role r
JOIN sys_menu m ON m.remark = 'migration:000079:linux_audit'
WHERE r.code = 'admin';
