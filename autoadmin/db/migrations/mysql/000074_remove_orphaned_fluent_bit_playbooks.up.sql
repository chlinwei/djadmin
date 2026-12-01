-- 000026 已删除 Fluent Bit 软件包；仅清理这两条不再被引用的旧专用模板。
DELETE FROM automation_playbook_template
WHERE category = 'software_package'
  AND name IN (
    'Fluent Bit 离线安装（RPM/DEB）', 'Fluent Bit 离线卸载（RPM/DEB）',
    'Fluent Bit 离线安装 (RPM/DEB)', 'Fluent Bit 离线卸载 (RPM/DEB)'
  )
  AND NOT EXISTS (
    SELECT 1 FROM monitor_software_package AS package
    WHERE package.install_playbook_template_id = automation_playbook_template.id
       OR package.uninstall_playbook_template_id = automation_playbook_template.id
  )
  AND NOT EXISTS (
    SELECT 1 FROM automation_task AS task WHERE task.playbook_template_id = automation_playbook_template.id
  );
