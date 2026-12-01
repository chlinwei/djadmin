WITH grouped AS (
  SELECT d.id, rule->>'group' AS name,
         COALESCE(MIN((rule->>'interval_seconds')::int) FILTER (WHERE (rule->>'enabled')::boolean),
                  MIN((rule->>'interval_seconds')::int)) AS interval_seconds
  FROM monitor_managed_alert_draft AS d
  CROSS JOIN LATERAL jsonb_array_elements(d.rules) AS entries(rule)
  GROUP BY d.id, rule->>'group'
), group_lists AS (
  SELECT id, jsonb_agg(jsonb_build_object(
    'id', gen_random_uuid(), 'name', name, 'interval_seconds', interval_seconds
  )) AS groups_json
  FROM grouped GROUP BY id
)
UPDATE monitor_managed_alert_draft AS d
SET rules = jsonb_build_object('rules', d.rules, 'groups',
  COALESCE((SELECT groups_json FROM group_lists WHERE id = d.id), '[]'::jsonb));
