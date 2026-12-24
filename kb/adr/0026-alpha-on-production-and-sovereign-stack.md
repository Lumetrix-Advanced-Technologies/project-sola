---
status: "accepted"
date: 2026-12-07
accepted: 2026-12-07
decision-makers: ["Founders", "Platform architect"]
consulted: ["Backend lead", "Frontend lead", "AI lead", "Payments lead", "Security reviewer", "Ops lead"]
informed: ["All engineers", "Product", "Support"]
supersedes: []
superseded-by: ""
tags: [deployment, alpha, production, simulator, hosting, sovereignty, email, sms, llm, voice, billing, branches, autopilot, entity]
---

# ADR-0026: The alpha runs on the production deployment, then graduates to live, on a self-managed (sovereign) stack

## Context and Problem Statement

On 2026-12-07 the founders answered the 101 questions in "Owletly — decisions before the alpha" (decision log
D-1019 to D-1119). Several answers change how Owletly is deployed and operated, and they reach beyond the alpha:

* **A-01 option 2** (D-1019): the alpha runs on the *future production system* and switches to live later, instead of the
  recommended separate, simulator-only alpha deployment. D-026 still says live mode exists only in production; D-851
  and NEW-21 (D-1106) say the TEST order and payout tools "never exist in production"; the A-09 recommendation said the
  alpha database is wiped and never moved into production.
* **NEW-14 / Q-3** (D-1022, D-1087): one rented VPS in Singapore runs everything behind Caddy; production stays
  self-managed ("self managed cloud and VPS later in Singapore"). **NEW-2** (D-1024): everything under owletly.com.
* **Sovereignty**: **P2-12** (D-1088) self-managed email and SMS; **A-11** (D-1030) the offline version or the cheapest
  API, and Owletly's own self-served conversational model; **Q-8** (D-1042) sovereign AI voice calls; **NEW-19**
  (D-1105) platform data to train an in-house model; **A-22** (D-1025) a very lean budget.
* **Entity**: **P1-16** (D-1035) Lumetrix owns the software and licenses it to patiHash; **NEW-1** (D-1036) Lumetrix
  holds every developer account; **B-01 / NEW-4** (D-1081, D-1038) the public name is "Owletly", a registered business
  name of Lumetrix, the issuer "Lumetrix · Owletly team", and patiHash is never public although it runs the Bangladesh
  operations.
* **Product shape**: **B-10 / NEW-7 / P2-05 / P2-14** (D-1084, D-1104, D-1058, D-1059) every module is billed
  separately through an Odoo-like configurator, tax-inclusive and premium, owlEDU optional; Owletly must serve online
  businesses *and* physical stores with several branches and locations; **NEW-27** (D-1109) the full suite should run
  an entire business with the owner as the approving proxy.

What exists today (2026-12-07): nothing is deployed; owletly-core has no container image; there is no CI; BUG-0015 (the
runtime database role) is open and D-066 blocks any production-mode deploy while it is; `OWLETLY_ENV=prod` with
`OWLETLY_INTEGRATIONS_MODE=simulator` is already a supported combination (D-954; security.md §3 tests
`TestDevExceptionsNeedDevOrTest`, `TestStagingRefusesTheSimulatorMetaSecret`); the integration mode is **one switch
per server**, not per workspace (ADR-0012); the TEST tools answer 404 in live mode (D-851); the brain speaks only to
Anthropic or to nothing (ai.md §7.1); Owletly cannot send email or SMS.

The question: **how do we run the alpha on the production system without letting simulator data, TEST tools or alpha
secrets leak into the live system, and what does a self-managed, Lumetrix-owned stack look like for the alpha and for
launch?**

## Decision Drivers

* Respect the founders' answers (A-01, NEW-14, Q-3, P2-12, A-11, Q-8, B-01, NEW-4, P1-16, NEW-1, B-10, NEW-27).
* Never mix simulated and real money, orders, ledger lines or network-ledger (shield) phone hashes in one database.
* Keep D-587 (Owletly never takes, holds or routes buyers' money), D-746 / D-058 (data rules for AI), ADR-0011 rule 4
  (the AI proposes, core disposes) and the integration-port design (ADR-0012).
* A very lean budget (A-22: about US$50-150 a month for the alpha, estimate) and two key holders (A-16).
* Platform terms and the law win over preference: platform API terms, Bangladesh's telecom licensing, Australian and
  Bangladeshi tax and privacy law (see the conflicts in [alpha-plan §11](../product/alpha-plan.md)).
* Everything must be confirmable by a test, a script or a recorded drill, not by care.

## Considered Options

1. A separate alpha deployment, simulator only, production built later (the questionnaire's recommendation).
2. **The alpha runs on the production deployment in simulator mode; graduation re-provisions the data plane and
   rotates every secret on the same hosts, then switches to live** (chosen).
3. The alpha runs on the production deployment and its data carries into live mode.
4. Mixed mode: simulator workspaces and live workspaces side by side on one deployment.

## Decision Outcome

Chosen option: **2**, because it is the only option that gives the founders what A-01 asks for (the alpha exercises the
real production hosts, domains, certificates, pipeline, backups and monitoring, so graduation is a procedure rather
than a migration) while keeping the rule that simulated records never reach a live database. Option 3 would put TEST
orders, simulated payouts, simulated ledger lines and made-up phone hashes into live books and into the shared fraud
list. Option 4 is not possible without redesigning ADR-0012: the integration mode is per server, and live adapters are
never built in simulator mode (D-026).

### 1. One production deployment, two epochs

| | Simulator epoch (the alpha) | Live epoch (after graduation) |
|---|---|---|
| Hosts and addresses | `app.`, `api.`, `ops.`, `pay.owletly.com` on the Singapore VPS (NEW-2, NEW-14) | the same |
| `OWLETLY_ENV` / `OWLETLY_INTEGRATIONS_MODE` | `prod` / `simulator` (D-954) | `prod` / `live`; each provider and platform still behind its own live gate and flag (payments runbook §5, connect runbook §10) |
| TEST order and payout tools (D-851, NEW-21) | available to owners and admins | absent (the API answers 404 in live mode, as built). "Never in production" in D-851 and D-1106 reads as **never in live mode** |
| Data | made-up shoppers, friendly shops' own products and prices (A-09); simulator state kept across restarts (`OWLETLY_SIM_STATE_DIR` on a volume) | a fresh, empty data plane; nothing restored from the alpha |
| Core secrets | alpha set, held by the two key holders (A-16) | a new set; the alpha set is destroyed |
| Meta JS SDK in the console build | left out (NEW-15) | included only once live Meta is approved (F-2) |
| Sign-in | allow-listed testers behind the gate, self sign-up off (`identity.allow_self_signup=false`) (A-14) | open sign-up with email verification and TOTP (A-14 "later they register first") |

**Epoch marker (built 2026-12-22; [deploy runbook §9](../runbooks/deploy.md#9-graduation-to-live-adr-0026-1), [alpha
runbook §10](../runbooks/alpha.md)).** The first migration run writes the deployment's epoch (`simulator` or `live`)
into a platform table (`platform.module_settings`, module id `platform.epoch`: mode, created_at, the build's version).
With `OWLETLY_ENV=prod`, core-migrate refuses before it applies anything and owletly-core refuses to start in live mode
on a database whose epoch is `simulator`, and in simulator mode on a `live` database; `dev` and `test` only record the
epoch. `owletly alpha status` shows it as the live gate `db.epoch`; the in-place purge of a disposable copy (`owletly
alpha graduate --confirm`) flips the marker to live in the same transaction as its run-once marker. This makes option 3
impossible by accident.

**Graduation (one runbook, rehearsed once on a disposable copy before it is used):**

1. Freeze the alpha: export the feedback queue, the bug-log evidence and the Genesis gate evidence (Q-6) to the KB;
   announce the end to testers.
2. Take a final encrypted backup; keep it, and every alpha backup, no longer than the tester privacy notice allows
   (A-21; proposal: 30 days), then delete them. Alpha backups are never restored into the live epoch.
3. Stop the stack; drop the database, the NATS JetStream streams, Redis and the simulator state volume.
4. Generate a new `OWLETLY_JWT_SECRET`, `OWLETLY_PII_PEPPER`, `OWLETLY_LINK_SECRET`, `OWLETLY_VAULT_KEY` (with no
   `OWLETLY_VAULT_OLD_KEYS`), `OWLETLY_BRAIN_API_KEY` and new database, Redis and NATS passwords; revoke the alpha gate
   accounts; destroy the alpha values in the password manager after the check in step 7.
5. Create the database with the production roles (D-055, BUG-0015 fixed), migrate, write the `live` epoch, run the
   first-admin command.
6. Rebuild and deploy the web apps for live (Meta script only when F-2 is approved), switch
   `OWLETLY_INTEGRATIONS_MODE=live`, keep every provider gate off, then open gates one by one as each public-launch
   gate passes ([alpha-plan §9](../product/alpha-plan.md)).
7. Smoke test: TEST tools answer 404; the simulator webhooks answer 404; no row from the alpha exists; backups of the
   new epoch run and one restore is tested.

**A staging set remains necessary.** After graduation there is no simulator deployment left for e2e runs (A-23), demos
(NEW-21) or rehearsals. The staging set already reserved by NEW-2 (`app.staging.owletly.com` and its siblings) runs as
a disposable simulator-mode stack: a second small VPS created by CI for a run and destroyed after it (hourly billing),
never on the production database host. *Note 2026-12-22 (beta plan A1, D-1676):* the staging set built as
`deploy/prod/staging.sh` ([deploy runbook §7.3](../runbooks/deploy.md#73-the-staging-set-deployprodstagingsh)) runs the
production compose in **live mode** with each provider's TEST credentials, because the sandbox campaign needs the live
adapters against the providers' sandboxes; owletly-core and `gen-secrets.sh --check` recognise it by its staging domain
and accept there the test credentials a live server refuses (and refuse the live keys a live server needs). Simulator-mode
e2e runs and demos stay on the rehearsal copy ([e2e runbook §1.1](../runbooks/e2e.md)) until a suite mode for the live
staging set exists.

### 2. Hosting: one self-managed VPS in Singapore

* One VPS (proposal for the alpha: 8 vCPU, 16-32 GB RAM, 200+ GB SSD; about US$40-80 a month in Singapore, estimate)
  running Docker Compose: Caddy (TLS, routing, the generated security headers of `deploy/web/`), owletly-core (roles
  `api` and `worker`), a one-shot migration job, owletly-brain, a local model server, PostgreSQL 17 with pgvector, Redis,
  NATS JetStream, the mail server, the sign-in gate and the monitoring stack. Only 80/443 (and the mail ports) are open;
  SSH by key only, from the key holders' addresses.
* A second, very small VPS at a **different provider** (about US$5 a month, estimate) watches the first from outside
  (uptime and heartbeat), receives the off-site backup copy and can alert when the main server is down. Monitoring on
  the monitored box alone cannot report its own death.
* Backups: nightly encrypted logical dumps plus WAL archiving to S3-compatible object storage; 14 days in the alpha
  (A-22); one restore test before the friendly shops join (A-23). **Before the live epoch carries real money**, point-in-time
  recovery is on and a warm standby exists (Q-3 makes production a single self-managed VPS; see CF-25).
* Production secrets storage, the penetration-test firm and the on-call model are decided after the alpha (Q-5). Until
  then: the password manager plus root-only environment files on the server (A-16), never in Git.

### 3. Sovereign stack: self-hosted first, a lawful route where self-hosting alone is not allowed or not deliverable

| Capability | Self-hosted part (Owletly runs it) | What must still come from outside, and why | Fallback |
|---|---|---|---|
| Email (P2-12, A-27) | Mail server on the VPS (for example Postfix with OpenDKIM, or an all-in-one server such as Stalwart), Owletly's own DKIM keys, SPF, DMARC with reports to our own mailbox, reverse DNS; a `notify` port in core with an SMTP adapter and a simulator | Most VPS providers block outbound port 25 by default and unblock it only on request, and a new IP has no sending reputation (CF-09) | the same SMTP adapter pointed at a paid relay, switched by configuration only |
| SMS (P2-12, A-27) | Owletly's SMS service: templates, queue, rate limits, delivery receipts, opt-out, audit | Application-to-person SMS to Bangladeshi numbers must go through the mobile operators or a BTRC-licensed aggregator with a registered sender ID; SIM boxes or phone gateways are not an option (CF-10) | a second licensed aggregator behind the same port |
| LLM (A-11, A-22) | A small open-weight model (quantized) served on the VPS by an OpenAI-compatible server (for example llama.cpp's server or vLLM), reached by a new brain provider | Quality and speed of a CPU-served small model are limited; a cheap API covers what it cannot | the cheapest API whose terms exclude training on our data, with a spend cap; then templates (as today) |
| Own model (A-11, NEW-19) | Fine-tuning pipeline, evaluation, serving ([alpha-plan §8](../product/alpha-plan.md)) | Rented GPU hours for training; base weights under a licence that allows it; **training data only from synthetic and consented first-party sources** (CF-05, CF-06) | the API fallback |
| Voice calls (Q-8) | Telephony switch (for example FreeSWITCH or Asterisk), self-hosted Bangla speech-to-text and text-to-speech, the existing disclosed scripts and quiet hours (shield) | A licensed telephony trunk (IPTSP) to reach Bangladeshi phones (CF-11) | the manual call queue in the console (as built) |
| Monitoring and alerting (A-20) | Metrics, logs, dashboards, alert rules and uptime checks, self-hosted; alerts to the person on duty | An outside vantage point (the second VPS) | email and a push channel |
| Access gate (A-13, A-14) | A self-hosted sign-in gate with TOTP in front of `ops.` and the console (Caddy forward-auth), allow-listed emails; API-side refusal of non-allow-listed sign-ins (CF-21) | nothing | Cloudflare Access (the questionnaire's example), if the founders prefer a hosted gate |
| Feedback (A-19), CSP reports (NEW-25) | In-app feedback button and report endpoint in owletly-core | nothing | the WhatsApp group (A-19 option 1) |

### 4. Lumetrix is the only public entity, within what the law allows

* Lumetrix owns the software (P1-16), every developer, infrastructure, domain and AI account (NEW-1, A-04), and signs
  every platform agreement. Accounts use role mailboxes and two key holders with two-step login (A-16).
* The public name is "Owletly", registered as a business name of Lumetrix (NEW-4); the issuer line is
  "Lumetrix · Owletly team" (B-01); legal pages follow Australian law with privacy@owletly.com (P1-18, P1-19).
* patiHash does not appear in the product, marketing, platform listings or legal pages (B-01). **Exception the law
  makes:** documents a statute requires to name the legal supplier (an Australian tax invoice: the seller's identity and
  ABN; a Bangladeshi VAT invoice, Mushak-6.3: the registered supplier's name, address and BIN) carry the legal entity
  in the place the law requires. Which entity sells to Bangladeshi merchants and holds the bKash and Nagad merchant
  accounts is **open** (CF-01): until the founders decide, the Bangladeshi billing rail stays in simulator mode and no
  real Bangladeshi tax invoice is issued.

### 5. Modular, per-module billing

Every product and suite is a billable module (NEW-7, B-10): the merchant picks modules in an Odoo-like configurator,
sees the tax-inclusive total (P2-05), and pays only for what it uses; owlEDU is free and optional (B-10); connect is a
module (P2-14). Upgrades take effect at once with a prorated charge and downgrades at the end of the period ("like
Claude's", P2-09); duplicate payments are refunded to the paying wallet (P2-09). This replaces the plan ladder
(`growth`, `scale`) in [modules/billing.md](../architecture/modules/billing.md); the free admin-managed `alpha` plan
covers the alpha (A-27). Prices are set by the founders (premium, P2-14).

### 6. Online businesses and physical stores with branches

A workspace may have several **branches** (shops, outlets), each with its own stock locations, point-of-sale registers,
cash sessions, staff scoped to the branch, prices and reports, on the existing double-entry stock locations and the
ledger with a branch dimension. POS moves from Horizon 2 into the plan ([alpha-plan §6](../product/alpha-plan.md)).
Shopper payments at the counter go to the merchant's own accounts (D-587, Q-1).

### 7. "Owner as proxy" autopilot

The suite may run the business for the owner (NEW-27), within these rules:

* The AI never writes directly: an **agent runtime in owletly-core** turns proposals into the same audited core
  commands the console and the API use (ADR-0011 rule 4 stays; security.md §8.1 L2).
* Every action type has an owner policy: off, suggest, act after approval, or act and report, with limits (amounts,
  quantities, counts per day) and quiet hours. Approvals reach the owner in the console and on the owner's own phone.
* Money never moves to or through Owletly (D-587); Owletly never pays suppliers (NEW-32); refunds and supplier orders
  run on the merchant's own accounts and inside the owner's limits.
* A per-workspace and global kill switch, a dry-run mode ("what I would have done") before any policy is switched on,
  and a full audit trail.

### Consequences

* Good, because the alpha proves the real hosts, certificates, headers, backups, monitoring and deploy pipeline, so
  launch is a rehearsed procedure.
* Good, because simulator data can never reach the live epoch (epoch marker, fresh data plane, new secrets).
* Good, because self-hosting keeps the code, keys, templates and data paths Owletly's own, and every outside piece sits
  behind a port with a fallback, so the founders can move providers without code changes.
* Bad, because the alpha's workspaces and data do not carry into production; testers re-onboard after graduation.
* Bad, because one VPS is a single point of failure, and self-hosted email, monitoring and models add operating work
  for a small team; the extra alpha scope (A-11, A-19, A-27, P2-12) delays the team phase by about 1-2 weeks (CF-26).
* Bad, because a staging stack is still needed after graduation (small, disposable).
* Neutral, because the integration mode stays per server; per-workspace live pilots use the existing per-tenant flags
  in the live epoch (NEW-38).

### Confirmation

* Core tests `TestLiveModeRefusesSimulatorEpochDatabase` and `TestSimulatorModeRefusesLiveEpochInProd`
  (`internal/platform/alpha`, written with the epoch marker 2026-12-22), and
  `TestMigrateWritesTheEpochOnceAndRefusesTheOtherModeInProd` (`cmd/owletly`: the marker is written once, a production
  migrate with the other mode is refused before it applies anything).
* Existing tests stay green: the D-851 TEST endpoints answer 404 in live mode; `TestDevExceptionsNeedDevOrTest`;
  `TestStagingRefusesTheSimulatorMetaSecret`; `deploy/web/headers.test.ts` and `deploy/web/validate.sh`.
* BUG-0015's start-up check (D-055) refuses a superuser or table-owner runtime login in `prod`.
* The graduation runbook is rehearsed once on a disposable copy; the rehearsal and the alpha restore test are recorded
  in the logbook with dates. *2026-12-23 (beta E9):* the rehearsal is a script, `deploy/prod/rehearse.sh graduate`
  ([deploy runbook §7, §9](../runbooks/deploy.md#9-graduation-to-live-adr-0026-1)): checklist §10 steps 3-10 on the
  workstation copy with every provider gate off, asserting the live gates, the epoch marker, the simulator webhooks
  turning from 401 to 404 under their routing headers (a bare probe is a 404 in both epochs and proves nothing — the
  same-day review of the first record; the TEST page's 404 is noted, not asserted), no alpha workspace, the smoke
  test, a backup and a restore test of the new epoch; its assertions are each shown to bite by
  `deploy/prod/tests/run.sh`. **Recorded run 2026-12-23 on a rebuilt copy: PASSED in 61 s**, every assertion green;
  its first attempt found that `gen-secrets.sh --rotate` dropped every setting outside its template (Caddy came up on
  the production defaults), fixed the same day, and the review found the fixed `--rotate` cutting a carried value at a
  backslash (fixed, with `--check` refusing the stray half-line) — the record and the findings are in
  [go-live checklist §9](../runbooks/alpha-go-live-checklist.md#9-what-the-rehearsals-proved-2026-12-07-2026-12-11-and-what-they-could-not).
* CI refuses a release whose console build contains Meta's script while the deployment's `VITE` flag says "no Meta".
* *2026-12-23 (beta E10, E14; D-1687):* the sovereign stack's secrets rest encrypted (sops + age, `deploy/prod/secrets/`,
  the custodians' age identities in Bitwarden, the servers' on the servers; `OWLETLY_JWT_SECRET` and `OWLETLY_PII_PEPPER`
  rotate with an overlap through key ids and pepper versions) and every third-party image it pulls is pinned by digest
  with a CI check against the registries (`deploy/prod/images.sh`), the brain's packages by `pip-compile` hashes:
  [deploy runbook §1.3, §2, §8.1](../runbooks/deploy.md), [accounts-and-secrets §5](../runbooks/accounts-and-secrets.md).
* An external uptime check alerts the person on duty within 5 minutes of the API going down (drill recorded).

## Pros and Cons of the Options

### 1. Separate alpha deployment (recommended in the questionnaire)

* Good, because it is the cleanest separation and matches D-026's reading of staging.
* Bad, because the founders chose otherwise (A-01), and production hosting would be built and proven later.

### 2. Production deployment, simulator epoch, graduation (chosen)

* Good, because it meets A-01 and keeps the data rules.
* Bad, because graduation discards the alpha data and needs a rehearsed procedure.

### 3. Production deployment, data carried into live

* Good, because testers keep their workspaces.
* Bad, because TEST orders, simulated payouts and ledger lines and made-up phone hashes would sit in live books and in
  the shared fraud list; the A-09 recommendation and D-851 exist to prevent exactly this.

### 4. Mixed simulator and live workspaces on one deployment

* Good, because demos and live merchants could share one system.
* Bad, because the integration mode is per server and live adapters are never built in simulator mode (ADR-0012,
  D-026); it would need a redesign and widen the blast radius of a mistake.

## More Information

* Decision rows: D-1019 to D-1119 (2026-12-07), in particular D-1019 (A-01), D-1022 (NEW-14), D-1087 (Q-3), D-1088
  (P2-12), D-1030 (A-11), D-1042 (Q-8), D-1105 (NEW-19), D-1081 (B-01), D-1038 (NEW-4), D-1084 (B-10), D-1109 (NEW-27).
* Engineering plan, accounts and secrets, public-launch gates and every conflict with a proposal:
  [alpha-plan.md](../product/alpha-plan.md).
* Related: ADR-0003, ADR-0011, ADR-0012, ADR-0018, ADR-0021, ADR-0025; D-026, D-055, D-058, D-066, D-587, D-746,
  D-851, D-954; BUG-0015, BUG-0526, BUG-0571.
* Revisit when: the founders answer CF-01 (the Bangladeshi entity), CF-05 (training data) or CF-13 (data protection
  and hosting); before the first live payment; or if a second region or a managed cloud is chosen.
* Contract amendment (2026-12-19, BUG-1057 / BUG-1060): the email and SMS port of the table above was built as the
  `notify` module (Owletly · Notifications, platform tier, registered 2026-12-07); the architecture contract now lists
  it in the §1 product map, the §4 tier table ("18 since ADR-0026") and its three ports in §7 (`Notifier`,
  `Invitations`, `FeedbackDesk`). `services/core/internal/modules/all/kb_contract_test.go` keeps both tables equal to
  the manifests.
