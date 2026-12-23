-- identity 0008: public sign-up and the owner two-step policy (public beta, track E3 and E4; D-1682, D-1691;
-- kb/architecture/modules/identity.md §3). Forward-only.
--
-- The terms an owner accepted at sign-up (SignupInput.accepted_terms_version, the identity setting
-- current_terms_version) are kept on the membership, not the account: the terms bind the workspace, and a person who
-- owns two workspaces accepted them twice. accepted_terms_at is when; a later version shows the owner a banner until
-- POST /v1/identity/terms/accept records the new one.
--
-- two_step_required_since starts the 7-day grace of the owner two-step policy (identity setting owner_two_step =
-- required, global with a per-workspace override): set at the owner's first sign-in or GET /me under the policy while
-- two-step login is off; after the grace the owner's sessions without two-step login lose their roles until it is set
-- up. An operator's identity.reset_two_step clears it (a fresh grace, the recovery after a lost phone).
ALTER TABLE identity.memberships
  ADD COLUMN accepted_terms_version text NOT NULL DEFAULT '' CHECK (length(accepted_terms_version) <= 40),
  ADD COLUMN accepted_terms_at timestamptz,
  ADD COLUMN two_step_required_since timestamptz;

-- The sign-up waiting list (D-1691: sign-up is open to Bangladesh and Australia; everyone else, and everyone while
-- the console access list is on, leaves an address). One row per address, however often it is left; nothing public
-- reads it (POST /public/v1/identity/waitlist answers 202 for every address), operators list it with
-- identity.waitlist_list. Global like identity.users (no workspace yet), so no tenant_id and no RLS.
CREATE TABLE identity.signup_waitlist (
  email       citext PRIMARY KEY CHECK (length(email) BETWEEN 3 AND 254),
  country     text NOT NULL DEFAULT '' CHECK (length(country) <= 2),
  reason      text NOT NULL CHECK (reason IN ('country_closed', 'access_allowlist')),
  tenant_name text NOT NULL DEFAULT '' CHECK (length(tenant_name) <= 200),
  name        text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
  requests    int NOT NULL DEFAULT 1 CHECK (requests >= 1),
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
CREATE INDEX signup_waitlist_created_idx ON identity.signup_waitlist (created_at, email);
