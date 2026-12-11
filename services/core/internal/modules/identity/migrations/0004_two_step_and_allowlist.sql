-- identity 0004: two-step login, recovery codes, the console access allow-list and one-time passwords
-- (founders' answers A-13, A-14 and A-27 of 2026-12-07; security.md §3.1).
--
-- Two-step login is TOTP (RFC 6238). The secret is sealed by platform/vault (purpose bound to the user) and never
-- returned after set-up; totp_enabled_at is NULL while a set-up is pending. totp_last_step refuses a code twice.
ALTER TABLE identity.users
  ADD COLUMN totp_secret_sealed text NOT NULL DEFAULT '',
  ADD COLUMN totp_enabled_at timestamptz,
  ADD COLUMN totp_last_step bigint NOT NULL DEFAULT 0,
  -- set when an operator or the CLI created the account (or reset its password) with a one-time password: the
  -- console asks the person to choose their own (POST /v1/identity/auth/change-password clears it)
  ADD COLUMN password_change_required boolean NOT NULL DEFAULT false;

-- Single-use recovery codes for two-step login: only SHA-256 digests bound to the user are stored. Global like
-- identity.users (a person, not a workspace), so no tenant_id and no RLS; only identity reads it.
CREATE TABLE identity.recovery_codes (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
  code_hash  text NOT NULL UNIQUE,
  created_at timestamptz NOT NULL,
  used_at    timestamptz
);
CREATE INDEX recovery_codes_user_idx ON identity.recovery_codes (user_id) WHERE used_at IS NULL;

-- The console sign-in allow-list (A-14): while it is on (identity setting access_allowlist, always on with
-- OWLETLY_ALPHA=1) only these emails and platform operators get a console session, and sign-up is closed.
-- Managed by operators (identity.access_allowlist_* actions, `owletly allowlist`). Global, no RLS.
CREATE TABLE identity.access_allowlist (
  email      citext PRIMARY KEY CHECK (length(email) BETWEEN 3 AND 254),
  note       text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
  added_by   text NOT NULL DEFAULT '' CHECK (length(added_by) <= 200),
  created_at timestamptz NOT NULL
);
