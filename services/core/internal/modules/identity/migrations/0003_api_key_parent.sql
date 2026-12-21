-- identity 0003: API keys created by an API key (2026-12-05 review, run 5).
--
-- A key holding identity.api_key.manage may create keys, but never more than itself: the new key's scopes must be
-- scopes the calling key has, its roles' permissions must be within the calling key's roles, and it inherits the
-- calling key's creator (created_by: the person MCP narrows a key to). created_by_key records the calling key, so
-- revoking a key revokes every key it created (and theirs).

ALTER TABLE identity.api_keys ADD COLUMN created_by_key uuid REFERENCES identity.api_keys(id);
CREATE INDEX api_keys_created_by_key_idx ON identity.api_keys (created_by_key) WHERE created_by_key IS NOT NULL;
