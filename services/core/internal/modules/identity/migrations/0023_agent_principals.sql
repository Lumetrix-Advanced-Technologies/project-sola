-- identity 0023: agent principals (public beta, track C2; ADR-0030, identity.md §9). Forward-only.
--
-- The owner-controlled autopilot (module pilot) acts as a per-workspace AGENT PRINCIPAL: a row of identity.api_keys
-- named "pilot@<workspace>" with agent = 'pilot'. Like an assistant's OAuth grant it has no usable secret (key_hash is
-- random and never shown, prefixed "agent:" so it can never equal a key digest), so it never authenticates a request:
-- pilot builds it in process for one catalogue action. It holds EXACTLY agent_permissions (the permissions of the
-- actions the owner enabled), never a role, so never the owner wildcard; its creator's current permissions narrow it
-- again on every use. It is listed on the console's API keys page, where revoking it stops the autopilot at once.
-- At most one is active per workspace and agent.
ALTER TABLE identity.api_keys ADD COLUMN agent text
  CHECK (agent IS NULL OR agent ~ '^[a-z][a-z0-9_]{1,31}$');
ALTER TABLE identity.api_keys ADD COLUMN agent_permissions text[];
ALTER TABLE identity.api_keys ADD COLUMN agent_updated_at timestamptz;

ALTER TABLE identity.api_keys ADD CONSTRAINT api_keys_agent_shape CHECK (
  (agent IS NULL AND agent_permissions IS NULL)
  OR (agent IS NOT NULL AND agent_permissions IS NOT NULL AND cardinality(agent_permissions) <= 100
      AND cardinality(roles) = 0 AND oauth_client_id IS NULL AND created_by_key IS NULL AND key_hash LIKE 'agent:%')
);

CREATE UNIQUE INDEX api_keys_active_agent_uniq ON identity.api_keys (tenant_id, agent)
  WHERE agent IS NOT NULL AND revoked_at IS NULL;

COMMENT ON COLUMN identity.api_keys.agent IS 'An agent principal (pilot, ADR-0030): no secret, never a role; NULL for keys and assistant grants';
COMMENT ON COLUMN identity.api_keys.agent_permissions IS 'Exactly the permissions an agent principal holds (its enabled actions)';
COMMENT ON COLUMN identity.api_keys.agent_updated_at IS 'When an agent principal''s permissions last changed';
