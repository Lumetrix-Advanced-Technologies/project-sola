# identity — Owletly · Identity (workspaces, people, roles, API keys, AI-assistant sign-in)

> Module id `identity` · product parent **Owletly** (`owletly`) · tier `platform` · version 0.1.0 · no dependencies
> Owner: platform team · created 2026-12-07 (the module dates from Phase 0; this page collects what was spread over
> [security.md](../security.md) §3 and [open-platform.md](../open-platform.md) §2 and §4.4) · code
> `services/core/internal/modules/identity` · SDK `packages/sdk/src/modules/identity.ts`, `developer.ts`
> Decisions: A-13, A-14 (operators with two-step login, the console access list), NEW-18 (D-1080, API-key policy),
> NEW-27 (D-1109, AI-assistant sign-in), P3-13 (D-1098, one company BIN field)

## 1. Purpose

identity knows who is calling: workspaces (tenants), people and their memberships with roles, the platform operators,
API keys and the AI assistants an owner connected. It provides the request authenticator every other module relies on
(`httpx.Authenticator`), the role → permission map built from every module's manifest, and the ports
`contracts.Workspace`, `contracts.WorkspaceMembers` (§10), `contracts.APIKeyDirectory`, `contracts.IdentitySealedSecrets` and the API-key resolution the MCP
server uses (`APIKeyScopesFunc`). It is platform tier: it may read across workspaces (sign-in, key resolution).
`contracts.Workspace` also counts `seats` for billing's warn-first limits (`contracts.UsageCounter`, `usage.go`: memberships not
disabled; [billing.md](billing.md) §3.11.8, 2026-12-11).

## 2. API

| Surface | Routes |
|---|---|
| public `/public/v1/identity` | `POST /auth/login` (password; answers a two-step challenge when TOTP is on), `POST /auth/mfa`, `POST /auth/signup` (since 2026-12-23 answers no token until the address is confirmed; 202 to the waiting list while the access list is on; open to `signup_countries` only), `GET /signup` (what the sign-up page may offer), `POST /waitlist` (beta E3), the emailed links `POST /auth/verify-email`, `POST /auth/resend-verification`, `POST /auth/forgot`, `POST /auth/reset` (beta E1, E2) |
| session `/v1/identity` | `GET /me`, `GET /roles`, `POST /auth/switch-tenant`, `POST /auth/logout`, `POST /auth/change-password`, two-step `GET /mfa`, `POST /mfa/totp/setup \| enable \| disable`, `POST /mfa/recovery-codes` |
| workspace `/v1/identity` (RBAC) | `GET/POST /users`, `PATCH /users/{id}` (since 2026-12-24 with `branch_ids`; §8), `GET/POST /api-keys` (`branch_ids` limits a key; §8), `DELETE /api-keys/{id}`, `GET/PATCH /company`, the consent screen `GET/POST /oauth/requests/{id}`, `POST /terms/accept` (no permission: an owner whose roles the two-step policy withholds can still accept; beta E3), `GET /audit` (the workspace's activity log for owners and admins who are people; beta E17) |
| root (OAuth 2.1, open-platform.md §4.4) | `GET /.well-known/oauth-authorization-server`, `POST /oauth/register`, `GET /oauth/authorize`, `POST /oauth/token`, `POST /oauth/revoke` |

## 3. Rules

* **Sessions** are 12-hour JWTs; every request re-checks the person and membership (cached 30 s), so disabling,
  removal, a role change or leaving the access list takes effect within 30 seconds.
* **Suspended workspaces** get no session (`usable()` needs an active workspace; the platform guard would refuse every
  `/v1` route anyway). Since 2026-12-12 (BUG-0438) the workspace's **owner** is answered 403 `tenant_suspended` with
  `workspace` and, when billing suspended it for non-payment, where to pay — `pay_url`, `pay_via`, `invoice_number`,
  `amount` from billing's optional `contracts.SuspendedPayLink` (the link of the suspension notice) — at login, after the
  two-step code and on switch-tenant; still no token. An operator suspension has no link; other members keep
  `no_workspace` / `not_a_member`. Counted as `identity_logins_total{result="tenant_suspended"}`. An owner who also has
  an active workspace signs in to that one, so the session (login, two-step, switch-tenant, sign-up) and `GET /me`
  carry `suspended_workspaces` (id, slug, name, roles of each suspended workspace the person owns; never in `tenants`):
  the console lists them in the workspace switcher and in a shell notice, and choosing one calls switch-tenant, whose
  403 carries the pay link (`apps/console/src/shell/SuspendedWorkspace.tsx`). A session issued before the suspension
  stays valid but reaches nothing (the guard refuses its `/me` and switch-tenant too), so the console's billing banner
  and switcher end it with "Sign in again" (`useSignInAgain`), and the new sign-in answers as above. An owner whose
  workspaces are all suspended and who signs in without `tenant_slug` (the console never sends one) is told about the
  oldest one billing can link a payment for, else the oldest; every such 403 also carries `suspended_workspaces` (the
  same shape as the session's) so a sign-in by slug can reach each one (BUG-0987, 2026-12-18). Every refusal of a
  non-active workspace by identity names it in `workspace`, a platform admin's support access included (no pay link:
  only the owner pays); only the platform guard refuses without one, which the console reads as "this session's own
  workspace was suspended" (BUG-0988, 2026-12-18).
* **One-time passwords** (operator reset, invitation, tester workspace, `owletly admin create`) set
  `password_change_required`; until changed, the session reaches only `/me`, change-password and logout (403
  `password_change_required` elsewhere, ops included). 2026-12-07.
* **Email verification** (beta E1, 2026-12-23): a self sign-up starts with `users.email_verified_at` null and gets no
  token: notify template `email_verify` carries a link to the console's `/verify?token=…` (256 random bits; only the
  SHA-256 digest is stored in `identity.email_verifications`, 24 hours, once, a newer link retires the older ones).
  Until `POST /public/v1/identity/auth/verify-email` is called with it, an **owner** gets no console session: sign-in
  answers 403 `email_unverified` (the password was right, so the account is named) and the authenticator refuses a
  token minted anyway with 401 `email_unverified`; staff and operators are never unverified (an inviter or the Owletly
  team vouches for the address and the one-time password reaches only that mailbox: `insertUser` sets the stamp), API
  keys and shopper pages never pass through this check. Verifying is audited (`identity.email.verified`) and drops the
  cached principal state so a refused session works at once. `POST /auth/resend-verification` sends a fresh link to an
  account that exists and is unconfirmed. An operator can vouch for an address the link never reached (ops action
  `identity.verify_email`, dangerous, global: the same stamp and audit, the open links retired) — support's path, and
  the E2E suite's, which has no mailbox (`e.SignUp`). Migration 0007 stamps every existing account verified (all were made by the
  team or by invitation). A build without a notifications module cannot send the link, so there a sign-up is verified
  at once, as before; production always has notify. `GET /me` and the session carry `user.email_verified`; the
  sign-up answer carries `email_verification_required`. Counted as `identity_logins_total{result="email_unverified"}`.
* **Self-service password reset** (beta E2, 2026-12-23): `POST /public/v1/identity/auth/forgot` answers 202
  `{accepted:true}` for every address **before any lookup** (the lookup and the sending run in the background, so the
  answer's timing says nothing about the account); an enabled account is emailed `password_reset_request` with a link
  to `/reset?token=…` (digest in `identity.password_resets`, 30 minutes, single use, a newer request supersedes the
  older link, the client address kept for abuse reports) and the request is audited (`identity.password.reset_requested`).
  `POST /auth/reset` with the token and a password that meets `password_min_length` sets the password, writes
  `users.sessions_not_before` (every token issued before that second is refused with 401 `session_revoked`; the
  authenticator compares the token's `iat`, cached states are dropped), clears `password_change_required`, stamps the
  address verified, zeroes the E6 lockout counters, audits `identity.password.reset_self` and emails `password_changed`;
  a spent, expired, superseded or malformed token answers 401 `invalid_token`; the answer is `Cache-Control: no-store`
  (`httpx.NoReplay`). `/forgot` and `/resend-verification` each allow **3 requests an hour per address and 3 per
  client address** (429 `rate_limited` with `Retry-After`), counted whether or not the account exists; a disabled
  account is told nothing. The link tokens are the secret: notify keeps them in the stored copy of a queued message
  (`contracts.Notifier` has no redacting path; reported for notify to close).
* **Durable password lockout** (beta E6, 2026-12-23; `lockout.go`, on the 0006 pattern): wrong passwords are counted
  per account in `identity.users` (`password_failures`, `password_failures_since`, `password_locked_until`), so
  neither the per-minute bucket in Redis nor a cache restart forgets them. The 10th within 15 minutes of the first
  locks password sign-in for 15 minutes; after a lock ends, every further wrong password locks again for twice as long,
  up to a day. While locked, every sign-in with that address answers `429 account_locked` with `Retry-After` **before
  the password is looked at** (a right password is not told apart from a wrong one and nothing counts meanwhile), so
  the answer names the account — like `two_step_locked` and `email_unverified` do — at the price of ten wrong passwords,
  one email and an alert. The holder is emailed once per series (notify `account_locked`, on the first lock), each lock
  is audited (`identity.password.locked`, system actor, no workspace: the account is global), metered
  (`identity_logins_total{result="password_lockout"}`, refusals `password_locked_out`). A series ends with a right
  password, a password reset (the emailed link, or an operator's `identity.reset_password` — the way a lock is lifted
  for a person who cannot wait; `store.setPassword` zeroes the counters, so a self-service change does too), or a day
  of quiet after the last lock ended; below the threshold the 15-minute window from the first wrong password applies.
  A vmalert rule mirroring `TwoStepLockout` on `result="password_lockout"` belongs in
  `deploy/prod/monitoring/vmalert/rules/owletly.yml` (deploy track).
* **The workspace's activity log** (beta E17, 2026-12-23; `auditlog.go`): `GET /v1/identity/audit` lists the rows of
  `platform.audit_log` that carry the session's `tenant_id`, newest first, with cursor pagination (`limit` ≤ 200) and
  the filters `actor` (an actor id: a member's user id, an API key's id) and `action` (a key or its prefix,
  `^[a-z0-9_.]{1,80}$`; 400 otherwise), reusing `audit.Logger.Query`. Owners and admins who are people only (403
  `owner_or_admin_required`; API keys and assistants 403 `user_required`): a role check in the handler rather than a
  new permission, because rbac grants every `*.read` key to the viewer role and the platform's `ReadExempt` list is
  not identity's to edit. The projection is `id, at, actor{type,id,name}, action, resource, resource_id`: no
  `before`/`after` (payloads hold emails, phones and addresses), no client `ip`, no `request_id`; an operator
  (`platform_admin`) is shown as "Owletly support" with an empty id. `platform.audit_log` has no RLS (a platform
  table with a nullable `tenant_id`), so the scope is the WHERE clause on the principal's tenant and a `tenant_id`
  parameter is ignored. Console: Settings → Activity (`apps/console/src/pages/settings/ActivityPage.tsx`): who (members
  and keys named from the Team and API-key lists, "Owletly support", "Automatic"), what in plain words
  (`describeAction`), area, resource, Load more, filters by member or key and by area (module prefix).
* **Public sign-up** (beta E3, 2026-12-23; D-1691, D-1677). `GET /public/v1/identity/signup` tells the console's
  `/signup` page what it may offer — `open` (`allow_self_signup`), `invite_only` (the access list is on), the
  `countries` sign-up is open to (identity setting `signup_countries`, default `BD` and `AU`), the `terms_version` to
  accept (`current_terms_version`) and the password rule; nothing in it is about an account. A sign-up from any other
  country answers 403 `signup_country_closed` with `countries`, and the console shows the waiting-list panel instead:
  `POST /public/v1/identity/waitlist` (email, optional country, business name and name) stores one row per address in
  `identity.signup_waitlist` (reason `country_closed`) and answers 202 for **every** address before anything is
  written (the row is written in the background; 3 requests an hour per address and per client address, 429 with
  `Retry-After`; a malformed address or an unknown country answers 400). **The access list stays the master switch**:
  while it is on a sign-up still validates the body, then answers 202 `{accepted, waitlisted, reason: "access_allowlist"}`
  and the address joins the same list — nothing is created, no account is looked up, so an existing account's address
  gets the same answer. `allow_self_signup=false` still answers 403 `signup_disabled`. Operators see the list with
  `identity.waitlist_list` (oldest first, with the open countries) and prune it with `identity.waitlist_remove`
  (audited `identity.waitlist.removed`). `SignupInput.accepted_terms_version` is **required and must equal the version
  in force** while `current_terms_version` is set (400 with the field error `required` or `terms_version_outdated` and
  `current_terms_version` in the problem, so the console reloads the terms and asks for the tick again); it is kept on
  the owner's **membership** (`accepted_terms_version`, `accepted_terms_at`: the terms bind the workspace, and an owner
  of two workspaces accepted them twice), audited as `identity.terms.accepted` and named in `identity.tenant.signed_up`.
  With no version in force (dev, the alpha) the field is optional and nothing is asked: the go-live sets the version.
  **An address that has an account already is never refused** (review of E3): the sign-up answers exactly what a new
  one gets — 201, no token, `email_verification_required`, the workspace and owner as asked for under fresh ids
  nothing was created with — so `POST /auth/signup` never says whether an address has an account (the slug is
  checked **before** the address, so 409 `slug_taken` comes the same way for both; slugs are public). Nothing is
  created; the holder is emailed notify `signup_existing_account` ("someone tried to create a workspace with your
  address; sign in, or use Forgot your password") with a plain link to the sign-in page, never into the account,
  limited like the recovery routes (3 an hour per address and per client) and silently, since the answer has gone;
  the attempt is audited on the account as `identity.signup.address_in_use` (`notified` false when limited or the
  account is disabled) and counted as `identity_logins_total{result="signup_address_in_use"}`. The console's inbox
  screen tells both kinds of person to look at the email. Only a build without a notifications module (module tests,
  a reduced build), where nobody can be told, still answers 409 `email_taken`; production always has notify.
  `GET /me` carries `terms` (`current_version`, `accepted_version`, `accepted_at`, `acceptance_required`); after a
  version change the owner — never the staff, who were invited under the terms — sees the first-login banner until
  `POST /v1/identity/terms/accept {version}` records the new version (400 `terms_version_outdated` for an old one, 409
  `terms_not_versioned` with none in force, 403 for an API key). Counted as
  `identity_logins_total{result="signup_country_closed" | "signup_waitlisted" | "signup_address_in_use"}`. Console: `apps/console/src/pages/SignupPage.tsx`
  (business name, a workspace address suggested from it, the country from the open packs or "Another country", the
  owner's name, email and password, the terms and privacy checkbox naming the version with links to the site's
  `/legal/terms` and `/legal/privacy`; the inbox screen after; the waiting list for a closed country or while
  invite-only; "Sign-up is closed" when off), the sign-in page's "Create your workspace" link, and the shell's
  `TermsBanner` (`apps/console/src/shell/PolicyBanners.tsx`).
* **Owner two-step policy** (beta E4, 2026-12-23; D-1682). Identity setting `owner_two_step` is `optional` (the
  default: the console prompts owners without two-step login strongly, dismissible per tab) or `required`; **global
  with a per-workspace override** (the settings store merges the layers, so an operator requires it for one workspace
  or for all; a workspace `null` falls back to the defaults, `Reset` to the global value). Under `required`, an owner
  whose two-step login is off gets a **7-day grace** from the first sign-in or `GET /me` under the policy
  (`memberships.two_step_required_since`; the console shows the dated banner), after which the authenticator
  **withholds the roles of every owner session without two-step login** in that workspace — an account that never set
  it up, or an older password-only session of one that did — so every permission-guarded route answers 403
  `permission_denied` while `GET /me`, the two-step set-up routes, change-password, switch-tenant and sign-out (none
  carry a permission) still answer; the console shows the gate with the set-up card in the page's place, and the
  two-step session the set-up answers opens everything again. `GET /me` carries `owner_two_step` (`policy`,
  `required`, `grace_until`, `enforced`, `session_mfa`) for owners only; `GET /mfa` reports `required` for them as it
  does for operators, and `POST /mfa/totp/disable` answers 409 `two_step_required` while a workspace they own requires
  it. Staff, API keys and an operator's support access are untouched. The recovery after a lost phone is the
  operator's `identity.reset_two_step`, which now also **restarts the grace** (`grace_restarted: true`) so the person
  sets it up again against an open console; flipping the policy off and on again does not restart a grace. The
  withholding answers `permission_denied` rather than a dedicated `mfa_required` because the route-level gate lives in
  `httpx.RequireAuth` (platform), which identity does not touch; a `Principal.OwnerMFARequired` flag there would let
  the API say `mfa_required` as it does for operators (reported for the platform).
* **Operators** need two-step login (TOTP) for ops and support access while `OWLETLY_OPERATOR_MFA=required`; at most
  `OWLETLY_OPS_MAX_ADMINS` (3); the access list (A-14) admits only listed emails and operators to the console.
* **Wrong two-step codes** (review 2026-12-08) are counted per account in `identity.users` (sign-in, switching it off,
  new recovery codes): the 10th within a week locks two-step sign-in for 15 minutes, doubling per further wrong code up
  to a day — `429 two_step_locked` with `Retry-After`, no new challenge, even a correct code refused; the holder is
  emailed once per window (notify `two_step_locked`), each lock audited (`identity.two_step.locked`), metered
  (`identity_logins_total{result="mfa_lockout"}`) and alerted (`TwoStepLockout`); a correct code clears the count and
  `identity.reset_two_step` lifts a lock. That operator reset emails the person a security notice through
  `contracts.Invitations` (kind `two_step_reset`, no password; BUG-0852) when two-step login was on, and reports
  `notice_sent` so the operator knows whether to tell them another way.
* **API keys** (`owletly_sk_`, SHA-256-hashed, shown once): roles say what, scopes where (`read`, `write`,
  `webhooks:manage`, `mcp:read`, `mcp:write`); a key creates keys only within its own power. **NEW-18:** Sales by
  default, no full-access keys (every scope at once, or an assistant key with the owner role: 422), existing ones
  re-issued by `identity.reissue_full_access_keys`. **A key stops with its creator's access** — disabled, removed, or
  off the access list while it is on — and never does more than the creator may do now (REST and MCP).
* **AI assistants** sign in with OAuth 2.1 (authorization code + PKCE S256, dynamic registration or a client metadata
  document, RFC 8707 resource = the MCP server, RFC 9207 `iss`, rotated refresh tokens, RFC 7009 revocation). The
  approval is a **grant**: an API-key row without a secret (`kind: "oauth"`), revoked in the console like a key.
* **Where the links go (2026-12-28, hosting-topology WEB-4).** The consent redirect opens the oauth `consent_url`
  setting, else the console's origin (config `ConsoleBaseURL`: `OWLETLY_CONSOLE_URL`, else `app.` of the checkout's
  domain); the e-mailed verification, password reset, invitation and closure links use notify's `console_url`, else the
  same origin. Before, the consent screen had its own guess (`pay.` → `app.`, else the first credential CORS origin);
  without `OWLETLY_CONSOLE_URL` a production server still takes the first credential CORS origin before the `app.`
  guess (config `ConsoleBaseURL`). With `OWLETLY_CONSOLE_URL` set, an `oauth.consent_url` on another origin (set by
  hand before the console moved) degrades identity's health (`stale_console_urls`).
* **Console (apps/console, 2026-12-08).** The consent screen is `/oauth/consent?request=…` (signed in, outside the
  console frame, `apps/console/src/pages/OAuthConsent.tsx`): who asks (a self-registered client is said to be
  unverified; a metadata-document client shows its domain), the workspace it will act in, where it returns (a return to
  this computer is warned about), Look / Look and act (acting ticks looking), the role it acts as (Sales by default,
  Viewer suggested for look-only, never Owner: 422 `assistant_key_owner_refused` in words), then Allow or Deny sends the
  browser back to the assistant; an expired request or a role that cannot connect assistants says what to do; the
  server's notes are shown only where the screen does not already say them. Developer → API keys: a new key acts as
  Sales by default, the preset picks its default role, the full-access refusal is explained before sending, keys to
  re-issue are flagged and connected assistants are listed with Disconnect (`modules/developer`); Developer → MCP lists
  assistant orders above the confirmation amount for a person to confirm or reject (`components/McpConfirmations.tsx`).
* **Company BIN**: one field, kept by books (`PATCH /v1/books/company`); identity's `GET /company` shows it
  (`bin_source: "books"`) and refuses a different `bin_vat_reg_no` (422 `bin_managed_in_books`). P3-13, 2026-12-07.

## 4. Control plane (manifest)

| Kind | Key | |
|---|---|---|
| Flag | `identity.api_keys` (on) | API keys and connected assistants of a workspace |
| Flag | `identity.oauth` (on) | AI-assistant sign-in (global and per workspace) |
| Settings | `allow_self_signup`, `session_ttl_hours` 12, `password_min_length` 10, `access_allowlist`, `oauth.*` (global: token lifetimes, registration, metadata documents, consent URL, registrations per address), `signup_countries` `["BD","AU"]` (global), `current_terms_version` `""` (global), `owner_two_step` `optional` (global with a workspace override) | |
| Actions | `identity.revoke_all_api_keys`, `identity.disable_user`, `identity.reset_password`, `identity.access_allowlist_add \| remove \| list`, `identity.create_platform_admin`, `identity.list_platform_admins`, `identity.reset_two_step` (restarts the owner two-step grace), `identity.reissue_full_access_keys`, `identity.oauth_clients`, `identity.oauth_block_client`, `identity.waitlist_list \| remove` | |
| Job | `identity.oauth_prune` (hourly) | spent codes, old tokens, unused dynamic clients |
| Live gates | `identity.operators_two_step` (blocking), `identity.no_full_access_keys` (reported) | `owletly alpha status / graduate` |

## 5. Data

`identity.users`, `recovery_codes`, `access_allowlist`, `oauth_clients`, `email_verifications`, `password_resets`,
`signup_waitlist` are global (no tenant; only identity reads them). `identity.memberships` (since 0008 also
`accepted_terms_version`, `accepted_terms_at`, `two_step_required_since`), `membership_branches` (0022, §8), `companies`, `api_keys` (0022: `branch_ids`), `oauth_codes`, `oauth_tokens` are tenant rows with forced RLS.
Migrations: 0001 schema, 0002 key scopes, 0003 keys created by keys, 0004 two-step login and the access list, 0005 OAuth
and the key policy (2026-12-07), 0006 the wrong-code count and lock (2026-12-08), 0007 email verification, password reset links, `sessions_not_before`
and the E6 lockout columns `password_failures`, `password_failures_since`, `password_locked_until` (2026-12-23; every
existing account stamped verified; the lockout itself is `lockout.go`, no further migration), 0008 the membership's terms columns and two-step grace and the sign-up waiting
list (2026-12-23, beta E3 and E4), 0022 `membership_branches` and `api_keys.branch_ids` (2026-12-24, public beta B2; §8).

## 6. Tests

`TestLoginMeAndAPIKeys`, `TestPlatformAdminAndRoles`, `TestInviteUpdateAndOwnerRules`, `TestSignup`, `TestOpsActions`,
`TestAPIKeyScopesAreEnforced`, `TestAPIKeyCreatorRBAC`, `TestAPIKeyCannotMintBroaderKey`, `TestAPIKeySecretIsNotKeptForReplay`,
`TestTwoStepLogin`, `TestTwoStepLoginLocksAfterRepeatedWrongCodes`, `TestOperatorsNeedTwoStepLogin`, `TestAccessAllowlist`, `TestAlphaForcesTheAccessList`,
`TestCreatePlatformAdmin`, `TestTwoStepSecretsAreRewrapped`; 2026-12-07: `TestAPIKeyPolicyNEW18`,
`TestAPIKeyFollowsItsCreatorOnREST`, `TestOneTimePasswordMustBeChanged`, `TestCompanyBINComesFromBooks`,
`TestOAuthAuthorizationServer`, `TestOAuthAuthorizeIsNotAnOpenRedirect` (2026-12-28: errors before consent show a page, never an automatic redirect), `TestOAuthFollowsTheApproverAndTheSwitches`, `TestOAuthClientMetadataDocument`,
`TestOAuthTablesAreIsolated`; connect `TestMCPWithOAuth`, `TestMCPConfirmationAboveAmount`; 2026-12-12:
`TestSuspendedOwnerIsToldWhereToPay` (BUG-0438; billing's `TestSuspendedOwnerSignInGetsThePayLink` with real billing);
2026-12-13: `TestUserCreatedEventCarriesNoPII` (BUG-0422), `TestResetTwoStepTellsThePerson` (BUG-0852; notify's
`TestTwoStepResetNoticeThroughIdentity` with real notify); 2026-12-23 (beta E1, E2): `TestSignupNeedsEmailVerification`,
`TestForgotAndResetPassword`, `TestRecoveryRoutesAreLimited`, `TestRecoveryAnswersDoNotDependOnTheAccount` (the answer
arrives with the mail path stuck), `TestConsoleOrigin`, `TestLinkTokens`; console `ForgotPage`, `ResetPage`,
`VerifyPage` and `LoginPage` tests; SDK `identity email verification and password reset`; 2026-12-23 (beta E3, E4):
`TestSignupTermsVersion`, `TestSignupCountriesAndWaitlist`, `TestSignupWhileInviteOnlyJoinsTheWaitlist`,
`TestOwnerTwoStepPolicy` (`TestAccessAllowlist` and `TestSignupCountry` follow the new answers); console `SignupPage`
and `PolicyBanners` tests; SDK `identity public sign-up`; 2026-12-23 (beta E6, E17):
`TestPasswordSignInLocksAfterRepeatedWrongPasswords`, `TestPasswordLockDurations`, `TestWorkspaceActivityLog` (own
rows only, a `tenant_id` parameter ignored, the other workspace's owner sees only theirs, no payload, address, request
id or operator name in the body, pagination, filters, admin yes / sales, API key no); console `ActivityPage` tests;
SDK `identity activity log`; 2026-12-24 (public beta B2, §8): `TestBranchScopedMembers` (branches on the session and
`/me`, owners and admins never narrowed, a promotion drops the branches, a branch manager sees and shapes the staff of
their branches only and grants branch roles only), `TestBranchScopedAPIKeys` (a key's limit on its principal, no key
reaching further than its parent, the creator's current branches narrowing every key they made, a key whose creator
lost its branches reaches none); platform `TestBranchScope` (the helper), rbac `TestBranchRoles`; the isolation tests
of each surface are listed in stock.md §11, sales.md, books.md and pulse.md (`TestBranchScoped*Isolation`); console
`TeamPage` and `shell/branch` tests; SDK `identity branch-scoped roles`.

## 7. Privacy requests (beta E7, 2026-12-23)

`export.go` and `close.go` hold the owners' two requests about the workspace itself — "Export my workspace" (one a
day, a streamed per-module CSV archive in a large object, a signed 24-hour link) and "Close workspace" (emailed
confirmation, 30-day schedule, the purge on the owner connection keeping Owletly's billing records) — the public link
routes, the jobs `identity.workspace_export`, `identity.privacy_expire_exports` and `identity.privacy_purge_due`, and
the operators' port `contracts.PrivacyOps` (ops Privacy page). Migrations `0020_privacy_requests.sql` and
`0021_closure_members.sql` (numbered apart from the 0007+ beta sequence so the two tracks could land in either order;
the runner applies by version, gaps included). An export never contains `notify.messages` (the stored emails carry the
capability links of §3). The design and the audit actions: [security.md §6.7](../security.md#67-privacy-requests-as-built-beta-e7-2026-12-23);
the operators' procedure: [runbooks/privacy.md](../../runbooks/privacy.md). Routes: `GET /v1/identity/privacy`,
`POST /v1/identity/privacy/exports`, `POST|DELETE /v1/identity/privacy/closure`,
`GET /public/v1/identity/privacy/exports/{id}/download?exp=&sig=`, `POST /public/v1/identity/privacy/closure/confirm`.

## 8. Branch scoping (public beta, track B2, 2026-12-24)

Branches are stock's entity ([stock.md](stock.md) §3; B1 put `branch_id` on warehouses, operations, orders, journal
entries and lines and the order economics). B2 lets a membership be **narrowed to branches** so a shop's staff see
and write only their shop.

* **Data.** `identity.membership_branches (tenant_id, membership_id, branch_id)`: the branches a membership is
  narrowed to; **no rows = every branch**. `identity.api_keys.branch_ids uuid[]`: a key's own limit (NULL = every
  branch). The branch ids point at `stock.branches` without a foreign key (another schema): identity checks them
  through stock's `contracts.Branches` port when stock is registered (unknown → 400 on `branch_ids`, archived → 422
  `branch_archived`); an archived branch leaves an assignment in place.
* **Who is scoped.** A member whose membership has rows and whose roles include neither `owner` nor `admin`
  (`rbac.BranchUnscoped`). Owners and admins are never narrowed: branches named for them are refused (422
  `branch_scope_not_applicable`) and a promotion to owner or admin that names no `branch_ids` drops the rows. Any
  role may be scoped (a scoped `sales` or `warehouse` member is fine); the two **branch roles** were added for it:
  `branch_manager` (everything a branch does — stock and its transfers, orders and returns, the counter (owlERP
  POS, `pos.*`, since track B3), customers, dispatch, the branch's staff through `identity.user.*`, the autopilot's
  policies of its branches (`pilot.policy.manage`, track C3, [pilot.md](pilot.md) §6) — plus every read, minus the workspace's
  knobs: prices, module settings, billing, ownership, API keys) and `cashier` (the counter: `pos.read`, `pos.sell`, `pos.return`, `pos.session.manage` —
  not `pos.register.manage`: whether a register sells past its stock and which methods it takes are the manager's,
  [pos.md](pos.md) — `stock.read`, `sales.read`, `crm.read` and **not** the viewer rule: a cashier sees no books, ad
  spend or members). The catalogue is
  `platform/rbac`; `GET /roles` lists nine roles.
* **The principal.** The authenticator puts the membership's branches on `Principal.BranchIDs` (nil = every branch)
  from the same cached state as the roles, so an assignment takes effect within 30 s. An API key carries its own
  limit **narrowed to its creator's current branches** on every use (a key never reaches a branch the person who
  made it cannot; a key whose creator lost every branch reaches none: every list — the members list, branches and
  warehouses included — answers 403 rather than an empty page).
  JWTs carry no branches in production (the `br` claim exists for module tests through `testkit.BranchToken`;
  identity ignores it).
* **The one helper.** `httpx.BranchScope` (`Principal.BranchScope()`, `httpx.BranchScopeFrom(ctx)`): `Narrow` for
  lists (the caller's `?branch_id` is checked, nothing asked = the scope's branches), `Check` for every get and write
  (the row's branch), `One` for single-branch figures (the lone branch unasked; several → 403 with `branch_ids` to
  choose from), `RequireUnscoped` for figures with no branch form. Every refusal is **403 `branch_forbidden`**. Jobs
  and event handlers have no principal and see every branch. Where it is applied: stock branches (list, get, edit;
  opening a branch, moving the default or archiving one needs an unscoped caller: which branches exist and which
  is the default are the workspace's to decide), warehouses, operations and moves (the operation's branch, after
  the warehouse rule decided it, rolls back a receipt into another branch's warehouse); sales orders — in the
  store's order loaders, so every path (get, by number, idempotent replay, edit, transition, return, payment) is
  covered — a new order's resolved branch (checked before the crm contact is touched, so a refused order changes
  nothing) and the dashboard (`GET /stats`: `Narrow`, `?branch_id`, `branch_ids` in the answer); books entries
  (list, get), manual postings and reversals (the entry's branch, the default one unnamed), the profit and loss
  (`One`), and the company-wide statements (trial balance, balance sheet, general ledger, summary, aged, VAT,
  integrity: `RequireUnscoped`); sales returns (`Check` on the single read, `Narrow` on the list, since the B2
  review of 2026-12-24); pulse order economics (`Narrow`) and the overview (`One`); stock's branch transfers (B6:
  either side reads, the destination requests and receives, the source dispatches) and branch prices and promotions
  (B7); owlERP POS (B3 to B5: registers, sessions, cash movements, sales, returns, receipts and the catalogue `Check`
  the register's branch, every list and the POS day `Narrow`; a cashier sells only at a register of their branch,
  [pos.md](pos.md) §5); shield's assessments, verifications (and the review queue's count), voice calls and advance
  payments (`Narrow` on the lists, `Check` on the single reads and an order's shield view, by the order's branch kept
  on shield's rows, else asked of sales as the caller for a single read; a row not yet labelled is left out of a
  scoped caller's lists; BUG-1460) and its dashboard and calibration
  (`GET /v1/shield/stats`, `/calibration`: `RequireUnscoped`, BUG-1502; the console does not ask for them for a scoped
  member and hides the Calibration tab; [shield.md](shield.md)). Not yet branch-aware (workspace-wide for every reader
  who holds the permission): products, prices, quants and stock levels, stock locations (`GET /stock/locations`),
  purchase orders, books invoices, their print and payments, shield dispatch, pulse campaigns and attribution, crm.
  Workspace-wide by design: shield's customer reports (`GET /v1/shield/blacklist`: one active report per phone
  number for the whole workspace, weighing on every branch's orders from that number, like crm's contacts).
* **Staff of own branch.** A branch-scoped caller with `identity.user.*` lists only members narrowed to branches
  within their own (never owners, admins or members without branches), changes only those, and may grant only
  `branch_manager`, `cashier`, `sales`, `warehouse`, `viewer`; every member they invite or change must keep at least
  one branch within theirs (403 `branch_forbidden` / `permission_denied` otherwise). Keys: a scoped member must
  limit a key to their branches; a key limited to branches mints keys within them only.
* **Console.** Settings → Team (`/settings/team`) lists members with roles and, once the workspace has a second
  branch, their branches, with an assign dialog (a branch manager ticks their own only). The shell's **branch
  switcher** (topbar, next to the workspace) is how a scoped member moves between their outlets and a workspace-wide
  filter for everyone else; the branch pickers of orders, moves, order economics and the profit and loss share its
  selection (`shell/branch.ts`: the URL's `?branch=` wins while present). `GET /me` carries `branch_ids`.
* **Events.** `identity.membership.created / updated` and `identity.api_key.created` carry `branch_ids`
  ([event-catalog.md](../event-catalog.md)).

## 9. Agent principals (public beta, track C2, 2026-12-25)

The owner-controlled autopilot ([pilot.md](pilot.md), [ADR-0030](../../adr/0030-agent-runtime-and-owner-policies.md))
acts as an **agent principal**, which identity provides through `contracts.AgentPrincipals` (`agents.go`).

* **Data.** A row of `identity.api_keys` with `agent = 'pilot'` (migration 0023), named `pilot@<workspace slug>`,
  prefix `owletly_agent`, `agent_permissions` (exactly what it holds) and `agent_updated_at`. It has **no usable
  secret** (`key_hash` is `agent:` + a random digest nobody holds; `resolveKey` refuses the row anyway), **no role**,
  no OAuth client and no parent key (CHECK `api_keys_agent_shape`), and at most one is active per workspace and agent
  (unique partial index).
* **Sync** (`SyncAgent`, called by pilot when an action is switched on or off): the permissions must be declared and
  not owner-only (`identity.owner.*`, `billing.manage`: 422), and the person on whose behalf it is synced must hold each
  of them now (403 `permission_denied`). That person becomes the principal's **giver** (`created_by`: every sync by a
  person rewrites it, an operator tool's sync keeps it, and pilot's sync back after a rolled-back policy write puts
  back the giver it replaced, `AgentSync.Giver`, unchecked since resolution narrows to the giver anyway), so a
  principal whose giver left works again once a current owner or admin syncs it, and a later owner's action is not cut
  back to the first giver's role. The active principal
  is updated in place when its permissions or its giver change (`identity.agent.permissions_changed`, before and after,
  with `given_by`); with none active a new one is created (`identity.agent.created`, the `identity.api_key.created`
  event with `kind: "agent"`). Nothing enabled and no principal: none is created.
* **Resolution** (`ActiveAgent`, before every action): its permissions narrowed to its giver's current role
  permissions, and `branch_ids` its giver's current branches (B2, `keyBranches`: never a branch the giver cannot reach;
  pilot puts them on the REST principal); 409 `agent_not_set_up`, 403 `agent_revoked`, 403 `agent_creator_lost_access`
  (the giver left, was disabled or taken off the access list). `LatestAgent` returns the newest, active or revoked,
  with its stored permissions and its giver's branches.
* **Keys page.** `GET /v1/identity/api-keys` lists it with `kind: "agent"`, `agent` and `agent_permissions`; revoking
  it (`DELETE /v1/identity/api-keys/{id}`, also `identity.revoke_all_api_keys`) stops the autopilot at once, and a
  revoked principal is never revived: the next sync creates a new one with a new id.
* **Audit.** pilot builds the REST principal with `Agent = "pilot"`, so the rows its calls write carry actor type
  `agent` (`agent:<id>`) and request id `pilot:<proposal id>`. Tests: `agents_integration_test.go`
  (`TestAgentPrincipals`, `TestAgentPrincipalFollowsItsGiver`).

## 10. Workspace members by id or role (public beta, track C5, 2026-12-25)

`contracts.WorkspaceMembers` (`workspace.go`) answers who the active members of a workspace are — membership and account
not disabled — with their roles and branches (owners and admins: every branch): `Member(tenant, user)` (ok false for a
member of another workspace, a disabled one or nobody) and `MembersWithRole(tenant, roles…)`, oldest membership first.
notify uses it to reach one member who is not an owner (`Audience: user`, an admin approver), and pilot to find the
approvers of an approval (owners and admins) and to check a link's approver when the link is used. Never a password
or a phone number. Test: `workspace_test.go` (`TestWorkspaceMembersByIDAndRole`).
