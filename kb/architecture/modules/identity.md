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
`contracts.Workspace`, `contracts.APIKeyDirectory`, `contracts.IdentitySealedSecrets` and the API-key resolution the MCP
server uses (`APIKeyScopesFunc`). It is platform tier: it may read across workspaces (sign-in, key resolution).
`contracts.Workspace` also counts `seats` for billing's warn-first limits (`contracts.UsageCounter`, `usage.go`: memberships not
disabled; [billing.md](billing.md) §3.11.8, 2026-12-11).

## 2. API

| Surface | Routes |
|---|---|
| public `/public/v1/identity` | `POST /auth/login` (password; answers a two-step challenge when TOTP is on), `POST /auth/mfa`, `POST /auth/signup` (closed while the access list is on) |
| session `/v1/identity` | `GET /me`, `GET /roles`, `POST /auth/switch-tenant`, `POST /auth/logout`, `POST /auth/change-password`, two-step `GET /mfa`, `POST /mfa/totp/setup \| enable \| disable`, `POST /mfa/recovery-codes` |
| workspace `/v1/identity` (RBAC) | `GET/POST /users`, `PATCH /users/{id}`, `GET/POST /api-keys`, `DELETE /api-keys/{id}`, `GET/PATCH /company`, the consent screen `GET/POST /oauth/requests/{id}` |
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
| Settings | `allow_self_signup`, `session_ttl_hours` 12, `password_min_length` 10, `access_allowlist`, `oauth.*` (global: token lifetimes, registration, metadata documents, consent URL, registrations per address) | |
| Actions | `identity.revoke_all_api_keys`, `identity.disable_user`, `identity.reset_password`, `identity.access_allowlist_add \| remove \| list`, `identity.create_platform_admin`, `identity.list_platform_admins`, `identity.reset_two_step`, `identity.reissue_full_access_keys`, `identity.oauth_clients`, `identity.oauth_block_client` | |
| Job | `identity.oauth_prune` (hourly) | spent codes, old tokens, unused dynamic clients |
| Live gates | `identity.operators_two_step` (blocking), `identity.no_full_access_keys` (reported) | `owletly alpha status / graduate` |

## 5. Data

`identity.users`, `recovery_codes`, `access_allowlist`, `oauth_clients` are global (no tenant; only identity reads
them). `identity.memberships`, `companies`, `api_keys`, `oauth_codes`, `oauth_tokens` are tenant rows with forced RLS.
Migrations: 0001 schema, 0002 key scopes, 0003 keys created by keys, 0004 two-step login and the access list, 0005 OAuth
and the key policy (2026-12-07), 0006 the wrong-code count and lock (2026-12-08).

## 6. Tests

`TestLoginMeAndAPIKeys`, `TestPlatformAdminAndRoles`, `TestInviteUpdateAndOwnerRules`, `TestSignup`, `TestOpsActions`,
`TestAPIKeyScopesAreEnforced`, `TestAPIKeyCreatorRBAC`, `TestAPIKeyCannotMintBroaderKey`, `TestAPIKeySecretIsNotKeptForReplay`,
`TestTwoStepLogin`, `TestTwoStepLoginLocksAfterRepeatedWrongCodes`, `TestOperatorsNeedTwoStepLogin`, `TestAccessAllowlist`, `TestAlphaForcesTheAccessList`,
`TestCreatePlatformAdmin`, `TestTwoStepSecretsAreRewrapped`; 2026-12-07: `TestAPIKeyPolicyNEW18`,
`TestAPIKeyFollowsItsCreatorOnREST`, `TestOneTimePasswordMustBeChanged`, `TestCompanyBINComesFromBooks`,
`TestOAuthAuthorizationServer`, `TestOAuthFollowsTheApproverAndTheSwitches`, `TestOAuthClientMetadataDocument`,
`TestOAuthTablesAreIsolated`; connect `TestMCPWithOAuth`, `TestMCPConfirmationAboveAmount`; 2026-12-12:
`TestSuspendedOwnerIsToldWhereToPay` (BUG-0438; billing's `TestSuspendedOwnerSignInGetsThePayLink` with real billing);
2026-12-13: `TestUserCreatedEventCarriesNoPII` (BUG-0422), `TestResetTwoStepTellsThePerson` (BUG-0852; notify's
`TestTwoStepResetNoticeThroughIdentity` with real notify).
