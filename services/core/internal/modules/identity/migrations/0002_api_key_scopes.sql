-- identity 0002: API-key scopes (ADR-0025 §6, owletly as a platform).
--
-- A key's scopes narrow what its roles allow:
--   read             REST: the read permissions of the key's roles (GET-style routes)
--   write            REST: every permission of the key's roles (implies read), except managing outbound webhooks
--   webhooks:manage  REST: the outbound webhook endpoints API (connect.webhook.*)
--   mcp:read         the MCP server at /mcp: read tools
--   mcp:write        the MCP server at /mcp: write tools (implies mcp:read)
--
-- Keys created before this migration keep FULL scope (backward compatibility, dev only): the column is added with the
-- full set as its default (Postgres fills existing rows with it), then the default becomes {read,write} for keys
-- inserted without an explicit list.

ALTER TABLE identity.api_keys
  ADD COLUMN scopes text[] NOT NULL DEFAULT '{read,write,mcp:read,mcp:write,webhooks:manage}';

ALTER TABLE identity.api_keys ALTER COLUMN scopes SET DEFAULT '{read,write}';

ALTER TABLE identity.api_keys
  ADD CONSTRAINT api_keys_scopes_valid CHECK (
    cardinality(scopes) BETWEEN 1 AND 5
    AND scopes <@ ARRAY['read', 'write', 'mcp:read', 'mcp:write', 'webhooks:manage']::text[]
  );
