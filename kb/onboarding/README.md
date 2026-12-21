# Onboarding — Start here

> Status: **Living** · Owner: Architecture · Created 2026-12-18 · Last reviewed 2026-12-19 (the plan now walks every
> onboarding page; one rules table, one pull-request checklist, a "before day one" list) · Goal: a new developer (human
> or agent) has the stack running, knows the rules and has a first change on a pull request within one working day
> The path, in order: this page · [set up your machine](setup.md) · [codebase tour](codebase-tour.md) ·
> [how we work](how-we-work.md) · [first tasks](first-tasks.md) · keep open: [cheat sheet](cheat-sheet.md) ·
> Binding rules: [architecture contract](../architecture/00-architecture-contract.md)

This page is a guided path through the knowledge base, not a copy of it. Every topic links to the document that owns
it. When this page and that document disagree, the linked document wins (and the contract wins over every document):
fix this page in the same change. Commands were checked against the `Makefile`, `package.json`, `.env.example`,
`docker-compose.yml`, `services/core/cmd` and the seed on 2026-12-18; if one has changed, `make help` and
`go run ./cmd/owletly --help` (from `services/core`) are right and this page is wrong.

Contents: 1 Before day one · 2 Owletly in five sentences · 3 Who uses it · 4 The one-day plan · 5 Rules you must not
break · 6 What to read, and when · 7 Your first change · 8 Who owns what · 9 Where to ask · 10 Keep this page true

---

## 1. Before day one

Your lead arranges these before you start. Without them the day is spent waiting.

- [ ] **Access:** a GitHub account with access to the private repository and push rights for topic branches, and an
      SSH key or a token for Git.
- [ ] **The GitHub CLI** signed in: `gh auth status` names your account. The first change uses `gh pr list`,
      `gh pr create` and `gh pr checks`.
- [ ] **A machine:** Linux or macOS, 8 GB of RAM or more, and at least 10 GB of free disk. Measured on 2026-12-18:
      `node_modules` about 0.7 GB, the three Docker images about 0.75 GB, the Go module and build caches a few GB (they
      grow), the brain's venv 0.15 GB, Playwright's Chromium (demo smoke test only) up to 1.4 GB, plus the database
      volume.
- [ ] **The tools installed** ([setup](setup.md) §2): Docker with Compose v2, usable without `sudo`; Go 1.27;
      Node.js 24; Python 3.12 or newer; Git, make, curl, jq and gh. Installing them takes longer than the half hour the
      plan gives to checking them.
- [ ] **Your first issue:** one per newcomer, chosen with your lead from [first tasks](first-tasks.md) §2 or §3, so
      two people who start in the same week never work on the same bug.
- [ ] **Your contacts.** The KB names roles, not people, so your lead names these:

| Contact | What for | Until it is written down |
|---|---|---|
| Your lead | the plan, your first issue, a step that takes twice its budget | the person who hired you |
| A buddy for the day | quick questions while you set up and read | ask your lead |
| The reviewer of your first pull request | review and merge; the repository has no `CODEOWNERS` file yet | ask your lead |
| The team chat channel | day-to-day questions; the KB names no channel | your lead adds you |

## 2. Owletly in five sentences

1. Owletly is an AI-native business operating system: an ERP and CRM for small businesses that sell through chat,
   social pages and marketplaces, mostly cash on delivery, built for Bangladesh first.
2. One event spine runs the whole order: an AI sales agent answers the shopper from the real catalogue, the chat
   becomes a checkout link and an order, the order is checked for delivery risk, booked with a courier and posted to a
   double-entry ledger.
3. It is sold as five products under one parent (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR) and built as modules in
   one Go binary (`owletly-core`; 18 modules on 2026-12-18, `make modules` lists them), a Python AI service
   (`owletly-brain`) and React apps for merchants, operators and shoppers.
4. Owletly is the business owner's dashboard, never the seller: buyer payments go straight into the owner's own
   provider account, and Owletly earns only its subscriptions (D-587).
5. Every outside system (couriers, wallets, card providers, telephony, Meta, marketplaces) sits behind a port with a
   deterministic simulator, and development runs in simulator mode, so nothing you do locally reaches a real provider
   ([ADR-0012](../adr/0012-integration-ports-and-simulators.md)).

The longer version: the [root README](../../README.md) (products, quickstart, architecture at a glance) and
[PRD v2](../product/prd-v2.md) §1 to §5.

## 3. Who uses it

| Who | What they do | Where | Seeded demo login (development only) |
|---|---|---|---|
| Business owner (the merchant) | Runs the business: catalogue, orders, chat inbox, risk queue, books, plan and billing | console, `http://localhost:5173` | `owner@dhakathreads.test` |
| The owner's staff | One role each: admin, accountant (books), sales (orders, chat inbox), warehouse (stock, dispatch), marketer, viewer; each role grants a set of permissions | console | `accounts@dhakathreads.test`, `sales@dhakathreads.test`, `warehouse@dhakathreads.test` |
| Shopper (the owner's customer) | Chats on Messenger, Instagram or WhatsApp, opens a checkout link, pays the owner or chooses cash on delivery, follows the order; sees the shop's name and colours, not Owletly | shopper pages, `http://localhost:5175` | none: public signed links |
| Platform operator (the Owletly team) | Runs the platform: modules, settings, flags, kill switches, tenants, jobs, outbox, incidents, billing, the academy, this KB | Owletly ops, `http://localhost:5174` | `ops@owletly.local` |
| The owner's own tools | Automations and AI assistants through scoped API keys, signed outbound webhooks and an MCP server | the API, `http://localhost:8080` | an API key the owner creates |

The password of every seeded login is `owletly-dev-password` (`OWLETLY_SEED_PASSWORD`). It is a **development-only**
value, deliberately public, and the seed refuses to run in production. Personas with names and pains:
[PRD v2](../product/prd-v2.md) §3.2. Roles and permissions: [contract](../architecture/00-architecture-contract.md)
§10 and [`services/core/README.md`](../../services/core/README.md) (Platform notes).

## 4. The one-day plan

Times are elapsed working time, about eight hours, and assume §1 is done. Tick the boxes as you go. If a step takes
twice its budget, stop and ask (§1, §9): the stack and the rules are documented, so a long struggle usually means a
document is wrong, and a wrong document is a bug worth logging. Each page says in its contents line which sections are
for day one; the rest waits for the first week (§6).

### 0:00 to 0:30 · Check the tools, clone

- [ ] Check the tools ([setup](setup.md) §2):

```bash
docker compose version && go version && node --version && python3 --version && gh auth status
```

- [ ] Clone and configure: [setup](setup.md) §3 (the URL comes from your lead).
- [ ] Read the root [README](../../README.md) from the top down to "Ports and demo logins". Parts of it are older than
      the code (reported for the fix phase); where it disagrees with this path, this path is right:
  * the status line says v0.5; the current release is v0.7.1 ([changelog](../changelog.md));
  * "55 migrations": there are more than a hundred now (`make migrate-status` lists them);
  * "Node 22+": use Node 24, as CI does;
  * `make web-install` runs `npm install`, which may rewrite `package-lock.json`: run `npm ci` instead;
  * it offers shoppers "bKash or Nagad": shopper checkout never offers Nagad (D-1120, §5);
  * its payments quickstart says **Books**: the console's entry is **Accounts**.

### 0:30 to 1:30 · The stack running, and you signed in

Step by step, with what each check should print: [setup](setup.md) §3 to §10 (8 GB of RAM or less: §3 and §4 there,
Postgres only). The short version, from the repository root:

```bash
cp .env.example .env     # dev defaults; fake secrets that owletly-core refuses when OWLETLY_ENV=prod
make up                  # Postgres :55432, Redis :56379, NATS :54222
make migrate             # the first run downloads the Go modules and compiles: a few minutes
make seed                # the demo workspace "Dhaka Threads Ltd." (development only)
npm ci                   # every web workspace, from package-lock.json: before make run, never next to a Go build
make run                 # owletly-core on :8080; leave this terminal open
```

`make run` compiles every module on first use, so `curl -s localhost:8080/readyz` answers "connection refused" for a
few minutes. Wait for `ok` (or `degraded`, when only the optional brain is off), then start the apps you need, one
terminal each:

```bash
npm run dev:console      # merchant console   http://localhost:5173
npm run dev:ops          # Owletly ops        http://localhost:5174
npm run dev:checkout     # shopper pages      http://localhost:5175
```

- [ ] Sign in to the console as `owner@dhakathreads.test` and to Owletly ops as `ops@owletly.local`, both with the
      development-only password in §3.
- [ ] Done when `/readyz` says `ok` (or `degraded` only because the brain is off) and both consoles show the Dhaka
      Threads data.

### 1:30 to 2:00 · Watch one order go through

- [ ] Follow step 1 of the root README's [payments quickstart](../../README.md#payments-quickstart-simulator-mode):
      create a checkout link through the API, open it, choose **Pay now with bKash** and press **Approve** on the
      simulator's TEST page.
- [ ] In the console, find the order under **Sales**, tab **Orders**; its payment under **Payments** (with the
      Owletly items at the foot of the sidebar); and the ledger posting under **Accounts** (owlERP), tab **Journal**.
      The command palette finds each by name too, for example "Journal entries".
- [ ] In Owletly ops, open **Modules** (each module's settings, flags, actions, kill switch and health, all rendered
      from its manifest), **Events & Outbox**, **Jobs** and **Knowledge Base**, where this page is served.

### 2:00 to 3:30 · The rules and the shape

- [ ] §5 of this page (15 minutes).
- [ ] The [architecture contract](../architecture/00-architecture-contract.md) §1, §2, §4 to §7, §10 and §13
      (40 minutes). It is binding: changing it needs an ADR.
- [ ] The [codebase tour](codebase-tour.md) §1 to §5, with the code open beside it, and the
      [overview](../architecture/overview.md) §4, the module dependency graph (35 minutes).

### 3:30 to 4:15 · Your area

Take a break first. Then, with your lead, confirm the module or app you will work in and your first issue (§1).

- [ ] Read its module document in [`architecture/modules/`](../architecture/modules/README.md) (owner, manifest,
      tables, events, ports, settings, runbook notes).
- [ ] Read "How to build a module" in [`services/core/README.md`](../../services/core/README.md#how-to-build-a-module):
      the file layout, `Init`, the store and service, handlers, tests with `testkit`.
- [ ] Run its tests (the database tests need `make up`, or at least Postgres):

```bash
cd services/core
export OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable'
go test -p 2 ./internal/modules/sales/...     # put your module's id in place of sales
cd ../.. && npm test -w @owletly/console      # or @owletly/ops, @owletly/checkout, @owletly/ui, @owletly/sdk
```

### 4:15 to 4:45 · How we change things

- [ ] [How we work](how-we-work.md) §2 to §5: branches and pull requests, commits, the gate, what "done" means
      (20 minutes).
- [ ] [First tasks](first-tasks.md) §1: the checklist before you start, and the check that nobody else is fixing your
      issue.

### 4:45 to 6:30 · Your first change

- [ ] [First tasks](first-tasks.md) §2, steps 1 to 8: the guided change (BUG-0983) or, when it is taken or fixed, the
      same steps on your issue from [first tasks](first-tasks.md) §3.

### 6:30 to 7:30 · The gate and the commit

- [ ] The day-one gate in [how we work](how-we-work.md) §4: your package's tests, `go vet` and gofmt, the KB guard
      tests and the web tests of what you touched. Leave the full `make test` to CI.
- [ ] Commit: [first tasks](first-tasks.md) §2 step 9, in the form of [how we work](how-we-work.md) §3.

### 7:30 to 8:00 · The pull request, and leave the path better

- [ ] Push and open a draft pull request whose description carries the "done" checklist
      ([how we work](how-we-work.md) §5): [first tasks](first-tasks.md) §2 steps 10 and 11. Ask your reviewer (§1).
- [ ] Write down what confused you today, and fix this page or the document that confused you in a small KB change of
      its own. That is how this page stays true.

## 5. Rules you must not break

This is the one list of the standing rules; the other onboarding pages link here. Each rule is enforced by a test, the
database or review, and most have been broken at least once ([bug log](../logbook/bugs.md)). Read the linked source
once; where each rule shows in the code is the [codebase tour](codebase-tour.md) §8.

| Rule | In practice | Source |
|---|---|---|
| Tenancy is row-level security | Every tenant table has `tenant_id uuid not null` and is enrolled with `SELECT platform.enable_tenant_rls('<schema>.<table>')`, which enables and **forces** RLS. Code touches tenant data only inside `db.InTenantTx` (or `InTenantReadTx`); the runtime role `owletly_app` is not a superuser and has no `BYPASSRLS`. `InPlatformTx`, which sets `app.bypass_rls`, is for ops and platform code only. The tenant always comes from the credential, never from the URL or body | [contract](../architecture/00-architecture-contract.md) §5 and §10, [ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md), [security](../architecture/security.md) §3.3 and §3.4 |
| One schema per module | A module owns a Postgres schema named after its id and never reads or writes another module's schema; no foreign keys across module schemas: store the other module's uuid plus the snapshot you need (D-048) | [contract](../architecture/00-architecture-contract.md) §4 rule 2, [data model](../architecture/data-model.md) §3 |
| No cross-module imports | Module code never imports another module's package. It calls a port in `internal/contracts` (resolved from `Deps.Ports`) or reacts to an event. A port file is owned by the module that provides it (named on its first line); consumers ask the owner for changes; methods may be added, never renamed | [contract](../architecture/00-architecture-contract.md) §4 rule 1 and §7, [ADR-0002](../adr/0002-go-modular-monolith.md) |
| Events go through the outbox | Publish only with `Bus.PublishTx` inside the business transaction, together with that transaction's `EnqueueTx` jobs and `Audit.Record` entries. Delivery is at least once with no global order, so every handler is idempotent. Types are `<module>.<entity>.<past_tense_verb>`; a new one goes in the manifest's `Publishes` and in the event catalog | [contract](../architecture/00-architecture-contract.md) §6, [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md), [outbox runbook](../runbooks/outbox-and-events.md) §1, [event catalog](../architecture/event-catalog.md) |
| Migrations are forward-only | `NNNN_description.sql` in your module's `migrations/` directory, one transaction per file, working with the previous release of the code. **Never edit a file that has been applied anywhere** (a teammate's database, CI, a shared branch): add the next number (`make migrate-verify` catches drift) | [migrations runbook](../runbooks/migrations.md) §1, §3 and §4, D-036 |
| Money is integer minor units with a currency | `bigint` minor units plus `currency char(3)` in the database, `money.Amount{Minor, Currency}` in Go, `<name>_minor` plus `currency` in the API. Never a float. The ledger is immutable and must balance: corrections are reversals | [ADR-0007](../adr/0007-money-integer-minor-units.md), [ADR-0008](../adr/0008-immutable-double-entry-ledger.md) |
| Runtime knobs live in the manifest | Anything an operator may need to tune is a setting, flag or action in the module's manifest, so Owletly ops controls it. Never a hard-coded constant | [contract](../architecture/00-architecture-contract.md) §4 rule 4 and §11, [ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md) |
| Simulators first, official APIs only | Keep `OWLETLY_INTEGRATIONS_MODE=simulator` in development: no live adapter is built. Integrations use the platforms' official APIs: no scraping, no automated seller-centre sessions | [ADR-0012](../adr/0012-integration-ports-and-simulators.md), [ADR-0013](../adr/0013-official-meta-cloud-apis-only.md), D-026, D-743 |
| No secrets in the repository | Real keys live only in a git-ignored `.env` or on the server, never in a log, an event, a job payload, a fixture or the KB (the KB ships inside container images). The values in `.env.example` are deliberately fake. Placeholder addresses use reserved domains (`*.test`, `*.example`, `example.com`) | [security](../architecture/security.md) §7, [accounts and secrets](../runbooks/accounts-and-secrets.md), [KB index](../README.md) §4.7, BUG-0981 |
| A new dependency needs an ADR | Only the Go libraries listed in contract §3 are pre-approved; prefer the standard library. A new npm package is reviewed for its maintainers and install scripts | [contract](../architecture/00-architecture-contract.md) §3, [security](../architecture/security.md) §11 |
| Owletly never holds buyer money (D-587) | Every buyer payment goes straight into the business owner's own provider account under the owner's own agreement. Owletly takes no cut (payments caps `platform_fee_bps` at 0, D-623), is never the merchant of record and earns only subscriptions. Shopper pages and the AI agent speak for the shop; "Powered by Owletly" is a small line the owner can turn off (D-712) | [ADR-0021](../adr/0021-payment-providers.md), [payments module](../architecture/modules/payments.md), decision log D-587 |
| No platform-sourced data for AI training (D-746) | Data that came from the Shopify, Amazon, Meta, Daraz, Google, Whop or AliExpress APIs never trains a model; the platforms' terms forbid it, and training-tier (`may_train`) backends never see it. The founders' wish to train an in-house model on it (D-1105) is an open conflict (CF-05): until it is settled, training data is consented first-party or synthetic only | [AI models runbook](../runbooks/ai-models.md) §8.2, [alpha plan](../product/alpha-plan.md) §8.1, [security](../architecture/security.md) §8.3, decision log D-746 |
| Nagad is only for Owletly's own subscriptions (D-1120) | Nagad collects merchants' payments to Owletly (billing, Flow A). Shopper checkout and advance fees never offer it; the payments module refuses it. bKash into the owner's own account stays for shoppers. The e2e scenario `TestNagadIsOwletlysSubscriptionRailOnly` guards it | [payments module](../architecture/modules/payments.md), [payments runbook](../runbooks/payments.md), [e2e runbook](../runbooks/e2e.md) §2, D-1120, D-1123 |
| How the name is written (D-1081) | In running text, page titles, legal pages and invoices the name is **Owletly**, never "OWLETLY" or "Owlet.ly"; the public company line is "Lumetrix · Owletly team" and no other company is named in public. Identifiers never change (`owletly-core`, `OWLETLY_*`, `@owletly/*`, module ids), product names keep their spelling (owlERP, owlKEEPER), and the logo wordmark stays lower-case until the founders answer CF-16. The KB and the READMEs were brought to it on 2026-12-19 (BUG-0651) and `TestLivingDocsWriteTheNameAsDecided` keeps them there; `kb/product/tools/name_casing_scan.py --plan C` lists anything a new page gets wrong | [brand guidelines](../brand/brand-guidelines.md) §3.2, [name-casing inventory](../product/name-casing-inventory.md), decision log D-1081 |
| The KB changes with the code | Whoever changes behaviour updates the KB in the same change. Every bug found is logged, even one fixed at once, with a regression test. Decisions get a decision-log row, significant ones an ADR (MADR, immutable once accepted). Changelog lines go under `[Unreleased]`. Who writes the two logs during a fix round: [how we work](how-we-work.md) §5 | [KB index](../README.md) §4 and §5, [contract](../architecture/00-architecture-contract.md) §12 |

## 6. What to read, and when

**Day one** is the plan in §4. Each onboarding page marks its own day-one sections: [setup](setup.md) §1 to §11,
[codebase tour](codebase-tour.md) §1 to §5, [how we work](how-we-work.md) §2 to §5, [first tasks](first-tasks.md)
§1 and §2. The [cheat sheet](cheat-sheet.md) is for keeping open, not for reading.

**The rest of your first week**, in this order (the [KB index](../README.md) §1 lists a similar set with times):

| Step | Read | Why |
|---|---|---|
| 1 | The rest of the onboarding pages: [codebase tour](codebase-tour.md) §6 to §9, [how we work](how-we-work.md) §6 to §10, [first tasks](first-tasks.md) §3 to §5, [setup](setup.md) §12 to §15 | The web side, the tests, code style, security, writing in the KB, the next issues |
| 2 | ADRs [0002](../adr/0002-go-modular-monolith.md), [0003](../adr/0003-postgres-schema-per-module-forced-rls.md), [0005](../adr/0005-transactional-outbox-nats-jetstream.md), [0012](../adr/0012-integration-ports-and-simulators.md), [0014](../adr/0014-manifest-driven-ops-control-plane.md) | The five decisions every module depends on, with the options that were rejected |
| 3 | [Overview](../architecture/overview.md) §2, §3, §5 and §6, [data model](../architecture/data-model.md) §3, [event catalog](../architecture/event-catalog.md) | Containers, components, the cross-cutting mechanics, the runtime flows, and the conventions your first migration and first event must follow |
| 4 | [Security](../architecture/security.md) §1 to §4 | Trust boundaries, tenancy, webhook and link verification: the mistakes that become incidents |
| 5 | [Local development](../runbooks/local-dev.md), [migrations](../runbooks/migrations.md), [e2e](../runbooks/e2e.md), [simulators](../runbooks/integrations-simulator.md) | The depth behind the setup page, how to change the schema, run the black-box suite and drive the providers |
| 6 | [Bug log](../logbook/bugs.md) (skim the index), [changelog](../changelog.md), [roadmap](../product/roadmap.md) | What already went wrong, what each release delivered, what is next |
| 7 | [Glossary](../product/glossary.md) | COD, RTO, MFS, Mushak, upazila and the other words the code uses |
| 8 | Your area's extra reading | The second paragraph of [KB index](../README.md) §1 lists it per area: connect, payments and billing, tax, shield, the brain, books, ops |

## 7. Your first change

The whole loop is [first tasks](first-tasks.md) §2: a real bug, worked from the failing test to the pull request. Its
§3 lists good first issues. The one checklist a pull request carries is [how we work](how-we-work.md) §5; it includes
the KB index's review checklist ([KB index](../README.md#5-how-to-contribute) §5).

Avoid for a first change: the contract (it needs an ADR), another module's directory, a migration of a shared table,
and anything that switches a live provider on.

## 8. Who owns what

Owners are roles, not people; the header line of each document names its owner. The person to ask is in §1.

| Area | Owner | What that means for you |
|---|---|---|
| A module: `services/core/internal/modules/<id>/` and `kb/architecture/modules/<id>.md` | that module's team | Change only your own module's directory and document |
| A port: `services/core/internal/contracts/<port>.go` | the module that provides it (first line of the file) | Consumers ask the owner; methods may be extended, never renamed |
| `services/core/internal/modules/all/all.go` | shared: one line per module | Touch it only when a module is added |
| `services/core/internal/platform/`, `deploy/` | Platform (`deploy/` with infra) | Ask Platform before changing the kernel |
| A runbook | the owner in its header: mostly Platform, Ops, or Ops with a module team | [KB index](../README.md) §6 still lists Architecture for runbooks; the header wins |
| The [architecture contract](../architecture/00-architecture-contract.md) | Platform; changed only through an ADR | Propose an ADR; do not edit it in a feature change |
| KB structure, ADRs, decision log, architecture documents, logbook format | Architecture | Follow [KB index](../README.md) §4 |
| `services/brain/` and [`architecture/ai.md`](../architecture/ai.md) | AI lead, with the closer and shield leads | |
| `apps/*`, `packages/*` | Frontend (web hosting with Platform) | Screens are built from `@owletly/ui` and call the API through `@owletly/sdk` |
| `kb/product/` | Product | |
| `brand/`, `kb/brand/` | Brand owner | Colours, logos and motion come from `brand/tokens.json` |
| Business decisions: prices, payment rails, legal positions, naming | the founders | Recorded as decision-log rows with owner "Founders" |
| An incident postmortem | the incident commander of that incident | [Incident response](../runbooks/incident-response.md) |

The full table: [KB index](../README.md) §6.

## 9. Where to ask

* **Anything on day one:** your buddy, then your lead (§1).
* **About a document:** its owner, named in its header line. If the document is wrong, fixing it is part of your
  change.
* **About a module or a port:** the module team (module document header; port file, first line).
* **About an architecture rule:** Architecture or Platform. A change to a rule is an ADR, discussed on its pull
  request.
* **About the product or the business:** check the [decision log](../decisions/decision-log.md) first (search for the
  topic) and the questions still open with the founders in [alpha plan](../product/alpha-plan.md) §1 and §11 (the
  CF items). A new question goes to the founders through your lead; the answer becomes a decision-log row.
* **About a change under review:** on its pull request. Discussion of ADRs happens there too.
* **Something is broken in a running system:** open an incident in Owletly ops and follow
  [incident response](../runbooks/incident-response.md).
* **In chat:** when an answer settles something, write it into the KB, or it is lost.

## 10. Keep this page true

Owner: Architecture. Change this page when a command, port, login or rule it names changes, in the same change as the
code. Keep it short: link to the detailed document instead of copying it, and keep §5 the only rules table. Every
table must render on GitHub (`TestKBTablesRenderAsWritten` in `services/core/internal/modules/all`), and every
relative link must resolve (checked by hand until `scripts/kb-lint` exists, [KB index](../README.md) §7).
