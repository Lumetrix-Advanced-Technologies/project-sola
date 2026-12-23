# Security testing — the ZAP baseline, the penetration test and the disclosure channel

> Owner: Owletly team (platform / security reviewer) · Created 2026-12-23 (beta E11; [D-1692](../decisions/decision-log.md): scope and baseline ready by March, the firm is an external fact) · Design: [security.md](../architecture/security.md) §2, §3.6, §3.7, §4, §9, §12 · Related: [deploy](deploy.md) §7 (the rehearsal stack), [web-hosting](web-hosting.md) §4, [incident-response](incident-response.md), [accounts-and-secrets](accounts-and-secrets.md) A12 (the role mailboxes)

Three things, in the order they happen: the automated baseline that any of us can run against a copy of the stack
(§2), the external penetration test we commission once (§3), and the standing channel through which anyone outside
tells us about a problem (§4). None of them is a gate by itself: each produces a list, and the list is worked through
the bug log like every other defect (§5). Nothing here runs against production: the targets are the rehearsal stack
(`owletly.test` on a workstation or a CI runner, [deploy §7](deploy.md)) or the staging set ([deploy §7.3](deploy.md)).

## 1. What is tested, and what is not

| Surface | Where it is | How it is reached | Tested by |
|---|---|---|---|
| The public site (landing, pricing, legal pages, `security.txt`) | `owletly.com`, `www.` → apex (apps/site, pre-rendered, no script) | anyone | ZAP baseline; pentest (low priority: static) |
| The merchant console | `app.` (apps/console, a SPA on the core API) | anyone once `OWLETLY_GATE_CONSOLE=off` (the public beta); allow-listed testers behind the gate during the alpha | ZAP baseline; pentest |
| The shopper pages | `pay.` (apps/checkout: checkout links, advance-fee payment, order tracking, try-on and game links) and the public API they call | anyone with a link | ZAP baseline; pentest |
| The API | `api.`: `/v1` (API keys and user sessions), `/public` (constant-time on existence, rate limited), `/hooks` (provider webhooks), `/mcp` (owners' AI assistants, OAuth with PKCE), `/.well-known/oauth-authorization-server`; never `/ops`, `/metrics`, `/readyz` | anyone | ZAP baseline (`/healthz` as the seed); pentest |
| The sign-in gate | `auth.` (Authelia: passwords, TOTP, the console and operators' access lists) | anyone | ZAP baseline; pentest |
| The operators' console and its API | `ops.` (apps/ops; `/ops`, `/v1`, `/public` behind the gate, admins with TOTP) | gate accounts only | pentest, with a gate account we create |
| Monitoring | `mon.` (VictoriaMetrics, VictoriaLogs, Alertmanager; Grafana on the monitoring network only) | gate accounts only | pentest, with a gate account we create |
| Mail | `mail.` (docker-mailserver: SMTP submission, POP3S for the bounce mailbox), `mta-sts.` (the policy file) | anyone | pentest (configuration review, not spam testing) |
| The status page | `status.` (beta E12: rendered by Caddy from the probes' results and the on-duty notice, no other process; `deploy/prod/status`) | anyone | pentest (low priority: static; what it may reveal about the stack) |
| The brain | `owletly-brain` on the backend network, bearer key from core | not reachable from the edge | pentest only through core's behaviour (prompt injection, the facts-only validator) |

Out of scope, and said so on [/legal/security](https://owletly.com/legal/security/): the platforms and providers
Owletly connects to (Meta, Shopify, WooCommerce, Daraz, Amazon, Whop, Google, AliExpress, bKash, Nagad, Stripe,
SSLCommerz, couriers, SMS and telephone providers), merchants' own websites and accounts, denial of service and load
testing (that is the k6 work of E18, [deploy §4.2](deploy.md)), social engineering and physical attacks, and scanner
output without a shown impact.

## 2. The OWASP ZAP baseline

`zap-baseline.py` (spider plus passive scan, no active attacks) against every public host of a running rehearsal
stack, one host at a time, with a rules file per kind of host that says which alerts are ignored (and why) and which
fail. It finds header, cookie and information-disclosure regressions; it does not find authorisation or logic bugs
(that is §3).

### 2.1 Run it

```bash
deploy/prod/rehearse.sh up                       # the rehearsal stack: owletly.test on 127.0.0.1:18443, Caddy's own CA
deploy/prod/tests/zap/zap-baseline.sh            # site www app pay api auth; reports under deploy/prod/rehearsal/zap/
OWLETLY_ZAP_TARGETS="pay api" OWLETLY_ZAP_MINUTES=5 deploy/prod/tests/zap/zap-baseline.sh   # some hosts, a longer spider
deploy/prod/rehearse.sh down
```

The script reads the rehearsal's env file (`OWLETLY_DOMAIN`, `OWLETLY_HTTPS_BIND`), resolves every host name to Caddy's
address through a hosts file the ZAP container mounts, runs `ghcr.io/zaproxy/zaproxy:stable` on the host network
(Caddy listens on 127.0.0.1 in a rehearsal) and writes, per target, `zap-<target>.html` (read this one), `.json`, `.md`
and `.log`, plus `summary.md` for all targets. It exits 0 when every target was scanned, warnings and FAIL alerts
included, and 1 only when ZAP itself could not scan a target. Its self-test (a fake docker, no network):
`deploy/prod/tests/zap/zap-baseline.test.sh`.

**In CI** (`.github/workflows/ci.yml`, job `zap`): by hand only, from the Actions tab → ci → *Run workflow*. The job
builds and starts the rehearsal stack on the runner, runs the script, puts `summary.md` in the job summary and the
reports in the `zap-baseline` artefact (30 days), then removes the stack. It is `continue-on-error`: a red ZAP job
never blocks a merge or a release. Expect 30 to 60 minutes, most of it image builds. Run it before a release that
changes an app's headers, cookies or the edge (`deploy/web/headers.ts`, the Caddyfile), and once a month during the
beta.

**First run (2026-12-23: the job has not yet run on a GitHub runner; only the script's self-test and a workstation
rehearsal are proven).** What to expect and where to look: `rehearse.sh up` builds every image on the runner — the
same Dockerfiles as the `images` job, but all of them in one job, so a build that fails there fails here first and the
step's log names the image; the stack is sized for an 8 GB server ([deploy §4](deploy.md)), which a standard runner
has, but a build and the stack together have not been measured there. The ZAP image runs as its own user (uid 1000)
while the runner's user is 1001, so the script opens the report directory, the rules files and the hosts file to that
user before each run — a `summary.md` row of `error (exit 3)` with a permission or name-resolution error in
`zap-<target>.log` means that opening did not hold (the self-test checks it under `umask 077`). An empty
`zap-baseline` artefact means the script never got to a target: read the rehearsal step. Record the first successful
run's date and its FAIL/WARN counts in §5, next to the NEW-18 line, then make the monthly run a habit.

### 2.2 Read the report

| Column of `summary.md` | Means |
|---|---|
| `clean` | no alert above the rules file's IGNOREs |
| `warnings` | WARN alerts: read `zap-<target>.html`; most are informational. A new WARN that names a header or a cookie is a defect |
| `FAIL alerts` | a rule marked FAIL fired (a security header missing on a web host): a defect, S2, fix before the release |
| `error (exit 3)` | ZAP could not reach or scan the host: the stack was not up, or the hosts file did not resolve. Rerun; if it repeats, the script or the stack has a bug |

Every WARN or FAIL that is a defect becomes a bugs.md row (§5). An alert that is not a defect is added to the rules
file with its plugin id, `IGNORE` and the reason in brackets — never without the reason, and never a FAIL rule's id.

### 2.3 The rules files

`deploy/prod/tests/zap/rules-web.tsv` (the site, the console, the shopper pages, the gate): FAIL on a missing CSP
(10038), anti-clickjacking header (10020) or `X-Content-Type-Options` (10021), which every web host sends from
`deploy/web/headers.ts` ([security.md §2.1](../architecture/security.md)); IGNORE for cache-control opinions (10015,
10049: pages revalidate and hashed assets are immutable on purpose), suspicious comments (10027), timestamps (10096)
and "modern web application" (10109). `rules-api.tsv` (api.): the same ids as WARN, because JSON answers carry no
policy and are not framed, while a page served under `api.` would be a finding. HSTS (10035) stays WARN on both: the
rehearsal's Caddy uses its own CA and the HSTS header is the production host's.

## 3. The penetration test

One external test before the public beta's general availability (security.md §12, last row; D-1692: ready by March,
the firm and the dates are founder gates G6). This section is the scope document to hand the firm; the rules of
engagement are §3.3.

### 3.1 Scope

**Hosts** (one domain, the production names; the test runs against the staging set or a rehearsal with the same
Caddyfile, never production): `<domain>`, `www.`, `app.`, `ops.`, `pay.`, `api.`, `auth.`, `mon.`, `mail.`,
`mta-sts.`, `status.` — the host blocks of `deploy/prod/caddy/Caddyfile` ([deploy §3](deploy.md); the site's
`/legal/security` lists the same hosts and `apps/site/src/render.test.ts` fails when the two drift). Caddy is the only thing
listening on 80 and 443 ([deploy §3.4](deploy.md)); `:2020` is Caddy's metrics on the monitoring network, not exposed.

**APIs**, with the properties to attack (the references are the controls as designed):

| Mount | Properties to test | Reference |
|---|---|---|
| `/public/v1/*` (sign-up, sign-in, two-step, forgot and reset, verify-email, checkout submit and consent, the public catalogue, document and export links, closure confirmation) | constant-time answers on existence (no path reveals whether an email, id or token exists); the edge limits (Caddy `rate_limit`, 429 with `Retry-After`) and core's per-IP and per-account limits; the durable password lockout; signed capability links (tampered, expired, wrong purpose, revoked, rotated `kid`) | [security.md §2.1, §3.1, §4, §9](../architecture/security.md), [identity.md](../architecture/modules/identity.md) |
| `/v1/*` (API keys and sessions) | tenant isolation: a key or session of workspace A never reads or writes a row of workspace B (every tenant table is RLS-enrolled and FORCEd; the runtime role is not the owner); scopes and roles: a key cannot mint a broader key, a Sales key cannot reach admin routes, an assistant key is never Owner; a key dies with its creator's access; idempotency never replays a one-time secret | [security.md §3, §12](../architecture/security.md), [open-platform.md §2](../architecture/open-platform.md) |
| `/hooks/*` (Meta, Shopify, WooCommerce, Daraz, Amazon, Whop, Google, AliExpress, Stripe, bKash, Nagad, SSLCommerz, couriers, SMS and telephony providers) | signature verification on the raw body (forged, tampered, replayed, unsigned, wrong prefix, expired timestamp, rotated secret); an unknown account is ignored; nothing is stored before verification; a provider's own "pull to verify" where the signature is weak (bKash) | [security.md §4, §12](../architecture/security.md), [payments.md](payments.md) §8, [connect.md](connect.md) |
| `/mcp` and `/.well-known/oauth-authorization-server` | OAuth with PKCE S256 only; exact redirect-URI match; the consent screen is a bearer-token JSON decision made by the console, decided once, ten minutes; scopes `mcp:read` / `mcp:write` only, role Sales by default and never Owner; the grant narrows to its approver's access and stops with it; code and refresh reuse detected | [security.md §3.6](../architecture/security.md), [open-platform.md §4](../architecture/open-platform.md) |
| `/ops/*` (through `ops.` only) | unreachable on `api.`; behind the gate (admins with TOTP) and core's own operator two-step requirement; sensitive views need a recorded reason and are audited | [security.md §3.1, §10](../architecture/security.md), [alpha.md](alpha.md) |

**Consent binding** — three places where a consent must stay tied to the person and browser that gave it:

1. **Connect** (OAuth and key-grant callbacks from Shopify, Meta, WooCommerce and the others): a callback from another
   browser parks the grant; only the starter, in the starting workspace, confirms it; key grants are always parked; a
   console on another origin binds through credentialed CORS to the configured console origins only
   ([security.md §3.7](../architecture/security.md); tests `TestConsentBindingRefusesAnotherBrowser`,
   `TestConsentBindingDeclineAndExpiry`, `TestCrossOriginConsentBinding`). Attack: start a connection as the tester's
   victim, complete the callback from the attacker's browser or workspace.
2. **Checkout** (the shopper's consent to the shop's policies): the submit refuses an online payment without the box
   ticked while a policy is published; the recorded consent names the policy versions published at the time, and a
   version change between page load and submit re-asks; the advance-fee payment refuses a payer without a consent to
   the current versions ([checkout.md §3.7](../architecture/modules/checkout.md)). Attack: replay an old consent, submit
   with a stale version, pay an advance without consenting.
3. **Sign-up and the terms** (E3): `accepted_terms_version` is required at sign-up, stored on the membership and
   audited; a terms change shows every owner a banner until accepted ([identity.md](../architecture/modules/identity.md)).
   Attack: sign up without a version, or with a version that was never published.

**Webhooks out** (the open platform's outbound webhooks and merchants' WooCommerce shops): the SSRF guard outside dev
and test (`TestStagingKeepsTheWebhookSSRFGuard`, `TestSSRFGuard`), signed deliveries, secrets never returned or
logged.

**RLS and tenant isolation** — the property the whole system rests on ([security.md §3](../architecture/security.md)):
every tenant table enrolled (ENABLE + FORCE + policy; the platform integration test over `pg_class`), the runtime
role neither superuser nor owner (`TestCheckRuntimeRole`), and the `testkit` leak tests per module. The firm gets two
workspaces in two countries with every module on, plus one operator account, and tries every read and write of A from
B through `/v1`, `/public` (links of A used by B), `/mcp` and the consoles. A single cross-tenant row read is a SEV1 in
the incident sense ([incident-response](incident-response.md)) and is fixed before anything else.

**Also in scope**: the gate (Authelia session fixation, TOTP replay, the ban after failed sign-ins), the AI surfaces
(prompt injection through a shopper's message or a product listing; the agent must never name the vendor, reveal
another shop or act outside its permissions — [security.md §8](../architecture/security.md)), the mail server's
configuration (open relay, STARTTLS downgrade, DKIM/SPF/DMARC/MTA-STS as published), the host configs' security
headers ([web-hosting §4](web-hosting.md)), and the supply-chain evidence (signed images, pinned actions; a review, not
an attack).

### 3.2 Out of scope

§1's list, plus: anything that needs physical access or a compromised device, the founders' and the team's personal
accounts, the provider sandboxes (bKash, Stripe, Meta test apps: their terms), and volume beyond what the staging set's
profile stands (the k6 scenarios of E18 measure that separately).

### 3.3 Rules of engagement

- **Target**: the staging set ([deploy §7.3](deploy.md): live mode, api + worker, its own env file) or a rehearsal
  stack with `OWLETLY_GATE_CONSOLE=off`, with the simulators for every provider (no real money moves; a sandbox run
  exists only where a rail is approved). Never production. The firm's source addresses are allow-listed at the edge for
  the window; no production data is ever copied to the target.
- **Accounts**: we create two workspaces (Bangladesh and Australia, every module on, the demo shop's data from
  `cli alpha demo-shop`), one owner and one Sales user per workspace, one API key per role, one operator with TOTP, and
  one gate account. Credentials go to the firm through Bitwarden's send feature, never by email. All of them are
  revoked after the retest.
- **Window**: agreed dates, the on-call engineer named ([incident-response](incident-response.md) §2), SEV1 cover
  10:00–22:00 Asia/Dhaka (D-1692). Exploitation stops at proof: no mass extraction, no destructive action on data the
  firm did not create.
- **Reporting**: findings in a shared spreadsheet or document as they are found (not only at the end), each with
  CVSS v3.1, the request that proves it, and the fix suggested. Critical and high findings are told the same day by
  phone or chat, then written up.
- **Remediation time**: reserved in the plan after the window — critical fixed within 7 days, high within 30, medium
  within 90, low into the backlog with an owner; every finding is a bugs.md row with the firm's id in its title (§5).
  One retest of critical and high findings is part of the engagement.
- **Confidentiality**: the report is ours; the firm may name us as a client only with written consent; no finding is
  published by either side before the fix and the retest.

### 3.4 What the firm receives

This runbook; [security.md](../architecture/security.md) (the threat model and the verification matrix §12);
[deploy §3](deploy.md) (the Caddyfile and the networks); [open-platform.md](../architecture/open-platform.md) (the API
key scopes, the webhook wire format, the MCP tools and the OAuth server) with the route tables of the module documents
under `kb/architecture/modules/` (core publishes no OpenAPI document; the `packages/sdk` client is the executable
description of `/v1` and `/public/v1`); the accounts of §3.3; and the ZAP reports of the latest baseline, so it does
not spend its hours on what the scanner already found.

## 4. The disclosure channel

- **`security@owletly.com`** is the address every public statement names. It is a role mailbox on the team's own
  mail server like `privacy@` and `abuse@`: `deploy/mail/setup.sh` creates it with the other role mailboxes, while the
  A12 row and the §1 checklist of [accounts-and-secrets](accounts-and-secrets.md) still list the mailboxes without it
  (reported 2026-12-23). Read every working day by the on-call engineer; anything marked URGENT is read first within
  the SEV1 cover hours.
- **`/.well-known/security.txt`** (RFC 9116; also at `/security.txt`) is generated by the site build
  (`apps/site/src/render.ts`, `securityTxt`): `Contact`, `Preferred-Languages: en, bn`, `Canonical`, `Policy`
  pointing at the page below, and an `Expires` **six months after the build**. A stale copy is never trusted, so the
  site must be rebuilt at least every six months; every release does, and the check below says when it was not.
- **`/legal/security`** is the disclosure policy itself (engineering's page, in force and indexed; not one of the
  founders' legal drafts): where to write, the hosts in scope, the rules (own workspaces only, no one else's data, no
  real shoppers or merchants, no high-volume scans against the live system, 90 days before publication), and what we
  promise (acknowledgement within 3 business days, assessment within 7, fixes within 7 / 30 / 90 days by impact, a
  credit if wanted, no legal action against good-faith research within the rules). Change the page in `render.ts`
  (`securityPage`) and bump `SECURITY_POLICY_UPDATED` in `content.ts` when the rules change; the acceptable-use draft
  §7 points merchants at it.

A report that arrives: acknowledge within 3 business days (a short reply from the mailbox, no detail of our own), open
a bugs.md row with severity by impact, treat a confirmed problem that exposes data or lets someone into an account as
SEV2 or SEV1 per [incident-response](incident-response.md) (a personal-data breach is at least SEV2), tell the reporter
when it is fixed, and ask whether they want a credit in the release notes.

Checks (after every deploy of the site, and monthly):

```bash
curl -s https://owletly.com/.well-known/security.txt           # Contact, Expires in the future, Canonical, Policy
curl -s https://owletly.com/.well-known/security.txt | sed -n 's/^Expires: //p' | xargs -I{} date -d {} +%s | awk -v now="$(date +%s)" '{ exit ($1 > now) ? 0 : 1 }' && echo "security.txt still valid"
curl -sI https://owletly.com/security.txt | head -n 1           # 200, the older location
curl -sI https://owletly.com/legal/security/ | grep -i x-robots  # nothing: the page is indexed
```

## 5. Recording what was found

Every finding — a ZAP alert that is a defect, a pentest finding, a report to `security@` — is a row in
[kb/logbook/bugs.md](../logbook/bugs.md) through the orchestrator (never written by hand in a track), with the source
(`ZAP <plugin id>`, `pentest <firm id>`, `security@ <date>`) in the title and the severity by impact: S1 cross-tenant
data or account takeover, S2 a missing control with a shown path, S3 hardening with a plausible path, S4 informational.
The firm's name, the dates and the engagement's acceptance are decision-log rows (the orchestrator writes them). The
penetration test's result closes the last row of [security.md §12](../architecture/security.md).

**NEW-18, the full-access key check** (D-1080; [alpha-go-live-checklist](alpha-go-live-checklist.md) step 10a): run
with every security exercise, because a scanner or a tester with a full-access key proves nothing about scopes.
`deploy/prod/compose.sh run --rm cli alpha status` must show `identity.no_full_access_keys` passing; if not, the ops
action `identity.reissue_full_access_keys` (dry run first), then narrower keys. Repeated 2026-12-23 against the
development stack (`owletly alpha status` on the dev database): `ok identity.no_full_access_keys — no active key holds
every scope or gives an assistant the owner role`.
