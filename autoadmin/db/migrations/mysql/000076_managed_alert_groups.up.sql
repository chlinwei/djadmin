WITH grouped AS (
  SELECT d.id, CAST(r.group_name AS BINARY) AS group_name,
         COALESCE(MIN(CASE WHEN r.enabled THEN r.interval_seconds END), MIN(r.interval_seconds)) AS interval_seconds
  FROM monitor_managed_alert_draft AS d
  CROSS JOIN JSON_TABLE(d.rules, '$[*]' COLUMNS (
    group_name VARCHAR(100) PATH '$.group',
    interval_seconds INT PATH '$.interval_seconds',
    enabled TINYINT PATH '$.enabled'
  )) AS r
  GROUP BY d.id, CAST(r.group_name AS BINARY)
), group_lists AS (
  SELECT id, JSON_ARRAYAGG(JSON_OBJECT(
    'id', UUID(), 'name', CONVERT(group_name USING utf8mb4), 'interval_seconds', interval_seconds
  )) AS groups_json
  FROM grouped GROUP BY id
)
UPDATE monitor_managed_alert_draft AS d
LEFT JOIN group_lists AS g ON g.id = d.id
SET d.rules = JSON_OBJECT('rules', d.rules, 'groups',
  CAST(COALESCE(g.groups_json, JSON_ARRAY()) AS JSON));
