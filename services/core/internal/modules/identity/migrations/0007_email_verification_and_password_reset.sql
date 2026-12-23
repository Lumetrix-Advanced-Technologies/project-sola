-- identity 0007: email verification, self-service password reset and the columns of the durable password lockout
-- (public beta, track E1, E2 and E6; security.md §9 "Login"; kb/architecture/modules/identity.md §3).
--
-- Sign-up opens to the public with the beta, so an address must be proven before its owner's console session is
-- accepted (API keys and shopper pages are not affected): email_verified_at is set by the link of notify template
-- email_verify, or by a password reset (the person held the mailbox). Every account that exists already was created
-- by the Owletly team or by an invitation (the dev seed, the alpha's testers and operators), so it counts as
-- verified and nothing changes for it; from now on only a self sign-up starts unverified.
ALTER TABLE identity.users
  ADD COLUMN email_verified_at timestamptz,
  -- a self-service password reset ends every other sign-in: tokens issued before this instant are refused
  ADD COLUMN sessions_not_before timestamptz,
  -- E6, the durable password lockout on the 0006 pattern: wrong passwords since password_failures_since; the 10th in
  -- 15 minutes locks password sign-in until password_locked_until (15 minutes, doubling, at most a day)
  ADD COLUMN password_failures int NOT NULL DEFAULT 0 CHECK (password_failures >= 0),
  ADD COLUMN password_failures_since timestamptz,
  ADD COLUMN password_locked_until timestamptz;
UPDATE identity.users SET email_verified_at = created_at WHERE email_verified_at IS NULL;

-- Email verification links: only the SHA-256 digest of the token is stored; a link works once, for 24 hours, for the
-- address it was sent to. Global like identity.users (a person, not a workspace), so no tenant_id and no RLS; only
-- identity reads it.
CREATE TABLE identity.email_verifications (
  id         uuid PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
  email      citext NOT NULL CHECK (length(email) BETWEEN 3 AND 254),
  token_hash text NOT NULL UNIQUE,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz
);
CREATE INDEX email_verifications_user_idx ON identity.email_verifications (user_id) WHERE used_at IS NULL;

-- Password reset links (POST /public/v1/identity/auth/forgot): the digest only, single use, 30 minutes; a newer
-- request supersedes the older links. requested_ip is kept for the audit trail of abuse reports.
CREATE TABLE identity.password_resets (
  id           uuid PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
  token_hash   text NOT NULL UNIQUE,
  requested_ip text NOT NULL DEFAULT '' CHECK (length(requested_ip) <= 64),
  created_at   timestamptz NOT NULL,
  expires_at   timestamptz NOT NULL,
  used_at      timestamptz
);
CREATE INDEX password_resets_user_idx ON identity.password_resets (user_id) WHERE used_at IS NULL;
