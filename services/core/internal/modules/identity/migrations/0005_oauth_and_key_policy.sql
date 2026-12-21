-- identity 0005: AI-assistant sign-in (Owletly as an OAuth 2.1 authorization server for /mcp; founders' NEW-27,
-- alpha-plan P2q, D-1109) and the API-key policy of NEW-18 (P2p, D-1080). Design: kb/architecture/open-platform.md §4.4.
--
-- An approved authorization is a GRANT: a row of identity.api_keys with oauth_client_id set. It has no usable secret
-- (a random hash nobody holds), so it never works on the REST API; it carries the roles and MCP scopes the owner
-- chose on the consent screen, its creator (the person who approved), and shows in the console's key list, where
-- revoking it ends the connection. Access and refresh tokens point at it, so everything that already narrows a key
-- (the creator's current access, the access list, the API-key flag, revocation) narrows a connected assistant too.

-- Registered clients (RFC 7591 dynamic registration, or a client ID metadata document fetched from its https URL).
-- Global like identity.users (an assistant such as Claude.ai is not a workspace's), so no tenant_id and no RLS; only
-- identity reads it. Only a digest of a confidential client's secret is kept.
CREATE TABLE identity.oauth_clients (
  client_id                  text PRIMARY KEY CHECK (length(client_id) BETWEEN 8 AND 512),
  kind                       text NOT NULL CHECK (kind IN ('dynamic', 'metadata_document')),
  client_name                text NOT NULL CHECK (length(client_name) BETWEEN 1 AND 200),
  client_uri                 text NOT NULL DEFAULT '' CHECK (length(client_uri) <= 512),
  logo_uri                   text NOT NULL DEFAULT '' CHECK (length(logo_uri) <= 512),
  redirect_uris              text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
  grant_types                text[] NOT NULL DEFAULT '{authorization_code,refresh_token}',
  token_endpoint_auth_method text NOT NULL DEFAULT 'none'
    CHECK (token_endpoint_auth_method IN ('none', 'client_secret_basic', 'client_secret_post')),
  secret_hash                text NOT NULL DEFAULT '',
  software_id                text NOT NULL DEFAULT '' CHECK (length(software_id) <= 200),
  software_version           text NOT NULL DEFAULT '' CHECK (length(software_version) <= 100),
  created_at                 timestamptz NOT NULL,
  updated_at                 timestamptz NOT NULL,
  last_used_at               timestamptz,
  -- an operator blocked the client (identity.oauth_block_client): no new consent, its tokens stop working
  blocked_at                 timestamptz,
  blocked_reason             text NOT NULL DEFAULT '' CHECK (length(blocked_reason) <= 200)
);
CREATE INDEX oauth_clients_created_idx ON identity.oauth_clients (created_at);

-- The grant: an API-key row bound to the client it was approved for.
ALTER TABLE identity.api_keys ADD COLUMN oauth_client_id text REFERENCES identity.oauth_clients(client_id) ON DELETE CASCADE;
CREATE INDEX api_keys_oauth_client_idx ON identity.api_keys (oauth_client_id) WHERE oauth_client_id IS NOT NULL;

-- Authorization codes (single use, 60 s) and access / refresh tokens. Only SHA-256 digests are stored. Tenant rows:
-- forced RLS; the token endpoint and the MCP server resolve them before the workspace is known (platform tx).
CREATE TABLE identity.oauth_codes (
  code_hash      text PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  api_key_id     uuid NOT NULL REFERENCES identity.api_keys(id) ON DELETE CASCADE,
  client_id      text NOT NULL REFERENCES identity.oauth_clients(client_id) ON DELETE CASCADE,
  redirect_uri   text NOT NULL,
  code_challenge text NOT NULL CHECK (length(code_challenge) BETWEEN 43 AND 128),
  scopes         text[] NOT NULL,
  resource       text NOT NULL,
  created_at     timestamptz NOT NULL,
  expires_at     timestamptz NOT NULL,
  used_at        timestamptz
);
CREATE INDEX oauth_codes_expiry_idx ON identity.oauth_codes (expires_at);
SELECT platform.enable_tenant_rls('identity.oauth_codes');

CREATE TABLE identity.oauth_tokens (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  api_key_id  uuid NOT NULL REFERENCES identity.api_keys(id) ON DELETE CASCADE,
  client_id   text NOT NULL REFERENCES identity.oauth_clients(client_id) ON DELETE CASCADE,
  kind        text NOT NULL CHECK (kind IN ('access', 'refresh')),
  token_hash  text NOT NULL UNIQUE,
  scopes      text[] NOT NULL CHECK (scopes <@ ARRAY['mcp:read', 'mcp:write']::text[] AND cardinality(scopes) >= 1),
  -- RFC 8707: the one resource the token is for (the MCP server's canonical URI); checked on every use
  resource    text NOT NULL,
  -- one authorization's chain of refresh tokens: a refresh token used twice revokes the whole family
  family_id   uuid NOT NULL,
  created_at  timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  revoked_at  timestamptz
);
CREATE INDEX oauth_tokens_key_idx ON identity.oauth_tokens (api_key_id);
CREATE INDEX oauth_tokens_family_idx ON identity.oauth_tokens (family_id);
CREATE INDEX oauth_tokens_expiry_idx ON identity.oauth_tokens (expires_at);
SELECT platform.enable_tenant_rls('identity.oauth_tokens');
