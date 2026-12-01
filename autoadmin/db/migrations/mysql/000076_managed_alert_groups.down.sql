UPDATE monitor_managed_alert_draft SET rules = JSON_EXTRACT(rules, '$.rules');
