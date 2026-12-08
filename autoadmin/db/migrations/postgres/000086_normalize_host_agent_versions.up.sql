UPDATE assets_hostsystem
SET agent_version = NULLIF(SUBSTRING(agent_version, 10), '')
WHERE LEFT(agent_version, 9) = 'dj_agent:';
