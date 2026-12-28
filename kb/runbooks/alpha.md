# Runbook — The internal alpha on the production system

> Status: **Living** · Owner: Platform · Created 2026-12-07 · Reviewed 2026-12-08 (§10: graduation is deploy §9; the in-place purge runs as the owner, once) · Decisions: founders' answers of 2026-12-07 (A-01 option 2,
> A-02, A-09, A-13, A-14, A-19, A-20, A-27, B-01, B-08, NEW-1, NEW-2, NEW-14, NEW-21, P2-12, Q-3; "Nagad only for our
> subscriptions") · Code: `services/core/cmd/owletly` (`alpha`, `admin`, `allowlist`, `workspace`, `db`),
> `internal/platform/alpha`, `internal/platform/config` · Related: [migrations §6](migrations.md#6-production-deploy-checklist),
> [security §3](../architecture/security.md#3-identity-access-control-and-tenant-isolation),
> [web hosting](web-hosting.md), [integrations simulator](integrations-simulator.md), the deploy files in `deploy/prod/`

The alpha runs **on the future production system** (A-01 option 2): one self-managed VPS in Singapore behind Caddy
(NEW-14, Q-3), every app on an owletly.com subdomain (NEW-2: `owletly.com` site, `app.` console, `ops.` ops, `pay.`
shopper pages, `api.` owletly-core), `OWLETLY_ENV=prod`, but with the **integration simulators**: no real money, no
real platform, no real courier or telephony. The same hosts are switched to live later with a fresh data plane and a new
secret set ([deploy](deploy.md) §9, ADR-0026), once `owletly alpha graduate` (dry run) shows every live gate passing (§10).

Contents: 1 What changes on prod + simulator · 2 Configuration · 3 Database roles (BUG-0015) · 4 Operators and the ops
console (A-13) · 5 The console access list (A-14) · 6 Tester workspaces and the demo shop (A-27) · 7 TEST tools
(NEW-21, D-851) · 8 Payment rails during the alpha · 9 Invitations, email and SMS · 10 Graduating to live ·
11 Troubleshooting

---

## 1. What changes on prod + simulator

| | Before 2026-12-07 | Now |
|---|---|---|
| `OWLETLY_ENV=prod` with `OWLETLY_INTEGRATIONS_MODE=simulator` | allowed silently ("staging", D-026, D-954) | refused unless **`OWLETLY_ALPHA=1`** acknowledges it; `OWLETLY_ALPHA=1` with live mode is refused (graduate first) |
| Dev defaults in prod | JWT / pepper / link secrets and the vault key refused | also any `dev-only…` secret, two identical secrets, the dev seed password, the compose `owletly:owletly` database login (runtime or migration URL), an http or localhost `OWLETLY_PUBLIC_BASE_URL`, localhost CORS origins |
| TEST tools (TEST orders and payouts through `connect.simulate`, the payment simulator's TEST page) | simulator mode only | unchanged: they follow the **integrations mode**, so they work on the alpha and answer 404 once live (D-851 adapted; `TestTestToolsFollowTheIntegrationsMode`) |
| Development relaxations (`Config.DevExceptions`: webhooks to private addresses, the simulated Meta app's public secret) | dev / test only | unchanged: the alpha keeps the SSRF guard (D-954) |
| Commerce and payment simulator state | in memory on prod | kept across restarts only when `OWLETLY_SIM_STATE_DIR` is set explicitly with `OWLETLY_ALPHA=1` (the payment simulators too since 2026-12-12, BUG-0861: refunds of TEST payments captured before a deploy work after it); graduation drops its volume (the in-place purge empties it, §10.1) |
| The runtime database role | superuser + `SET ROLE` everywhere | prod refuses to start unless it logs in as a dedicated non-owner role (§3) |
| Console sign-in | anyone with an account | only emails on the access list and operators while `OWLETLY_ALPHA=1` (§5); sign-up closed |
| Operators in ops | a password | a password **and** two-step login (§4) |

D-026 ("live only in production; staging stays simulator") now reads: a deployment with `OWLETLY_ENV=prod` runs live,
or — the alpha, a rehearsal, a demo — runs the simulator with the explicit `OWLETLY_ALPHA=1`.

## 2. Configuration

owletly-core refuses to start with a wrong production configuration (`config.Validate`); `deploy/prod/gen-secrets.sh`
writes a matching env file and `deploy/prod/compose.yml` sets the rest. The values that matter for the alpha:

| Variable | Alpha value | Notes |
|---|---|---|
| `OWLETLY_ENV` | `prod` | |
| `OWLETLY_INTEGRATIONS_MODE` | `simulator` | the default; `live` after graduation |
| `OWLETLY_ALPHA` | `1` | the acknowledgement; unset after graduation |
| `OWLETLY_DATABASE_URL` | `postgres://owletly_app_login:…@…/owletly` | §3; never the owner |
| `OWLETLY_MIGRATE_DATABASE_URL` | `postgres://owletly_owner:…@…/owletly` | only for `owletly migrate` / `core-migrate`; not in the api or worker environment |
| `OWLETLY_JWT_SECRET`, `OWLETLY_PII_PEPPER`, `OWLETLY_LINK_SECRET` | three different random values ≥ 32 characters | `openssl rand -base64 48` |
| `OWLETLY_VAULT_KEY` | `<kid>:<base64 of 32 bytes>` | `openssl rand -base64 32` |
| `OWLETLY_PUBLIC_BASE_URL` | `https://pay.owletly.com` | shopper pages; https, not localhost (a rehearsal uses `owletly.test`) |
| `OWLETLY_PUBLIC_API_URL` | `https://api.owletly.com` | required in prod; an origin with no path ([deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)) |
| `OWLETLY_CONSOLE_URL` | `https://app.owletly.com` | every link back into the console; must be in `OWLETLY_CORS_CREDENTIAL_ORIGINS` |
| `OWLETLY_OPS_URL` | `https://ops.owletly.com` | operator links in team mail |
| `OWLETLY_CORS_ORIGINS` | `https://app.owletly.com,https://ops.owletly.com,https://pay.owletly.com` | |
| `OWLETLY_CORS_CREDENTIAL_ORIGINS` | `https://app.owletly.com` | |
| `OWLETLY_OPERATOR_MFA` | `required` (the prod default) | `optional` is refused in prod unless `OWLETLY_OPS_ALLOWED_CIDRS` is set |
| `OWLETLY_OPS_ALLOWED_CIDRS` | empty, or the team's addresses | optional network allow-list for `/ops/v1` (client address behind Caddy) |
| `OWLETLY_OPS_MAX_ADMINS` | `3` | A-13: at most three named operators |
| `OWLETLY_SIM_STATE_DIR` | `/var/lib/owletly/sim` | the commerce simulator's channels and the payment simulators' sessions, refunds and subscriptions survive restarts |
| `OWLETLY_SEED_PASSWORD` | unset | the dev seed refuses prod; the demo shop never uses it (§6) |

Check a configuration without starting anything: `owletly version` loads nothing; `owletly alpha status` loads it,
checks the database role and prints the live gates (§10) — a configuration error is printed and nothing else runs.

## 3. Database roles (BUG-0015)

The runtime pool must not be able to regain owner or superuser rights with `RESET ROLE`. With `OWLETLY_ENV=prod`
owletly-core (api, worker and every `owletly` command except `migrate`) runs `db.CheckRuntimeRole` at start and
**refuses to start** when the login (session) user, or any role it can become, is a superuser or has BYPASSRLS,
CREATEROLE, CREATEDB or REPLICATION, owns the database, a schema or a table, or when `SET ROLE owletly_app` did not
apply (`TestCheckRuntimeRole`, `TestProdRefusesAnUnsafeDatabaseRole`).

`deploy/prod/postgres/init/10-roles.sh` creates the roles on a fresh database. On an existing one:

```bash
# with the OWNER url in the environment (never the runtime one)
OWLETLY_MIGRATE_DATABASE_URL=postgres://owletly_owner:…@db:5432/owletly \
  owletly db create-runtime-role --password-file /etc/owletly/db-app-password   # generated if missing, mode 0600, never printed
# then the runtime URL
OWLETLY_DATABASE_URL=postgres://owletly_app_login:<password>@db:5432/owletly owletly db check-role
```

Migrations run as the owner, before the api and worker start: `owletly migrate up` reads
`OWLETLY_MIGRATE_DATABASE_URL` (else `OWLETLY_DATABASE_URL`, the dev setup).

## 4. Operators and the ops console (A-13)

A-13 (founders: "go with recommended"): at most three named operators, two-step login required. Two layers protect
`ops.owletly.com`: the edge sign-in gate of `deploy/prod/gate/` (named admins, two-step login at the gate) and
owletly-core itself — an operator's session reaches `/ops/v1` (and enters other workspaces for support) **only after
two-step login** (`OWLETLY_OPERATOR_MFA=required`). A password-only operator session is an ordinary user's: `/ops/v1`
answers `403 mfa_required`, `GET /v1/identity/me` says `operator_mfa_required: true`.

**The first operator** (the demo seed refuses prod):

```bash
owletly admin create --email ops-lead@owletly.com --name "Ops lead"
# operator Ops lead <ops-lead@owletly.com>: created (1 operator(s) now)
# one-time password (shown once, pass it on privately): …
owletly admin list
```

A fourth operator is refused (`operator_limit_reached`) unless `--allow-over-limit`; disable one first
(`identity.disable_user`). Re-running `admin create` for an existing operator changes nothing; `--reset-password`
issues a new one-time password.

**First sign-in** (until the ops app ships the screens, with curl or the SDK's `identity.*` calls):

```bash
API=https://api.owletly.com
TOKEN=$(curl -s $API/public/v1/identity/auth/login -d '{"email":"ops-lead@owletly.com","password":"<one-time>"}' \
  -H 'Content-Type: application/json' | jq -r .access_token)
# 1. choose an own password
curl -s $API/v1/identity/auth/change-password -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"current_password":"<one-time>","new_password":"<own, 10+ characters>"}'
# 2. set up two-step login: scan otpauth_url (or type secret) into an authenticator app
curl -s $API/v1/identity/mfa/totp/setup -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"password":"<own>"}'
# 3. confirm with a code: answers 10 recovery codes (store them offline) and a two-step session
curl -s $API/v1/identity/mfa/totp/enable -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"code":"123456"}'
```

From then on `POST /public/v1/identity/auth/login` answers `{"mfa_required": true, "mfa_token": "owletly_mfa_…"}` and
`POST /public/v1/identity/auth/mfa {"mfa_token": …, "code": "123456"}` (or `"recovery_code"`) issues the session. A
challenge lives 5 minutes and takes 5 codes; a TOTP step is accepted once; a recovery code once.

**Lost phone:** another operator runs `owletly admin reset-two-step --email …` (or the ops action
`identity.reset_two_step`, button **Reset two-step** on the ops Alpha page); the person signs in with their password and sets it up again. They are emailed a security
notice (notify `two_step_reset`, with where to report it if they did not ask for it); when the command or the ops page says no notice
was emailed (`notice_sent: false`: no mail server yet; ops keeps that message up until dismissed, BUG-1036), tell them yourself through a channel you know is theirs.
Operators cannot switch two-step login off themselves. Owners and staff may set it up too (optional for them).

## 5. The console access list (A-14)

While `OWLETLY_ALPHA=1` the console admits only **emails on the access list and operators** (founders: "only
allow-listed tester emails reach the console"), and sign-up creates nothing. Shopper pages and the API (API keys)
stay public. Someone taken off the list loses their console session within a minute. **Since 2026-12-23 (beta E3)** a
sign-up while the list is on is no longer refused: the console's `/signup` page takes the details and
`POST /public/v1/identity/auth/signup` answers `202 {waitlisted: true, reason: "access_allowlist"}`, putting the
address on the **sign-up waiting list** for the operators (the same list a business from a country the beta is not
open to joins through `POST /public/v1/identity/waitlist`; D-1691: Bangladesh and Australia are open, identity setting
`signup_countries`). Nothing says whether an address has an account. Review it with
`identity.waitlist_list` (ops → identity → actions), invite the people you want (`owletly allowlist add`, then tell
them to sign up again or create their workspace for them, §6) and take them off with `identity.waitlist_remove`.
`allow_self_signup=false` still closes sign-up outright (`403 signup_disabled`).

```bash
owletly allowlist add mina@rangpur-crafts.example rafi@rangpur-crafts.example --note "Rangpur Crafts (friendly shop 1)"
owletly allowlist list
owletly allowlist remove rafi@rangpur-crafts.example
```

The same as ops actions `identity.access_allowlist_add | _remove | _list`. Creating a tester workspace or adding a
tester (§6) lists the email automatically. After graduation the list stops being forced; the identity setting
`access_allowlist` keeps it on until people "register first" (A-14) — then switch it off and set
`allow_self_signup`.

**Since 2026-12-23 (beta E1, E2)** two self-service flows sit beside the access list, both public and both silent
about whether an address has an account:

* a self sign-up gets no session until the person opens the link Owletly emailed (24 hours; console `/verify`); an
  owner who tries to sign in first is answered `403 email_unverified` and the console sends them to the inbox screen,
  which can resend the link (`POST /public/v1/identity/auth/resend-verification`, 3 an hour per address and per
  client). A sign-up with an address that **already has an account** gets the very same answer and inbox screen
  (nothing is created): the holder is emailed `signup_existing_account` telling them to sign in or use "Forgot your
  password?", and the attempt is audited on the account as `identity.signup.address_in_use` — so when someone says
  "I signed up and never got the link", look for that row before resending anything. Every account that existed before 0007 (operators, testers, invited staff) counts as verified: nothing
  changes for the alpha's people, and `owletly admin create`, an invitation and a tester workspace still vouch for
  the address;
* "Forgot your password?" on the sign-in page (`/forgot`) emails a 30-minute single-use link to `/reset`; the reset
  ends every other sign-in of the account (`401 session_revoked` for an old token), clears a one-time password's
  change request and is audited (`identity.password.reset_self`). An operator can still hand out a one-time password
  with `identity.reset_password`; the person may replace it either way.

**Owner two-step login (beta E4, D-1682).** Identity setting `owner_two_step` is `optional` by default (the console
prompts owners strongly) and can be flipped to `required` globally or for one workspace (ops → identity → settings):
owners without two-step login then get seven days with a banner, after which their password-only sessions keep no
role in that workspace until they set it up (the console shows the set-up card in the page's place; staff and
operators are untouched). An owner who lost their phone is reset with `identity.reset_two_step` as before, which now
also restarts the seven days.

**Locked out after wrong passwords (beta E6).** Ten wrong passwords within 15 minutes pause password sign-in to that
account for 15 minutes (`429 account_locked`, the console says until when); every further wrong password after a lock
ends doubles the next one, up to a day, and the holder was emailed at the first lock (notify `account_locked`). A
person who cannot wait: check the lock (`SELECT password_failures, password_locked_until FROM identity.users WHERE
email = …` on the runtime connection), make sure it is them (the email tells them to reset their own password from the
sign-in page, which also lifts the lock), then if needed run the ops action `identity.reset_password` (ops → identity
→ actions; for an operator's own account, `owletly admin create --email … --reset-password`): the one-time password
lifts the lock and is replaced at the next sign-in.
`identity.reset_two_step` does **not** lift a password lock. Each lock is audited as `identity.password.locked`; a
burst of them across accounts is a credential-stuffing run — look at the client addresses in the ops audit view and
consider the edge limiter (E5).

**Settings → Activity (beta E17).** Owners and admins see their own workspace's audit rows (who, what, which
resource, when; no payloads or client addresses) at `GET /v1/identity/audit`. When a merchant asks "who did this?",
point them there first; the ops audit view (`GET /ops/v1/audit?tenant_id=…`, a support read that is itself audited)
holds the payloads and addresses when the merchant's view is not enough.

## 6. Tester workspaces and the demo shop (A-27)

A-27 option 1: a shared "Dhaka Threads" demo shop plus an empty workspace per tester or friendly shop, on a free,
operator-managed **alpha** plan (never invoiced, never suspended); every module for the team, the main flow, connect
and owlEDU for the shops; the owner gets a one-time password passed on privately.

```bash
# a team member: every module
owletly workspace create --name "Team: Shamim" --slug team-shamim --owner-email shamim@owletly.com --owner-name Shamim --profile team
# a friendly shop (after the tester agreement, A-21): books, stock, crm, sales, payments, closer, checkout, shield, connect, edu
owletly workspace create --name "Rangpur Crafts" --slug rangpur-crafts --owner-email mina@rangpur-crafts.example --owner-name Mina --profile shop
# another person into a workspace (role admin by default)
owletly workspace add-member --workspace rangpur-crafts --email rafi@rangpur-crafts.example --name Rafi --role sales
```

The ops console runs the same actions (`ops.create_tester_workspace`, `ops.add_workspace_member`). Every workspace
created while `OWLETLY_ALPHA=1` is flagged `metadata.alpha = true` (graduation purges it).

**The demo shop** loads only in simulator mode and never with the dev password:

```bash
owletly alpha demo-shop --member shamim@owletly.com:Shamim --member mina@rangpur-crafts.example:Mina:viewer
```

It creates (or refreshes) "Dhaka Threads Ltd." on the alpha plan with the modules' demo data, skips the dev platform
admin and the ops demo incidents, gives its demo staff accounts (`…@dhakathreads.test`) random passwords nobody knows,
and adds each `--member` (one-time password shown once for a new account).

**Data rules (A-09):** made-up data plus the friendly shops' own products and prices; no real customer names, phone
numbers or addresses — use made-up Bangladeshi numbers (real numbers would enter the shared fraud network list).

## 7. TEST tools (NEW-21, D-851)

The TEST order and TEST payout levers (`POST /v1/connect/connections/{id}/simulate`), the TEST seller-centre views and
the payment simulator's TEST page (`/public/v1/payments/sim/{token}`) exist while the integrations mode is
`simulator`, for owners and admins as built (NEW-21: "they never exist in production" now means "never in live
mode"). After the switch to live they answer 404 and the console hides them.

## 8. Payment rails during the alpha

Everything is simulated. Nagad is **Owletly's own subscription rail only** (founders, 2026-12-07): the Bangladesh
country pack offers shoppers cash on delivery and bKash (cards only under the dormant SSLCommerz contingency);
Owletly's invoices can be paid by bKash or Nagad. Migrations payments 0006, checkout 0005 and shield 0007 removed Nagad
from stored shopper settings. Tester workspaces are on the free alpha plan, so no invoice is issued during the alpha.

## 9. Invitations, email and SMS

Self-hosted email and SMS (P2-12, A-27) are built by the notifications module (separate change). identity hands
every one-time password (new operator, tester owner, invited member, operator password reset) to
`contracts.Invitations` when a module provides it; until then — or when it reports "not sent" — the password is shown
**once** to whoever created the account (CLI output, the ops action result, the invite response) and never written to
the audit log. Pass it on privately (A-27).

## 10. Graduating to live

**The procedure is [deploy](deploy.md) §9** ([ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §1,
binding; D-1070): a **fresh data plane and a new secret set** on the same hosts; nothing from the alpha is restored into
live. This section is core's part of it: the live gates and the inventory, checked with the **live** configuration
(`OWLETLY_INTEGRATIONS_MODE=live`, `OWLETLY_ALPHA` unset, everything else unchanged — except `.env.brain`:
`OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN` removed and no free-tier AI backend) before the data plane is dropped:

```bash
owletly alpha status                                   # read only: live gates and what the alpha holds
owletly alpha graduate                                 # dry run: refuses, or lists exactly what the alpha holds
```

Keep the dry run's output as the record of what the alpha held ([go-live checklist](alpha-go-live-checklist.md) §10
step 3). After the fresh data plane is up, `owletly alpha status` must show the platform gates passing.

**The live gates (blocking unless noted):**

| Gate | Passes when |
|---|---|
| `env.prod`, `env.live_mode`, `env.alpha_unset`, `env.operator_mfa` | `OWLETLY_ENV=prod`, `OWLETLY_INTEGRATIONS_MODE=live`, no `OWLETLY_ALPHA`, `OWLETLY_OPERATOR_MFA=required` |
| `db.runtime_role` | §3 |
| `identity.operators_two_step` | at least one enabled operator, every one with two-step login |
| `billing.live_mode` | billing setting `mode: live` and flag `billing.live_mode` on (after a recorded sandbox run, ADR-0021) |
| `billing.bd_collection_account` | the team's bKash or Nagad merchant credentials complete in billing's settings |
| `billing.bd_issuer_registration`, `billing.stripe_account` | reported, not blocking |
| `payments.live_rail.bkash`, `.stripe`, `.sslcommerz` | one per shopper rail (2026-12-22, beta plan A5): `payments.live_mode` on — globally or for any workspace — needs the rail's recorded sandbox run, named by its [`sandbox-runs.md`](../logbook/sandbox-runs.md) heading in the global ops action `payments.open_live_rail {provider, sandbox_run}` ([payments §9](payments.md#9-sandbox-run-the-live-gate)); with the flag off a rail without a run is simply closed (passes). `payments.close_live_rail {provider, reason}` withdraws the record. Nagad is never a rail here (D-1120: billing's) |
| `payments.stripe_keys` | the Lumetrix platform Stripe account present (`OWLETLY_STRIPE_SECRET_KEY`, `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET`; D-1676); reported while the Stripe rail is closed, blocking once it is open |
| `payments.stripe_mode` | the key's mode (`sk_live_` / `sk_test_`; since D-1676 the mode is derived from `OWLETLY_STRIPE_SECRET_KEY`, nothing is stored) agrees with what is asked of it: a live key only with the Stripe rail open **and** `payments.live_mode` on, a test key never when both hold |
| `payments.stripe_connect_secret` | with a platform key, the Connect endpoint secret of `POST /hooks/payments/stripe` is present (webhooks are verified before they are parsed) |
| `payments.no_simulated_accounts` | no `payments.provider_accounts` row with `mode = simulator` is left (graduation purges them with their alpha workspaces; one left afterwards is a workspace that connected on the simulator and must connect again) |
| `brain.no_training_backends` | owletly-brain reports no AI backend that may train on prompts and `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN` off (`GET /v1/info` → `data_policy`; passes without a brain). Remove the switch from `.env.brain` and restart brain first ([ai-models](ai-models.md) §2.2; D-746; review 2026-12-08) |
| `pilot.policies_all_off_at_graduation` | no autopilot policy of any workspace is in a mode other than `off` and `pilot.enabled` is not on at the global layer (D-1681: the live system starts with every action off); testers stop their autopilots first ([autopilot](autopilot.md) §1, §5) |
| `pilot.redteam_actions_green` | the actions red team's self-check of the binary finds nothing outside the catalogue, above policy, in a proposal or across workspaces and branches ([autopilot](autopilot.md) §4) |
| `pilot.owner_phone_verified_for_money_out` | every workspace whose autopilot may ask to send money out has an owner with a verified phone and SMS alerts on; one real approval is rehearsed on the testers' own numbers and recorded before graduation ([autopilot](autopilot.md) §5) |
| `shield.network_notice_recorded` | **not blocking** — the shopper fraud-check notice (D-1686; [shield §10.2](../architecture/modules/shield.md)): passes when shield's global setting `network_notice_version` names the version the shopper pages show (`GET /v1/shield/network-notice` → `shown_version`, today `2026-12-25`, which also names the checkout page's device code, beta D6), **or** `shield.network_sharing` is off globally and for every workspace. Graduation makes it pass by itself: the moment the database becomes live (the first migrate of the fresh data plane, or `alpha graduate --confirm` on a disposable copy, which reports it under `live_epoch`) shield switches `shield.network_sharing` off globally and for every workspace unless the pages' version is recorded. To share again, an operator records the version (ops → module settings → shield, global layer: `network_notice_version`) and then switches the flag on. It warns on a flag switched on again without the version recorded, or on a recorded version the pages no longer show; nothing is shared then either |
| `platform.not_graduated` | graduation has never completed on this database |
| `db.epoch` | the database's epoch marker exists (ADR-0026 §1; written by the first `migrate up`): `live`, or `simulator` that graduation is about to flip; missing = run `owletly migrate up` |

Payment rails and platforms open later one by one behind their own gates (`payments.live_mode` plus the rail's recorded
run in `payments.open_live_rail`, `live_enabled`, connect's per-platform gates F-1…F-6); graduation does not open them.
Meta's pasted-token developer fallback is refused in live unless the operator-only flag `closer.pasted_token_fallback`
allows it; closer's health lists the workspaces that still hold a pasted token (`meta_pasted_tokens`; beta plan A6).

**The epoch marker** (ADR-0026 §1, 2026-12-22): every database carries the integrations mode its first `migrate up` ran
with (`platform.module_settings`, module id `platform.epoch`; `alpha status` prints it as `database epoch`). With
`OWLETLY_ENV=prod`, `migrate up` (core-migrate) refuses before applying anything and owletly-core refuses to start when
the mode differs from the epoch — live on the alpha's database, the simulators on live data — and the error points at
the [go-live checklist](alpha-go-live-checklist.md) §10 step 6 (drop the data plane). The live epoch is reached by the
fresh data plane of [deploy §9](deploy.md#9-graduation-to-live-adr-0026-1) (its first migrate writes `live`), or on a
disposable copy by the in-place purge below, which flips the marker in the same transaction as its run-once marker. The
CLI is exempt from the start-up refusal (this section runs the live configuration against the alpha's database on
purpose); dev and test only record the epoch.

### 10.1 The in-place purge (`--confirm`): disposable copies only

`owletly alpha graduate --confirm` purges the alpha **in place**: every alpha workspace with every row in every schema
(orders including TEST orders, TEST payouts, links, payment attempts and sessions, simulated channel connections,
conversations, books' ledger and invoices, invoices on the alpha plan, …); then the platform-wide simulator data the
modules report — identity: accounts left without a workspace (testers; **operators stay**) and the access list;
billing: the invoice number series and the simulator's tax rates; shield: the shared fraud network built from made-up
phones — and the **contents** of the simulator state directory (the directory is the `sim_state` volume's mount point
and stays). With the run-once marker it flips the epoch to live and runs the modules' live-epoch starters
(`module.LiveEpochStarter`, as the first migrate of a fresh data plane does): shield switches `shield.network_sharing`
off unless the shopper notice the pages show is recorded (D-1686; the report's `live_epoch`, audited with
`platform.alpha.graduated`). **What stays:** operators, platform settings and flags (but that one), the owlEDU academy,
the audit log (append-only), incidents. It is **not** the live procedure (ADR-0026 wants a fresh data plane and new secrets); it serves a disposable
copy — a rehearsal of the gates, a staging stack reset.

```bash
deploy/prod/compose.sh stop core-api core-worker   # nothing may use the simulators while their state is emptied
deploy/prod/compose.sh run --rm cli-owner alpha graduate --confirm --sim-state-dir /var/lib/owletly/sim
deploy/prod/compose.sh up -d core-api core-worker
```

* **Stop owletly-core first and start it after** (BUG-0997, 2026-12-18). A core left running keeps the alpha's
  simulator state in memory. Since 2026-12-18 it treats the emptied directory as a purge: it locks the lock files the
  next process makes, drops what it held and writes nothing of it back. Before, it kept locking the deleted lock files
  and wrote its whole copy back on its next request. Stopping it is still the procedure, because it is the only way the
  purge cannot race a request in flight. A core that runs on after the purge makes the lock files and the commerce
  epoch file again, which hold no alpha data.

* It refuses (nothing is deleted) unless every blocking gate passes and every workspace is an alpha one (flag the rest
  with `owletly alpha flag <slug>`, or pass `--include-unflagged`).
* It runs the purge as the database **owner** (`OWLETLY_MIGRATE_DATABASE_URL`; on the stack the `cli-owner` tool
  service, never `cli`): books' posted journal lines and entries and its issued invoices are immutable (BK002, BK005)
  for every role but the owner inside a marked whole-workspace purge (books migration 0042, review 2026-12-08). On the
  runtime role it refuses before deleting anything (`workspace purge: the connection is not the database owner`).
* **It runs once.** After a completed purge every other gate passes, so a second run would empty the live fraud network
  and the access list, delete accounts left without a workspace and, with `--include-unflagged`, every real workspace.
  The run writes a marker (`platform.module_settings`, module id `platform.alpha_graduation`) and the audit entry
  `platform.alpha.graduated` **before** it clears the simulator state, so a file system error can never leave a
  completed purge without its marker; from then on `graduate` refuses, dry run or not. If the simulator state could not
  be cleared, it says so (`WARNING … delete what is left … by hand`) and graduation is still complete.
* A run that fails partway (a workspace that cannot be deleted) writes no marker and can be run again.
* Take a backup (`compose.sh run --rm backup backup`) right before `--confirm`: it is the only undo.

## 11. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `OWLETLY_ENV=prod with OWLETLY_INTEGRATIONS_MODE=simulator needs the explicit acknowledgement OWLETLY_ALPHA=1` | set `OWLETLY_ALPHA=1` (alpha, rehearsal) or `OWLETLY_INTEGRATIONS_MODE=live` |
| `OWLETLY_ALPHA=1 is for simulator mode only` | graduate first (§10), then unset it |
| `refusing to start with OWLETLY_ENV=prod: db: unsafe runtime database role` | `OWLETLY_DATABASE_URL` logs in as the owner or a superuser: §3 |
| `403 mfa_required` on `/ops/v1` | set up two-step login (§4) and sign in again; the old session stays password-only |
| `403 network_not_allowed` on `/ops/v1` | the client address is outside `OWLETLY_OPS_ALLOWED_CIDRS` (behind Caddy the forwarded address counts) |
| `403 access_not_allowlisted` at sign-in | `owletly allowlist add <email>` |
| `403 signup_disabled` | sign-up is closed during the alpha: create the workspace (§6) |
| `403 email_unverified` at sign-in | a self sign-up has not opened its verification link: resend it from the console's `/verify` screen, or check `identity.users.email_verified_at` |
| `401 session_revoked` | the account's password was reset by emailed link; every older session ended: sign in again |
| `409 operator_limit_reached` | three operators exist: disable one or pass `--allow-over-limit` |
| `alpha demo-shop: the demo shop loads only in simulator mode` | the configuration is live |
| graduation refused: `not flagged as alpha` | `owletly alpha flag <slug>` or `--include-unflagged` |
| graduation refused: `platform.not_graduated` | the alpha already graduated; nothing to do (never remove the marker on a live system) |
