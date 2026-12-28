# Changelog

All notable changes to owletly (formerly code-named Sola) are recorded here. **Entries before v0.5 were written under the name Sola and keep their original wording;** read "Sola" as owletly ([ADR-0023](adr/0023-rebrand-to-owletly.md)). The format follows [Keep a Changelog 1.1](https://keepachangelog.com/en/1.1.0/);
versions follow [Semantic Versioning](https://semver.org/) once the first release is cut. Conventions: [`README.md`](README.md) §4.5.

How to use it: add a line under `[Unreleased]` in the **same change** that alters behaviour, prefixed with the area in
parentheses (`(books)`, `(kb)`, `(platform)` …) and a link to the ADR, bug or decision where one exists. At release,
move the entries under a dated version heading. Dates are Asia/Dhaka calendar days.

## [Unreleased]

Changes after the Genesis v0.1 build milestone (2026-12-01):

### Fixed (2026-12-26)

* (brain, ci) `make lock-check` resolves at the cutoff `requirements.lock` records on its first line, so a dependency's
  new release no longer fails every pull request; the weekly `brain-lock-refresh` workflow moves the cutoff and opens a
  pull request ([BUG-1523](logbook/bugs.md#bug-1523), [deploy](runbooks/deploy.md) §8.1).

### Added

* (adr) [ADR-0021](adr/0021-payment-providers.md) (market-based payment rails, `payments` and `billing`) was proposed and **accepted on 2026-12-01** and is built:
  see **v0.2 Payments** below.
* (adr) [ADR-0022](adr/0022-tax-per-market-country-locked.md) (tax per market, country-locked; revenue per holder entity and settlement account) was **accepted on 2026-12-02** (founders' request) and is built:
  see **v0.3 Tax, revenue & advance fee** below.
* (adr) The **Bangladesh card contingency** (option T4 of ADR-0021, founders' decisions D-585, D-586, D-587 of 2026-12-03) is built **dormant**: see **v0.4 Bangladesh card contingency** below.
* (product) `Project SOLA PRD v2.docx` at the repository root: a Word edition of [PRD v2](product/prd-v2.md) with an executive evaluation of v1 and the brand family table.
* (kb) Runbook and index coverage: every file in `kb/` is listed in [`README.md`](README.md) §2.
* (deploy) **Vercel** as a host for the web apps and the demo: `vercel.json` rendered from the same header source as every
  other host (`renderVercel` in `deploy/web/hosts.ts` and `apps/demo/scripts/lib/host.ts`), committed as
  `apps/site/vercel.json` and `apps/demo/vercel.json` and pinned by tests ([web-hosting §3.2](runbooks/web-hosting.md),
  [demo §4.4](runbooks/demo.md)). The demo build runs Vite through Node instead of a shell script. Not deployed yet.
* (kb) The Vercel deployment documented end to end: what runs where, both projects, the DNS rows at Spaceship and what
  `dns.sh` and `doctor.sh` then report ([deploy §1.5](runbooks/deploy.md)), what moving the console or checkout would need,
  the go-live checklist, the account (A25) and `security.md` §2.1.2.

### Changed

* (kb) **Event catalog re-derived from the 13 manifests** ([`architecture/event-catalog.md`](architecture/event-catalog.md)): status per D-054
  (102 `implemented`, 21 `implemented†` = published but not yet asserted by a test, 7 designed types still `planned`), actual consumers and handler names,
  13 built events that were missing from the first catalog, four designed identity events renamed or dropped, two dead subscriptions documented (`identity.company.created`,
  `sales.quote.*`). One convention exception flagged: `identity.user.created` carries `email` and `name`.
* (kb) **Data model consolidated from the migrations** ([`architecture/data-model.md`](architecture/data-model.md)): all 127 tables in 14 schemas with purpose, keys,
  RLS status (108 forced, 6 fenced, 13 global or platform), cross-module uuid references and a diagram per module; checked against a migrated database.
* (kb) **Architecture overview §10 "As built"** ([`architecture/overview.md`](architecture/overview.md)): what runs where, the 13 modules with manifest counts,
  ports provided and consumed, integration adapters (live versus simulator), the ops control plane, known gaps. Kill-switch flow §6.4 corrected (guard snapshot
  TTL 5 s; ports refuse with `module_killed`, D-064).
* (product) [Roadmap](product/roadmap.md): Genesis delivery status, exit-criteria evidence (§2.7), H1 starting point (§3.5), H2 and H3 status.
* (kb) Root [`README.md`](../README.md) rewritten with verified commands, ports, demo logins, repository map and the architecture at a glance.

## v0.8.0-beta.8 The front end hosted apart from the back end — 2026-12-28

The web apps can now be deployed and hosted apart from the API (the founder, 2026-12-28: "just make the front end and
back end separate"): [ADR-0034](adr/0034-front-end-and-back-end-hosted-apart.md), the audit in
[hosting-topology.md](architecture/hosting-topology.md). Five batches, each checked by an independent reviewer and
committed with every suite green. Decisions D-2234 to D-2295.

### Added
* (web) Build once, host anywhere: each app reads its API origin from the page at deploy time (`deploy/web/configure.mjs`
  rewrites the page, its CSP, `_headers`, the host configs and the console's service worker), so one build serves any
  API; release archives and an atomic release switch.
* (deploy) A web stack of its own (`deploy/web/stack`): on a server of its own or as a second compose project on the
  API's host; the API stack's edge serves each app `on`, `off` or from the web stack; the console's gate works across
  servers (`OWLETLY_GATE_REMOTE`); ops stays same-origin with the API behind the gate by default and can be served by
  the web stack through a gated `ops-api.<domain>`.
* (core) `OWLETLY_CONSOLE_URL`, `OWLETLY_OPS_URL` and a required `OWLETLY_PUBLIC_API_URL` build every link; trusted
  proxies and the client-IP header (`OWLETLY_TRUSTED_PROXIES`, `OWLETLY_CLIENT_IP_HEADER`); an admin listener for
  health and metrics; a drain on shutdown for a load balancer.

### Fixed
* (live) Live-selling streams reconnect across origins (the CORS preflight allows `Last-Event-ID`).
* (edge) Rate limits key on the client's address behind a proxy, never on a spoofable header (BUG-1233).

Backend modules stay one process group: module groups and per-module services were left out by the founder.

## v0.8.0-beta.7 Compaction, round 2 — 2026-12-27

The second round of the code reduction (D-1695, [compaction.md](architecture/compaction.md) §12 to §17), one batch at
a time against the same API-shape snapshots, plus the defects it found. Decisions D-2172 to D-2233; bugs BUG-1552 to
BUG-1592.

**Result:** 375,307 → 371,460 hand-written code lines outside the tests in this round (370,953 after R4, then +507
for F6's money fixes); 390,046 → 371,460 against the K0 baseline (−4.8 %); with the tests 569,276 → 553,842 (−2.7 %). The 25-35 % target is not reachable without removing
features: compaction.md §16.4 and §17 measure what sharing can still save.

### Changed
* (core) jscpd's Go clone families folded into typed helpers (916 → 491 clones, 7,824 → 3,541 duplicated lines); the
  integration tests' repeated setup in testkit (`must`, `Env.Expect`, `testkit.Data`; Go tests −3,706 lines).
* (integrations) Wire-level golden transcripts of every adapter's requests and answers, and a first adapter kit.
* (console, ops) Form, dialog, section-card and chart kits; one console test harness.
* (ci) Every code budget lowered to the new numbers.

### Fixed
* (payments, integrations) A 2xx whose body never arrived is an unknown outcome, never a success or a failure: a
  bKash v1 refund that may have been executed is recorded for a manual check and never sent twice; Stripe, SSLCommerz,
  Nagad and the SMS routes the same.
* (shield) A courier booking whose answer is lost is recorded as unknown, never booked twice, and settled by the
  courier's lookup or an operator; a parcel the courier cannot take back is always put in the attention queue and
  audited (`shield.parcel.not_cancelled`).
* (integrations) Errors never quote a secret from a URL (a seller's access token, an SMS key, an SMTP password).
* (console) Permission checks follow the server's rule exactly; (core) `owletly seed` is idempotent; signed tokens
  decode strictly; flaky token-tamper tests made deterministic.

## v0.8.0-beta.6 Compaction, round 1 — 2026-12-26

The first round of the code reduction the founders asked for (D-1695, [ADR-0033](adr/0033-compaction-and-code-budgets.md),
[compaction.md](architecture/compaction.md)), eight batches one at a time, each checked by an independent reviewer
and committed only with the full Go suite and every web suite green. No behaviour changed: an API-shape snapshot of
every route, handler input, answer shape, error, event, setting, permission, migration, seeded row and SDK call was
recorded first and held through every batch. Decisions D-2136 to D-2171; bugs BUG-1524 to BUG-1551.

**Result:** 390,046 → 375,307 hand-written code lines outside the tests (−3.8 %), far from the 25-35 % target;
compaction.md §11 names where the rest has to come from.

### Changed
* (platform) A typed handler kit in `httpx` that every module's `http.go` now uses (the handler files −24 to −32 %),
  shared row-scan and transaction helpers, settings declared once in struct tags (settings files −32 %), a demo-seed
  kit.
* (sdk) Request and response types generated from Go by `cmd/gen-sdk` (−8,239 hand-written lines), with a CI check that
  they are current.
* (console, ops) Problem, query, current-user and page-frame kits replacing every copy.
* (all) Dead code deleted; every hand-written file over 800 lines split along its seams.

### Added
* (ci) The compaction's guards: a code budget per area, no hand-written file over 800 lines, knip and jscpd at their
  budgets, golangci-lint's `dupl` and `gocyclo`.

## v0.8.0-beta.5 Beta phase 5: AI, voice and fraud — 2026-12-26

The beta's AI, voice and fraud work ([beta plan](product/beta-plan.md) Track D and A13), seven batches one at a time,
each checked by an independent reviewer, repaired where refuted and committed when green; then a follow-up batch that
checked every bug still open against the code. Decisions D-2041 to D-2135
([ADR-0031](adr/0031-device-reuse-signal-and-calibration.md), [ADR-0032](adr/0032-telephony-gateway-and-bangla-speech.md)); bugs BUG-1445 to BUG-1520, all fixed but BUG-1517 (shield's shipments list is not yet
branch-aware, documented in identity.md §8).

### Added
* (checkout, shield) The shopper fraud-check notice (EN and BN) on every shopper page, its version kept with each
  order's consent record; the shared fraud network uses only orders taken under a recorded notice (D-1686), and flips
  off at graduation where none is recorded.
* (shield) Voice off by default (D-1683) with a manual call queue: the number with a tap-to-call link, "mark as
  called" with the answer, the Bangla call script.
* (brain) Scorecards tracked in git with a CI gate; the server-run harness for the model check (the run itself and the
  50-reply human review are pending on the server); the AI gate records (no paid API fallback, D-1685).
* (closer, sales, connect, ops) The training-data programme behind `closer.training_opt_in` (off): provenance and the
  owner's consent on first-party records, the de-identified export for operators, a synthetic Bangla corpus, the
  fine-tuning recipe and the own-model adapter kept off unless it beats the current path on the scorecards (D-1693).
  Nothing is trained, downloaded or uploaded.
* (shield) The bounded `DEVICE_REUSE` signal behind `shield.device_reuse` (off), the device pseudonym purged 30 days
  after the order; daily calibration with console and ops views, the network view hidden below three workspaces.
* (voice) Owletly's own voice gateway (a hardened Asterisk with a Go service) tested end to end against a softphone;
  self-hosted and simulated Bangla speech providers with a word-accuracy evaluation. Voice stays off until a licensed
  trunk exists (gate G2).

### Fixed
* (shield) Branch-scoped readers see only their own branches' shield rows, assessments, calls and advance payments.
* (brain) The distillation guard refuses teachers under another licence and public addresses in any spelling.
* (deploy) The web host's base images are pinned by digest and checked like every other image.

## v0.8.0-beta.4 Beta phase 4: the autopilot — 2026-12-25

The owner-controlled autopilot ([beta plan](product/beta-plan.md) Track C, C1 to C10), six batches one at a time, each
checked by an independent reviewer, repaired where refuted and committed when green; then a follow-up batch that
checked every bug still open against the code. Decisions D-1966 to D-2040
([ADR-0030](adr/0030-agent-runtime-and-owner-policies.md)); bugs BUG-1396 to BUG-1444, all fixed.

### Added
* (pilot) A new module, behind `pilot.enabled` (off at launch): a closed action catalogue that executes only through
  the same REST paths and permission checks a person uses; a revocable agent principal `pilot@<workspace>` holding
  exactly the enabled actions' permissions, narrowed to the branches and rights of the person who gave them, never
  Owner; audit rows with actor type `agent`.
* (pilot) Owner policies per action (off, dry run, suggest, approve, act) with amount and daily limits, quiet hours and
  branch rows; every policy ships off; `act` needs seven dry-run days or an audited owner override, `act` only on the
  ERP tier and above, money out above Tk 5,000 always two-step (D-1681).
* (pilot) The runtime: durable subscriptions turn events into proposals from deterministic rules, each outcome kept on
  the proposal; the approvals inbox with single-use signed approve and reject links by email and SMS; the dry-run
  shadow log and the daily digest with a one-tap stop; the anomaly stop that pauses an action and opens an ops
  incident; a red-team suite; three live gates for graduation.
* (kb) ADR-0030, the pilot module doc and the autopilot runbook.

### Fixed
* (pilot) Lifting a limit on an acting policy needs a new dry run or the owner's override.
* (notify, identity) The workspace-closure confirmation link no longer sits in the delivery log other admins read;
  failed messages that carried a capability link are never re-sent with a placeholder; the operators' feedback digest
  no longer skips a day when the hourly job drifts.

## v0.8.0-beta.3 Beta phase 3: stores and POS — 2026-12-25

The rest of the beta's stores-and-POS work ([beta plan](product/beta-plan.md) Track B, B3 to B9), one batch at a time,
each checked by an independent reviewer, repaired where refuted and committed when green; then a follow-up batch that
checked every bug still open against the code. Decisions D-1886 to D-1965 ([ADR-0029](adr/0029-branches-branch-scoped-roles-and-pos.md));
bugs BUG-1316 to BUG-1395, all fixed but BUG-1339 (a WebUSB limit with Windows vendor drivers, documented).

### Added
* (pos) owlERP POS, a new paid ERP module: registers per branch, cash sessions with a float, a count and a posted
  variance, counter sales idempotent per register and client id through the sales command path, split refunds at the
  counter, cash movements limited to expense and transfer accounts, receipts with the Mushak-6.3 fields.
* (console) The till app at `/pos`: offline first (a service worker scoped to the till, the branch catalogue in
  IndexedDB, an ordered replay queue with provisional numbers and replay bounds), barcode by keyboard wedge or camera,
  ESC/POS printing over the print dialog, WebUSB or Web Bluetooth, Bangla and English, a manager screen for held sales.
* (pos, books) Counter payments recorded, never initiated (D-587, D-1679): the bKash TrxID or card approval code once
  per workspace, statement matching in books, the POS day on the ops tenant page; Nagad recording built and off.
* (stock) Branch transfers through transit with a receive count and the discrepancy posted; branch prices and branch
  promotions, honoured by sales and the till.
* (billing) POS outlets counted (two registers of a branch are one outlet); ERP Pro includes one.
* (kb) [Retail VAT and fiscal-device research pack](legal/research/retail-vat-and-efd.md); ADR-0029; pos module doc
  and runbook.

### Fixed
* (pos, sales) A back-dated sale by anyone without `pos.register.manage` is never cheaper than today; the till refuses
  to post while its till account differs from books' cash account; an offline till keeps selling through a lapsed
  sign-in for at most the register's `max_offline_hours`.
* (stock) Only an unscoped caller with `stock.pricing.manage` changes workspace-wide prices.

## v0.8.0-beta.3a Beta phase 3a: branches and branch-scoped roles — 2026-12-24

The first half of the beta's stores-and-POS work ([beta plan](product/beta-plan.md) Track B, B1 and B2), built one batch at
a time, each checked by an independent reviewer and committed when green. Decisions D-1862 to D-1885; bugs BUG-1298 to
BUG-1315.

### Added
* (stock) Branches: `stock.branches` with one default branch per workspace, `branch_id` on warehouses and operations,
  the `contracts.Branches` port; console Branches page.
* (sales, books, pulse) The branch dimension on orders, journal lines and invoices; per-branch P&L and order economics.
* (identity) Branch-scoped roles: `cashier` and `branch_manager`, allowed branches on memberships and API-key grants,
  the shared `httpx.BranchScope` helper (403 `branch_forbidden`), Team-page branch assignment, a branch switcher.

### Fixed
* (sales) Returns were readable across branches; the single read now checks the order's branch and the list narrows by
  it ([BUG-1315](logbook/bugs.md#bug-1315)).

## v0.8.0-beta.2 Beta phase 2: platform readiness — 2026-12-23

The public beta's platform work ([beta plan](product/beta-plan.md) Track E), built in six parallel tracks, each item
checked by an independent reviewer, then a full gate. Decisions D-1677 to D-1694 fixed every default beforehand.

### Added

* (identity) **Self sign-up with email verification and password reset**: `POST /public/v1/identity/auth/{signup,
  verify-email, resend-verification, forgot, reset}` with constant-time answers and per-address and per-IP limits;
  console Sign-up, Verify, Forgot and Reset pages (bn/en); terms acceptance with a version on the membership and a
  first-login banner after a change; sign-up open for Bangladesh and Australia, a waiting list elsewhere (D-1691);
  the access allow-list stays the master switch. Operator action `identity.verify_email` as a support lever.
* (identity) **Owner two-step policy** `owner_two_step` (optional by default, D-1682; 7-day grace, recovery by an
  operator); **durable password lockout** (10 failures per 15 min, doubling to 24 h, 429 `account_locked`); a
  **merchant-facing audit log** (`GET /v1/identity/audit`, console Settings → Activity).
* (platform, edge) **Rate limiting that never fails open**: an in-process fallback when the cache is down, with a
  metric and a log line; Caddy rate limits on login, sign-up, recovery and checkout submit; the console gate as a
  switch (`OWLETLY_GATE_CONSOLE`) so `app.` can be served ungated while `ops.` and `mon.` stay gated.
* (privacy) **Export my workspace**, **Close workspace** (30-day scheduled deletion, ledger records kept), shopper
  erasure from the shield network and merchant-facing contact erasure; console and ops Privacy pages;
  [`kb/architecture/data-protection/`](architecture/data-protection/records-of-processing.md) (records of processing,
  retention schedule, DPIA, data-subject-request runbook, processors).
* (deploy) **Point-in-time recovery** (pgBackRest, 7-day WAL, nightly full, restore-to-timestamp test), a **warm
  standby** at a second provider with a promote runbook and a recorded drill (and the abort logic that keeps an
  unpromoted standby, fixed after review), the **graduation rehearsal** (`rehearse.sh graduate`, recorded green),
  Alertmanager **escalation** and an on-call runbook (SEV1 cover 10:00–22:00 Dhaka, D-1692), a self-hosted
  **status page**, a recorded **game day**; **supply-chain pins** (image digests checked in CI, hashed Python
  requirements); **secrets storage** (sops+age, D-1687), JWT key ids with dual validation, versioned crm peppers.
* (billing) The **Mushak-6.3 document**: a pure-Go PDF (bn/en) generated when a Bangladesh invoice is issued, served
  under a signed link, downloadable from the console; books' merchant invoice print reuses it.
* (site, security) The legal footer from one shared `brand/legal-entity.json` (site and Stripe invoices),
  `/.well-known/security.txt` and `/legal/security`, a pentest scope and an OWASP ZAP baseline job, k6 load
  scenarios with a first measurement recorded.

### Fixed

* BUG-1139 (the checkout privacy template's advertising recipient line). The phase's own findings are logged for
  phase 6; the Bangla console UI (E19) is beta.1 by D-1684.

### Verified

* Gate (2026-12-23): Go build, vet, gofmt, staticcheck (56 pre-existing, the phase's two fixed), the full suite
  (62 packages); migrations 0007, 0008, 0020, 0021, 0077, 0078 and the seed on the dev database; all 33 e2e
  scenarios against the rebuilt core; brain (769); web typecheck, ESLint, tests and builds; pricing check; deploy
  config tests (62); whitespace; secret scan.

## v0.8.0-beta.1 Beta phase 1: the foundation — 2026-12-23

The founder asked (2026-12-22) to complete every remaining feature for the public beta, with Lumetrix as Owletly's sole
owner, every external credential in `.env`, no gate waiting on a decision, and a clean codebase. This is the first of
six phases ([beta plan](product/beta-plan.md); programme decisions D-1675 to D-1695).

### Changed

* (billing, ops, console) **Lumetrix is the sole owner, seller of record and invoice issuer** ([ADR-0028](adr/0028-lumetrix-sole-owner.md),
  D-1675): one holder `lumetrix` over the settlement accounts bKash, Nagad and Stripe; migration 0076 rewrites every
  stored `patihash` holder; billing settings `issuer` (legal name, ABN, address, email) and an optional
  `bd_collection_agent` printed only on Bangladesh invoices; revenue and tax reports have one holder row and refuse
  `?holder=patihash`; ops Revenue, Tax, Contingency, the SDK and the console invoice document follow.
* (platform, every integration) **Platform credentials live in the server `.env`** (D-1676): `config.PlatformCredentials`
  reads `OWLETLY_<PROVIDER>_*` for Meta, Stripe, bKash, Nagad, SSLCommerz, Shopify, Daraz, Amazon, Whop, Google,
  AliExpress, the SMS aggregators and the SIP trunk; the integrations hub serves them; the module-settings fields and
  the ops actions that sealed platform keys are gone (five migrations clear stored values); `GET /ops/v1/credentials`
  shows presence and the last four characters; `deploy/prod/.env.example` §5.7, `compose.yml`, `gen-secrets.sh --check`
  and the runbooks describe the one path. Per-workspace merchant secrets stay in the vault.

### Added

* (deploy) `deploy/prod/staging.sh`: the production compose on a throwaway host in live mode with test credentials, the
  place every sandbox run happens; `kb/logbook/sandbox-runs.md` with the record template.
* (platform) The ADR-0026 **epoch marker**: written at first migrate, it refuses live on a simulator database and the
  simulators on live data, and never adopts `live` on a database migrated by a pre-marker build.
* (payments, closer) Payments live gates in `owletly alpha status`; the Meta pasted-token fallback refused in live.

### Fixed

* BUG-1092, BUG-1108 (a bKash advance refunded twice when the answer was lost), BUG-1084 (partial COD subtracted
  twice), BUG-1085, BUG-1100 (full price taken online for pre-order goods), BUG-1136 (a shopper link to an API URL),
  BUG-1142 (lower-case brand names), BUG-1080 (hard-coded refund window). Docs honesty: the bKash and Nagad headers
  say what has and has not run against a sandbox.

### Recorded

* Decisions D-1675 to D-1695 (the founder's instructions and the 17 resolved beta decisions) and the phase's
  engineering decisions; the defects the phase found are logged for phase 6.

### Verified

* Gate (2026-12-23): Go build, vet, gofmt, staticcheck (56 pre-existing), the full suite (58 packages); migrations and
  seed on a rebuilt dev database; all 33 e2e scenarios against the rebuilt core; brain ruff and pytest (767); web
  typecheck, ESLint, tests (1,836) and builds; pricing check; deploy config tests (25); whitespace; secret scan; no
  `patihash` left outside historical notes and the Go module path.

## v0.7.3 Integration of dev, Go 1.27.5, the Git workflow and the production env template — 2026-12-22

The second maintainer's `dev` branch (Vercel as the host of the owletly.com site and the demo: `vercel.json` rendered
from the same header source as every other host, pinned by tests; the demo build runs Vite through Node for Windows)
was reviewed and merged. The founders asked for branch rules, a proper branch hierarchy and one `.env` for every
external service.

### Fixed

* (ci) `govulncheck` was red on `master` and `feat/alpha`: six Go standard-library advisories (`net/http`,
  `encoding/json`), all fixed in Go 1.27.5. `go.mod` now pins `toolchain go1.27.5` and `services/core/Dockerfile` builds
  with 1.27.5; the scan is clean.
* (kb) The onboarding pages pointed newcomers at `feat/alpha` as the integration branch; they now say `dev`.

### Added

* (repo) The Git workflow: [`runbooks/git-workflow.md`](runbooks/git-workflow.md) (`master` production, `dev` integration,
  `release/*`, topic branches, hotfixes, releases by tag), `.github/CODEOWNERS`, `.github/pull_request_template.md`,
  the rulesets to apply once the plan allows them (`.github/rulesets/*.json`), CI on `dev`, `release/**`, `fix/**` and
  `chore/**` as well; repository settings: head branches deleted on merge, squash with the pull-request title, rebase
  merging off, Actions token read-only by default.
* (deploy) [`deploy/prod/.env.example`](../deploy/prod/.env.example): every setting and secret the production stack reads,
  in six groups, with what is required, generated, defaulted or optional per external service; `gen-secrets.sh --check`
  validates the filled file. Commerce, Meta and payment credentials stay in the vault, never in the file.

## v0.7.2 Round two: the found defects, the backlog and onboarding — 2026-12-20

The founder asked (2026-12-18) to fix every remaining bug "including backlogged" and to add onboarding guides to the
knowledge base. Round two covered the 77 defects found during round one and the 5 backlogged items that had waited on
founders' decisions; for those, engineering built the safest default consistent with the standing decisions and
recorded each as a decision row marked *founders' backlog default, to review*.

### Fixed

* (bugs) **72 fixed with regression tests**, each confirmed by an independent reviewer (BUG-1003's reviewer confirmed
  the reported symptom and found a neighbouring dead end, logged as BUG-1155). Highlights: the card-number scanner's
  cubic cost on one unauthenticated request (BUG-1038); pay-first checkout charging the full price for a pre-order cart
  (BUG-1010); a lost-answer bKash refund re-sent and executed twice (BUG-1002); trial-ending notices that outlived the
  purchase; tax summaries reversing voids in the month voided; sales stats and dashboards summing currencies; the
  console's hard-coded taka inputs; shield advance re-checks on amended orders; SchemaForm's removed-entry errors;
  Stripe card error wording; simulator state growth and lock files; the e2e settle wait; the KB contract listing
  `notify`, with a test that keeps the contract's module tables equal to the manifests.
* (backlog) **BUG-0481** operator overrides of a workspace's payment providers, narrowing only within its country pack,
  with a reason, audited, shown in ops and the console. **BUG-0490** international checkout behind the country pack:
  an international address model (Australia with state and postcode rules) and merchant-defined shipping; Bangladesh
  unchanged. **BUG-0501** a bKash v2 tokenized-checkout client (authorize, capture, void, refund, IPN) selected by the
  credential's `api_version`, v1.2.0-beta still the default until validated against a sandbox; every assumption marked.
  **BUG-0600** the hosted shopper pages show the merchant content SSLCommerz's review lists, from the merchant's own
  settings and policy templates with blanks the merchant must fill, and an unchecked consent box. **BUG-1043** days
  follow the workspace's time zone (pulse, sales, crm, the console's ranges) with a pulse migration; Asia/Dhaka
  workspaces unchanged. **BUG-0651** the name is written "Owletly" everywhere D-1081 requires.

### Added

* (kb) **Onboarding guides** in [`kb/onboarding/`](onboarding/README.md): start here with a timed first-day plan,
  setup, a codebase tour, how we work, first tasks and a cheat sheet; reviewed as a first-day developer (25 problems
  fixed), 675 links checked.

### Recorded

* 138 decision rows (D-1537 to D-1674), including the five backlog defaults and the contract amendment for ADR-0026.
* 92 further defects found by the round (BUG-1065 to BUG-1156; 4 fixed, 88 open: 23 S3, 65 S4).

### Verified

* Gate (2026-12-20): Go build, vet, gofmt and the full suite (58 packages); 12 new migrations and the seed on the dev
  database; every e2e scenario against the rebuilt core; brain ruff and pytest (767); web typecheck, ESLint, tests and
  builds; pricing check; `git diff --check`; secret and personal-data scan. All green after two assertion repairs.

## v0.7.1 Bug-fix round and demo — 2026-12-13

The founders asked (2026-12-12) to "fix any existing bugs and make the demo polished and fully functional (as much as
possible)". Every open bug in the [bug log](logbook/bugs.md) was checked against the code, two reviewers each, and every
fix was confirmed by an independent reviewer before a full gate.

### Fixed

* (bugs) **179 open items triaged** (168 logged bugs and 11 findings from the 12 December demo check): 67 were already
  fixed in the code and are now closed with their evidence, 8 were duplicates, 7 intended behaviour (`Won't fix`),
  3 stay open because they need something the repository cannot supply (BUG-0481 a founders' decision on per-workspace
  provider overrides; BUG-0501 bKash v2 sandbox credentials; BUG-0600 the founders' Q73 answer and SSLCommerz's reply).
* (bugs) **92 fixed in code with regression tests** (90 completely, BUG-0199 and BUG-0490 in part), in seven parallel
  tracks: billing (the public catalogue carries the plan-rollover and pack-refund rules; the pricing tables read on a
  phone; USD/AUD sub-cent token prices; approved catalogue status; provider names such as bKash shown properly; a
  suspended workspace can reach billing; ops invoice list; revenue months in UTC), payments (simulator state shared
  between the API and the worker, BUG-0861 S1; Stripe un-cancel; dispute amounts; link-secret rotation overlap),
  commerce (shield advance cap and refund deadline clock; partial refunds; tax-code migration; workspace currency for
  new products), platform (audit retention, tenant creation crash window, migration checksum drift, RBAC billing
  read/manage, path redaction, two-step reset notice, starter academy content, the brain's "confirmed" wording), web
  (SchemaForm editing, Tailwind class merging, focus rings, Bengali day periods, AUD symbol, checkout tax label,
  favicons) and the KB (stale links and module documents).
* (kb) The decision log's numbering: 283 rows had reused D-1000 to D-1082; renumbered D-1138 to D-1420 (D-1421,
  [table](decisions/decision-log-renumbering-2026-12-12.md)); 449 broken link cells repaired (BUG-0966, BUG-0967).
* (repo) Root ESLint configuration: `npx eslint .` works again across all workspaces (gate fix).

### Recorded

* 114 engineering decisions from the fix round (D-1423 to D-1536) and D-1422 (ADR-0022 accepted, BUG-0550).
* 86 further defects the fixers and reviewers found (BUG-0979 to BUG-1064; 9 fixed on the spot, 77 open: 2 S2,
  11 S3, 64 S4), queued for the next round.

### Verified

* Gate (2026-12-13): Go build, vet, gofmt and the full suite; migrations and seed on the dev database; every e2e
  scenario against the rebuilt core; brain ruff and pytest; web typecheck, ESLint, tests and builds; pricing check;
  `git diff --check`; secret and personal-data scan. All green.

## v0.7 alpha platform and founders decisions — 2026-12-08

The founders answered the 101-question alpha questionnaire on 2026-12-07 (decisions D-1019 to D-1120). This release records those answers, builds the platform for the internal alpha (phase 1) and builds the product decisions (phase 2). An adversarial review followed (5 lenses, 34 of 39 findings confirmed and fixed) and then a final verification. Design: [ADR-0026](adr/0026-alpha-on-production-and-sovereign-stack.md). Plan: [alpha-plan](product/alpha-plan.md). Built on `feat/alpha` and rehearsed on one machine. **Nothing is deployed**, and every integration still runs in simulator mode. The founders' later answers (D-1121 to D-1128, 2026-12-11) are recorded, and most of them are not built yet (see *Not done*).

### Added

* (adr) [ADR-0026](adr/0026-alpha-on-production-and-sovereign-stack.md), accepted 2026-12-07:
  * The alpha runs on the production deployment with simulator integrations (`OWLETLY_ALPHA=1`) and graduates to live with a one-shot procedure.
  * It runs on one self-managed VPS in Singapore, on a sovereign stack.
  * Lumetrix is the only public entity.
  * It also sets per-module billing, branches and the owner-as-proxy direction.
* (product) Phase 0 documents:
  * The [alpha and launch plan](product/alpha-plan.md): phases 1 to 5, launch gates, the accounts Lumetrix needs, and 31 conflicts with proposals.
  * The [pricing proposal](product/pricing.md), which is not approved.
  * Outreach drafts: the [bKash email](product/outreach/bkash-email-2026-12.md) and the [Nagad note](product/outreach/nagad-note-2026-12.md).
  * The [accounts and secrets runbook](runbooks/accounts-and-secrets.md), which names every account, key and secret and holds no values.
  * [Legal drafts](legal/drafts/README.md): terms, privacy policy, acceptable use, data deletion, the alpha tester agreement and shopper footers. These are not legal advice and have not been reviewed by counsel.
* (deploy) `deploy/prod/` holds the single-VPS production stack ([deploy](runbooks/deploy.md), [backups](runbooks/backups.md), [monitoring](runbooks/monitoring.md), [go-live checklist](runbooks/alpha-go-live-checklist.md)):
  * Images: core, brain, web (console, ops, checkout and site) and backup.
  * Edge and sign-in: Caddy in front of an Authelia sign-in gate. Admins on `ops.` and `mon.` use TOTP, and allow-listed testers use `app.`.
  * Data services: Postgres 17 with pgvector, plus Redis and NATS JetStream, both with passwords.
  * Database roles: the migration owner and the runtime role are separate.
  * Secrets and provisioning: `gen-secrets.sh` generates secrets and `provision.sh` provisions the server; both are idempotent.
  * Releases: `deploy.sh` verifies each signed image by digest and can roll back.
  * Backups: restic backups with an automated restore test.
  * Monitoring: VictoriaMetrics, vmalert, Alertmanager (Telegram and email), VictoriaLogs with Fluent Bit, Grafana, blackbox probes and a heartbeat.
  * Optional slots: a mail server (docker-mailserver with DKIM, DMARC and MTA-STS), an SMS gateway and an AI model server (`deploy/ai/profiles`).
  * Local rehearsal: `rehearse.sh` runs the stack on `owletly.test` and walks it with 74 checks.
* (ci) GitHub Actions, every action pinned by commit SHA:
  * `ci.yml` runs the go, brain, web and deploy jobs.
  * `release.yml` runs CI, checks the pricing snapshot, then builds and signs the images with cosign keyless signing.
  * `deploy-alpha.yml` deploys the alpha. It runs only when started by hand.
* (platform) Alpha production readiness:
  * Simulator integrations on the prod system need `OWLETLY_ALPHA=1`. The prod config refuses every dev default.
  * The runtime database role is checked at start (BUG-0015).
  * One-shot graduation: `owletly alpha graduate`. A second run is refused (BUG-0811).
  * `owletly admin create` creates the first admin.
  * Operators must sign in with two-step login (TOTP and recovery codes). After 10 wrong codes in a week, the account's two-step sign-in is locked.
  * The console has an allow-list, and sign-up is closed.
  * Tester workspaces and a demo shop.
  * A person who signs in with a one-time password must change it before using the API.
* (notify) New 18th module `notify` ([modules/notify.md](architecture/modules/notify.md), [email-and-sms runbook](runbooks/email-and-sms.md)):
  * Owletly's own email over SMTP submission, with per-message bounce addresses. Bounce and complaint handling blocks the address, which is stored hashed.
  * An SMS router: the licensed Bangladeshi aggregators SSL Wireless and Alpha SMS, Twilio, an alpha-only Android phone gateway, and a simulator.
  * Invitations, owners' alerts, and in-app feedback with screenshots, triaged in ops.
* (brain) AI provider chain ([ai-models runbook](runbooks/ai-models.md)):
  * One OpenAI-compatible adapter. The default order is self-hosted (llama.cpp, Ollama or vLLM), then Gemini, Groq, OpenRouter, DeepSeek and Anthropic. The template always answers last.
  * Daily USD, token and request budgets, overall and per workspace.
  * A circuit breaker per backend and a 12 s deadline for the whole chain.
  * In prod, any backend that may train on prompts is refused.
  * Personal data is masked for every backend.
  * The provider scorecard.
* (site) `apps/site` builds owletly.com, pre-rendered with no client script:
  * The landing page, a real 404, and the legal drafts under `/legal/`, each marked "Draft for review" and noindex.
  * The pricing page, built from the committed catalogue snapshot. `npm run pricing:check` compares the snapshot with a live API.
* (billing) Per-module billing (P2a to P2f, P2s):
  * A module catalogue with tax-inclusive BDT, USD and AUD prices and bundles. Ops can edit it, and it stays a `proposal` until approved.
  * `billing.subscription_items` and an exact quote engine.
  * The configurator, `POST /v1/billing/subscription/modules`. Upgrades are immediate and prorated. Downgrades take effect at the end of the period.
  * Duplicate payments are refunded to the paying wallet.
  * AUD month-end rates come from the RBA and Bangladesh Bank, and a person approves them. A voided invoice is reversed in the month it is voided.
  * Linking an existing Stripe account.
  * owlEDU is free and optional.
  * Old-plan workspaces move to modules at renewal with `billing.migrate_to_modules`.
  * Modules can be bought by card under the Bangladesh card contingency.
  * Warn-first usage counters (P2-14) for seats, orders per month, shield checks and AI conversations. `GET /v1/billing/usage` reports them, and an hourly `billing.usage_check` job sends one notice per limit, level and month. Nothing is enforced.
* (connect, shield) Phase 2 answers (P2g to P2n, P2v):
  * Last unit: an atomic reservation, a per-product safety buffer, and automatic cancellation of the losing order on Shopify, WooCommerce and Whop. On Daraz and Amazon the owner approves the cancellation.
  * Settlement report imports, with fees kept on refunds booked as an expense, and a reconciliation queue.
  * A Meta data-deletion request disconnects the catalog, offers a one-click reconnect, and opens an ops review with a deadline.
  * A per-connection switch for automatic courier booking. It is off by default.
  * A WooCommerce one-time shop code, and "Assist me".
  * Channel-held stock (FBA and FBD) with audited corrections.
  * Trusted-supplier AliExpress auto-orders. These are placed and paid on the merchant's own account, never by Owletly.
  * Ops decisions on dismissals, account moves, default locations and settlements.
  * The shared fraud network receives outcomes only from orders taken on Owletly's own surfaces (D-746). Earlier contributions from platform orders are withdrawn.
* (identity, open platform) Phase 2 platform tasks:
  * An OAuth 2.1 authorization server for `/mcp` (P2q): server and resource metadata, dynamic client registration, PKCE S256, resource binding, a consent screen, refresh rotation and revocation.
  * API-key policy (P2p): new keys get the Sales role by default, and full-access and owner-role assistant keys are refused. An assistant's orders above a set amount wait for a person's confirmation.
  * Official app scaffolds for Zapier, Make and n8n in `integrations/apps/` (P2r).
  * Scheduled tax-rate changes with advance notice (P2t).
  * VAT withholding review with certificate deadlines (P2u).
* (console, ops) Screens:
  * Console: the plan configurator, locked-module navigation, refunds, Stripe linking, key policy, assistant confirmations, the OAuth consent page, owlEDU team progress, and the connect phase-2 pages (last units, reconciliation, settlements, channel-held stock, decisions, help connecting).
  * Ops: the alpha page, Pricing, the billing desk, Feedback, Queues, month-end rates, the tax-rate schedule, and OAuth clients.

### Changed

* (brand) The name is written "Owletly" in running text (B-01). The issuer is "Lumetrix · Owletly team", and patiHash appears in no merchant-facing text or API field. The `notify` module uses the Owletly ink colour.
* (payments, checkout, shield) Nagad is used only for Owletly's own subscriptions (D-1120, D-1123). It is removed from shopper checkout and advance fees by migrations `checkout/0005`, `payments/0006` and `shield/0007`.
* (core) A reply from the brain may take longer when it is served by a self-hosted model on a CPU. The core client sends the brain's shared key and the workspace id. The id stays local: brain keeps budgets per workspace and never sends the id to API providers.
* (ops) Opening a workspace's connect, Meta or API-key data requires an access reason (P2o). The feedback list records one audited read for each workspace it shows.
* (kb) The KB index now lists ADR-0026, the alpha plan, the pricing proposal, the outreach and legal drafts, the `identity` and `notify` module documents, and seven new runbooks. The decision log adds D-1019 to D-1128.

### Fixed

* (platform) Concurrent checkouts and sales-order creation deadlocked the database pool (BUG-0836, BUG-0837).
* (platform) Settings, flag and kill-switch changes reached the worker only after the cache expired (BUG-0859).
* (closer, connect) Five SECURITY DEFINER helpers returned nothing under the production roles (BUG-0860).
* (deploy) Production migrations failed when the owner was not a superuser (BUG-0823).
* (deploy) Rehearsal fixes for compose, Caddy, the gate, Grafana, Fluent Bit, the backup alerts, the restore test and the mail slot (BUG-0824 to BUG-0833, BUG-0850, BUG-0851, BUG-0853 to BUG-0855, BUG-0858).
* (billing) BUG-0571: a second subscription checkout cancelled the first without a refund (BUG-0869).
* (billing) A ladder workspace's configurator would have dropped its modules at renewal (BUG-0882).
* (billing) A settlement "accept" no longer books the fee twice.
* (connect, sales) FBA and FBD orders no longer reserve the merchant's own stock (BUG-0867).
* (ops, apps) Ops was unusable once operators had to use two-step login (BUG-0845). The console sign-in SDK path is fixed (BUG-0835). Phase-2 screen fixes: BUG-0878 to BUG-0881 and BUG-0883 to BUG-0887.
* (connect, console) Last-unit decisions show both orders' channel numbers. Reconciliation amounts are shown in major units.
* (deploy) The owletly-web image builds the pricing page from the committed snapshot and refuses an image without it. The release checks the snapshot before building any image.
* (e2e) Three stale assertions are fixed, found by the final verification:
  * TestBangladeshCardContingency and TestTaxAndRevenue still expected the internal holder `patihash` on the merchant's pay providers. They now check that no holder is shown and that the subscription never names patiHash.
  * TestQuoteToCash failed whenever owletly-brain was down. The core fallback names the regular price after today's price, and the test now accepts that.

### Security

* Two-step login for operators. After 10 wrong second-step codes in a week, the account's two-step sign-in is locked, and an alert is raised.
* A session opened with a one-time password can only change the password (BUG-0874).
* API keys lose their access with their creator, and lose the owner role on a demotion (BUG-0875).
* SMS callback replay is closed (BUG-0876, review 2026-12-08). The nonce uses only the signature headers of the provider that verified the callback, so adding another provider's header no longer gets past it.
* Sender-spoof protection on the mail server (BUG-0877).
* HSTS on `api.`, `auth.` and `mon.`.
* The brain refuses to start in prod without a key of at least 32 characters (BUG-0812).
* Action results are no longer audited raw, so shown-once secrets stay out of the audit log (BUG-0839).
* A one-time password nested in an ops action result is no longer kept for an idempotent replay. This covers `owner.temporary_password` from `ops.create_tester_workspace` (BUG-0844, fixed 2026-12-11).
* Images are signed in the release and verified by digest at deploy. The runtime database role has no superuser, BYPASSRLS or ownership rights (BUG-0015, BUG-0834).

### Not done

* Nothing is deployed. No live provider, platform, mail or SMS route has been used. The live gates F-1 to F-6 and the public-launch gates in alpha-plan §9 are open. The accounts are being set up as needed (D-1127).
* Prices are not approved:
  * D-1121 asks for a recalibration a bit above Zatiq.
  * D-1124 moves billing to prepaid, usage-based action tokens, with Free, Pay as you go and monthly plans. This is not built.
  * Usage limits only warn. Nothing is enforced, and the console has no usage screen yet.
* No real model has been measured. The model will be chosen by the scorecard (D-1125). The Android SMS route is alpha-only and blocks graduation (D-1126).
* There are no live adapters for gateway settlement reports (CSV only). Cancellations on Daraz and Amazon are done by hand after the owner approves.
* The official apps have not been submitted for the vendors' review. MCP confirmation covers `create_manual_order` only, and there is no per-tool consent.
* Open bugs:
  * BUG-0861: a core restart loses open TEST payment sessions.
  * BUG-0852: an operator's two-step reset is not announced to the person.
  * BUG-0821: the confirm_order template wording.
* Founders' answers still needed: CF-01, CF-04, CF-05, CF-12 and CF-13 (each blocks a public-launch gate), CF-03, CF-15, CF-16, CF-18, CF-31, Q-3, and the named admins and on-call pair (A-13, A-16, A-20).
* Phases 3 to 5 have not started: branches and physical stores, the owner as proxy, and sovereign AI and voice.
* Verified at this tree (2026-12-11):
  * gofmt, go vet and go build pass; `make test` passes 56 packages.
  * `make e2e` passes all 24 scenarios against the restarted dev stack.
  * owletly-brain: ruff clean and 651 pytest tests pass.
  * Root typecheck and lint pass with 0 warnings; vitest passes 1,208 tests in 6 workspaces; the build passes.
  * `deploy/prod/tests/run.sh all` passes 27 of 27.
  * The official-app scaffold tests pass 16 of 16.
  * `pricing:check` passes.

## v0.6 owletly connect — 2026-12-05

[ADR-0025](adr/0025-owletly-connect-commerce-platforms.md) (founders, 2026-12-04, D-739 onward): one cockpit over every platform a small business sells on. Built in five build-and-review runs on `feat/owletly-connect`, **in simulator mode only**: no adapter has called a real platform, and every live gate (F-1 to F-6) is open. As built: [overview §10.11](architecture/overview.md); module: [`modules/connect.md`](architecture/modules/connect.md).

### Added

* (connect) New module **`connect`** (owletly connect → *Apps & channels*; suite tier; the 17th module; manifest 0.4.0). It holds connections, sealed credentials, listing links, sync cursors, a webhook inbox, sync runs, payouts and payout lines, oversell and push-failure alerts, privacy requests, sourcing orders and catalog landing links. Schema `connect` has 21 tables under forced RLS (11 migrations). 18 `connect.*` events ([event catalog §3.17](architecture/event-catalog.md)), flags `connect.<platform>.enabled` for 8 platforms, and 12 ops actions.
* (integrations) Integration kind **`commerce`**: one `Provider` interface with declared capabilities, an OAuth 2.0 / 2.1 (PKCE) helper, per-platform webhook verification on the raw body, rate-limit hints and an SSRF guard. Contract-tested live adapters for **Shopify** (GraphQL Admin API 2026-10), **WooCommerce** (key grant, REST wc/v3), **Daraz** (Open Platform), **Amazon** (SP-API), **Whop** (OAuth 2.1 + PKCE or a pasted key), **Google Merchant** (Merchant API v1), **Meta catalog** (Catalog Batch API) and **AliExpress** (dropshipping sourcing). One commerce simulator plays every platform (TEST consent page, signed webhooks, state under `OWLETLY_SIM_STATE_DIR` in dev and test) ([integrations §1.1](architecture/integrations/README.md)).
* (platform) **`platform/vault`**: AES-256-GCM envelope sealing with key ids (`OWLETLY_VAULT_KEY`; previous keys decrypt-only). Connect credentials, app secrets, webhook-endpoint secrets, closer's Meta tokens and WhatsApp PINs and payments' provider credentials are all sealed by it. One platform-wide `connect.rewrap_secrets` re-seals them.
* (connect) Sync engine:
  * Catalog publish and pull, matching by SKU, then barcode, then a title match the owner confirms; per-channel listing data.
  * One stock pool pushed to every linked listing (`available − buffer`, capped, debounced, reconciled). Channel-held FBA / FBD listings are never pushed. The oversell guard pauses a product on every channel.
  * Orders imported idempotently with the channel's prices and tax; tracking pushed back; payouts handled by status.
  * Coalesced "Sync now"; stable catalog landing links for Meta and Google.
* (sales) Channel **`marketplace`**: `Orders.ImportOrder`, `source.marketplace`, channel tax lines (`CHANNEL`, `CHANNEL_REMITTED`), the setting `marketplace_cod_verification`, channel-collected (`platform_collected`) payments with `channel_due_minor`. New ports `OrderRedaction` and `MarketplaceOrderReducer`.
* (books) Per-connection clearing accounts `1158.<id>` (`Ledger.EnsureAccount`), payment method `platform`, channel fees and payouts booked only when paid. New ports `PaymentRefunds` and `OrderCredits`. (crm) `ChannelContactErasure`.
* (closer) **Meta one-click connect**: Facebook Login for Business (Pages, Instagram) and WhatsApp Embedded Signup v4 as a Tech Provider, owner API `/v1/connect/meta/*`. One Meta app (`contracts.MetaApp`), the Meta **data deletion callback** and status page, and **Conversions API** events (Purchase, InitiateCheckout, LeadSubmitted) ([meta.md](architecture/integrations/meta.md)).
* (open platform) API-key **scopes** (`read`, `write`, `webhooks:manage`, `mcp:read`, `mcp:write`); signed **outbound webhooks** (`X-Owletly-Signature`, retries, replay, auto-disable); the **MCP server** at `/mcp` for the owner's own AI assistant; the **AI listing writer** (owletly-brain `POST /v1/listing/write`, facts only, English and Bangla, synchronous or as a job) ([open-platform.md](architecture/open-platform.md)).
* (ops) Connect pages and the tenant Connect panel. Read-only `contracts.ConnectOps` views at `/ops/v1/connect/*` and `/ops/v1/tenants/{tid}/connect/*`, every per-workspace read audited; they include every workspace's connections (disconnected ones too) and a connection's failed imports. A workspace's API keys through `contracts.APIKeyDirectory`.
* (console) *Apps & channels* (`/apps`, `/apps/connections/:id`, `/apps/meta`), the consent confirmation dialog, the product editor's Channels tab, the marketplace card on sales orders, and the *Developer* area (`/developer`, `/developer/webhooks`, `/developer/mcp`).
* (sdk) Modules `connect`, `connectMeta` and `developer`; marketplace fields in `sales`; ops connect reads.
* (platform) Job queue coalesce mode (`jobs.Job.Coalesce`, migration 0002); global-only settings (`x-global-only`); `owletly dev prune-e2e`.
* (e2e) `TestConnect` and `TestOpenPlatform`.
* (kb) ADR-0025; [`modules/connect.md`](architecture/modules/connect.md); [`open-platform.md`](architecture/open-platform.md); eight platform documents; [`runbooks/connect.md`](runbooks/connect.md); overview §10.11; security §2.1.1, §3.6 and §3.7; glossary §5.1; roadmap §3.8.

### Changed

* (connect) Reconnect **in place** keeps a connection's id, links, orders and settings. Connecting the same account again after a disconnect **revives** the old connection, so open orders are never imported a second time.
* (connect) Channel **reductions** (partial refunds, lines the channel cancelled) are applied per order: refunded out of clearing, the order lowered before dispatch, the invoice credited after. Amazon **marketplace-facilitator tax** is kept out of the merchant's revenue and netted out of payouts. Daraz COD is recorded as collected by the channel.
* (connect) Shipments owed to a channel, and confirmed supplier orders, are caught up by the tick (`connect.catch_up`; "Sync now" streams `fulfillment` and `sourcing`). Ready-to-ship pending state is kept on the order link. `health` carries exact attention counts; `/runs` accepts `?status=`.
* (connect) Shopify compliance webhooks reach disconnected connections in every workspace. Amazon buyer data is erased 30 days after the order closes (`connect.pii_retention`).
* (sales) The merchant can no longer dispatch, add tracking to or mark delivered an order the channel ships itself (409 `channel_fulfilled`), and the console no longer offers these actions.
* (closer) The messaging window is capped at Meta's 24 hours (migration 0007). Message tags follow Meta's policy. Private replies are limited to one per comment within 7 days.
* (integrations) The Meta version is pinned at v26.0 everywhere (closer, pulse, catalog, CAPI).
* (payments) Provider credentials are sealed by the vault (`payments.seal_credentials`).
* (kb) The contract is amended (product map, tiers, connect ports, the `commerce` kind, official APIs only, the vault, idempotency, channel-fulfilled orders). Counts re-derived: 17 modules, 181 tables in 18 schemas, 76 migrations, 167 published event types, 87 permissions / 376 settings / 58 flags / 92 actions.

### Fixed

* (connect, sales, books, crm, closer, ops, console, sdk) Run 1 to 5 bugs BUG-0652 to BUG-0750 ([logbook](logbook/bugs.md)). Among them:
  * Two connections could share one clearing account.
  * A channel payment was counted twice.
  * The ordinary sales create path could forge marketplace orders.
  * FBA SKUs would have been converted to merchant-fulfilled.
  * Payouts were booked whatever their status.
  * A push lost a stock change made while it ran.
  * A channel refund before payout stayed owed in clearing.
  * Channel fees were booked twice when a payout arrived before its order.
  * "Sync now" was silently dropped.
  * `connect.rewrap_secrets` missed closer's and payments' secrets.
  * The production CSP blocked the Meta SDK.
  * Daraz COD orders said both "prepaid" and "to collect".
  * The simulator forgot its state after a restart.
  * Ops could not see disconnected connections.
* (connect) Token refreshes are serialised per connection, so racing jobs no longer put a healthy Whop or Shopify connection into `reconnect_required`.
* (connect) A Meta data deletion request now reaches the person's Meta catalog connection (privacy review).
* (kb) Retired-name leftovers and file references garbled by the v0.5.1 mechanical rename. Stale indexes and counts.

### Security

* (connect) **Consent binding** of the OAuth and key-grant callbacks. Without the starting browser's HttpOnly cookie, the grant is parked sealed, and only the person who started it, in that workspace, can confirm it (`POST /v1/connect/consent/{pending,confirm,decline}`). A consent link sent to another shop owner therefore cannot put that shop in the sender's workspace. WooCommerce key POSTs are always parked ([security §3.7](architecture/security.md)).
* (identity) An API key can create only keys within its own scopes and roles (403 `scope_exceeds_key` / `role_exceeds_key`). Revoking a key revokes every key it created (`created_by_key`).
* (platform) One-time secrets (API keys, webhook signing secrets, session tokens, temporary passwords) are never stored by the idempotency layer (`httpx.NoReplay`). A repeat request answers 409 `idempotent_secret_not_replayable`, and migration 0003 scrubbed the stored ones.
* (platform) Development exceptions (SSRF for webhook targets, the public simulator Meta secret) need `OWLETLY_ENV` dev / test (`Config.DevExceptions`); a simulator-mode staging deployment keeps the guards.
* (connect, closer) Ops action input, secrets included, is no longer written to the audit log (BUG-0656, S1).
* (connect, closer) The Facebook user's id and name are no longer audited (BUG-0710).
* (connect, closer) A catalog landing link is no longer one single-use checkout link shared publicly (BUG-0707, S1).
* (connect, closer) Tokens are sealed, webhooks are verified before parsing, merchant URLs pass the SSRF guard, and privacy exports are managers-only and no-store.
* (console) The CSP admits only Meta's JS SDK as a third-party script. `frame-ancestors` and COOP must come from the host ([security §2.1.1](architecture/security.md)).

### Not done

* No live run against any platform or against Meta; gates F-1 to F-6 are open.
* Shopify App Store installs and embedded token exchange.
* Amazon SQS / EventBridge notifications (polling only).
* FBA as a channel warehouse (FBA orders still reserve owletly stock).
* Autopilot rules.
* OAuth for `/mcp`.
* Orders a channel raises after import are not followed.
* A Whop fee kept on a refunded order is left to the next payout.
* No guard on the Meta **Marketing API** version lifetime (about 12 to 13 months; move the pin yearly, [meta.md §2](architecture/integrations/meta.md)).
* Host headers for the console CSP.
* An ops screen for a connection's failed imports (the API and SDK exist).
* BUG-0657: the deploy order for sales' `source` keys.

### Minor-issues pass (2026-12-05)

* (closer, pulse, connect) **Meta API version guard**: a version table with Graph and Marketing expiry dates (sources in `integrations/metaapi`), settings refuse unknown or expired versions per family, a separate Marketing API version for the Conversions API, a daily check with warnings at 90, 30 and 7 days, closer health degraded 30 days before expiry.
* (closer) Meta user hash keyed with `OWLETLY_PII_PEPPER` (ADR-0010) instead of the app secret; legacy hashes still match.
* (connect) Reconnecting cancels a pending disconnect erasure; an erasure already running finishes first (one transaction, lock order shared with reconnect).
* (connect, sdk) Consent binding across origins: credentialed CORS only for `OWLETLY_CORS_CREDENTIAL_ORIGINS`, `SameSite=None; Secure` cookie for cross-site starts, SDK retries without cookies if the browser refuses.
* (connect) `contracts.Connect` removed (it had no caller); resuming, un-killing or reconnecting queues the shipment catch-up at once.
* (sdk, console) Run-5 fields declared in the SDK; the console shows lines a channel reduced after import and tax the marketplace remits.
* (deploy) Host-agnostic security headers for console, ops and checkout from one source (`deploy/web/headers.ts`): CSP, frame-ancestors, COOP `same-origin-allow-popups`, HSTS; generated `_headers`, nginx, Caddy and Envoy configs; drift test. Runbook `runbooks/web-hosting.md`.
* (ops) Failed imports listed per connection with an audited dismiss.
* (product) `owletly PRD v2.docx` generated from `prd-v2.md` (`kb/product/tools/prd_docx.py`); name-casing inventory and scan tool for founders' question B-01.
* (e2e) TestConnect steps m-p: Shopify compliance webhook after disconnect, cookieless consent with owner confirmation, shipment catch-up after a pause, partial refund.

Reviewer's addendum:

* connect: a disconnect erasure now runs in one transaction. It locks the connection (FOR SHARE) and then the request (FOR UPDATE), the same order as a reconnect, and the crm and sales erasure calls run inside it. A reconnect that commits while an erasure runs waits for it, and the erasure stays done. Otherwise the erasure waits for the reconnect, finds the request cancelled and erases nothing. Before, a reconnect landing mid-erasure was overwritten with "completed" after the buyers were erased. A failed erasure rolls back whole and records its error for the retry. Test: TestDisconnectErasureWaitsForAConcurrentRevive.
* @owletly/sdk: a call sent with credentials 'include' (connect Start and reconnect against a cross-origin API) is repeated once without cookies when the browser refuses it with a network error. This happens when the console's origin is missing from OWLETLY_CORS_CREDENTIAL_ORIGINS, which is the production default. Start keeps working and the callback asks the owner to confirm; before, Connect failed with "Failed to fetch". Documented in connect.md §10.
* kb/product/tools/prd_docx.py: lint fixes only (ruff, brain ruleset); the generated Word file has the same text.
* Verified: make test, all 84 e2e tests (TestConnect m to p included), brain pytest (444) and ruff, root typecheck, test, lint (0 warnings) and build. The stack runs on the new binary (migrations 79/79, seed, /readyz ok).

## v0.5.1 Full rename — 2026-12-04

The founders answered report items B-02 to B-05 (D-735 to D-738); B-05 asked for every remaining use of the former name
to go ([ADR-0024](adr/0024-full-rename-to-owletly.md)). Entries from here on use the new names; older entries keep theirs.

### Changed

* (platform) Go module `github.com/patihash/owletly/core`; binaries `owletly-core` and `owletly`; settings `OWLETLY_*`; stream
  `OWLETLY` and subjects `owletly.<type>`; JWT issuer `owletly`; API keys `owletly_sk_`; headers `X-Owletly-*`; metrics `owletly_*`;
  idempotency keys `owletly:…`; stored values `owletly_managed` and refund origin `owletly` (ADR-0024).
* (infra) Compose project `owletly`, database `owletly`, roles `owletly` / `owletly_app`, test databases `owletly_t_*`. Dev data,
  sessions and keys from before the rename are not carried over (migrate and seed a fresh database).
* (brain) Service `owletly-brain`, package `owletly_brain`, settings `OWLETLY_BRAIN_*`.
* (web) Packages `@owletly/*`; `OwletlyClient`, `useOwletlyQuery`, `useOwletlyMutation`, `OwletlyProvider`; storage keys `owletly.*`;
  CSS motion classes `owletly-*`; the deprecated dot alias of the old wordmark is removed.
* (payments) Nagad order ids start `OWL` (provider limit of 20 characters).
* (billing) Invoice series `OWL-BD` / `OWL-INT` (D-736); the one-off rename of the demo platform admin is removed.
* (kb) Living documents, ADR bodies and research carry the new names, with a naming note on dated records; the decision log,
  logbook, older changelog entries, the PRD v1 mirror, ADR-0017, ADR-0023 and `brand/legacy-sola/` keep the former name.

### Fixed

* (checkout) Render-purity lint errors that were already on `master`: confetti scatter is deterministic per piece, the voucher
  error and the prize wheel adjust their state while rendering instead of in effects (the wheel keeps one timer for reduced motion).

## v0.5 Owletly rebrand — 2026-12-04

The founders' decisions of 2026-12-03 (D-661 to D-664, [ADR-0023](adr/0023-rebrand-to-owletly.md), which supersedes ADR-0017), built on the branch `feat/owletly-rebrand` on 2026-12-03 and 2026-12-04 **in simulator mode; nothing is deployed**. The product is renamed from Sola to **owletly** (owletly.com): an owl identity, a five-product family (**owlERP**, **owlKEEPER**, **owlLIVE**, **owlEDU**, **owlXR**) under the owletly parent, an owl-mascot motion language, and one new module, **owlEDU**, the merchant academy.
**The rename is user-facing only (D-664):** text, titles, logos, favicons, colours, manifest names, problem types, demo logins, example domains, shopper pages and the docs changed; the Go module path, module ids, schemas, `SOLA_*` settings, `sola-core` / `sola-brain`, `@sola/*` packages, event subjects, webhook headers, the `sola_sk_` key prefix and the repository name did **not**, and [ADR-0023 §6](adr/0023-rebrand-to-owletly.md) lists every one with the reason.
**owletly's role (D-587) is now visible in the product:** shopper pages present the business owner as the seller, owletly appears to shoppers at most as a small optional "Powered by owletly" line the owner can turn off, and the AI agent speaks as the shop's assistant, never as owletly. Money flows are unchanged: no buyer payment touches owletly.

**By the numbers (change since v0.4):** 16 modules (+1, `edu`) · 155 tables in 17 schemas (+8, all in `edu`; 55 migrations, +2) · 149 event types published (+2, `edu.lesson.completed` and `edu.course.completed`), 121 consumed patterns (unchanged) ·
83 permissions (+5: `edu.read`, `edu.manage`, `ops.edu.read`, `ops.edu.manage`, `checkout.settings.manage`), 346 settings (+5: four in `edu`, `show_powered_by` in checkout), 45 flags (+2), 75 ops actions (+2) · 1,090 top-level Go test functions under `internal/` (1,070 at v0.4; counted 2026-12-04).
Derived mechanically from `go run ./cmd/sola modules --json`, the migrated dev database (155 tables, 55 migrations applied; RLS enabled on 139 tables, forced on 133 and fenced on 6) and grep, as in D-576. The test counts are counts of top-level `Test` functions, **not a pass record**: the full-suite result is the build's and is not asserted here.

### Added

* (brand) **The owl identity** ([brand guidelines](brand/brand-guidelines.md), rewritten): the lowercase `owletly` wordmark whose "o" is an owl face, the parent mark with ear tufts, the app icon, five product marks (owl + SUFFIX in the product colour) in light and dark, favicons and web-app manifests, generated reproducibly from `brand/tokens.json` by `brand/scripts/build_logos.py`. Geometry is measured from the founders' samples and the typeface (Poppins SemiBold) is chosen by a scored fit, not by taste (D-680, D-681). The palette has measured contrast, text-safe `-text` and `-on-dark` variants and a gate, `python3 brand/scripts/palette.py --check` (D-682, D-683). The retired Sola art, generator and tokens are archived in `brand/legacy-sola/` (D-692).
* (ui, motion) **The owl motion language** in `@sola/ui` ([motion](brand/motion.md)): the owl's nine moods (idle blink, look around, follow the pointer, thinking, happy hop, sleepy but awake, wink, shy, static), `OwlLoader`, `OwlSpinner`, `SuccessBurst`, `PageTransition`, a branded skeleton sheen, springy button, switch, checkbox and tab motion, and an owl toast. CSS and SVG only, transform and opacity only, 120 to 250 ms micro-interactions, nothing on an interaction path above 400 ms, `prefers-reduced-motion` respected everywhere, no animation library; the checkout critical path measured 98.1 KB gzipped JavaScript on 2026-12-03 (budget 100 KB). `tokens.test.ts` fails if the CSS drifts from the tokens or a budget breaks (D-685, D-686).
* (edu) **owlEDU, the merchant academy** ([`modules/edu.md`](architecture/modules/edu.md), [ADR-0023](adr/0023-rebrand-to-owletly.md) §3): module `edu` 0.1.0 (suite tier, depends on `identity`); schema `edu` with eight tables, three of them global content with forced RLS and a `read_published` plus a `platform_all` policy (D-675); the workspace API `/v1/edu` (courses, lessons, start, complete, server-graded quiz, dismiss, progress and streaks, contextual tips); the port `contracts.Academy` and the ops authoring routes `/ops/v1/edu/*` with `ops.edu.read` and `ops.edu.manage` (D-674); flags `edu.tips` and `edu.quizzes`; actions `edu.reseed_starter_content` and the dangerous `edu.reset_user_progress`; a starter academy in Bangla and English installed by seed, by the action and on worker start without overwriting operator edits (D-676); answer keys never leave the server (D-678); two events published in the completing transaction (D-677); owlEDU is in every default plan (D-673). **Console:** the academy, lessons with quizzes, progress, quiet tips under the top bar on each area's main screens. **ops:** authoring at `/academy` with a Bangla and English side-by-side editor, preview as a merchant and reorder.
* (checkout) **"Powered by owletly" as a merchant setting**: `show_powered_by` (default true) on the public link view as `merchant.show_powered_by`; `PUT /v1/checkout/settings` with the new permission `checkout.settings.manage`, accepting only that key (anything else is 403 `setting_operator_only`) and audited; a switch in the console's Checkout links page (D-671, D-712). Shopper pages (`apps/checkout`) take the merchant's colour, show a neutral "shop face" instead of the mascot, draw the tab icon and title from the shop and render the footer as its own lazy chunk (D-702 to D-706).
* (closer, brain) **The agent speaks as the shop's assistant**: `persona_name` empty means "<shop name> assistant", saved values "Sola" or "Owletly" are treated as unset, the seeded chat line no longer names the product (D-669); sola-brain's prompt makes the agent the shop's assistant and a new guardrail violation `vendor_named` rejects a reply that names owletly, an owl product or Sola, falling back to the safe template (D-670).
* (kb) [ADR-0023](adr/0023-rebrand-to-owletly.md) (accepted 2026-12-03; supersedes ADR-0017, which is marked superseded with a dated note); [`brand/motion.md`](brand/motion.md); [`architecture/modules/edu.md`](architecture/modules/edu.md); the owlEDU rows of the contract (tier table and the `Academy` port), the data model (§4.16) and the event catalog (§3.16); overview §10.10; roadmap §3.7; the PRD's §5.11; the glossary's brand entries; founders' questions Q76 to Q87.

### Changed

* (apps) **console, ops and checkout rebranded**: names, titles, logos, favicons and web-app manifests, colours, copy. The console groups products in the sidebar by family with the owletly parent (Payments, Plan & billing, Workspace settings) pinned at the bottom (D-693); pages fade up on route change (D-695); success shows the owl's hop only for rare wins (D-698); focus rings are solid and measured (D-715). ops groups modules by family and shows the feature name under the product wordmark (D-707); operator-facing service names (`sola-core`, `sola-brain`) are kept beside the owletly label (D-710, D-720).
* (platform) Manifests carry the product ids `owletly`, `erp`, `keeper`, `live`, `edu`, `xr`, names of the form "<product> · <module>" and the product colour (D-665); the problem `type` is `urn:owletly:problem:<code>` (the `code` is unchanged, D-667); default shopper-page colours follow the new palette, and the default checkout `logo_color` is empty so shopper pages stay neutral without a merchant colour (D-679, D-713).
* (billing) **New platform invoices and credit notes are numbered `OWL-BD-…`, `OWL-INT-…` and `OWL-BD-CN-…`**; issued `SOLA-…` numbers are never rewritten, each prefix keeps its own gapless series and an operator override of `invoice_prefixes` still wins (D-666). The issuer lines read `patiHash · Owletly team` and `Lumetrix · Owletly team`; plan names read "owletly free", "owlKEEPER", "owlERP Shield", "owlERP Books + Stock", "owletly suite: Growth" and "owletly suite: Scale".
* (seed, config) The demo platform admin is `ops@owletly.local` (an existing `ops@sola.local` is renamed in place; the password `sola-dev-password` is unchanged, D-672, D-717); `.env.example` names the production hosts `app.owletly.com`, `ops.owletly.com` and `pay.owletly.com`.
* (kb, README) The root README and the living KB documents say owletly and use the family map; **dated records keep "Sola" with a note** (the decision log, the logbook, the older changelog entries, accepted ADR bodies, the PRD v1 mirror, the evaluation of v1, the founders' questions and the legal and provider research). Brand guidelines §2.4 references became §3.1 and §12; links to the retired Sola art are code spans that point to `brand/legacy-sola/` (BUG-0614).

### Fixed (found by the independent review, D-711 to D-720)

* Shopper-facing copy no longer names the vendor (the card note, the seller disclosure), owners can turn the footer off, and the default merchant colour is no longer owl teal (BUG-0628, BUG-0629, BUG-0630, BUG-0620); the agent's default persona and the brain's prompt no longer name the software vendor (BUG-0603, BUG-0604); success toasts no longer hop for every save (BUG-0632); faint or missing focus indicators (BUG-0633); the SDK's network error and local problem type (BUG-0631); leftover Sola in the living docs and one console preview (BUG-0634). Open items from the rebrand are in the bug log, not repeated here.

### Not changed on purpose

* The identifiers listed in [ADR-0023 §6](adr/0023-rebrand-to-owletly.md): Go module path, module ids, schemas, database name and roles, `SOLA_*`, npm names, service and binary names, Makefile targets, event subjects and stream, the `sola_sk_` prefix, the JWT issuer, `X-Sola-*` headers, provider metadata keys, browser-storage keys, issued `SOLA-…` invoice numbers and the demo password value. A mechanical rename is a separate future job (founders' question Q81).
* The two Word files at the repository root (`Project SOLA Draft.docx`, `Project SOLA PRD v2.docx`) are dated copies and still say Sola.

## v0.4 Bangladesh card contingency — 2026-12-03

The founders' decisions of 2026-12-03 (D-585, D-586, D-587), built the same day **in simulator mode, against local databases and HTTP fakes of the providers**. bKash and Nagad stay the Bangladesh rails; **if either rejects Sola, operators switch it off from the ops console and Sola runs on Visa and Mastercard**. That fallback is built now and **dormant: every switch is off by default and nothing changes for anyone until an operator turns one on**.
**Shopper side (Flow B):** Bangladeshi merchants accept Visa / Mastercard through a local gateway on the **merchant's own account**, **SSLCommerz** first (Stripe cannot onboard Bangladesh-registered merchants), which per its documentation also carries bKash and Nagad. **Subscription side (Flow A):** Bangladeshi merchants may pay their Sola subscription by Visa / Mastercard through **Stripe Billing on the team's Stripe account (Lumetrix)**, superseding D-508's "never offered the Stripe rail" **only while the switch is on**.
**Sola's role (binding, D-587):** a dashboard for business owners; it never takes, holds, pools, routes or forwards a buyer's payment, takes no cut and is never the buyer's merchant of record; its own revenue is subscriptions only. **Nothing moves real money. Nothing has been run against SSLCommerz's sandbox or Stripe's test mode. No legal or tax position is verified** (Bangladesh Bank card limits for a business paying a foreign SaaS, Lumetrix's possible Bangladeshi tax exposure, licensing and escrow questions are counsel's: [legal §8 Q14 and Q19 to Q22](legal/bangladesh-payments-and-bkash.md), decision report P1-16), and the code refuses to switch the subscription card on in live mode until counsel's written clearance is recorded. Built by the payments, billing, ops, checkout, shield, books, pulse and platform teams, the console, ops and checkout apps, the E2E and the integration-research roles.

**By the numbers (change since v0.3):** 15 modules (unchanged) · 147 tables in 16 schemas (unchanged: no new table; 53 migrations, +3: payments `0005_sslcommerz`, billing `0004_card_contingency` and `0005_payment_action_required`) · 147 event types published (unchanged: **no new event**), 121 consumed patterns (unchanged) ·
78 permissions (unchanged), 341 settings (+3), 43 flags (+3), 73 ops actions (this phase added none; v0.3 reported 72) · 1,070 top-level Go test functions under `internal/` (1,014 at v0.3; counted 2026-12-03) · 4 new TypeScript test files and 8 existing ones extended (the vitest totals were not re-counted).
Derived mechanically from `go run ./cmd/sola modules --json`, the migration files, the migrated dev database (147 tables, 53 migrations applied) and grep, as in D-576. The test counts are counts of top-level `Test` functions, **not a pass record**: the phase's full-suite run is reported by the build, and the black-box scenario is listed below, not asserted green here.

### Added

* (payments) **SSLCommerz adapter `payment.sslcommerz`** (raw HTTPS, no SDK; simulator by default and never constructed in simulator mode; hosted redirect only, never "Easy Checkout"; BDT 10.00 to 500,000.00) and its simulator behaviour (TEST page; approve, decline, expire, below-minimum), with the IPN hook `POST /hooks/payments/sslcommerz` and the browser return by form POST. **An IPN or return is only a hint**: `verify_sign` is a filter (401 when missing, wrong or another store's); a payment is applied only after the transaction query and the **Order Validation API** with the merchant's own credentials and an exact `tran_id`, BDT and amount match (D-057, D-588, D-589, D-601).
  Refunds by API stay pending until the status query says `refunded` (`payment.RefundQuerier`, polled by the reconcile job; a refund accepted without a reference becomes a manual refund). Migration `0005_sslcommerz` (the provider CHECK). Module [`payments.md`](architecture/modules/payments.md) §14.
* (payments, platform) **Gated pack data and one switch for the shopper side**: country pack `BD` (version `2026.12.3.2`) lists `sslcommerz` and the `card` method as **gated**; only payments applies them, and only while the flag **`payments.bd_card_contingency`** (default off, global or per workspace) is on (D-598). Credentials `credentials.sslcommerz.{store_id, store_passwd (masked), channels auto/cards/all, base_url (operator-only), mode}` (writable only while the switch is on, D-604), the kill flag `payments.provider.sslcommerz.enabled`, reason `contingency_off`, health `bd_card_contingency`.
* (billing) **Subscription card contingency** ([`billing.md`](architecture/modules/billing.md) §3.10, billing 0.2.0): flag **`billing.bd_card_contingency`** (default off), settings `bd_card_contingency_counsel_cleared` (default false) and `bd_card_contingency_currency` (USD), `card_contingency` on the subscription view and `card` on plans, `provider: "stripe"` on checkout and change-plan. The subscription **moves** to the Lumetrix / Stripe rail (issuer and holder Lumetrix, USD, `SOLA-INT`, GST export only with documented evidence, otherwise held for review, never GST10) and returns to the Bangladesh rail when the card subscription ends; an overdue BDT invoice is voided `superseded_by_card` (D-609 to D-614, D-618).
  Migration `0004_card_contingency` (`subscriptions.contingency`). Port extensions `CardContingencyGate` and `CardContingencyDetail`.
* (billing) **Renewals that wait for 3-D Secure** (BUG-0567): `invoice.payment_action_required` handled (the invoice is pulled from Stripe before its hosted link is stored), `action_required` and `action_url` on invoices, the notice `payment_action_required`, reminders with the link, dunning kind `action_required`, TEST page kind `invoice` in the simulator; migration `0005_payment_action_required`. Likelier for Bangladeshi cards, handled for every Stripe-rail workspace.
* (ops) **Bangladesh contingency panel** ([`ops.md`](architecture/modules/ops.md) §5): `GET /ops/v1/payments/contingency` (`ops.flag.read`; `?tenant_id=&reason=` is an audited tenant read) lists every switch involved (wallet kill flags on both sides, both contingency switches, SSLCommerz's kill flag, the live-mode flags, `billing.suspend_on_nonpayment`) with defaults, global values and per-workspace overrides, what is engaged, the counsel gate and its warning, and billing's side; changes still use the audited flag endpoints.
  **The counsel gate** (D-615, D-616): in live mode ops refuses `billing.bd_card_contingency` with 422 `counsel_not_cleared` (audit `ops.flag.refused`), and recording `bd_card_contingency_counsel_cleared` needs a reason that names counsel's advice.
* (checkout, shield, books, pulse) The card option **"Pay now by card (Visa / Mastercard)"** on the pay-first page and **"Card (Visa / Mastercard)"** on shield's advance page, offered only through a usable payments provider, with the note that the shopper pays the shop directly (D-606); books posts SSLCommerz captures to `1155` and its fee at capture (Dr 6310 / Cr 1155; setting `capture_fee_providers`, D-603); pulse uses the real gateway fee; shopper pages name the business owner as the seller.
* (apps) **ops**: **Payments → Bangladesh contingency** page (switches, counsel dialog, guided procedures, per-workspace pilot) and a "Bangladesh rails" line on Overview; **console**: Plan & billing "Pay Sola by card" with the notice in English and Bangla, plans with the card price, Payments → Providers → SSLCommerz (credentials, channels, enable); **checkout**: card copy and status text. `@sola/sdk` additive.
* (integrations research) New folder [`architecture/integrations/`](architecture/integrations/README.md): [`sslcommerz.md`](architecture/integrations/sslcommerz.md) and [`stripe-bd-cardholders.md`](architecture/integrations/stripe-bd-cardholders.md) (Bangladeshi cardholders on Lumetrix's Stripe account; Stripe Connect account types and liability), decisions D-588 to D-597.
* (tests) Per behaviour: the adapter (identifiers and amounts, request shape, verify-before-trust, refunds, forged and replayed IPNs, credentials never leaked, mode and host agree, a refund whose answer was lost); payments (dormant by default and invisible outside Bangladesh, per-workspace switch, simulator end to end, a live adapter against an `httptest` fake, form-POST return); billing (tax decision, dormant, checkout, adoption, return, overdue BDT invoice superseded, paid-up period kept, an older checkout adopted, counsel gate, first invoice before the subscription events, 3-D Secure renewals); ops (panel, authorisation, live-mode gate); checkout, shield, books, pulse; country pack gating; Stripe Connect Standard accounts and no application fee.
  New vitest files: `apps/console/src/modules/billing/lib/card.test.ts`, `apps/ops/src/lib/contingency.test.ts`, `apps/ops/src/pages/contingency/ContingencyPage.test.tsx`, `packages/sdk/src/modules/payments.test.ts`. The black-box scenario `TestBangladeshCardContingency` (`services/core/e2e/card_contingency_test.go`) covers dormant, operator switches, card checkout, advance, refund, subscription and restore ([`runbooks/e2e.md`](runbooks/e2e.md)).
* (kb) [ADR-0021](adr/0021-payment-providers.md) v0.4 note (option T4 built dormant, D-585 to D-587), dated notes on [ADR-0022](adr/0022-tax-per-market-country-locked.md) (the one exception to "the rail fixes the issuer") and [ADR-0019](adr/0019-country-packs.md) (gated pack data); the integrations index; event catalog (payload notes, **no new event**), data model (53 migrations, no new table), overview §6.5, §6.6, §10.4, §10.6, §10.7 and the new §10.9, security §4, the legal research note and **Q19 to Q22**, roadmap §3.4 and §3.6, runbook cross-links, README map. [BUG-0568](logbook/bugs.md) (KB map missed the new folder) is addressed here.

### Changed

* (payments) **Stripe Connect uses the merchant's own full Stripe account** (Standard-equivalent controller properties), not Express; Sola refuses to charge on any account that is not merchant-owned (`reconnect_required`, audit `payments.provider.account_refused` / `account_replaced`); **no application fee is ever computed or sent** (`platform_fee_bps` capped at 0, the request type has no fee field); every provider view carries a `relationship` (D-587, BUG-0565, BUG-0566). Nothing is live, so no real account was affected.
* (kb) The sentences "no card payments for Bangladeshi shoppers" and "the Stripe rail is never offered to a Bangladeshi workspace" now carry "unless the dormant contingency is switched on" in the overview, runbook and legal research; ADR-0021's T4 option and "revisit when" trigger record that it fired. The data model now says 53 migrations; 147 tables and 147 event types are unchanged.
* (runbooks) [`local-dev.md`](runbooks/local-dev.md) says which command builds the server for a detached restart (BUG-0569).

### Fixed

* Bugs found while building (status in [`logbook/bugs.md`](logbook/bugs.md), which the orchestrator owns): BUG-0565 and BUG-0566 (Express accounts and the dispute-evidence wording), BUG-0567 (3-D Secure renewals), BUG-0568 (KB map), BUG-0569 (restart builds the CLI), **BUG-0570** (a paid older contingency checkout would have been ignored; fixed before finishing, with a test); open: BUG-0571 (two completed card checkouts, the second replaces the first without a refund) and BUG-0572 (`billing.sync_from_stripe` cannot recover a not-yet-adopted checkout).

### Security

* Verify before trust on every SSLCommerz notification; exact amount match with the stored attempt amount (never the posted one); a fresh `val_id` only; `GatewayPageURL` must be https on the configured host (no open redirect); credentials travel in SSLCommerz's query strings, so the adapter never logs a URL and strips it from transport errors; `base_url` is operator-only and the sandbox host is refused in live mode; merchant store passwords are masked on every read.
* No card data touches Sola on either side (hosted pages only, SAQ A); Stripe's hosted invoice link is checked (https, `stripe.com` in live mode) after a pull from Stripe before it reaches an owner; a subscription is adopted only after a verified pull of the workspace's own customer and Sola's marker.
* The counsel gate is enforced twice (ops at the flag write, billing at run time) and audited; every switch is a manifest flag and every write is in the audit log.

### Not done, gated or known (details: [ADR-0021 v0.4 note](adr/0021-payment-providers.md), [integrations README §4](architecture/integrations/README.md), [runbook §3.2, §3.3, §10.5](runbooks/payments.md))

* **Nothing is live and nothing was run against a provider.** The SSLCommerz adapter and the Stripe contingency requests were exercised only against fakes built from the providers' documentation; the sandbox runs of runbook §9 (SSLCommerz sandbox, Stripe test mode with a Bangladeshi test workspace) are open and block every live switch. SSLCommerz's licence status is as it states, not checked against Bangladesh Bank (D-597).
* **Counsel and provider answers are open**: Lumetrix's Bangladeshi exposure (legal Q14, P1-16), Bangladesh Bank card limits and the buyer's bank's VAT deduction (legal §4.8, Q19), the GST export evidence (Q20, ADR-0022 G3), licensing, escrow and marketplace questions with a card gateway (Q21), wallets through SSLCommerz after a bKash or Nagad rejection (Q22), and SSLCommerz's Q-S1 to Q-S7.
* **Founders' questions**: fees acceptable for small merchants and whether Sola tells merchants to apply to SSLCommerz (SSLCommerz Q-F1); USD or BDT on the card rail (Stripe Q-F1); what happens to running card subscriptions when the switch is turned off (today they continue; Stripe Q-F2); Stripe's own confirmation e-mail on top of Sola's 3-D Secure notice (Stripe Q-F4); whether forgiving the days between an overdue BDT invoice's period start and the card start is the business rule (D-612).
* **Gaps**: the Sola checkout page does not show the merchant's terms, refund policy, delivery times, trade licence number or an unchecked consent checkbox that SSLCommerz's website review lists (research §3.3, Q-S2); a `risk_level = 1` SSLCommerz payment is captured like any other, not held for review (D-592); no dispute or settlement feed from SSLCommerz (chargebacks and payouts are in the merchant's panel; books reconciles `1155` against the bank); a second paid try under one `tran_id` is reported, not recorded; a changed `store_id` while attempts are open can hide an old-store payment; merchants with an existing Stripe account cannot link it by OAuth (a new account is created) and Accounts v1 controller properties are used, not v2; the Standard controller request and Lumetrix's platform profile are unconfirmed in Stripe test mode; the BIN is not sent to Stripe as a customer tax id (D-618); Stripe's `tax_id_collection` with an existing customer is untested.

## v0.3 Tax, revenue & advance fee — 2026-12-02

The founders' follow-up request of 2026-12-02, built the same day **in simulator mode, against local databases and HTTP fakes**: tax per market that is **locked to the workspace's country**
([ADR-0022](adr/0022-tax-per-market-country-locked.md)); Sola's own revenue shown as a total and **categorised by holder entity and settlement account**; the **bKash subscription terms and the Bangladeshi
law that applies** researched and turned into product constraints ([`kb/legal/`](legal/README.md)); and **shield's advance fee moved onto the payments integration** (ADR-0021 step 4), with **Nagad kept as a first-class
Bangladesh provider next to bKash** (founders' decision of the same day; patiHash holds a Nagad merchant account too). **Nothing moves real money. No rate, rule or classification has been verified by a tax adviser or a lawyer**
(every value is `verified_by_adviser: false`); issuing live tax invoices stays gated on the counsel items in the ADR and the checklist in [`runbooks/tax.md`](runbooks/tax.md) §10. Built by the platform, books, sales, checkout,
billing, payments, shield, ops and legal-research teams and the console, ops and checkout apps.

**By the numbers (change since v0.2 Payments):** 15 modules (unchanged) · 147 tables in 16 schemas (+5: four in `billing`, one in `shield`; 50 migrations, +7) · 147 event types published (+3), 121 consumed patterns (+5) ·
78 permissions (+1), 338 settings (+14), 40 flags (+3), 72 ops actions (+6) · 1,014 top-level Go test functions under `internal/` (934 at v0.2; counted 2026-12-02) · 10 new TypeScript test files (listed under tests; the vitest totals were not re-counted).

### Added

* (platform) **`internal/platform/taxpack`**: the country-locked indirect-tax engine (pure, no I/O). Regimes `BD_VAT` (VAT 15 %, 7.5 % trading stage, 5 % truncated, zero-rated, exempt, input codes; Mushak-6.3 and 6.7; registration statuses; half up per line),
  `AU_GST` (GST 10 %, GST-free, export, input taxed, capital purchases; "Tax invoice"; half up per document) and the explicit `UNCONFIGURED` regime for every other country (no tax computed, "Invoice" and a footer, no codes, nothing borrowed). Every rate and rule carries source, access date,
  confidence and `verified_by_adviser`; operator overrides (books global setting `tax_rate_overrides`) are effective-dated, sourced and country-locked by a generated JSON Schema; `TestParityWithResearchJSON` keeps the Go data equal to the research file.
  `countrypack.Pack.TaxRegime` names the regime (pack version `2026.12.3`). New port `contracts.TaxRegimes` (provided by books).
* (books) **Country-locked tax** (migration `0005_tax_country_lock`, [`books.md`](architecture/modules/books.md) §3.9): `taxes.country`, database triggers (`BK006`) and a CHECK so a company can only store or use its own country's codes, regime seeding (`VAT7_5` / `VAT7_5P` new; AU codes; none for
  unconfigured countries; AU chart names "GST collected / paid"), the company's tax registration (`PATCH /v1/books/company`), `GET /v1/books/tax-regime`, a computed `tax_document` on invoices (Mushak-6.3 / "Tax invoice" / "Invoice") and the invoice's regime snapshot and buyer tax id; problem codes
  `tax_country_locked`, `tax_regime_unconfigured`, `tax_rate_locked`, `tax_scope_mismatch`, `tax_not_registered`.
* (sales) Regime defaults for `vat_inclusive`, `default_tax_bps` and rounding (half up: A$10.05 ex GST now has GST A$1.01), the line's regime `tax_code` (migration `0005_tax_codes`; `NO_TAX` where no regime computes tax), refusal of a catalog rate outside the regime (422 `tax_country_locked`), `GET /meta` tax fields.
* (checkout) `tax_label` ("VAT" / "GST" / none) on every totals object; **Nagad as a pay-first method** next to bKash (`online:nagad`).
* (billing) **VAT / GST on Sola's own invoices, by the issuing entity** (migration `0003_tax_revenue`, [`billing.md`](architecture/modules/billing.md) §3.5): patiHash (Bangladeshi VAT, default `VAT15`, Mushak-6.3) on the bKash / Nagad rail, Lumetrix (Australian GST; `GST_EXPORT` only for a documented
  business abroad) on the Stripe rail; price basis per currency; a frozen tax snapshot; invoices numbered per fiscal year in Bangladesh; buyer details (`PUT /v1/billing/tax-profile`); **VAT withheld at source** accepted as settlement with a Mushak-6.6 certificate recorded later; **credit notes** for refunds
  (`billing.record_refund`); Stripe tax rates created per (regime, code, rate) and the tax mirrored from verified webhooks; consumers outside Australia held for review (`billing.review_tax_profile`).
* (billing) **Revenue and tax reporting**: `contracts.Billing.Revenue` and `TaxSummary`; the dated FX table (`billing.set_fx_rate`, `billing.list_fx_rates`); two reconciling levels (settlement account, holder entity) plus currency and a converted total labelled a management view; MRR and ARR per holder.
  **Bangladeshi workspaces pay by bKash or Nagad** (their choice; both settle to patiHash; per-provider kill flags `billing.provider.<name>.enabled`); the second capture of a double payment is recorded, never dropped.
* (payments) **Nagad adapter** (`payment.nagad`, wraps the wallet kind's Nagad client): first-class and enabled by default in Bangladesh; no refund API, so refunds are pending **manual refunds** the merchant confirms or cancels (`POST /v1/payments/refunds/{id}/confirm|cancel`);
  migrations `0003_nagad`, `0004_nagad_first_class`; checkout migration `0004_nagad_method`.
* (shield) **Advance fee on the payments integration** (ADR-0021 step 4; migration `0006_payments_rail`, shield 0.3.0): attempts created through `contracts.Payments`, the shopper chooses bKash or Nagad, retry after a decline, refunds on cancellation to the original payment within Bangladeshi deadlines
  (events `shield.advance_fee.refund_due` and `.refund_overdue`), books and sales post the advance **once**, Bangla disclosures and country-locked advance-fee rules (`GET /v1/shield/compliance`: cap while goods are not ready to ship, refund clock, hand-over hours), the one-off action
  `shield.migrate_advance_payments` for in-flight wallet advances.
* (ops) Revenue and Tax: `GET /ops/v1/billing/revenue` and `/billing/tax-summary` (JSON and CSV), permission `ops.billing.read`; the ops console's **Revenue** page (account and holder cards, monthly columns, FX rates panel, CSV) and **Tax** page (regimes with sources, operator rate overrides, tax collected, CSV).
* (apps) **console**: Tax details on Plan & billing, the tax document panel on books invoices, the regime and registration panel on Books → Taxes, a bKash or Nagad choice when paying, Nagad credentials and manual-refund confirmation in Payments, the advance-fee panels in shield. **checkout**: the advance-fee screen with a provider choice and retry.
  `@sola/sdk`: tax, revenue, provider-choice and advance types (additive).
* (tests) Per behaviour with the testkit: the country lock in the API, the schema and the database (including a migration test on a pre-lock database and a test that the migration's code lists equal `taxpack`), UNCONFIGURED, non-registered merchants, overrides, rounding, Flow A per issuer and customer country, VAT withheld at source, credit notes,
  Stripe tax rates, revenue reconciliation and FX, bKash-or-Nagad payment, shield's advance fee through the real payments module (decision paths, retry, refunds, exactly-once accounting under redelivery, in-flight migration). New vitest files: `apps/checkout/src/checkout/advance.test.ts`,
  `apps/console/src/modules/{billing/lib/pay,billing/lib/tax,books/lib/tax,payments/lib/credentials}.test.ts`, `apps/console/src/modules/shield/components/advance.test.tsx`, `apps/ops/src/lib/{revenue,taxRegimes}.test.ts`, `apps/ops/src/components/MonthlyColumns.test.ts`, `packages/sdk/src/modules/billing.test.ts`.
* (kb) **[ADR-0022](adr/0022-tax-per-market-country-locked.md)** and dated notes on ADR-0019 (tax regimes per country) and ADR-0021 (advance fee on payments, Nagad, accounts and holders); the legal and regulatory research folder [`kb/legal/`](legal/README.md) (Bangladesh payments, bKash and the law; tax per market and its JSON seed);
  new runbook [`runbooks/tax.md`](runbooks/tax.md) and tax, revenue and advance-fee sections in [`runbooks/payments.md`](runbooks/payments.md); event catalog (3 new types, changed payloads and consumers), data model (5 tables, columns, retention), overview §10.8, the architecture contract (port `TaxRegimes`, `Billing.Revenue` / `TaxSummary`, `nagad`); module documents `books`, `sales`, `billing`, `checkout`, `payments`, `shield`, `ops`; roadmap Payments track.

### Changed

* (billing) Invoices carry `net_minor + tax_minor = amount_minor`; a subscription's `amount_minor` is the catalog **price** per interval, not the taxed total (so MRR and renewals ignore the tax); invoice numbers in Bangladesh restart each fiscal year (July–June).
* (books) Tax codes belong to a country; the default sales rate, `delivery_tax_bps` and the 0 % codes follow the company's regime and registration status instead of Bangladesh's; order lines use the regime's codes; `tax_rounding` defaults to the regime's level (Australia: per document).
* (sales) Tax rounding is half up (was banker's), per the regime; order-line tax labels name the regime's codes (`GST10`, not `VAT10`).
* (shield) The `wallet` kind is **deprecated** for advance fees (kept only for attempts requested before 2026-12-02); `shield.advance_fee.paid` / `.refunded` carry `rail`, `provider` and `payment_attempt_id`; books and sales ignore the money of rail-`payments` events (they post from `payments.payment.*`).
* (payments, checkout) Bangladesh providers are `bkash` and `nagad`; default `providers_enabled` follows the pack (`bkash`, `nagad`); default checkout `payment_methods` gain `nagad` (Bangladeshi workspaces that offered bKash are backfilled).
* (adr, kb) The decision-log row D-538 ("Nagad off by default") is superseded by the founders' decision of 2026-12-02. Counts in README, data model, event catalog, overview and roadmap now say 147 tables, 50 migrations and 147 event types.

### Fixed

* Bugs found and fixed while building: [BUG-0507](logbook/bugs.md) (every workspace was provisioned with Bangladeshi VAT codes), BUG-0508 (a default tax rate of 15 % in every country), BUG-0509 (order invoices hard-coded Bangladeshi codes), BUG-0510 (books company country disagreeing with the workspace),
  BUG-0511 (sales labelled every tax "VAT"), BUG-0512 (banker's rounding against the ATO rule), BUG-0513, BUG-0515 (invoices numbered per calendar year, not per fiscal year), BUG-0516, BUG-0518 (the advance would have been posted twice), BUG-0519 to BUG-0521. The rest of BUG-0496 to BUG-0523 (research findings that this phase's code addresses, and review findings) are in the log, whose owner keeps their status.

### Security

* The tax lock is checked at the API, in the settings schema and in the database; a code of another country cannot be stored or used even by a direct write.
* Nagad's unsigned callbacks are treated as hints and pulled from Nagad before anything is applied (D-057); manual refunds are never sent to a provider; operator rate overrides are global-layer only (a merchant's value is ignored) and audited; `ops.billing.read` guards the platform-wide revenue and tax reports.
* A consumer outside Australia is held for operator review before buying a plan; a payer who completes both wallets is never charged silently (the second capture is kept and flagged).

### Not done, gated or known (details: [ADR-0022](adr/0022-tax-per-market-country-locked.md), [runbook §12](runbooks/tax.md))

* **Everything tax is unverified by an adviser** (G1 to G7 in ADR-0022: the rate and service code for Sola's subscription, patiHash's VAT registration, Lumetrix's GST treatment abroad, revenue attribution between the entities, merchant-side defaults, the Counsel status tables, **Nagad's merchant terms, which were not researched**).
  Live tax invoices, filings and customer statements about tax stay gated; the four payment switches of v0.2 are still off and no sandbox run is recorded.
* Only Bangladesh and Australia have regimes; every other country computes no tax. Stored books tax codes are **not migrated** when a rate changes (drift is reported); changing a workspace's country is not a guarded action; one override per code; Stripe subscriptions keep their original tax rate.
* Not built: the Tk 30 lakh / 50 lakh and A$75,000 threshold monitor, Mushak-9.1 and BAS exports, the Mushak-6.3 PDF, the turnover-tax invoice, non-creditable GST, an ops list of workspaces in unconfigured countries, executing refunds on the provider, a bKash v2 adapter (the adapter targets v1.2.0-beta; BUG-0501).
* The checkout app still prints a fixed "Prices include VAT." line; the SDK `AdvanceMode` type lacks `prepayment` (BUG-0522); the demo's seeded paid advances carry fake wallet ids (BUG-0523).

## v0.2 Payments — 2026-12-02

[ADR-0021](adr/0021-payment-providers.md) built end to end **in simulator mode and against HTTP fakes of the providers**: both money flows, rails chosen by the tenant's
country pack, one provider port. **Nothing moves real money, no live credential exists, and no run against bKash's sandbox or Stripe's test mode is recorded**; live traffic stays gated
on the ADR's counsel items, a recorded sandbox run and four switches that are all off ([runbook](runbooks/payments.md) §5). Built 2026-12-01 → 2026-12-02 by the
payments, billing, checkout, sales, books, pulse, identity and ops teams and the console, ops and checkout apps; accepted by the founders on 2026-12-01 (D-397, D-398).

**By the numbers (change since Genesis v0.1):** 15 modules (+2: `payments`, `billing`) · 142 tables in 16 schemas (+15; 43 migrations, +7) · 144 event types published (+21),
116 consumed patterns (+16) · 77 permissions (+5), 324 settings (+29), 37 flags (+7), 66 ops actions (+12) · 934 top-level Go test functions under `internal/` (805 at Genesis) ·
382 vitest tests (sdk 46, ui 66, checkout 62, console 179, ops 29; 290 at Genesis).

### Added

* (integrations) **`payment` integration kind** (`internal/integrations/payment`, owner `payments`; [contract §8](architecture/00-architecture-contract.md)): one `Provider` port with capability flags,
  a deterministic simulator per provider name, and two adapters. `bkash` re-homes the wallet kind's tokenized-checkout client (execute-after-approval, unsigned callbacks, pull-to-verify, D-057).
  `stripe` speaks Stripe's HTTP API directly (no SDK): Checkout Sessions, Billing subscriptions and customer portal, Connect Express accounts, refunds, payouts and disputes,
  `Idempotency-Key`, `Stripe-Account` for direct charges, pinned `Stripe-Version`, `Stripe-Signature` verification (HMAC-SHA256, tolerance, secret rotation) before anything is parsed.
  Live credentials are refused unless `live_enabled` is set. Idempotency keys `sola:<tenant>:<purpose>:<ref>:<attempt>[:<op>]`. The simulator's hosted page is the checkout app's TEST page.
* (platform) **Country packs in code** (`internal/platform/countrypack`, [ADR-0019 implementation note](adr/0019-country-packs.md)): `BD` (bKash, cash on delivery default, bKash billing in BDT) and `INTL`
  (Stripe, card, Stripe billing in USD, AUD for Australian workspaces); ISO 3166-1 validation; consumed through `contracts.Workspace`.
* (payments) **`payments` module** (core tier; [module doc](architecture/modules/payments.md)): Flow B. Rails by pack, enablement and readiness per provider with reasons, attempts with an enforced state machine
  and amounts never taken from the client, refunds (partial and full, one pending per attempt), chargebacks, Stripe payouts with fee lines, Stripe Connect Express onboarding, signed webhook ingress
  (`/hooks/payments/{stripe,bkash,simulator}`), payer return endpoint, jobs (expire, reconcile, settlements, Connect refresh, webhook retry), actions, health, seed. 11 events, 3 permissions, 4 flags.
* (billing) **`billing` module** (platform tier; [module doc](architecture/modules/billing.md)): Flow A. Plan catalog (global setting), one subscription per workspace, trial on `identity.tenant.created`, gapless
  invoices per rail (`SOLA-BD-…`, `SOLA-INT-…`), bKash pay links with Sola-run dunning (reminders on days 0, 3, 7, grace, suspension through the existing `tenant_suspended` path, lifted by payment) and Stripe Billing
  mirrored from verified webhooks, owner notices, entitlements (advisory by default), ops actions including manual invoice reconciliation, health with MRR, seed. 10 events, 2 permissions, 3 flags.
* (identity) `contracts.Workspace` port (tenant profile with its country pack, owners); sign-up takes an optional `country` (default `BD`) that selects the pack and sets the workspace's currency, time zone and
  locale; `GET /v1/identity/me` carries the pack.
* (checkout) **Pay-first checkout**: the page offers the pack's choices (cash on delivery stays the default in Bangladesh; Bangladeshi shoppers are never offered a card), a draft order holds its stock, the shopper
  pays on the provider page, `payments.payment.captured` confirms the order; failure, expiry, retry and cash-on-delivery fallback; `checkout.online_payments` ([module doc](architecture/modules/checkout.md) §3.5).
* (sales) Online payments recorded on the order from `payments.*` events; refunds of returns paid online go back through `payments` (`sales.online_refunds`, job `sales.refund_online_payment`).
* (books) New accounts 1156 (card processor clearing, Stripe) and 1157 (payments held in disputes) and the settings `payment_provider_accounts`, `accounts.gateway_fees` (6310) and `accounts.disputes_held`;
  postings for captures (Dr 1150 bKash wallet or 1156 / Cr customer advances 2310), refunds, chargebacks and payouts with fees, idempotent per `(payments, attempt | refund | dispute | settlement)`
  ([module doc](architecture/modules/books.md) §7).
* (pulse) The provider's real fee replaces the `gateway_fee_bps` estimate in order economics (`pulse.order_costs.online`).
* (ops) Per tenant: subscription, entitlements and good standing; payment providers with country-pack availability, readiness, mode and masked credential presence; billing counts and MRR in the overview;
  manifest actions for both modules; per-provider kill flags.
* (apps) **console**: Payments area (overview, transactions with refunds, providers with bKash credentials and Stripe Connect, settlements, disputes), Plan & billing (plans, invoices, pay), a billing banner and TEST badges.
  **checkout**: payment choices, "pay now" handoff, retry or cash on delivery, and the TEST page `/pay/sim/<token>`. **ops**: billing panel and payment-providers card on the tenant page, MRR in the overview.
  `@sola/sdk`: `payments` and `billing` clients.
* (tests) Per behaviour with the testkit and `httptest` fakes: simulator and adapter contract tests, forged / tampered / expired / replayed webhooks, rail selection per pack, idempotent creation, amount mismatch,
  refund limits, disputes and payouts, dunning with a fixed clock, gapless numbering, tenant isolation, masked credentials, card numbers never logged, and a vitest scan that no app renders a card field.
* (kb) New [`runbooks/payments.md`](runbooks/payments.md) (enable bKash, connect Stripe, test versus live, webhook endpoints and secret rotation, reconciliation, refunds, disputes, kill flags, the sandbox-run gate,
  billing dunning, suspension and manual reconciliation); module documents `payments.md` and `billing.md`; event catalog §3.14 / §3.15 and §4; data model §4.14 / §4.15; overview §6.5, §6.6, §10.7; security §4.2, §6.1, §7;
  ADR-0019 implementation note; ADR-0021 implementation status; roadmap Payments track.

### Changed

* (adr) ADR-0021 **accepted** (status, date and an implementation status note under Confirmation); the architecture contract gained the two modules, three ports and the `payment` kind.
* (shield) `collect_prepayment` now defaults to **false**: online prepayment belongs to the pay-first checkout; shield's wallet advance-fee path keeps working and stays opt-in for the legacy "pay in advance" choice.
* (checkout) Default `payment_methods` is `["cod", "bkash", "card"]`, filtered by the country pack; `legacy_wallet_methods` (default off) keeps the old bKash / Nagad advance choice.
* (books) `books.payment.recorded` carries `source_module` (`payments` for online payments; sales skips that echo because it records the money from `payments.*`).
* (kb) Counts: README, data model, event catalog, overview and roadmap now say 15 modules, 142 tables and 144 event types.

### Security

* Card data never reaches Sola (SAQ A target): hosted pages only, brand / last four / expiry for display, card-like numbers redacted from payments free text and logs and refused in paths and queries.
* Payment webhooks verify before parse (`Stripe-Signature`) or are treated as hints and pulled (bKash); the tenant is resolved from provider-issued ids through `SECURITY DEFINER` functions, never from metadata a merchant can edit;
  a payment is accepted only after a verified webhook or a server-side pull with matching amount and currency, never on a client redirect.
* The team's platform credentials live in global, masked, ops-managed settings; merchant credentials are write-only and masked; no `/ops/v1` route returns a secret.

### Not done, gated or known (details: [ADR-0021 status](adr/0021-payment-providers.md), [runbook §12](runbooks/payments.md))

* **Live gate closed**: six counsel items open (indirect tax and invoice issuer per rail, revenue attribution across the team's two settlement accounts, bKash terms, licensing, PCI confirmation, chargeback liability);
  no sandbox or test-mode run recorded; `payments.live_mode`, `billing.live_mode` and `live_enabled` all off.
* No card payments for Bangladeshi shoppers (deliberate; a gateway adapter is a later decision). bKash has no recurring charging, no void and no payout API in the adapter.
* shield's advance fee still uses the `wallet` kind (staged plan step 4); no auto-drafted incident on provider error rate; no retention job for `payments.webhook_events`; no `UpdateSubscription` for Stripe plan changes;
  suspended workspaces cannot open the console (they pay through the pay link in their notices); `payments.*` events carry `money.Amount` objects instead of `_minor` pairs.
* Tenant tables of `payments` and `billing` have forced RLS but no foreign key to `platform.tenants` ([data model §3.1](architecture/data-model.md)).

## Genesis v0.1 — 2026-11-28

The first complete build of Sola: one event spine from the first chat message to the last ledger line, for every product in the family, runnable on a laptop
against deterministic simulators. **Nothing is deployed, no real provider has been called, and production deployment is blocked by
[BUG-0015](logbook/bugs.md).** Built 2026-11-17 → 2026-11-28 by parallel module teams against the
[architecture contract](architecture/00-architecture-contract.md); captured in the first Git commit (`1089834`, 2026-12-01) and extended by
UI-review passes up to 2026-12-01.

**By the numbers:** 13 modules · 127 tables in 14 schemas (36 migrations) · 123 event types published, 100 consumed patterns · 72 permissions, 295 settings,
30 flags, 54 ops actions · 3 web apps + 2 packages · sola-brain (9 test files, 432 tests) · 373 bugs logged and triaged.

### Platform (`services/core`, Go 1.27)

* Modular monolith (`sola-core`, roles `api`, `worker`, `all`) with a manifest-driven module system: topological `Init`, capability interfaces (router, public
  router, hook router, subscriber, actions, health, starter, seeder), contract ports resolved lazily ([ADR-0002](adr/0002-go-modular-monolith.md)).
* PostgreSQL 17 + pgvector, schema per module, **forced row-level security** on 108 tenant tables, a fenced pattern (`SECURITY DEFINER` only) for cross-tenant fraud
  data and tenant-less webhook routing, composite tenant-safe foreign keys in stock, no cross-schema foreign keys ([ADR-0003](adr/0003-postgres-schema-per-module-forced-rls.md), D-048, D-049).
* Transactional **outbox → NATS JetStream** with idempotent consumers (`platform.inbox`), dead letters, replay and an in-process fallback ([ADR-0005](adr/0005-transactional-outbox-nats-jetstream.md));
  `SKIP LOCKED` **job queue** with unique keys, backoff and recurring jobs ([ADR-0006](adr/0006-postgres-skip-locked-job-queue.md)); kill-switch-aware pause semantics for consumers and jobs (D-064).
* Money as integer minor units ([ADR-0007](adr/0007-money-integer-minor-units.md)); immutable double-entry ledger with a deferred balance trigger ([ADR-0008](adr/0008-immutable-double-entry-ledger.md));
  UUIDv7 ids; Asia/Dhaka clock helpers; settings with JSON-Schema validation, versions and masked secrets; feature flags; audit log with immutability triggers; HTTP
  idempotency keys; RFC 9457 errors; cursor pagination ([ADR-0015](adr/0015-rest-json-api-conventions.md)); Prometheus metrics; `sola` CLI (`migrate up|status`, `seed`, `modules`, `outbox status`, `jobs list`, `version`).
* **Integration hub** with simulators first ([ADR-0012](adr/0012-integration-ports-and-simulators.md)): courier (Steadfast, Pathao, RedX), wallet (bKash tokenized checkout, Nagad), telephony (generic
  HTTP gateway), channel (Messenger, Instagram, WhatsApp via the Meta Graph API), ads (Meta Marketing API), brain. Live adapters exist but have only been exercised against local fakes.

### The modules

* **identity** (platform) — tenants, users and memberships, seven roles, JWT and `sola_sk_` API keys, company profile, self-service sign-up behind a flag.
* **ops** (platform) — the control plane backend: 21 permissions, settings, flags, actions, kill switches, tenants, jobs, outbox replay, audit, incidents, maintenance mode, read-only KB (see below).
* **books** — BD chart of accounts and journals, immutable balanced ledger, multi-currency with fixed document rates, VAT, invoices, credit notes, vendor bills, payments and allocations,
  bank and wallet statement import with reconciliation, period locks, automatic postings from dispatch, delivery, refusal, return, advance fee, courier settlement and goods receipts, trial balance, P&L, balance sheet, aged reports.
* **stock** — catalog with variants and Bangla names, short live/chat codes, seasonal wrap-around pricing and festival overlays (`QuotePrice`), warehouses and double-entry moves, race-safe reservations with TTL,
  lots and serials, reorder rules and draft POs, purchasing and receipts, season-starting alerts, hybrid search with pgvector.
* **crm** — contacts de-duplicated by phone with merge tombstones and data-subject erasure, channel identities, order-derived stats and lifecycle, timeline, shield risk tags, segments, B2B pipeline with deals and activities.
* **sales** — server-side order pricing, the binding order state machine with one event per status, returns and refunds, advance and prepaid payments mirrored from books and shield, stale-order sweeps, per-tenant numbering.
* **checkout** — signed, expiring, revocable public links (order, live, advance fee, order status), the public checkout API behind the mobile page, funnel statistics.
* **shield** — SRS-2 risk scoring reproducing every spec vector, verification state machine, Bengali voice-call escalation, bKash / Nagad advance fees, courier booking, tracking and settlement,
  merchant-local and cross-tenant **network ledger** (HMAC keys, give-to-get, k-threshold), blacklist moderation, 66 settings.
* **closer** — the AI sales agent and omnichannel inbox: webhooks with signature verification, conversation memory, price and stock guardrail, hand-off, quick replies, opt-in broadcasts, "Try the agent" sandbox, ad-referral attribution.
* **live** — live-selling sessions: comment-code parser (Bengali and Latin digits), timed stock locks, one private checkout link per comment, auto-release, claims, SSE control room.
* **pulse** — Meta ad hierarchy and spend sync, ad → chat → order attribution, per-order economics (courier, COD, advance, COGS), **net realised profit**, daily KPIs and alerts.
* **try** — 3D / 360 / overlay assets per product, signed share links, mobile viewer data with live price and order button, anonymous analytics.
* **play** — spin and scratch campaigns with server-side fair draws, budgets and stock, single-use vouchers redeemed by sales and delivered by closer (`contracts.Vouchers`).

### sola-brain (`services/brain`, Python 3.12, FastAPI :8090)

Offline-capable NLU for Bengali, English and Banglish (Bangla digits, BD phone formats, 64 districts, sizes and colours), intent classification with sentiment, template replies with a **facts-only guardrail**
(Claude optional through `ANTHROPIC_API_KEY`, then validated against the facts), deterministic hash embeddings (multilingual-e5 optional), Bengali voice-script generator for shield.
STT and TTS providers do not ship (501). ruff clean; evaluation sets with a confusion summary run in the tests ([ADR-0011](adr/0011-owletly-brain-ai-service.md)).

### Apps and packages (npm workspaces)

* `apps/console` (:5173) — merchant workspace for every product (home, inbox and sandbox, orders, contacts and pipeline, catalog, purchasing, books reports and documents, shield queue and dispatch,
  live control room, pulse profit, try, play); the UI is English with Bengali customer data and copy where relevant, a complete Bengali UI is an H1 item.
* `apps/ops` (:5174) — the operations control plane rendered from manifests (overview, modules with settings, flags, actions, health and kill-switch panels, tenants, events, jobs, audit, incidents, KB viewer, system).
* `apps/checkout` (:5175) — public mobile pages: order checkout, advance-fee payment, order status, live checkout, play (spin and scratch) and try (3D / AR) pages.
* `packages/ui` (design system on brand tokens) and `packages/sdk` (typed client for every module) ([ADR-0016](adr/0016-frontend-react-vite-three-apps.md), [ADR-0017](adr/0017-brand-system-flat-family.md)).

### The ops control plane

Every module is operable from its manifest with no module-specific UI code ([ADR-0014](adr/0014-manifest-driven-ops-control-plane.md)): validated and audited settings (global and per tenant, optimistic version, secrets masked), flags, actions with
confirmation for dangerous ones, **kill switches** (global needs a second approver, `identity` and `ops` cannot be killed, ports refuse with 503 `module_killed`), tenants with dependency-checked module enablement,
job retry and cancel, outbox lag and dead-letter replay, incidents with an automatic draft on a kill switch, global maintenance mode, audited tenant-data reads, and the KB served read-only. Details: [architecture overview §10.5](architecture/overview.md).

### Knowledge base

[ADRs](adr/0000-template.md) 0001–0020, the [decision log](decisions/decision-log.md) (D-001 … D-359), the [bug log](logbook/bugs.md) (BUG-0001 … BUG-0373), the [event catalog](architecture/event-catalog.md),
the [data model](architecture/data-model.md), 12 module documents, 7 runbooks, the incident process, PRD v2 with the evaluation of v1 and the roadmap, brand guidelines ([ADR-0020](adr/0020-knowledge-base-as-code.md)).

### Security hardening from the adversarial reviews

Every module was reviewed in two or more adversarial passes (shield R1–R21, checkout second review, books, stock and ops reviews) and by UI walk-throughs. Of 373 logged bugs: 8 S1, 62 S2, 135 S3, 168 S4;
314 fixed, 14 fixed in design, 45 open (most are S4 UI polish or build-ordering noise from parallel work). The open S1 and S2 sign-in entries (BUG-0245, 0267, 0287, 0315, 0317, 0341, 0357) describe SDK identity paths that no longer differ from the routes sola-core serves (`/public/v1/identity/auth/*`; login verified against the running stack on 2026-12-01), so they look fixed in the working tree but are still logged `Open`; the orchestrator owns the status update. The classes found, and the controls that now exist:

| Class | Examples found | Control now in place |
|---|---|---|
| **Tenant isolation and RLS** | policy cast raising on pooled connections (BUG-0017); a globally unique phone in the spec (BUG-0005); one table family with no isolation proof (shield R9); a courier webhook updating another tenant's parcel (R6); `ops.incident_meta` without RLS | forced RLS everywhere, fenced `SECURITY DEFINER` access for cross-tenant data, composite tenant FKs in stock, per-module isolation tests, runtime role check on `current_user` **and** `session_user` (D-055) |
| **Money, ledger and posting correctness** | foreign-currency invoices posted 1:1 into BDT (S1, BUG-0070); advances booked to AR; credit notes exceeding invoices; refunds counted as money received; period-lock races; COD collections swallowed; unsigned adjustment events | explicit FX rates (D-106), idempotent posting keys, deferred balance trigger, serialised period locks, commutative order handlers (`order_marks`), signed stock deltas |
| **Concurrency and idempotency** | deadlocks between PO receipt and reservations; double refunds reaching the wallet; reorder runs firing twice; replayed live comments making a second private reply; duplicate webhook outcomes | `SKIP LOCKED`, advisory locks, claim columns, unique idempotency keys per effect, the inbox, commutative consumers |
| **Webhook, link and redirect abuse** | open redirect via `return_url` (R5); SSRF through merchant-writable provider URLs (R11); forged unsigned bKash callbacks; per-link rate limit letting another link holder lock a customer out; stale checkout link re-inserted into another conversation | signature or pull-to-verify for every provider (D-057), signed revocable links (D-056), URL allow-lists, per-IP and per-link limits |
| **Secrets and PII** | masking revealing the last 4 characters of passwords and keys (BUG-0201); short secrets mostly revealed (R16); provider token caches reusable with wrong credentials (R17); voucher bearer codes in URLs and to read-only roles; erased contacts re-linked via `phone_hmac` | masking rules by length, credential-scoped caches, bearer codes never in events or URLs, erasure that keeps only the pseudonym, events without PII (one exception open) |
| **Operator-plane safety** | read-only operators getting write access from a stale setting; two-person rule bypassed with the operator's own email; maintenance mode locking out sign-in; KB path traversal by percent-encoding; lost audit rows on client disconnect | explicit permission model, approver checks, protected modules, `os.Root` file access, audit written before the response |
| **Spec defects** | blacklist weight ineffective, cold-start score, loyal customers misclassified, brute-forceable phone hashes, no order lines, money without currency | fixed in design by ADR-0007, 0009, 0010 before code |
| **Build and process** | modules that did not compile after interrupted attempts; migrations applied to a shared database while still being edited; seeders that were not idempotent | forward-only migrations, deterministic UUIDv5 seed ids, idempotent seeders |
| **UI and accessibility** | about 28 layout overflow and cramped-layout entries at 375 px and laptop widths; focus rings and dark-mode contrast below 3:1; unlabeled controls; raw 404 pages with useless Retry | responsive passes per module, focus and contrast tokens, labelled controls (two contrast items still open: BUG-0271, BUG-0373) |

Open items worth naming: **BUG-0015** (production database role) blocks production; **BUG-0189** (simulate bypassed give-to-get); BUG-0131 and BUG-0133 in ops.

### Tests (counts at 2026-12-01)

| Suite | Count | How counted |
|---|---:|---|
| Go (`services/core`) | 812 test functions at 20:55 on 2026-12-01 (805 under `internal/`: modules about 705, platform 57, integrations and contracts 43; 7 in the new `e2e/` package). The count grows as teams add tests | `grep -rh "^func Test" --include=*_test.go services/core \| wc -l` |
| sola-brain (pytest) | 432 tests, all passing; `ruff check` and `ruff format --check` clean | `pytest -q --collect-only`, then a run (exit 0) |
| Web (vitest) | 290 tests in 26 files, all passing: sdk 46, ui 66, checkout 42, console 119, ops 17 | `npm run test --workspaces --if-present` |

Go integration tests need `make up`; `make test-unit` runs the hermetic subset. The Go suite was not re-run in full for this entry (a black-box `e2e/` suite is being added and
does not compile yet); the golden path is covered leg by leg, not by one end-to-end test ([roadmap §2.7](product/roadmap.md)).

### Known gaps (tracked, not hidden)

* Every external integration is a simulator or an adapter verified only against local fakes; no sandbox run is recorded. Production deployment is blocked by BUG-0015.
* `identity` has no module document; `scripts/kb-lint` does not exist ([`README.md`](README.md) §7); 21 event types are `implemented†` (no test asserts them).
* No speech-to-text, no Mushak 6.3 printout, no Bangladesh-hosted deployment, no external penetration test, no benchmark for the performance SLOs; SRS-2 uses uncalibrated defaults.
* The accessibility exit criterion (G10) and the single end-to-end golden-path test (G1) are open.


### Design baseline (historical) — 2026-11-17 … 2026-11-18

Sola's first design baseline, written before the code and kept as written. The **Genesis v0.1 entry above supersedes** its "known gaps" (the CLI, Makefile, `.env.example` and the module documents now exist) and its "event catalog (all events `planned`)" (123 are published). Nothing is deployed.

##### Added

* (kb) **Knowledge base** created in `kb/` ([ADR-0020](adr/0020-knowledge-base-as-code.md)): [`README.md`](README.md) index and conventions;
  **ADRs 0001–0020** in MADR 4 ([`adr/`](adr/0000-template.md)); [decision log](decisions/decision-log.md) with **D-001…D-067**;
  [bug log](logbook/bugs.md) with **BUG-0001…BUG-0019**; [incident index, severity matrix and postmortem template](logbook/incidents/README.md);
  seven [runbooks](runbooks/local-dev.md) (local-dev, migrations, outbox-and-events, jobs, kill-switch, integrations-simulator,
  incident-response); this changelog.
* (architecture) **[Architecture contract](architecture/00-architecture-contract.md)** (binding): product family → modules, repository layout,
  stack and ports, module system (`Manifest`, capability interfaces, `Deps`), data conventions, events, ports, integrations,
  sola-brain API, HTTP conventions, ops control plane, KB rules, quality bar.
* (architecture) [C4 overview](architecture/overview.md) (context, containers, components, module dependency graph, four runtime flows,
  deployment, scaling, quality targets), [security architecture](architecture/security.md) (STRIDE per container, tenancy, webhook and
  link verification, PII, LLM prompt injection), [AI architecture](architecture/ai.md), [data model](architecture/data-model.md),
  [event catalog](architecture/event-catalog.md) (all events `planned`), [module doc template](architecture/modules/README.md).
* (shield) **[Shield Risk Score v2 (SRS-2)](architecture/fraud-scoring.md)** — binding specification with 33 test vectors (T01–T33), verification
  state machine, advance-fee rules, calibration plan and fairness notes ([ADR-0009](adr/0009-shield-risk-score-v2.md)).
* (product) [PRD v2](product/prd-v2.md), [roadmap](product/roadmap.md), [glossary](product/glossary.md),
  [competitive analysis vs Odoo](product/competitive-analysis-odoo.md) and the [evaluation of PRD v1](product/evaluation-v1.md)
  (scorecard, findings E-*, remediation map). The original PRD v1 and its diagrams are kept as history ([`product/prd-v1-original.md`](product/prd-v1-original.md)).
* (brand) [Brand guidelines and evaluation](brand/brand-guidelines.md): the flat `s●la` family adopted as the master identity
  ([ADR-0017](adr/0017-brand-system-flat-family.md)); source art, generated logos and design tokens in the repository-root `brand/` directory.
* (workspace) Foundations present in the repository at genesis, owned by their teams and **not yet verified by the KB owner**:
  `docker-compose.yml` (Postgres 17 + pgvector, Redis, NATS JetStream); `services/core` platform packages, integration ports and simulators;
  `services/brain` (FastAPI, deterministic fallback, optional Claude); frontend workspaces `apps/console`, `apps/ops`, `apps/checkout`,
  `packages/ui`, `packages/sdk`. Each team records its behaviour changes here as they land.

##### Changed

* (kb) **2026-11-18 — pre-merge corrections to the genesis set** (decision [D-045](decisions/decision-log.md); allowed because no commit exists yet,
  [`README.md`](README.md) §4.1 rule 6): SRS-2 monotonicity invariant restated with boundary vectors T30–T33 ([BUG-0011](logbook/bugs.md));
  auto-cancel on advance-fee expiry replaced by `advance_fee_expired_action` (default `manual_review`), `dispatch_sla_hours` and
  `advance_fee_cap_minor` ([BUG-0012](logbook/bugs.md), D-046); 730-day recency weight corrected to 0.0601 ([BUG-0013](logbook/bugs.md));
  `fraud-scoring.md` sections renumbered so citations resolve ([BUG-0014](logbook/bugs.md)); production database role model and startup check
  specified ([BUG-0015](logbook/bugs.md), D-055); order events defined as `sales.order.<status>` with no `confirmed` event
  ([BUG-0016](logbook/bugs.md), D-047); RLS policy text uses `nullif(current_setting(…), '')` ([BUG-0017](logbook/bugs.md)).
* (kb) Kill-switch release in `overview.md` §6.4 corrected to match the implemented table ([BUG-0018](logbook/bugs.md), D-064); event names in the catalog
  written in full; cross-reference and status corrections ([BUG-0019](logbook/bugs.md), D-067).
* (product) PRD v1 decisions superseded by the genesis ADRs: microservices → modular monolith ([ADR-0002](adr/0002-go-modular-monolith.md)),
  salted SHA-256 → HMAC pseudonymisation ([ADR-0010](adr/0010-phone-pseudonymisation-hmac.md)), the v1 fraud formula → SRS-2 ([ADR-0009](adr/0009-shield-risk-score-v2.md)),
  Asynq/Redis → Postgres `SKIP LOCKED` jobs ([ADR-0006](adr/0006-postgres-skip-locked-job-queue.md)), "Project X Mark 2" naming retired ([ADR-0017](adr/0017-brand-system-flat-family.md)).

##### Fixed

* (spec) Ten specification defects found in PRD v1 are logged and fixed **in design**: BUG-0001 blacklist weight, BUG-0002 cold start,
  BUG-0003 loyal customers, BUG-0004 phone hashing, BUG-0005 global unique phone, BUG-0006 no order lines, BUG-0007 money type,
  BUG-0008 product name, BUG-0009 seasonal wrap-around, BUG-0010 order statuses ([bug log](logbook/bugs.md)).

##### Security

* (platform) Security baseline defined in design: forced row-level security with a non-superuser runtime role ([ADR-0003](adr/0003-postgres-schema-per-module-forced-rls.md)),
  HMAC phone pseudonymisation with a server-side pepper and minimum-merchant thresholds ([ADR-0010](adr/0010-phone-pseudonymisation-hmac.md)),
  `X-Hub-Signature-256` verification for all Meta webhooks ([ADR-0013](adr/0013-official-meta-cloud-apis-only.md)), signed expiring public links,
  LLM prompt-injection controls and the facts-only guardrail ([`security.md`](architecture/security.md) §8, [ADR-0011](adr/0011-owletly-brain-ai-service.md)).
* (platform) **Known open item:** [BUG-0015](logbook/bugs.md) — the production database login role and the startup check that verifies
  `current_user` **and** `session_user` are not yet implemented; production deployment is blocked until they are.

##### Known gaps (tracked, not hidden)

* The Go CLI (`cmd/sola`, `cmd/sola-core`), the root `Makefile` and `.env.example` were not present when the runbooks were written; commands in
  [`runbooks/local-dev.md`](runbooks/local-dev.md) follow the contract and must be confirmed against the implementation.
* `scripts/kb-lint` (link, ADR front-matter and event-catalog checks, [`README.md`](README.md) §7) does not exist yet; reviewers check by hand.
* Module docs under `architecture/modules/` are written by the module teams as the modules land.
* Contract §6/§7 alignment (`sales.order.confirmed` example; the `voice_confirming → advance_required` transition of D-044) awaits the next contract revision (ADR required).

## Release template

```markdown
## [x.y.z] - YYYY-MM-DD

### Added
### Changed
### Deprecated
### Removed
### Fixed
### Security
```

[Unreleased]: #unreleased
