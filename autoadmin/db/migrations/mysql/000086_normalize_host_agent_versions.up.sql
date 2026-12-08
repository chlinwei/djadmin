UPDATE assets_hostsystem
SET agent_version = NULLIF(SUBSTRING(agent_version, 10), '')
WHERE LEFT(CAST(agent_version AS BINARY), 9) = 'dj_agent:';
