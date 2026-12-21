-- closer, 2026-12-05 minor fixes: the Meta user hash is keyed with OWLETLY_PII_PEPPER (ADR-0010), no longer with the
-- Meta app secret. Forward-only, additive.
--
-- user_hash         HMAC-SHA256(OWLETLY_PII_PEPPER, "owletly:meta:user:v1|" + app-scoped user id): what connect keeps on a
--                   Meta catalog connection (connect.connections.meta_user_hash) to match a deletion request. Rotating
--                   the Meta app secret no longer changes it.
-- legacy_user_hash  the hash keyed with the Meta app secret as it was when the request arrived (the key before
--                   2026-12-05), so catalog connections made before the change are still matched. '' when no app
--                   secret was configured. Rows written before this migration hold the legacy hash in user_hash: it
--                   is copied here (their user_hash is then a legacy value too; nothing new is keyed that way).
ALTER TABLE closer.meta_data_deletions
  ADD COLUMN legacy_user_hash text NOT NULL DEFAULT '' CHECK (legacy_user_hash = '' OR length(legacy_user_hash) = 64);
UPDATE closer.meta_data_deletions SET legacy_user_hash = user_hash WHERE legacy_user_hash = '';
