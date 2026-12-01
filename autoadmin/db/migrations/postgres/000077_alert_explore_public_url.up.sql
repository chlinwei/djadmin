INSERT INTO sys_config (create_time, update_time, "key", "value", value_type, name, description, is_readonly, default_value)
VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'monitor.alert.explore_public_url', '', 'string',
        '告警链接的 djadmin 对外地址', '填写收件人可访问的 djadmin Web 入口（含部署路径前缀），不填则保留告警原始来源地址。', FALSE, '');
