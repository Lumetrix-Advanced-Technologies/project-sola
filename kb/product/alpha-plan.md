# Owletly alpha and launch plan (from the founders' answers of 2026-12-07)

> **Status:** Living · **Owner:** Platform architect (engineering plan), Founders (decisions) · **Created:** 2026-12-07
> **Sources:** the questionnaire "Owletly — decisions before the alpha" (5 Dec 2026, 101 questions), the founders' answers
> (7 Dec 2026), recorded as **D-1019 to D-1119** in the [decision log](../decisions/decision-log.md) ·
> **Design:** [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) (alpha on production, graduation,
> sovereign stack, Lumetrix as the public entity, per-module billing, branches, owner-as-proxy autopilot)
> **Related:** [roadmap](roadmap.md) · [security.md](../architecture/security.md) · [payments runbook](../runbooks/payments.md) ·
> [connect runbook](../runbooks/connect.md) · [web-hosting runbook](../runbooks/web-hosting.md) · [ai.md](../architecture/ai.md)
> **Conventions:** every estimate is *(est.)* and in engineer-days for one engineer unless stated; "drives" names the
> questionnaire answer (and its decision row) the task comes from.

Contents: 1 Summary and what the founders still need to answer · 2 Timeline · 3 Testers, workspaces and data ·
4 Phase 1: alpha platform · 5 Phase 2: product decisions · 6 Phase 3: physical stores, branches and vertical
integration · 7 Phase 4: owner as proxy · 8 Phase 5: sovereign AI and voice · 9 Public-launch gates · 10 Accounts,
keys and secrets Lumetrix needs · 11 Conflicts and proposals · Appendix A: draft letter to bKash (P1-14)

---

## 1. Summary and what the founders still need to answer

What the answers mean for engineering:

* **The alpha is the production system in simulator mode** (A-01, D-1019). It runs on one self-managed VPS in Singapore
  behind Caddy (NEW-14, Q-3), on owletly.com subdomains (NEW-2), and graduates to live by a rehearsed procedure that
  starts the live system from an empty database with new secrets ([ADR-0026 §1](../adr/0026-alpha-on-production-and-sovereign-stack.md)).
  Nothing from the alpha's data carries into live.
* **Self-hosted where we can, a lawful outside route where we must**: email, SMS, monitoring, the sign-in gate, the
  feedback channel and a first small language model run on our own servers; SMS delivery, voice trunks and (for a
  while) email deliverability need licensed or reputable outside routes (P2-12, Q-8, A-11; §11 CF-09 to CF-11).
* **Lumetrix is the only public company**; it owns the software and every account (P1-16, NEW-1, A-04). The name is
  written "Owletly" (B-01).
* **Product direction**: every module billed separately with an Odoo-like configurator (B-10, NEW-7, P2-05, P2-14);
  physical stores with branches (B-10); the suite runs the business with the owner approving (NEW-27); own AI model
  later (NEW-19, A-11).
* The alpha scope grows: email and SMS sending (A-27), an in-app feedback button (A-19), full terms of service (A-21),
  a self-hosted model (A-11). The team phase moves from about 21 Dec 2026 to about **4-11 Jan 2027** *(est.)* (§2).

**Founders' answers needed** (details and proposals in §11; ★ = blocks a public-launch gate, ◆ = blocks part of the alpha):

| # | Question | Blocks |
|---|---|---|
| CF-01 ★ | Which company sells to Bangladeshi merchants, holds the bKash and Nagad merchant accounts and issues Bangladeshi VAT invoices? Is patiHash registered (trade licence, BIN, VAT)? | the Bangladeshi billing rail, the paid pilot (Q-7), P1-03, P1-04, P1-17, P2-01 |
| CF-04 ★ | With no advisers until revenue (P1-05), which adviser-dependent items do the founders accept at their own recorded risk, and which wait? | real tax invoices, live shopper payments in Bangladesh (P1-12) |
| CF-05 ★ | Training the in-house model on platform data (NEW-19) conflicts with D-746 and platform terms. Accept "consented first-party and synthetic data only"? | Phase 5, the privacy policy text (P1-19), platform reviews (F-1 to F-5) |
| CF-12 ★ | P1-15: may merchants keep entering their own bKash and Nagad credentials in Owletly so their shoppers pay them (as built), or must shopper payments work without Owletly holding them? | shopper payments in Bangladesh |
| CF-13 ★ | Real Bangladeshi shopper data on a Singapore server under an Australian-law privacy policy, with no Bangladeshi review: accept the risk, or keep phone and wallet numbers in Bangladesh? | the live epoch's hosting |
| CF-03 | Confirm that alpha workspaces are wiped at graduation (testers re-onboard). | graduation |
| CF-14 ◆ | NEW-17 "Option 1 and 2" contradict: must operators give a reason before opening connect, Meta and API-key views? | ops screens |
| CF-15 | B-08 "Option 2 and 3" contradict: can paid plans turn off "Powered by Owletly"? | shopper pages |
| CF-16 ◆ | B-01 "Owletly everywhere": does the logo wordmark become "Owletly" too, or only text? | the branding pass |
| CF-18 | NEW-10 on Daraz and Amazon: an automatic cancel of the losing order hurts the seller's rating. Auto-cancel there too, or ask the owner? | connect's oversell rule |
| CF-31 | B-10: owlEDU free and switchable off (the plan's reading), or a billed module? | terms §5.3, P2a |
| Q-3 | Confirm the reading "one self-managed VPS in Singapore now, self-managed cloud later" (the answer reads "self managed cloud and VPS later in singapore"). | production sizing |
| A-16 ◆ | Name the second key holder. | the first deploy |
| A-13 ◆ | Name the 2-3 platform admins. | the first deploy |
| A-20, A-19, A-23 ◆ | Name the on-duty primary and backup, the daily report sorter, and the founder who gives each phase's go. | Phase A |

---

## 2. Timeline *(all dates est.)*

| Step | When | Gate (who says go) |
|---|---|---|
| Phase 1 build (§4) | 8 Dec 2026 → about 4-11 Jan 2027 (holidays included; 2 engineers) | §4.8 smoke checklist passes |
| Alpha Phase A: the team | about 2 weeks from the go | the founder named under A-23 |
| Alpha Phase B: 3-5 friendly shops | about 2 weeks, from about 18-25 Jan 2027 | A-21 signed by every shop, the same founder |
| Alpha ends; Genesis gate review (Q-6) | about early to mid Feb 2027 | founders with product, platform and shield owners; every criterion met |
| Phase 2 (§5) | parallel with the alpha, Dec 2026 → Mar 2027 | per task |
| Graduation to live (ADR-0026 §1) | after the Genesis gate and the first public-launch gates (§9) | founders |
| Real-merchant pilot (Q-7, paid at a discount) | after graduation and CF-01 | founders |
| Phase 3 (§6), Phase 4 (§7) | Feb → Jun 2027 | per task |
| Phase 5 (§8) | data pipeline from Jan 2027; first fine-tune when enough consented data exists | AI evaluation gates (ai.md §6) |
| Public launch in Bangladesh | Horizon 1 window, Feb-Oct 2027 ([roadmap](roadmap.md)) | every gate in §9 |

A-23's definition of done stands: every tester finishes the main flow, end-to-end tests pass on a disposable copy, no
S1 or S2 bug is open, a backup restore works, accessibility and page speed are measured.

---

## 3. Testers, workspaces and data

* **Who** (A-02, D-1020): the team for about 2 weeks, then 3-5 friendly shops with a signed tester agreement; plan for
  about 10 workspaces. Each shop names one contact.
* **Workspaces** (A-27, D-1031): the shared "Dhaka Threads" demo shop (loaded by a simulator-only demo loader), plus one
  empty workspace per tester or shop; every module for the team; the main flow, connect and owlEDU for the shops; the free
  admin-managed `alpha` plan (no suspension for non-payment). An admin creates each login; the one-time password goes out
  **by Owletly's own email** once §4.9 is live, otherwise privately by hand.
* **Data** (A-09, D-1029): made-up data plus the shops' own products and prices; no real customer names, phones or
  addresses; made-up Bangladeshi phone numbers only (the shared fraud list has no consent wording yet).
* **Access** (A-14, D-1028): only allow-listed tester emails reach the console; shopper pages and the API are public.
  After the alpha, merchants register themselves (needs §4.9 email verification and TOTP, §9).
* **Support** (A-19, D-1033): one WhatsApp group plus a short form, one named person sorting reports daily into the bug
  log, plus the in-app feedback button (§4.10). Reports in Bangla and English.
* **On duty** (A-20, D-1034): a named primary and backup, 10:00-22:00 Dhaka time, with a founder as sponsor; uptime
  alerts go to the person on duty; one rehearsal of the emergency off-switch before Phase B.

---

## 4. Phase 1: alpha platform

Two engineers *(est.)* about 4-5 weeks of combined effort; the critical path is T1 → T3 → T5 → T6 → T16.

**What must be ready when** (review 2026-12-07; the whole of §4 is about 55-65 engineer-days *(est.)*, more than two
engineers finish by early January, so only the first group gates Phase A):

| Before | Tasks | Notes |
|---|---|---|
| Phase A (the team) | T1-T16 | part is already being written on 2026-12-07 (the BUG-0015 role check, a core Dockerfile, operator TOTP and the sign-in allow-list, the brain provider chain); one-time passwords go out by hand until E1-E3 |
| Phase B (friendly shops) | E1-E3, E5, §4.10 feedback button, the tester agreement and tester privacy notice (§4.11) | A-21 and A-19; real email to testers only |
| During the alpha | E4 (needs a licensed aggregator contract, so it waits on CF-01 and CF-10; simulator until then), AI2-AI4, §4.12 branding, the rest of §4.11 | the full legal set is ready before Phase B ends (A-21) |

If the first group slips, Phase A slips with it; the later groups do not move the start.

| ID | Task | Drives | Depends on | Est. (days) |
|---|---|---|---|---|
| T1 | Fix **BUG-0015** (the runtime pool logs in as a non-owner, non-superuser role; the start-up check reads `current_user` and `session_user`, D-055). D-066 blocks any `prod` deploy until it is fixed | A-01, A-23 | — | 2-3 |
| T2 | **Bug-log re-check**: BUG-0267, BUG-0341, BUG-0357 (sign-in, possibly fixed per BUG-0426) and **BUG-0526** (S1 order-creation pool deadlock, open); fix or close each with evidence; every open S1/S2 listed for the A-23 exit check | A-23 | — | 2-3 |
| T3 | **Containers**: a multi-stage Dockerfile for owletly-core (static Go binary, non-root, roles `api` / `worker`, a separate `migrate` command), reuse brain's Dockerfile; images tagged by commit | A-01, NEW-14 | — | 2 |
| T4 | **Compose for production** (`deploy/prod/`): Caddy, core-api, core-worker, migrate job, brain, model server, Postgres 17 + pgvector (production settings, `synchronous_commit=on`), Redis with a password, NATS JetStream with credentials, mail server, sign-in gate, monitoring; health checks, restart policies, resource limits, private network, only Caddy and the mail server publish ports | A-01, NEW-14 | T3 | 3 |
| T5 | **VPS provisioning** in Singapore (§10): hardened OS (unattended security updates, firewall, SSH keys only, fail2ban or equivalent), Docker, a `deploy` user, volumes, time sync; the small second VPS at another provider for outside monitoring and the off-site backup copy. Written as a repeatable script (cloud-init plus a shell or Ansible playbook) so the live server can be rebuilt | NEW-14, Q-3, A-22 | accounts §10.2 | 2-3 |
| T6 | **DNS and TLS**: `app.`, `api.`, `ops.`, `pay.owletly.com`, the reserved staging set, the mail records (MX, SPF, DKIM, DMARC, reverse DNS); Caddy routes the three static apps (headers generated by `deploy/web/`, web-hosting runbook §3) and `/v1`, `/public`, `/ops`, `/hooks`, `/mcp` to core; HSTS without preload (NEW-25) | NEW-2, NEW-25 | T5 | 1-2 |
| T7 | **Production config in simulator mode**: `OWLETLY_ENV=prod`, `OWLETLY_INTEGRATIONS_MODE=simulator`, `OWLETLY_PUBLIC_BASE_URL=https://pay.owletly.com`, CORS and credential origins set to the exact console origin, connect `callback_base_url` set to the public origin (the default is localhost, D-748), `identity.allow_self_signup=false`, every live gate off, console built without Meta's script (NEW-15), `OWLETLY_SIM_STATE_DIR` on a volume (simulator state survives restarts) | A-01, NEW-15, D-748 | T4, T6 | 2 |
| T8 | **Epoch marker** (ADR-0026 §1): migration writes `simulator` or `live`; core refuses live on a simulator-epoch database; tests `TestLiveModeRefusesSimulatorEpochDatabase`, `TestSimulatorModeRefusesLiveEpochInProd` | A-01, NEW-21 | — | 1-2 |
| T9 | **Secrets**: generate the alpha set (§10.3) on the server, store copies in the two-holder password manager (A-16), never in Git; record the key-holder table | A-16 | T5 | 0.5 |
| T10 | **First-admin command** (`owletly admin create`, being added by the identity work on 2026-12-07 and capped by `OWLETLY_OPS_MAX_ADMINS`; refuses when the cap is reached; prints a one-time password once; use the name the merged code has) and the **simulator-only demo loader** (refuses `live` and refuses a `live` epoch) | A-13, A-27 | T8 | 2 |
| T11 | **Sign-in gate** (A-13, A-14): a self-hosted gate with TOTP in front of `ops.` (admins only, at most 3) and the console (allow-listed tester emails), via Caddy forward-auth; core also refuses sign-in for emails not on the alpha allow-list while `allow_self_signup` is off (the gate protects only the static apps, not the public API, CF-21) | A-13, A-14 | T6 | 2-3 |
| T12 | **Backups and restore test**: nightly encrypted `pg_dump` plus WAL archiving to S3-compatible storage, a copy pulled by the second VPS, 14-day retention; NATS and simulator-state volumes snapshotted; one full restore into a disposable stack, timed and recorded | A-22, A-23 | T4, T5 | 2 |
| T13 | **Monitoring and alerting**: metrics (core already exposes counters such as `payments_webhooks_total`), logs with retention, dashboards for API latency, error rate, job queue, outbox lag, disk and memory; alerts to the person on duty (email from our own server plus a push channel); outside uptime checks from the second VPS for the four hosts | A-20, A-22 | T4, T5 | 3 |
| T14 | **CI and releases**: GitHub Actions (under the Lumetrix organisation) running Go, Python and TypeScript tests, lint, header tests, image builds; tagged releases deploy by a manual job over SSH (pull images, run `migrate`, roll `api` then `worker`) | A-23 | T3 | 2-3 |
| T15 | **e2e on a disposable copy**: CI creates a throwaway simulator stack (the staging set, ADR-0026 §1) on a short-lived VPS or a local runner, runs `services/core/e2e` with non-dev logins and clean-up, destroys it; never against the alpha while testers use it | A-23 | T3, T14 | 2-3 |
| T16 | **Smoke and go**: header checks (`deploy/web/validate.sh`), a manual walk from chat to order, TEST payment, courier and books, connect with simulated platforms, the off-switch rehearsal (kill-switch runbook), a restore drill; then workspaces created (§3) | A-23, A-20 | all above | 2 |

### 4.1-4.8 How the tasks group

| § | Group | Tasks | Notes |
|---|---|---|---|
| 4.1 | Code blockers | T1, T2 | BUG-0015 and the S1 re-check come first: D-066 forbids a `prod` deploy before T1 |
| 4.2 | Containers and compose | T3, T4 | owletly-core has no image today |
| 4.3 | Server, DNS and TLS | T5, T6 | one VPS in Singapore plus a small outside VPS (ADR-0026 §2) |
| 4.4 | Production config in simulator mode | T7, T8, T9 | the epoch marker keeps alpha data out of the live epoch |
| 4.5 | Backups, monitoring and on duty | T12, T13 | A-20: named primary and backup, 10:00-22:00 Dhaka time; alerts to the person on duty; the off-switch rehearsal in T16 |
| 4.6 | Access | T10, T11 | A-13: at most 3 named admins with TOTP at the gate; A-14: allow-listed testers; API-side refusal too (CF-21) |
| 4.7 | CI and e2e | T14, T15 | e2e never runs against the alpha while testers use it |
| 4.8 | Smoke and go | T16 | then §3's workspaces are created and Phase A starts |

### 4.9 Email and SMS sending (A-27, P2-12)

| ID | Task | Est. |
|---|---|---|
| E1 | `notify` port in core with templates (Bangla and English), a durable queue on the existing job system, idempotency, per-tenant and global rate limits, audit, opt-out for non-transactional messages; a simulator adapter for tests | 4 |
| E2 | Email adapter (SMTP submission with STARTTLS); the mail server on the VPS with DKIM keys we generate, SPF, DMARC (`rua` to our own mailbox), reverse DNS; ask the VPS provider to open outbound port 25; deliverability checks (a spam-score test, Gmail and Outlook inbox placement); an optional relay switch by configuration (CF-09) | 3 |
| E3 | First uses: one-time password and invitation emails (A-27), password reset, email verification (needed for self sign-up after the alpha, A-14), connect's oversell and failed-sync alerts (NEW-10), webhook-disabled notices, billing reminders (P2-12 recommendation) | 3 |
| E4 | SMS adapter to a BTRC-licensed aggregator (HTTP API; sender ID "Owletly" registered), delivery receipts, Bangla Unicode segment counting, cost counters; alpha: only to the testers' own numbers (made-up numbers for shoppers, A-09) | 3 |
| E5 | Mailboxes on our server: privacy@ (P1-19), support@, security@, abuse@, postmaster@, dmarc@; the account-recovery address of every infrastructure account stays **off** this server (§10.1) | 1 |

### 4.10 In-app feedback (A-19)

A "Feedback" button in the console and ops (screenshot optional, page URL, build id, workspace id, no shopper data) →
`POST /v1/feedback` → an ops queue with status and a link to the bug log; a daily digest email to the named sorter.
*(est. 3 days)*

### 4.11 Legal pages (A-21, P1-19)

Founders draft from templates under Australian law, as for rolestash (P1-19, P1-20); engineering publishes them at
`owletly.com/legal/…` and links them from the apps. Needed for the alpha: the **tester agreement** and a short **tester
privacy notice** (A-21). Ready before Phase B (founders asked for the full set): **terms of service**, **privacy
policy** (Australian Privacy Principles, with a Bangladesh section, CF-13), **data-deletion page** (Meta requires one),
**merchant terms** (including owners' own AI assistants, NEW-18), **acceptable use**, **shopper-page footers** that name
the merchant as the seller (D-587), and the checkout items (terms, refund policy, delivery times, trade licence,
unticked consent box). The pages must say what Meta, Shopify, Amazon and Google require about their data (CF-05).
Engineering supplies a checklist of required clauses per platform. First drafts are in [`kb/legal/drafts/`](../legal/drafts/)
(terms of service, privacy policy, data deletion, acceptable use; same pass) for the founders to finish. *(est. 2 days
engineering; drafting is the founders')*

### 4.12 Branding (B-01, B-06, B-07, B-08)

* B-01: run the casing pass with a new answer "Owletly everywhere", fix the 77 "Owletly team" lines the rename had put in
  capitals, and change the issuer lines to "Lumetrix · Owletly team" for the international rail. The logo waits for
  CF-16. *(est. 2)*
  **Done:** the issuers and product strings on 2026-12-07 (D-1218); the tool's plan C and the pass over the KB and the
  READMEs on 2026-12-19 (BUG-0651, [name-casing-inventory](name-casing-inventory.md) §5).
* B-06: shift owlXR's colour toward violet in `brand/` and the UI tokens. *(est. 0.5)*
* B-07: the founders approve the Bangla name, slogan and owlEDU lessons directly; record each approval. *(0)*
* B-08: "Powered by Owletly" as a plan-gated setting (interim per CF-15). *(est. 1)*

### 4.13 AI in the alpha (A-11, A-22)

| ID | Task | Est. |
|---|---|---|
| AI1 | New brain provider `openai_compat` (base URL, model, key optional) so one adapter reaches a local model server **and** most low-cost APIs; keep `anthropic`; a provider chain `local → api → templates` with per-tenant daily token budgets (ai.md §7.2) | 3 |
| AI2 | Serve a small open-weight instruction model, quantized, on the VPS (CPU) behind an OpenAI-compatible server; choose by the Banglish evaluation set (ai.md §6), with a licence that allows commercial use and fine-tuning | 2 |
| AI3 | Pick the API fallback by price **and terms**: no training on our data, no free tier that reserves that right (CF-06); record the terms in the decision log before the key is used (security.md §8.3); hard monthly spend cap | 1 |
| AI4 | Run the evaluation harness on all three (local, API, templates) on made-up data; publish the scores for the Genesis gate | 2 |

Expect a CPU-served small model to answer slowly (a few tokens per second) and below Claude's quality in Banglish;
deterministic NLU and templates stay the first path (ai.md §7.1), the model only phrases replies from facts.

### 4.14 Sandbox lab (Q-2)

T15 (e2e on a disposable copy) and T16 (smoke and go) close Phase 1. The **sandbox lab** runs in parallel:
as test accounts appear (§10.4), engineers run each real provider's sandbox from a laptop or the staging set, never from
the alpha, and record each run as evidence for §9.

---

## 5. Phase 2: product decisions

| ID | Task | Drives | Depends on | Est. (days) |
|---|---|---|---|---|
| P2a | **Per-module billing** (ADR-0026 §5): module catalog with tax-inclusive prices per currency (BDT, USD, AUD), subscription items instead of the plan ladder, entitlements switched by the existing module manifests, usage counters (warn first, enforce with the first paid plans, P2-14 recommendation), owlEDU free and optional, connect billable | B-10, NEW-7, P2-05, P2-14 | founders' price list | 12-15 |
| P2b | **Configurator** in the console and on the public pricing page: pick modules, see the tax-inclusive total, change later | P2-05 | P2a | 5 |
| P2c | **Upgrades and refunds**: immediate upgrade with a prorated charge, downgrade at period end, duplicate payments refunded to the paying wallet unless the merchant asks in writing for credit, payment notices always recorded | P2-09 | P2a | 4 |
| P2d | **AUD revenue report**: month-end rates fetched automatically from the Reserve Bank of Australia and Bangladesh Bank published rates, a person approves them, voids reverse in the month voided | P2-08 | — | 4 |
| P2e | **BUG-0571** (a second subscription checkout cancels the first without a refund) before any Stripe subscription; the C-06 card-fallback rules | C-06 | — | 2 |
| P2f | **Stripe Connect**: full accounts per international merchant, plus linking an existing Stripe account at launch | C-15 | Stripe test account (§10.4) | 4 |
| P2g | **NEW-10 last unit**: an atomic conditional reservation (row lock or conditional decrement) in the order the orders reach Owletly; ties broken by the channel's own order time, then by a fixed channel order; the product goes to 0 on every channel in the same transaction's outbox; a per-product **safety buffer** so the last units are withheld from slower channels; the losing order is cancelled automatically on channels where a seller cancellation carries no penalty and goes to the owner's approval queue on Daraz and Amazon (CF-18) | NEW-10 | — | 6 |
| P2h | **NEW-12**: import gateways' settlement reports and book fees kept on refunds as an expense automatically, with a reconciliation queue for mismatches (human in the loop) and re-run recovery | NEW-12 | — | 6 |
| P2i | **NEW-16**: on a Meta data-deletion request, erase the requester's data at once; disconnect the catalog automatically, notify the owner with a one-click reconnect, and put it in an ops review queue with a deadline | NEW-16 | — | 3 |
| P2j | **NEW-20**: the per-connection switch for automatic courier booking, off by default, controlled by the merchant | NEW-20 | — | 1 |
| P2k | **NEW-22**: WooCommerce one-time code (or an equivalent binding) so self-serve connection is safe | NEW-22 | — | 2 |
| P2l | **NEW-23**: separate stock tracking for FBA and FBD (channel-held locations) and owner corrections by hand (audited) | NEW-23 | — | 6 |
| P2m | **NEW-32**: optional automatic AliExpress ordering per trusted supplier; the order is placed on the merchant's own AliExpress account and paid there; Owletly never pays a supplier | NEW-32 | AliExpress approval | 3 |
| P2n | **NEW-33, NEW-35, NEW-37, NEW-38**: ops decides dismissals when a payout may exist; account moves with ops help; unmapped Shopify locations get stock through one explicit default mapping (never the same quantity duplicated, CF-19); the four small defaults | as named | — | 5 |
| P2o | **NEW-17**: a reason required before connect, Meta and API-key views (interim, CF-14) | NEW-17 | — | 1 |
| P2p | **NEW-18**: re-issue development keys, Sales role by default for "look and act" keys, console confirmation above an amount; "no full-access development keys" on the production checklist | NEW-18 | — | 3 |
| P2q | **NEW-27 AI-assistant login**: Owletly as an OAuth 2.1 authorization server for `/mcp` (PKCE, dynamic client registration, scoped consent screen, refresh rotation, revocation in the console) | NEW-27 | — | 10 |
| P2r | **NEW-27 official apps**: Zapier, Make and an n8n community node built on the public API and webhooks; each needs the vendor's review (lead time weeks) | NEW-27 | P2q helpful | 10 |
| P2s | **B-10 owlEDU rules**: free on every plan, owners see staff progress, quizzes required; optional module | B-10 | P2a | 2 |
| P2t | **P2-11** automatic tax-rate updates with advance notice, before the June 2027 Finance Act; **P3-13** clean-ups; **P1-09** the two open advance-fee bugs (10 % cap with ready-to-ship check, refund-deadline clock) | as named | — | 8 |
| P2u | **P2-07** withholding: BIN plus operator review, 30-day certificate deadline alerts, named chaser | P2-07 | — | 3 |
| P2v | **Network contributions from platform orders** (found in review 2026-12-07): shield's `onOutcome` and `backfillNetwork` contribute every participating tenant's cash-on-delivery outcomes to the shared network with no channel filter, so outcomes of orders imported from Shopify, Daraz, Amazon, Meta or Whop reach other merchants' scores, against D-746 and Shopify's API terms; contribute only orders taken on Owletly's own surfaces and, with notice on the shop, the merchant's own WooCommerce shop; local (same-merchant) outcomes stay; test that a Shopify-imported order never writes `network_outcomes` | NEW-13, D-746 | — | 2 |
| P2w | **Nagad on the shopper side, interim per P1-15** (until CF-12 is answered): in the live epoch `payments.provider.nagad.enabled` starts **off** and Nagad is left out of checkout methods and advance-fee providers (overriding P2-10's "Nagad second" for now); `billing.provider.nagad.enabled` (Owletly's own billing) is unchanged | P1-15, P2-10 | — | 1 |

### 5.1 Answers that need no new engineering work

Every answer is either a task above or listed here. "As built" means the questionnaire described it as built; each is
checked again when the feature it belongs to goes live.

| Answer (row) | What it means | Work |
|---|---|---|
| P3-01 (D-1054) | the four merchant tax defaults | none; as built |
| P2-10 (D-1061) | advance-fee and wallet defaults | none for bKash; Nagad's part is held by P2w until CF-12 |
| C-12 (D-1062) | wallet-switch safety rules | none; the two-operator procedure goes into the payments runbook (ops) |
| NEW-13 (D-1076) | open orders of the last 30 days on connect; fake-order check on merchant-shipped COD orders | none for import; the network part is P2v |
| P3-03 (D-1097) | international checkout before international merchants, then the next tax market by demand | roadmap only, after launch |
| C-02 (D-1099) | card-fallback owner is Lumetrix's founder; act only on a rejection | none (dormant contingency) |
| C-03 (D-1100) | SSLCommerz page wallets only when direct wallets are off; hold flagged payments | none; as built, checked when the fallback is switched on |
| NEW-28 (D-1110) | Messenger and Instagram 24-hour window; API and AI replies never count as human | none; as built |
| NEW-29 (D-1111) | channel status only for channel-shipped orders | none; as built |
| NEW-30 (D-1112) | Daraz COD orders stay "prepaid" in reports | none; as built |
| NEW-34 (D-1116) | approving a connection on another device | none; as built |
| P1-16, NEW-1, A-04, P1-01, NEW-4, P2-01, P1-17, P1-05, P1-12, P1-06 | company, accounts, money and adviser answers | founders' actions (§10, §11), no code |
| Q-5, Q-6, NEW-6, NEW-26, B-07 | decide after the alpha; gate review; confirmations; who moves the Meta version; Bangla approvals | process only |

---

## 6. Phase 3: physical stores, branches and vertical integration

The founders want Owletly to run online businesses and physical stores with several branches (B-10, D-1084), while each
merchant keeps its own couriers and payment accounts and Owletly integrates with them (Q-1, D-1040). Roadmap Horizon 2's
POS moves forward.

| ID | Task | Depends on | Est. (days) |
|---|---|---|---|
| B1 | **Branches**: a branch entity under the workspace (name, address, trade licence, opening hours), each with its own stock locations on the existing double-entry locations; a branch dimension on sales, stock moves and ledger lines; branch filters in reports (pulse) | — | 10 |
| B2 | **Branch roles**: staff assigned to branches; permissions scoped to a branch (a cashier sees only their register; a branch manager their branch); enforced in core queries and tested like tenant isolation | B1 | 8 |
| B3 | **Transfers between branches** using transit locations: request, dispatch, receive, discrepancy | B1 | 5 |
| B4 | **POS** (a new billable module): an installable web app that keeps working offline (queued sales, conflict-safe stock), barcode scanning, receipts on thermal printers, cash sessions and drawer counts, returns, customer lookup; payments at the counter on the merchant's own bKash or Nagad QR or card terminal (D-587) | B1, B2, P2a | 25 |
| B5 | **Branch prices and promotions** on the existing price lists | B1 | 4 |
| B6 | **Bangladeshi retail VAT**: ask (adviser or NBR helpdesk) whether merchants' outlets need the NBR's electronic fiscal devices and how a POS must integrate with them; build only what is confirmed | CF-04 | research 2 |
| B7 | **Vertical integration catalogue** (Q-1): each merchant's own couriers (Steadfast, Pathao, RedX), wallets, marketplaces, suppliers through their own accounts; adapters stay behind ports with simulators | — | ongoing |

---

## 7. Phase 4: owner as proxy (autopilot)

NEW-27 (D-1109): the full suite runs the business for the owner, who approves. Rules in
[ADR-0026 §7](../adr/0026-alpha-on-production-and-sovereign-stack.md).

| ID | Task | Depends on | Est. (days) |
|---|---|---|---|
| AP1 | **Action catalogue**: every action the agent may take mapped to an existing core command (reply in chat, confirm or hold an order, book a courier, raise a draft purchase order at a reorder point, adjust a price inside a band, publish a listing, chase an unpaid invoice, reconcile a payout, refund inside a limit) | Phase 2 | 5 |
| AP2 | **Policies**: per action type and workspace: off / suggest / act after approval / act and report; limits per action, per day and per amount; quiet hours; per-branch scope | AP1 | 8 |
| AP3 | **Agent runtime in core**: reads events, asks brain for proposals, checks the policy, executes through the command bus with the agent's own audited identity; never a direct database write | AP2 | 12 |
| AP4 | **Approvals inbox** in the console and on the owner's phone (email, SMS, and WhatsApp to the owner's own number within Meta's rules), one-tap approve or reject, expiry | AP3, §4.9 | 6 |
| AP5 | **Dry run** for every new policy ("what I would have done" for 7 days) and a daily digest | AP3 | 4 |
| AP6 | **Safety**: workspace and global kill switch, anomaly stop (unusual volume or amounts), two-step approval for money-out above a threshold, rate limits, red-team tests for prompt injection driving actions (security.md §8.1 L2) | AP3 | 6 |

---

## 8. Phase 5: sovereign AI and voice

### 8.1 Data the model may learn from (CF-05, CF-06)

| ID | Task | Est. (days) |
|---|---|---|
| D1 | **Provenance on every record**: `source` (Owletly first-party, platform name, synthetic) and `training_consent` (workspace opt-in under the merchant terms; shopper notice where the data is theirs) on conversations, orders and listings | 6 |
| D2 | **Training export** that includes only synthetic data and first-party records whose workspace opted in, de-identified (phone HMAC, names and addresses removed), and **excludes every platform-sourced record** (Shopify, Amazon, Daraz, Meta, Google, Whop, AliExpress) unless that platform's terms are later confirmed to allow it | 6 |
| D3 | **Synthetic Banglish corpus**: generated from templates, the gazetteer and product catalogs, plus team-written dialogues; no outputs of other vendors' models where their terms forbid training competing models | 8 |

### 8.2 Own conversational model (A-11, NEW-19)

| ID | Task | Est. (days) |
|---|---|---|
| M1 | Choose a base: open weights with a licence that allows commercial use and fine-tuning, good multilingual coverage, 1-8 billion parameters (CPU-servable when quantized at the low end) | 3 |
| M2 | Fine-tune with low-rank adapters on rented GPU hours (hourly, capped budget) on D2 and D3 data; tasks: intent, entities, facts-only reply phrasing in Bangla, Banglish and English | 10 |
| M3 | Evaluate with the existing harness and red-team set (ai.md §6); ship only if it beats the current path on the gates | 4 |
| M4 | Quantize and serve through AI1's provider; A/B against the API fallback per tenant | 3 |

### 8.3 AI voice calls (Q-8)

| ID | Task | Est. (days) |
|---|---|---|
| V1 | Talk to licensed telephony (IPTSP) providers for a SIP trunk and calling rules (disclosure, hours, opt-out); lead time 4-12 weeks (Q-8 recommendation) | founders |
| V2 | Self-hosted telephony switch, Bangla speech-to-text and text-to-speech models with commercial licences, brain's existing voice scripts, the shield voice-confirmation flow | 20 |
| V3 | Until V1 lands: the manual call queue in the console (as built) | 0 |

### 8.4 Fraud data (Q-9, F-3)

* Courier history only through written agreements with each courier, offered as a data partnership (Q-9); meanwhile a
  merchant's **own** delivery outcomes from its own courier account feed only that merchant's score, as the courier's
  terms allow; Owletly's network list grows from outcomes recorded in Owletly with consent wording, and never from orders imported
  from a third-party platform (P2v fixes the build, which today contributes them).
* Threat profiles (F-3) from first-party signals: refusal and return outcomes, order velocity, device and address
  patterns on Owletly's own checkout, merchant-reported fraud; Amazon buyer data stays hidden and erased (F-3) and never
  feeds a profile; aggregate, non-personal channel statistics only where a platform's terms allow.

---

## 9. Public-launch gates

Live mode opens per provider and per platform only when its gate passes. Owner in brackets.

| Gate | What must be true | Drives |
|---|---|---|
| Genesis | Every exit criterion met at the gate review (founders, product, platform, shield) | Q-6 |
| Code | BUG-0015 fixed (D-066); no open S1/S2; graduation runbook rehearsed; epoch marker live | A-01 |
| Identity | TOTP for owners and operators; self sign-up with email verification; console open to the internet | A-14, NEW-18 |
| Security | Penetration test booked about 6 weeks before launch, no open critical finding; production secrets storage chosen; point-in-time recovery and a standby (CF-25) | Q-5, Q-3 |
| Entity and names | CF-01 decided; "Owletly" registered as Lumetrix's business name; tax registrations in place for every invoice the system will print | NEW-4, P1-01 |
| Legal pages | Published: terms, privacy (privacy@ live), data deletion, merchant terms, shopper footers, checkout items | P1-19, A-21 |
| Tax | Founders' recorded risk acceptance for each adviser-dependent default (CF-04); Mushak-6.3 fields correct for the chosen seller | P1-03, P1-04, P1-06 |
| Meta | Business verification (Lumetrix), app review for each permission, WhatsApp Tech Provider, data-deletion callback, a recorded live test | F-2, NEW-8, NEW-9, NEW-15 |
| Shopify | Unlisted app, protected customer data approved, recorded sandbox run on a development store | F-1 |
| Daraz | Internal security review, Open Platform registration, penetration test passed, organisation-validated certificate on the webhook host | F-4 |
| Google | App verification after the privacy policy | F-5 |
| Amazon | Developer registration; hidden buyers with 30/90-day erasure | F-3, NEW-24 |
| Whop / AliExpress | Private Whop app; AliExpress commercial vendor approval | F-6, NEW-5 |
| WooCommerce | One-time code built (NEW-22); first real sandbox run | NEW-3 |
| Stripe (Lumetrix) | Test-mode runs recorded; BUG-0571 fixed; self-assessment as Stripe advises; live keys; businesses only, 0 % GST rule | P1-20, P1-07, C-15 |
| bKash / Nagad | Holder decided (CF-01); written terms (P1-14); credential model decided (CF-12); sandbox runs recorded; advance-fee bugs fixed (P1-09) | P1-12, P1-14, P1-15 |
| Email / SMS | Deliverability checked; DMARC reports clean; SMS sender ID approved | P2-12 |
| AI | API terms recorded (no training); tenant opt-in on; evaluation gates green | A-11, D-058 |
| Data protection | Privacy baseline (APPs plus a Bangladesh section) and the founders' decision on CF-13 | P1-18 |

---

## 10. Accounts, keys and secrets Lumetrix needs

> The maintained list, with custody, status and rotation, is the runbook
> [accounts-and-secrets.md](../runbooks/accounts-and-secrets.md) (written in the same pass). This section is the plan's view
> by phase; where the two differ, the runbook wins and this section is corrected.

### 10.1 Rules for every account

* **Lumetrix is the account holder** (A-04, NEW-1); the two key holders (A-16) are both admins; two-step login (an
  authenticator app or a hardware key, never SMS where avoidable) on every account.
* Register accounts to **role addresses**, and keep the **recovery address of the infrastructure accounts outside our
  own mail server** (if the VPS is down, a password reset to an address on that VPS cannot arrive). Proposal: a
  Lumetrix mailbox at an existing provider for registrar, DNS, VPS, backup storage, GitHub and the password manager.
* Every secret lives in the password manager and, where the system needs it, only on the server; never in Git, chat or
  email (security.md §7). Record for each: holder, where it is used, created, last rotated.
* Secrets the code reads from variables are listed with their names; "proposed" marks a variable that does not exist in
  the code yet.

### 10.2 Needed for the alpha (before Phase A)

| # | Account or service | What we get from it (ids, keys, secrets) | Where it goes | Cost *(est.)* | Drives |
|---|---|---|---|---|---|
| 1 | **Domain registrar** for owletly.com (name it, NEW-2) | login with two-step; registrar lock on; auto-renew | password manager | about US$15/year | NEW-2 |
| 2 | **DNS provider** (the registrar's DNS or a free DNS-only service) | login; an API token scoped to editing this zone only if Caddy uses DNS challenges | server env of Caddy (only if used) | free | NEW-2 |
| 3 | **VPS provider in Singapore** (for example Hetzner, Vultr, DigitalOcean, Akamai/Linode or OVHcloud; compare price, Singapore region, and whether outbound port 25 can be opened) | account login; an API token (optional, for scripted provisioning); billing alert; **port-25 unblock request**; reverse DNS for the mail IP | password manager; CI (token, if used) | about US$40-80/month for 8 vCPU / 16-32 GB | NEW-14, Q-3, P2-12 |
| 4 | **Second small VPS at another provider** (outside monitoring, off-site backup copy, disposable staging runs) | login; API token for CI to create and delete staging servers | password manager; CI secrets | about US$5/month plus hours | A-20, A-23 |
| 5 | **S3-compatible object storage** for backups (any provider; not the VPS provider) | access key id and secret key, bucket name, endpoint | server env of the backup job | about US$1-5/month | A-22 |
| 6 | **SSH keys** | one key pair per key holder (on their own devices), one deploy key for CI | `authorized_keys` on the servers (`provision.sh --deploy-keys / --admin-keys`); the `alpha` environment's secrets `ALPHA_SSH_HOST`, `ALPHA_SSH_USER`, `ALPHA_SSH_KEY`, `ALPHA_SSH_KNOWN_HOSTS` (`.github/workflows/deploy-alpha.yml`) | free | A-16 |
| 7 | **GitHub organisation owned by Lumetrix** (move the repository there; P1-16 says Lumetrix owns the software) | org owner rights for both key holders; Actions; GitHub Container Registry (the built-in `GITHUB_TOKEN` pushes and keylessly signs the images: no signing key to hold); a classic PAT with `read:packages` only for the server's pulls | `alpha` environment secrets `GHCR_READ_USER`, `GHCR_READ_TOKEN`; the server's `OWLETLY_RELEASE_REPOSITORY` names the repository whose signatures `deploy.sh` accepts (deploy.md §6.1) | free for a private repo at small scale | P1-16, A-23 |
| 8 | **Password manager** for two (a hosted team or family plan, or self-hosted on the second VPS) | the vault; an emergency-access setting between the two holders; printed recovery codes kept offline | — | free to a few US$/month | A-16 |
| 9 | **SMS aggregator licensed by BTRC** (Bangladesh). *Alpha only if the Bangladeshi contracting party exists (CF-01, CF-10); otherwise the E4 adapter runs on its simulator in the alpha and testers get one-time passwords by email* | API key or user and password; an approved sender ID ("Owletly"); a prepaid balance | `OWLETLY_SMS_SSLWIRELESS_*` or `OWLETLY_SMS_ALPHASMS_*` (notify; email-and-sms.md) | per-SMS price list; small top-up | A-27, P2-12 |
| 10 | **AI API fallback** (the cheapest provider whose terms exclude training on our data; Anthropic is already wired) | an API key with a monthly spend cap; the terms recorded | brain.env: `ANTHROPIC_API_KEY`, or `OWLETLY_BRAIN_<ID>_API_KEY` (`<ID>` = `GROQ`, `GEMINI`, `OPENROUTER`, `DEEPSEEK`) and `OWLETLY_BRAIN_SELFHOSTED_BASE_URL` for the local model, ordered by `OWLETLY_BRAIN_LLM_CHAIN` (AI1, built); `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN` stays `false` | capped, about US$10-30/month | A-11, A-22 |
| 11 | **Hugging Face account** (Lumetrix) | a read token for downloading open-weight models (some are gated); later a private org for our own weights | the model server's download step | free | A-11 |
| 12 | **Push channel for alerts** (self-hosted on the second VPS, or a messenger bot) | a Telegram bot token and chat id and/or an alert mailbox; the watch VPS's push-monitor URL | `OWLETLY_ALERT_TELEGRAM_BOT_TOKEN`, `OWLETLY_ALERT_TELEGRAM_CHAT_ID`, `OWLETLY_ALERT_EMAIL_TO` (Alertmanager); `OWLETLY_HEARTBEAT_URL` (the heartbeat, monitoring.md §4) | free | A-20 |

### 10.3 Secrets we generate ourselves (no account)

`deploy/prod/gen-secrets.sh` generates every one of them on the server (formats checked by `--check`; never printed); a
new set at graduation with `--rotate` (ADR-0026 §1).

| Variable or secret | Purpose | Notes |
|---|---|---|
| `OWLETLY_JWT_SECRET` | signs session tokens | ≥ 32 bytes; refused if it is the dev value in `prod` |
| `OWLETLY_PII_PEPPER` | phone pseudonymisation (shield's network list, Meta user hash) | losing it makes fraud-check records unmatchable, even from backups (A-16) |
| `OWLETLY_LINK_SECRET` | signs checkout, payment and billing links; derives the staging Meta secret (D-954) | rotating it invalidates outstanding links |
| `OWLETLY_VAULT_KEY` (`OWLETLY_VAULT_OLD_KEYS` for rotation) | seals every third-party token and app secret (D-745) | losing it makes saved platform logins unrecoverable |
| `OWLETLY_BRAIN_API_KEY` | core ↔ brain shared secret | required in `prod` (security.md §2) |
| Database passwords | the owner/migration role, the runtime role (non-owner, BUG-0015), a read-only backup role, the monitoring role | runtime in `OWLETLY_DATABASE_URL`; the owner connection in `OWLETLY_MIGRATE_DATABASE_URL` (migrations, and the `cli-owner` tool service for whole-workspace purges; deploy.md §3.1) |
| Redis password, NATS user and password (or keys) | internal services | in `OWLETLY_REDIS_URL`, `OWLETLY_NATS_URL` |
| Sign-in gate secrets | session secret, storage encryption key, the TOTP secrets of each admin and tester | gate configuration |
| DKIM private key(s) | signs owletly.com mail | mail server; public half in DNS |
| SMTP submission credentials and the bounce mailbox login | core → our mail server; core drains bounces from `no-reply@` | `OWLETLY_SMTP_URL` / `OWLETLY_SMTP_PASSWORD`; `OWLETLY_MAIL_BOUNCE_URL` / `OWLETLY_MAIL_BOUNCE_PASSWORD` |
| Backup encryption passphrase or key | encrypts every backup | **also kept off the server** by both holders; without it backups are useless |
| First admin one-time password | `owletly admin create` (T10, built) | shown once |
| `OWLETLY_SEED_PASSWORD` | dev only | **not set** in `prod` (the demo seed refuses production mode) |

### 10.4 Sandbox lab during the alpha (Q-2, free test accounts)

| # | Account | Test credentials | Where they go | Notes |
|---|---|---|---|---|
| 13 | **Stripe** (Lumetrix, Australia), test mode | `sk_test_…` (or a restricted `rk_test_…`), `pk_test_…`; webhook secrets `whsec_…` for the Connect endpoint and the Billing endpoint; Connect settings for full accounts and linking (C-15) | the server's `.env` (D-1676): `OWLETLY_STRIPE_SECRET_KEY`, `OWLETLY_STRIPE_PUBLISHABLE_KEY`, `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` (payments' Connect endpoint; the mode follows the key), `OWLETLY_STRIPE_WEBHOOK_SECRET` (billing's endpoint; billing still reads its sealed `stripe.*` settings until it overlays the hub, reported 2026-12-22) — payments runbook §4 | Stripe is for Lumetrix and international merchants only; it is not available to Bangladeshi companies |
| 14 | **bKash sandbox** | `app_key`, `app_secret`, `username`, `password`, sandbox base URL | billing global settings (Owletly's own collection) and a test tenant's payments settings | who holds the merchant relationship is CF-01 |
| 15 | **Nagad sandbox** | `merchant_id`, `merchant_number`, merchant private key, Nagad's PG public key | as above | CF-01, CF-12 |
| 16 | **Meta developer app** in development mode, under Lumetrix's Business portfolio | App ID (client id), **App Secret**, webhook **verify token** (we choose it), Facebook Login for Business `config_id`, WhatsApp Embedded Signup `whatsapp_config_id`, a WhatsApp test number, Graph API version | the server's `.env` (D-1676): `OWLETLY_META_APP_ID`, `OWLETLY_META_APP_SECRET`, `OWLETLY_META_VERIFY_TOKEN` (closer, live, pulse and connect's catalog all read the one app; G2 closed), then the public `config_id` / `whatsapp_config_id` with `connect.set_app_extras` for `meta_catalog` (connect runbook §10, §14) | the privacy policy URL and data-deletion URL must exist first (F-2) |
| 17 | **Shopify Partner account** (Lumetrix) and a development store | the app's Client ID and **Client secret** (also signs Shopify webhooks) | `OWLETLY_SHOPIFY_CLIENT_ID`, `OWLETLY_SHOPIFY_CLIENT_SECRET` (the server's `.env`, D-1676) | unlisted app (F-1) |
| 18 | **WooCommerce test shop** (WordPress on a cheap host or the staging server) | none at team level: each shop's REST keys are created by the connect flow | sealed per connection | first real sandbox run (NEW-3) |
| 19 | **Courier sandboxes** (Steadfast, Pathao, RedX), for testing the adapters only | each courier's test API keys or client id and secret | a test tenant's settings | live bookings use each merchant's own account (Q-1) |
| 20 | **Google Cloud project** in testing mode (later) | OAuth client ID and secret; Merchant API enabled; up to 100 test users | `OWLETLY_GOOGLE_CLIENT_ID`, `OWLETLY_GOOGLE_CLIENT_SECRET` (the server's `.env`, D-1676) | F-5 |

### 10.5 Added for the public launch

| # | Account or service | What we get | Where it goes | Drives |
|---|---|---|---|---|
| 21 | **Meta**: Business Verification of Lumetrix; app review (Advanced Access) per permission; **WhatsApp Tech Provider** enrolment; the app switched to live | the same App ID and secret (rotate the secret once before launch), live `config_id`s | as row 16 | F-2, NEW-8, NEW-9, NEW-26 |
| 22 | **Shopify**: the app distributed unlisted; protected customer data access approved | Client ID, Client secret | as row 17 | F-1 |
| 23 | **Amazon Selling Partner API**: developer registration (Lumetrix), a public app | the app's `application_id`; Login with Amazon client id and **client secret**; no PII role (F-3) | `OWLETLY_AMAZON_APP_ID`, `OWLETLY_AMAZON_CLIENT_ID`, `OWLETLY_AMAZON_CLIENT_SECRET` (the server's `.env`, D-1676; rotate the secret every 180 days, mandatory) | F-3, NEW-24 |
| 24 | **Daraz Open Platform** (Bangladesh) as an ISV | App Key (client id) and **App Secret**; webhook settings in Daraz's console | `OWLETLY_DARAZ_APP_KEY` (also signs webhooks, daraz.md §8), `OWLETLY_DARAZ_APP_SECRET` (the server's `.env`, D-1676) | F-4 |
| 25 | **Organisation-validated TLS certificate** for the Daraz webhook host (F-4) from a commercial certificate authority | certificate, chain, private key; manual renewal yearly | Caddy, for that host only (the other hosts keep free automatic certificates) | F-4 |
| 26 | **Google**: OAuth app verification (after the privacy policy) | the same OAuth client | as row 20 | F-5 |
| 27 | **Whop** developer account (private app) | none at team level (owners paste their own keys); a webhook secret if Whop webhooks are configured | `OWLETLY_WHOP_CLIENT_ID`, `OWLETLY_WHOP_CLIENT_SECRET`, `OWLETLY_WHOP_WEBHOOK_SECRET` (the `ws_…` secret shown once; the server's `.env`, D-1676) | F-6 |
| 28 | **AliExpress Open Platform** as a commercial vendor | App Key and **App Secret** | `OWLETLY_ALIEXPRESS_APP_KEY`, `OWLETLY_ALIEXPRESS_APP_SECRET` (the server's `.env`, D-1676) | NEW-5, NEW-32 |
| 29 | **Stripe live** (Lumetrix) | `sk_live_…` (restricted key preferred), `pk_live_…`, live `whsec_…` for both endpoints | the same `OWLETLY_STRIPE_*` variables with live values (the mode follows the key; `gen-secrets.sh --check` refuses test keys in live mode), then the live flags one tenant at a time | P1-20, C-15, C-06 |
| 30 | **bKash and Nagad live merchant accounts** for Owletly's own subscription billing | live credentials as rows 14-15 | billing global settings | CF-01, P1-14, P1-15 |
| 31 | **Licensed telephony trunk** (IPTSP) for AI voice calls | SIP host, username, password, caller numbers | the telephony switch (Phase 5) | Q-8 |
| 32 | **SMS sender ID** approved for production volumes | as row 9 | as row 9 | P2-12 |
| 33 | **Zapier, Make, n8n**: Zapier developer platform app, a Make custom app, an npm organisation for the n8n community node | Zapier and Make app ids; an npm publish token | CI secret `NPM_TOKEN` (proposed) | NEW-27 |
| 35 | **Rented GPU account** for fine-tuning (Phase 5) | API key with a budget cap | the training pipeline only, never the production server | A-11, NEW-19 |
| 36 | **Production secrets storage** (self-managed, chosen after the alpha) | unseal or decryption keys split between the two holders | — | Q-5 |
| 37 | **Penetration-test firm** | engagement letter, test accounts on the staging set | — | Q-5 |
| 38 | **Company and tax registrations** (not system secrets, but the platforms and invoices need them): Lumetrix ABN, GST registration when required, "Owletly" business-name registration; the Bangladeshi seller's trade licence, BIN and VAT registration (CF-01) | numbers entered in billing settings by ops | billing settings | NEW-4, P1-01 |

### 10.6 Deliberately not needed

* No third-party email or SMS platform account while self-hosting works (P2-12); a relay only as a fallback (CF-09).
* No managed cloud account (Q-3), no managed database.
* No Stripe account for patiHash or any Bangladeshi company (Stripe does not serve Bangladeshi entities).
* No courier production accounts held by Owletly (Q-1); no merchant's payment credentials held for Owletly's own use
  (P1-15).
* No mobile app-store developer accounts (the apps are web apps).
* No outside error-tracking or analytics service (self-hosted, sovereign).
* No OAuth signing keys for the AI-assistant login (P2q): its tokens are opaque and stored hashed, never signed (row 34
  of an earlier draft; 2026-12-08).

---

## 11. Conflicts and proposals

Each conflict names the answers involved, the risk, the closest compliant way to get what the founders want, and
whether the founders must answer (★ = needs the founders).

**CF-01 ★ Which company sells in Bangladesh** (B-01, NEW-4, P1-01, NEW-1, P2-01, P1-03, P1-04, P1-17, P2-07, Q-2,
P1-14, NEW-6, Q-7). The founders want Lumetrix as the only public company and patiHash hidden, yet: bKash and Nagad
merchant accounts are opened by Bangladeshi businesses (trade licence, Bangladeshi bank account); a Bangladeshi VAT
invoice (Mushak-6.3) must name the registered supplier and its BIN; the income-tax exemption (P1-17) belongs to a
registered Bangladeshi company; "keep Bangladeshi revenue in Bangladesh" (P2-01) needs a Bangladeshi receiver; and
P1-01 says patiHash is "still under the radar". **Proposal:** register patiHash (trade licence, BIN, VAT) and let it be
the Bangladeshi seller and merchant-account holder under the Lumetrix licence (P1-16), with "Owletly" registered as its
trading name too (NEW-4 option 1); patiHash appears only where the law requires (the legal-name line of a Mushak-6.3,
the bKash merchant name if bKash shows it) and nowhere else. The alternative, Lumetrix selling to Bangladeshi merchants
from Australia, means card or Stripe-style collection only (no bKash or Nagad for Owletly's own billing), Bangladeshi
VAT on imported services handled by the buyer or through a local registration, and Bangladeshi card limits for
merchants; it fits the market badly. Until decided, the Bangladeshi billing rail stays in simulator mode.

**CF-02 Australian invoices must identify the seller** (NEW-4 "invoice prints just Owletly team"). An Australian tax
invoice must show the seller's identity and ABN, and if Lumetrix is a company the Corporations Act requires its name
and ABN or ACN on public documents such as invoices. **Proposal:** "Owletly team" as the header; a footer line
"Owletly is a business name of {Lumetrix's legal name}, ABN …". No founders' answer needed beyond the legal name.

**CF-03 ★ Alpha on production versus the TEST tools and the alpha data** (A-01 versus D-026, D-851, NEW-21, the A-09
recommendation). Running the alpha on the production system puts TEST tools and simulated money on the production
hosts; carrying the data into live would pollute live books and the shared fraud list. **Proposal:** ADR-0026's two
epochs: TEST tools exist only in simulator mode (404 in live, as built), the database carries an epoch marker, and
graduation starts the live epoch empty with new secrets. Founders confirm the alpha workspaces are not kept.

**CF-04 ★ No advisers versus answers that need one** (P1-05 versus P1-04 "after the adviser checks one real invoice",
P1-03 5 % without confirmation, P1-17, NEW-24, NEW-31, P1-07, P2-11, P1-12's legal opinion, P1-18, C-06's question
whether Bangladeshi card payments create obligations for Lumetrix). **Proposal:** for each item, the founders either
accept a recorded risk (P1-06 option 2: name and date in the decision log) or wait; engineering keeps the safe defaults
where they cost nothing (Owletly never holds buyer money; no pooled collection; no payouts); use free official channels
meanwhile (the NBR's VAT helpdesk and published guidance, the ATO's guidance and private rulings); set a revenue
trigger at which the advisers are engaged. P1-04 cannot be met as written: either the first real Bangladeshi invoice is
issued at the founders' risk, or invoices stay on paper until an adviser checks one. P1-03's 5 % is only lawful if the
seller is VAT-registered (CF-01) and the service code fits; 15 % cannot under-collect.

**CF-05 ★ Training the in-house model on platform data** (NEW-19, also A-11, Q-9, F-3). D-746 records that platform data
is never used to train models, because Shopify's API terms (2026-02-27) and Amazon's data-protection policy forbid it;
Meta's platform terms also limit how platform data may be used; the questionnaire's recommended privacy text says
platform data never trains AI, and Australian Privacy Principle 6 limits using personal data for a secondary purpose
without consent. Training on it would risk app rejection or revocation on every platform. **Proposal:** train only on
synthetic data and Owletly's first-party data from workspaces that opt in under Owletly's own terms, de-identified,
with every platform-sourced record excluded by provenance (§8.1); D-746 stays until the founders decide otherwise.

**CF-06 "Any method" to build our own model** (A-11). Training on outputs of Claude, GPT or similar to build a competing
model breaks those vendors' usage terms; some open-weight licences restrict commercial use or naming; several free API
tiers reserve the right to use inputs for training, which security.md §8.3 and D-058 forbid for customer text.
**Proposal:** permissively licensed open weights, fine-tuned on §8.1 data; API fallback only under no-training terms.

**CF-07 Harvesting courier history "any other way"** (Q-9). Unofficial APIs, scraping or reusing merchants' courier
logins for a shared database would breach the couriers' terms and Bangladesh's data-protection law, and could expose
Owletly to the courier companies. **Proposal:** a written data-partnership offer to each courier (fraud outcomes in
exchange for aggregated delivery-success signals), each merchant's own history used only for that merchant, and
Owletly's own consented outcome network (§8.4).

**CF-08 Amazon data for threat profiles** (F-3). Amazon's data-protection policy allows buyer data only for fulfilment
and tax, and F-3 keeps buyers hidden anyway. **Proposal:** threat profiles from Owletly's first-party and consented
signals; Amazon contributes nothing personal (§8.4).

**CF-09 Self-hosted email deliverability** (P2-12). Outbound port 25 is blocked by default at most VPS providers and some
never open it; a new server has no sending reputation, and misconfigured mail lands in spam. **Proposal:** run our own
mail server (keys, templates and logs stay ours), pick a VPS provider that opens port 25 on request, set SPF, DKIM,
DMARC and reverse DNS, warm up slowly; keep a relay as a configuration-only fallback for password resets if inbox
placement fails.

**CF-10 Self-hosted SMS in Bangladesh** (P2-12). Application-to-person SMS to Bangladeshi numbers must go through the
operators or a BTRC-licensed aggregator with a registered sender ID; sending from SIM cards or phone gateways breaches
operator terms and telecom rules. **Proposal:** Owletly's own SMS service (templates, queue, receipts, opt-out) over a
licensed aggregator, two aggregators behind one port. The aggregator contract likely needs a Bangladeshi business
(CF-01).

**CF-11 Sovereign AI voice calls** (Q-8). Calls to Bangladeshi phones need a licensed telephony provider (IPTSP); routing
calls through unlicensed VoIP termination is illegal in Bangladesh; automated calls need disclosure, calling hours and
opt-out. **Proposal:** self-hosted switch and Bangla speech models over a licensed SIP trunk; the manual call queue until
then (§8.3).

**CF-12 ★ P1-15 versus the built shopper-payment design** (P1-15, Q-1). The question asked whether Owletly may use
merchants' Nagad credentials as a technology partner; the founders answered no. But today a merchant enters its own
bKash and Nagad credentials in Owletly so its shoppers pay the merchant directly (payments runbook §3), which is exactly
the technology-partner use the letters ask bKash and Nagad to permit; and Q-1 asks Owletly to integrate with merchants'
own payment accounts. **Proposal (founders choose):** (a) keep the built design and ask bKash and Nagad for
technology-partner permission (recommended; money still never touches Owletly, D-587); or (b) shopper payments by the
merchant's own static QR or payment link without any API, confirmed by hand. "We charge our users through our own
merchant account" is already how Owletly's own billing works and stays. **Interim until the founders answer** (the
legal drafts and the Nagad note already read P1-15 this way): Nagad is used only for Owletly's own billing, and the
shopper-side Nagad provider starts off in the live epoch (P2w); bKash Flow B continues, and the bKash letter asks
bKash's permission (Appendix A, question 1). The founders also say whether P1-15 covers bKash and couriers too
(Q-1 says merchants keep their own couriers, so courier credentials stay as built).

**CF-13 ★ Australian standards for Bangladeshi people's data, hosted in Singapore** (P1-18, P1-19, Q-3, NEW-14). The
Australian Privacy Act binds Lumetrix (and the APPs are a sound baseline), but Bangladeshi shoppers and merchants are also
protected by Bangladesh's own data-protection law, whose transition the questionnaire expects to end around May 2027 and
which may restrict keeping some data abroad; Meta, Shopify, Amazon and Google review the privacy policy against the law
that applies to the data. **Proposal:** APP-based policy with a Bangladesh section; design for moving the database to a
Bangladeshi host later without code changes; minimise what leaves the country (phone numbers stay pseudonymised); the
founders decide whether to accept the hosting risk before real Bangladeshi shopper data arrives.

**CF-14 ★ NEW-17 options contradict.** "A reason is required" and "no reason required". **Interim:** a reason is
required (the stricter option); business numbers and Page names are shown (both options agree).

**CF-15 ★ B-08 options contradict.** "Only paid plans can turn it off" and "always shown". **Interim:** shown on free and
alpha plans; paid plans may turn it off.

**CF-16 ★ "Owletly everywhere" and the logo** (B-01 versus brand guidelines §3.2, ADR-0023, D-727). The brand rules said
lower-case "owletly" always; the answer (D-1081) says "Owletly" everywhere, and brand guidelines §3.2 now say so. Text, invoices
and documents changed in one pass (the issuers on 2026-12-07, D-1218; the KB and READMEs on 2026-12-19, BUG-0651);
**the founders still say whether the wordmark changes** (NEW-7 commissions a custom wordmark anyway). Product names (owlERP,
owlKEEPER, owlLIVE, owlEDU, owlXR) and identifiers do not change.

**CF-17 WooCommerce self-serve** (NEW-22). The recommendation accepted the documented gap only while the team helps
every shop connect and named self-serve as the trigger for the one-time code. **Proposal:** build the code before the
pilot (P2k). No founders' answer needed.

**CF-18 ★ Declining the second order on marketplaces** (NEW-10). Owletly learns about an order after the channel has
accepted it, so "declining" means cancelling it on that channel; seller cancellations count against Daraz and Amazon
seller metrics. **Proposal:** P2g (atomic reservation, deterministic tie-break, safety buffer, instant zero on every
channel); auto-cancel on the merchant's own stores, owner approval on Daraz and Amazon unless the founders accept the
rating risk.

**CF-19 Unmapped Shopify locations** (NEW-37). Pushing the same quantity to every location makes Shopify add them up and
oversell. **Proposal:** unmapped locations follow one explicit default mapping; never duplicate a quantity.

**CF-20 Owner as proxy versus "the AI proposes, core disposes"** (NEW-27 versus ADR-0011 rule 4, security.md §8.1 L2).
**Proposal:** ADR-0026 §7: autonomy through policy-checked core commands, never direct writes; prompt-injection red-team
tests before any "act" policy.

**CF-21 The sign-in gate protects only the web apps** (A-13, A-14). A gate in front of the console does not stop anyone
calling the public API to sign up or sign in. **Proposal:** `identity.allow_self_signup=false` plus an API-side
allow-list during the alpha (T11). A self-hosted gate fits the sovereignty answers better than Cloudflare Access (the
questionnaire's example); either satisfies A-13.

**CF-22 Shared costs across the border** (A-04 versus P2-01, P1-16). Costs "shared" between Lumetrix and patiHash need
the written agreement P1-16 calls for, and Bangladeshi money cannot leave Bangladesh until a bank route exists (P2-01).
**Proposal:** Lumetrix pays international services (VPS, domain, AI, platform fees); the Bangladeshi entity pays local
ones (SMS aggregator, telephony, wallet fees); settle under the P1-16 agreement later.

**CF-23 Bangladeshi workspaces paying Lumetrix by card in USD** (C-06, P1-05). Whether this gives Lumetrix Bangladeshi tax
obligations was an adviser question; Bangladeshi cards also have foreign-payment limits. Part of CF-04.

**CF-24 A paid pilot from day one** (Q-7). Charging pilot merchants needs a live Bangladeshi billing rail (CF-01), real
tax invoices (CF-04) and the legal pages. The pilot waits for those, or starts free until they exist.

**CF-25 Production on one self-managed VPS** (Q-3). One server is a single point of failure; the alpha's nightly backups
lose up to a day. **Proposal:** before real money, point-in-time recovery (WAL archiving) and a warm standby at a second
provider, with a written failover runbook and a drill.

**CF-26 The alpha starts later** (A-23 versus A-11, A-19, A-21, A-27, P2-12). The added scope costs about 1-2 weeks; the
team phase moves from about 21 Dec 2026 to about 4-11 Jan 2027 *(est.)*.

**CF-27 Daraz specifics** (F-4, NEW-1). Daraz's webhooks need an organisation-validated certificate, which Caddy's free
automatic certificates are not (a bought certificate on that host, row 25). Daraz may also ask for a locally registered
company for an ISV account; if it does, CF-01 decides who holds it.

**CF-28 Decision-log numbering.** D-1000 to D-1017 each appear twice in the decision log (two passes on 2026-12-05).
The rows recorded here start at D-1019, after the highest number (D-1018). The orchestrator, who owns the logbook, may
want to renumber the second set in a later pass. *Resolved 2026-12-12 (D-1421):* later passes had collided further, so
every consolidated row from D-1000 up was renumbered D-1138 to D-1420; the founders' rows keep D-1019 to D-1137. Table:
[`decision-log-renumbering-2026-12-12.md`](../decisions/decision-log-renumbering-2026-12-12.md).

**CF-29 Automatic disconnect on a Meta deletion request** (NEW-16). The catalog belongs to the shop; a request from one
person (for example a former employee who connected it) could cut a working shop. **Proposal:** P2i (erase the person's
data at once, disconnect with a one-click owner restore, ops review).

**CF-30 AliExpress "discreet"** (NEW-5). Owletly serves many unrelated merchants, so commercial-vendor status is required,
and registration names the company (Lumetrix). **Proposal:** register as a commercial vendor under Lumetrix.

**CF-31 owlEDU free and optional** (B-10). "Free on every plan" and "every module billed separately, small businesses do
not need owlEDU" agree once owlEDU is a free module the owner may switch off. This is the reading P2a and P2s use; the
founders confirm it, because the terms of service leave owlEDU's price open (terms §5.3).

---

## Appendix A: draft letter to bKash (P1-14)

For Lumetrix to send (D-1056). The outreach draft maintained for sending is
[outreach/bkash-email-2026-12.md](outreach/bkash-email-2026-12.md) (same pass); this appendix is the engineering list of
questions it must cover. Fill in the brackets; CF-01 decides the merchant-account holder named in it.

> **Subject:** Owletly: technology-partner terms and developer support for bKash Tokenized Checkout
>
> Dear bKash Merchant and Developer Relations team,
>
> Thank you for your reply to our earlier message. Owletly is business-management software for Bangladeshi merchants
> (orders, stock, books, customer chat and sales channels), developed by Lumetrix [legal name, ABN], Australia, and
> operated in Bangladesh by [Bangladeshi entity, trade licence no.]. Owletly never collects, holds or forwards shoppers'
> money: every shopper payment goes straight into the merchant's own bKash merchant account.
>
> We would be grateful for written answers to the following:
>
> 1. **Technology partner.** May a merchant use its own bKash Tokenized Checkout credentials inside Owletly, so Owletly's
>    checkout pages create and verify payments on the merchant's behalf? Do you require a partner agreement, a
>    registration or a review for this, and what is the process and timeline?
> 2. **Our own billing.** For Owletly's own subscription fees, which merchant category, documents and fees apply to
>    [the Bangladeshi entity]'s merchant account?
> 3. **Limits, fees and settlement** for merchant payments (per transaction, daily and monthly), refund rules and the
>    refund window, and the settlement schedule.
> 4. **Holding until delivery.** Does bKash offer an authorise-then-capture or escrow-like flow for advance payments
>    on cash-on-delivery orders, and on what terms?
> 5. **Automatic renewals.** Is an agreement or subscription debit available for recurring fees, and on what terms?
> 6. **API versions.** Which Tokenized Checkout version should new integrations use, and is there an end-of-life date
>    for the current one?
> 7. **Developer support.** Could you provide sandbox credentials, the current API documentation, and a technical
>    contact for integration questions and the go-live checklist?
>
> Kind regards,
> [Name], [Title], Lumetrix · Owletly team
> [privacy@ / partnerships@owletly.com]
