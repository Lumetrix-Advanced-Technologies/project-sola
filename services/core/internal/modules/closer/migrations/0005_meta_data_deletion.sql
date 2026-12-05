-- Meta data deletion requests (Facebook Login "Data Deletion Request Callback" and "Deauthorize Callback URL", an App
-- Review requirement; follow-up 2026-12-04). A Facebook user who removes owletly's app, or asks Meta to delete their
-- data, is erased from every workspace they connected: their sealed tokens, the assets connected with them (pages,
-- Instagram accounts, WhatsApp numbers: disconnected), their name and id on the login. The shops' own records
-- (conversations with customers, orders) belong to those businesses and stay.
--
-- GLOBAL table (one request can span several workspaces): no tenant_id, no RLS. It stores ids and counters only —
-- never the Facebook user id: user_hash is an HMAC of it, targets lists workspace and login ids.
CREATE TABLE closer.meta_data_deletions (
  id                  uuid PRIMARY KEY,
  confirmation_code   text NOT NULL UNIQUE CHECK (confirmation_code ~ '^[A-Z0-9]{20}$'),
  kind                text NOT NULL CHECK (kind IN ('data_deletion','deauthorize')),
  user_hash           text NOT NULL CHECK (length(user_hash) = 64),
  issued_at           timestamptz NOT NULL,
  status              text NOT NULL DEFAULT 'received' CHECK (status IN ('received','completed','failed')),
  targets             jsonb NOT NULL DEFAULT '[]'::jsonb, -- [{tenant_id, login_id}] found when the request arrived
  workspaces          int NOT NULL DEFAULT 0,
  logins_erased       int NOT NULL DEFAULT 0,
  assets_disconnected int NOT NULL DEFAULT 0,
  attempts            int NOT NULL DEFAULT 0,
  last_error          text NOT NULL DEFAULT '' CHECK (length(last_error) <= 200),
  requested_at        timestamptz NOT NULL,
  completed_at        timestamptz,
  updated_at          timestamptz NOT NULL
);
CREATE INDEX meta_data_deletions_user_idx ON closer.meta_data_deletions (user_hash, requested_at DESC);
COMMENT ON TABLE closer.meta_data_deletions IS 'Meta data deletion / deauthorize requests (global; ids, an HMAC of the user id and counters only).';
