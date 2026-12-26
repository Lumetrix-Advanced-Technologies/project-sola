# Owletly — the AI-native business operating system

**Owletly** ([owletly.com](https://owletly.com), formerly code-named Sola) is the business owner's dashboard: an ERP + CRM hybrid for
conversation-driven, cash-on-delivery social commerce, built Bangladesh-first. It competes with Odoo on breadth (books, stock, sales, CRM) and aims to win on AI selling,
COD fraud defence, live commerce and operations. It **never takes a buyer's payment**: shoppers see the owner's shop, and Owletly appears to them at most as a small, optional "Powered by Owletly" line.

**New here? Start with [kb/onboarding/README.md](kb/onboarding/README.md)**: set up, find your way and get a first change on a pull request in one day.

> **Status: v0.5 Owletly rebrand (2026-12-04) on top of v0.4 Bangladesh card contingency (2026-12-03, built dormant), v0.3 Tax, revenue & advance fee (2026-12-02), v0.2 Payments (2026-12-02) and Genesis v0.1 (2026-11-28).** One event spine runs a shopper's chat message through quote, order,
> risk check, courier, delivery or refusal and the ledger, for every product in the family, on a laptop against
> deterministic simulators. v0.2 added online payments: shoppers pay merchants by **bKash or Nagad in Bangladesh** (cash on delivery stays the default) or
> **by card through Stripe elsewhere**, and merchants pay Owletly for their plan the same way ([payments quickstart](#payments-quickstart-simulator-mode) below).
> v0.3 adds [**tax per market, locked to the workspace's country**](#whats-new-in-v03-tax-revenue--advance-fee), **revenue by holder entity and settlement account**, the Bangladeshi law and bKash terms researched into configuration, and shield's advance fee on the payments integration.
> v0.4 adds a [**Bangladesh card contingency**](#whats-new-in-v04-the-bangladesh-card-contingency-dormant), **off by default**: if bKash or Nagad rejects Owletly, operators can switch it off and open Visa / Mastercard through SSLCommerz (shoppers pay the business owner's own store) and Stripe (owners pay their Owletly subscription).
> v0.5 renames the product from Sola to **Owletly** ([ADR-0023](kb/adr/0023-rebrand-to-owletly.md)): the owl identity, five products (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR), the new **owlEDU** academy module, an owl-mascot motion language, and shopper pages that present the business owner ([what changed](#whats-new-in-v05-the-owletly-rebrand)).
> **Nothing is deployed, no real provider has been called and no real money can move.** Every external integration
> (Meta, couriers, bKash, Nagad, SSLCommerz, Stripe, telephony, Meta Ads) is a simulator, or a live adapter tested only
> against local fakes; live payments are gated on legal review and a recorded sandbox run, and production deployment is blocked by [BUG-0015](kb/logbook/bugs.md).
> **No tax rate or rule has been verified by a tax adviser or a lawyer; nothing in this repository is tax or legal advice** ([`kb/legal/`](kb/legal/README.md)).
> What exists and what does not: [changelog](kb/changelog.md) · [roadmap status](kb/product/roadmap.md).

| Product | Modules | What it does |
|---|---|---|
| **Owletly** (parent) | `identity`, `ops`, `payments`, `billing`, `connect`, `notify` | workspaces, users, roles, API keys, the operations control plane ("Owletly ops"); online payments from shoppers straight to merchants (`payments`) and merchants' Owletly subscriptions (`billing`); stores, marketplaces and catalogs through official APIs (`connect`, *Apps & channels*); Owletly's own email and SMS, owners' alerts and in-app feedback (`notify`) |
| **owlERP** — business, stock and accounts | `books`, `stock`, `shield`, `pulse`, `pos` | double-entry ledger, VAT and Mushak invoices; catalog, seasonal pricing, branches and warehouses, reservations, purchasing; delivery and COD safety (fraud scoring, Bengali voice confirmation, advance fees, courier dispatch); ad attribution and net realised profit; the counter: registers per branch, cash sessions, counter sales and returns with counter payments recorded, never taken (`pos`, [module doc](kb/architecture/modules/pos.md)) |
| **owlKEEPER** — AI sales agent, "your AI shopkeeper that never sleeps" | `crm`, `sales`, `closer`, `checkout`, `play`, `pilot` | contacts, orders and returns, AI sales agent and omnichannel inbox, mobile checkout, in-chat games and vouchers; the owner-controlled autopilot, which does only what its closed action list and the owner's policies allow, as an audited agent principal (`pilot`, off at launch, [module doc](kb/architecture/modules/pilot.md)) |
| **owlLIVE** — live selling | `live` | live-stream selling with timed stock locks |
| **owlXR** — AR try-on and 3D | `try` | 3D / AR product viewers and try-on |
| **owlEDU** — learning | `edu` | the merchant academy: short lessons in Bangla and English, contextual tips, per-user progress ([module doc](kb/architecture/modules/edu.md)) |

Twenty modules in all; module ids never change with the brand, and the map above is binding in [contract §1](kb/architecture/00-architecture-contract.md).
Since 2026-12-04 the internal identifiers carry the name too (D-738, [ADR-0024](kb/adr/0024-full-rename-to-owletly.md)): the Go module path,
the `OWLETLY_` settings prefix, `owletly-core` / `owletly-brain`, the `owletly` CLI, the `@owletly/*` packages, the database, roles and event names.

## Quickstart

Prerequisites: Docker with Compose v2, Go 1.27, Node 22+ with npm, Python 3.12+. A laptop with 8 GB of RAM is enough
if you start Redis and NATS only when you need them ([local-dev runbook](kb/runbooks/local-dev.md)).

```bash
cp .env.example .env      # dev defaults (fake secrets; owletly-core refuses them when OWLETLY_ENV=prod)
make up                   # postgres+pgvector :55432, redis :56379, nats :54222 (monitor :58222)
make migrate              # platform schema, then every module in dependency order (55 migrations)
make seed                 # demo workspace "Dhaka Threads Ltd." and the starter owlEDU academy (idempotent)
make run                  # owletly-core API + workers on :8080
```

In other terminals:

```bash
make brain-venv brain-run          # owletly-brain on :8090 (works offline; optional ANTHROPIC_API_KEY)
make web-install                   # npm install for all workspaces
make web-dev-console               # merchant console (every product)   http://localhost:5173
make web-dev-ops                   # owletly ops, the operations console   http://localhost:5174
make web-dev-checkout              # shopper pages (checkout, status, play, try)   http://localhost:5175
```

Check it is alive and sign in as the demo owner:

```bash
curl -s localhost:8080/readyz     # postgres, nats, redis (critical) and brain (non-critical)
curl -s -X POST localhost:8080/public/v1/identity/auth/login \
  -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"owletly-dev-password"}'   # returns access_token
```

### Ports and demo logins

| Service | Port | Open |
|---|---:|---|
| owletly-core (API, `/public`, `/hooks`, `/ops/v1`) | 8080 | `/healthz`, `/readyz`, `/metrics` |
| owletly-brain | 8090 | `/healthz`, `/v1/info` |
| console · Owletly ops · shopper pages (Vite dev) | 5173 · 5174 · 5175 | the pages |
| PostgreSQL · Redis · NATS (+ monitor) | 55432 · 56379 · 54222 (58222) | `make psql` |

Demo workspace **Dhaka Threads Ltd.** (password `owletly-dev-password`, set by `OWLETLY_SEED_PASSWORD`; **dev only**):

| Login | Role | Use it in |
|---|---|---|
| `owner@dhakathreads.test` | owner | console (every product, owlEDU, the "Powered by Owletly" switch) |
| `accounts@dhakathreads.test` | accountant | console (books) |
| `sales@dhakathreads.test` | sales | console (closer, orders) |
| `warehouse@dhakathreads.test` | warehouse | console (stock) |
| `ops@owletly.local` | platform administrator | Owletly ops (`/ops/v1`), owlEDU authoring |

Other commands: `make help` (all targets) · `make modules` (manifests) · `make migrate-status` · `make migrate-verify` (fails on an applied migration edited afterwards) · `make test` (Go unit and
integration tests, needs `make up`) · `make test-unit` · `make brain-test` · `make web-test` · `make web-typecheck` ·
`make web-lint` · `make web-build` · `make vet` · `make fmt` · `make down` (keeps volumes).

## Payments quickstart (simulator mode)

Two money flows, one provider port, and the **country pack** of a workspace picks the rail ([overview §10.7](kb/architecture/overview.md), [ADR-0021](kb/adr/0021-payment-providers.md)):

| Workspace country | Shoppers pay the merchant (Flow B) | The merchant pays Owletly (Flow A) |
|---|---|---|
| Bangladesh (`BD`) | cash on delivery (default), or the merchant's own bKash or Nagad account (the shopper chooses); *dormant, off by default:* card through the merchant's own SSLCommerz store ([v0.4](#whats-new-in-v04-the-bangladesh-card-contingency-dormant)) | a BDT invoice with a bKash and a Nagad pay link each cycle (the payer chooses); *dormant, off by default:* the subscription by card through Stripe |
| any other country | card (Visa, Mastercard) through Stripe-hosted Checkout, into the merchant's own Stripe account | Stripe Billing subscription in USD (AUD for Australia) |

With `OWLETLY_INTEGRATIONS_MODE=simulator` (the default in `.env.example`) nothing leaves your machine: every provider is a simulator whose hosted page is a clearly labelled **TEST page**
(`http://localhost:5175/pay/sim/<token>`, buttons Approve, Decline, Cancel). The demo workspace is on the Bangladesh pack with bKash already enabled (Nagad since the 2026-12-02 backfill) and paid up on the v2 product tiers owlKEEPER Pro, owlERP, owlCONNECT, owlLIVE and owlXR (plan `modules`, monthly; owlEDU's Free start joins). A database seeded before 2026-12-12 keeps the legacy Growth plan: the seeder never resets billing.

**1. A shopper pays by bKash** (needs `make run` and `make web-dev-checkout`):

```bash
API=localhost:8080
TOKEN=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"owner@dhakathreads.test","password":"owletly-dev-password"}' | jq -r .access_token)
PRODUCT=$(curl -s -H "authorization: Bearer $TOKEN" "$API/v1/stock/products?limit=1" | jq -r '.data[0].id')
curl -s -X POST $API/v1/checkout/links -H "authorization: Bearer $TOKEN" -H 'content-type: application/json' \
  -d "{\"cart\":[{\"product_id\":\"$PRODUCT\",\"qty\":\"1\"}],\"channel\":\"messenger\"}" | jq -r .url      # http://localhost:5175/o/<token>
```

Open the printed link, fill the form and choose **Pay now with bKash** (cash on delivery stays the default choice), submit, press **Approve** on the TEST page: you land on the order page, paid and confirmed.
In the console (`make web-dev-console`, `http://localhost:5173`, log in as `owner@dhakathreads.test`) open **Payments** for the transaction, its fee and the **Refund** button; **Books** shows
Dr bKash merchant wallet / Cr customer advances. Decline or Cancel instead to see the retry and cash-on-delivery fallback.

**2. The merchant pays owletly.** Console → account menu → **Plan & billing** (`/billing`): the plan, the next invoice and its pay link, Choose a plan, Owletly invoices. Buying a plan opens the TEST page. In the ops console
(`http://localhost:5174`, `ops@owletly.local`) open Tenants → Dhaka Threads Ltd. → the billing panel; the overview shows MRR. To watch dunning and suspension: ops → Modules → billing → Actions → `billing.run_dunning`
with a future `as_of` on a workspace with an unpaid invoice (refused in production); `billing.mark_invoice_paid`, `billing.void_invoice` and `billing.reactivate_tenant` are the manual levers
([runbook §10](kb/runbooks/payments.md)).

**3. The international rail.** Sign up a workspace outside Bangladesh and open its payments providers (a new dev workspace, so it adds a tenant to your local database):

```bash
curl -s -X POST $API/public/v1/identity/auth/signup -H 'content-type: application/json' \
  -d '{"tenant_name":"Bondi Threads","slug":"bondi-threads","email":"owner@bondi.test","password":"a-long-dev-password","name":"Founder","country":"AU"}' | jq -r .access_token
# with that token: GET /v1/payments/providers          → stripe is the default and bKash is "not_in_country_pack"
#                  POST /v1/payments/providers/stripe/connect → an onboarding_url (the TEST page): approve, then enable Stripe
```

Once Stripe is enabled and ready, that workspace's checkout offers card payments (never bKash); until then it falls back to cash on delivery. Its plan is billed in AUD through Stripe.

**What is real and what is not.** The bKash, Nagad, SSLCommerz and Stripe adapters are complete against the providers' documented HTTP APIs and tested against local fakes (forged, expired and replayed webhooks, idempotency, refunds,
disputes, payouts), but **no real or sandbox account has been used**, no card number ever reaches Owletly (Stripe-hosted pages only) and live credentials are refused by four switches that are off. Going live needs the legal
review items in ADR-0021 and a recorded sandbox run: [`kb/runbooks/payments.md`](kb/runbooks/payments.md) (enable bKash, connect Stripe, webhooks and secrets, reconciliation, refunds, disputes, kill flags, billing operations).
Payment code lives in `services/core/internal/integrations/payment`, `internal/modules/payments`, `internal/modules/billing` and `internal/platform/countrypack`; tests: `go test ./internal/integrations/payment/... ./internal/modules/payments/... ./internal/modules/billing/...`
(with `make up` running for the database tests).

## What's new in v0.3: tax, revenue & advance fee

**Not tax or legal advice.** Every rate and rule below was researched by engineers and an AI assistant and is **unverified by an adviser** (`verified_by_adviser: false` everywhere); issuing live tax invoices is gated ([ADR-0022](kb/adr/0022-tax-per-market-country-locked.md), [`kb/runbooks/tax.md`](kb/runbooks/tax.md) §10).

* **Tax is locked to the workspace's country.** Bangladesh gets VAT (15 %, 7.5 % trading stage, 5 %, zero-rated, exempt; Mushak-6.3 tax invoices), Australia gets GST (10 %; "Tax invoice"), and every other country resolves to an explicit **unconfigured** regime that computes
  no tax and says so. A workspace can never store or use another country's tax codes: the API, the settings schema **and the database** refuse. Rates are sourced, effective-dated, operator-editable configuration; merchants cannot edit them.
* **Owletly's own invoices carry VAT / GST by the issuing entity**: patiHash (Bangladeshi VAT, bKash or Nagad) or Lumetrix (Australian GST, Stripe). VAT withheld at source by limited-company customers is accepted as settlement; refunds are recorded as credit notes.
* **Revenue is shown as a total and by holder.** The ops console's **Revenue** page (and `GET /ops/v1/billing/revenue`, CSV too) shows Owletly's own subscription revenue **net of tax** per settlement account (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix), per holder entity
  (patiHash, Lumetrix) and per currency, with a total in a reporting currency (a management view over a dated FX table) and a reconciliation that proves the levels add up. The **Tax** page and `GET /ops/v1/billing/tax-summary` give the adviser the VAT / GST figures.
* **Bangladeshi law, researched into configuration:** the bKash subscription terms and the Bangladesh rules that bear on payments, advance fees, VAT and records are in [`kb/legal/`](kb/legal/README.md); shield's advance-fee rules (refund clock, cap while goods are not ready to ship, Bangla disclosures) are country-locked settings.
* **shield's advance fee is collected through the payments integration** (bKash or Nagad, into the merchant's own account), refunded to the original payment on cancellation, and posted to the books exactly once. Nagad is first-class next to bKash.

Try it (after `make migrate` and `make run`, with `API`, `TOKEN` as in the payments quickstart):

```bash
# the workspace's tax regime, registration and code states (Dhaka Threads is a Bangladesh workspace: BD_VAT)
curl -s -H "authorization: Bearer $TOKEN" $API/v1/books/tax-regime | jq '{country, regime: .regime.code, status: .regime.status, charges_tax, default_sales_code, drift: (.drift | length)}'
# owletly's own revenue and VAT, as a platform administrator
OPS=$(curl -s -X POST $API/public/v1/identity/auth/login -H 'content-type: application/json' \
  -d '{"email":"ops@owletly.local","password":"owletly-dev-password"}' | jq -r .access_token)
curl -s -H "authorization: Bearer $OPS" "$API/ops/v1/billing/revenue?reporting_currency=USD" | jq '{reconciliation, total: .total}'
curl -s -H "authorization: Bearer $OPS" "$API/ops/v1/billing/tax-summary?format=csv"
```

In the ops console (`make web-dev-ops`, `ops@owletly.local`) open **Revenue** and **Tax**. A workspace outside Bangladesh and Australia (sign up with `"country":"KE"`) shows the unconfigured regime. Tests: `go test ./internal/platform/taxpack/... ./internal/modules/books/... ./internal/modules/billing/... ./internal/modules/sales/...`
from `services/core` (with `make up` running for the database tests).

## What's new in v0.4: the Bangladesh card contingency (dormant)

bKash and Nagad stay the Bangladesh rails. **If either rejects Owletly, an operator switches it off from the ops console and Owletly runs on Visa and Mastercard.** That fallback is built now and **dormant: every switch is off by default, and nothing changes for anyone until an operator turns one on.**
**Not legal advice, and not cleared for real money**: nothing has been run against SSLCommerz's sandbox or Stripe's test mode, and counsel's answers (Bangladesh Bank card limits for a business paying a foreign SaaS, Lumetrix's possible Bangladeshi tax exposure, licensing and escrow questions) are open.

* **Owletly's role (binding).** Owletly is a dashboard and management layer for business owners. It **never takes, holds, pools, routes or forwards a payment from a business owner's own customers**, takes no cut of it and is never their merchant of record: every buyer payment goes straight into the owner's **own** provider account under the owner's own agreement, and the shopper's pages present the owner as the seller.
  Owletly's own revenue is the owners' subscriptions only. Card details never reach Owletly (hosted pages, SAQ A).
* **Shoppers (Flow B)** pay Bangladeshi merchants by Visa / Mastercard through **SSLCommerz on the merchant's own store**; SSLCommerz also carries bKash and Nagad, so wallets stay reachable even if Owletly's direct integration is rejected. Switch: `payments.bd_card_contingency`. A payment counts only after Owletly has checked it with SSLCommerz itself.
* **Business owners (Flow A)** may pay their **Owletly subscription** by card through **Stripe Billing on the team's Stripe account (Lumetrix)**, in USD, while `billing.bd_card_contingency` is on. In live mode the switch is refused until counsel's written clearance is recorded.
* **Operators** see every switch on one page: ops → **Payments → Bangladesh contingency**, with the procedure in [runbook §3.3](kb/runbooks/payments.md). Other countries never see any of it.

Try it in the simulator (after `make migrate`, `make seed` and `make run`; `API` and `OPS` as in the v0.3 commands below):

```bash
# every switch with its default: both contingencies off, nothing engaged
curl -s -H "authorization: Bearer $OPS" $API/ops/v1/payments/contingency | jq '{engaged, counsel: .counsel.blocked, switches: [.switches[] | {key, global_effective}]}'
# switch the shopper side on for ONE workspace (a pilot), with a reason; every flag write is audited
curl -s -X PUT -H "authorization: Bearer $OPS" -H 'content-type: application/json' $API/ops/v1/flags/payments.bd_card_contingency \
  -d '{"value": true, "tenant_id": "<workspace id>", "reason": "pilot"}'
# that workspace can now connect its own SSLCommerz store (Payments → Providers in the console); checkout then offers "Pay now by card"
```

Details: [ADR-0021 v0.4 note](kb/adr/0021-payment-providers.md), the provider research in [`kb/architecture/integrations/`](kb/architecture/integrations/README.md), and the modules ([`payments.md`](kb/architecture/modules/payments.md) §14, [`billing.md`](kb/architecture/modules/billing.md) §3.10, [`ops.md`](kb/architecture/modules/ops.md) §5).
Tests: `go test ./internal/integrations/payment/... ./internal/modules/payments/... ./internal/modules/billing/... ./internal/modules/ops/... ./internal/platform/countrypack/...` from `services/core` (with `make up` running), and the black-box scenario `TestBangladeshCardContingency` in `services/core/e2e`.

## What's new in v0.5: the Owletly rebrand

The product is renamed from Sola to **Owletly**, with a new identity and a new module ([ADR-0023](kb/adr/0023-rebrand-to-owletly.md), founders' decisions D-661 to D-664). Built in simulator mode on the branch `feat/owletly-rebrand`; nothing is deployed.

* **One owl, five products.** The wordmark is lowercase `owletly` whose "o" is an owl face (teal `#239588`, white eyes, a gold beak); each product writes `owl` in ink and its suffix in its colour: **owlERP** (green), **owlKEEPER** (teal, "Your AI shopkeeper that never sleeps."), **owlLIVE** (blue), **owlEDU** (sky) and **owlXR** (indigo). Logos, tokens and the contrast checks are in [`brand/`](brand/README.md); the rules are in the [brand guidelines](kb/brand/brand-guidelines.md).
* **The owl moves.** Loading, empty and success states are the owl's moods: it blinks while idle, looks around while data loads, thinks while the AI writes, hops once for a rare win and never quite falls asleep. Motion is CSS and SVG only, quick (120 to 250 ms), limited to transform and opacity, and **off under reduced motion**; the checkout stays under its 100 KB JavaScript budget ([motion](kb/brand/motion.md)).
* **owlEDU, the merchant academy.** Short lessons in Bangla and English, quizzes graded on the server and tips where people work, with progress per person. The Owletly team writes the content in the ops console (Academy), every workspace reads it ([module](kb/architecture/modules/edu.md)).
* **Shoppers see the shop, not owletly.** Checkout and status pages carry the business owner's name and colour; "Powered by Owletly" is a small optional line that the owner can turn off, and the AI agent speaks as the shop's assistant. Money still goes straight to the owner's own account.
* **The name changed everywhere.** v0.5 renamed what people see; v0.5.1 renamed the internal identifiers too: the Go module path, `OWLETLY_*`, `owletly-core`, `owletly-brain`, `@owletly/*`, the database, event subjects and headers ([ADR-0024](kb/adr/0024-full-rename-to-owletly.md)). Platform invoices are numbered `OWL-BD-…` / `OWL-INT-…` (D-736).

Try it (after `make migrate`, `make seed` and `make run`; `API` and `TOKEN` as in the payments quickstart, here for the demo owner):

```bash
# owlEDU's starter academy, as the demo owner sees it (published courses with lesson counts)
curl -s -H "authorization: Bearer $TOKEN" $API/v1/edu/courses | jq '.data | map({slug, product, lessons})'
# a shopper-facing link names the shop and says whether the owletly footer is on
#   (open a checkout link from the console, then GET $API/public/v1/checkout/links/<token> -> merchant.show_powered_by)
# the owner turns the footer off (permission checkout.settings.manage; send true to turn it back on); any other key is refused with 403 setting_operator_only
curl -s -X PUT -H "authorization: Bearer $TOKEN" -H 'content-type: application/json' $API/v1/checkout/settings -d '{"show_powered_by": false}' | jq .settings.show_powered_by
```

In the console (`make web-dev-console`, `owner@dhakathreads.test`) open **Academy** for owlEDU and **Checkout links** for the footer switch; in Owletly ops (`make web-dev-ops`, `ops@owletly.local`) open **Academy** to write lessons. Set your system to reduced motion to see the owls stand still.
Tests: `go test ./internal/modules/edu/... ./internal/modules/checkout/...` from `services/core` (with `make up` running), `make brain-test` (the `vendor_named` guardrail), `make web-test` (tokens, motion, shopper pages and the product map) and `make e2e` (the owlEDU and brand scenarios).

## Architecture at a glance

```mermaid
flowchart LR
    subgraph web["apps (React + Vite)"]
        console["console :5173<br/>every Owletly product"]
        ops["Owletly ops :5174"]
        checkout["shopper pages :5175<br/>checkout, status, play, try"]
    end
    core["owletly-core :8080<br/>Go modular monolith<br/>20 modules, api + worker"]
    brain["owletly-brain :8090<br/>Python FastAPI"]
    pg[("PostgreSQL 17 + pgvector<br/>schema per module, forced RLS")]
    nats[["NATS JetStream<br/>transactional outbox"]]
    ext["providers<br/>Meta, couriers, bKash, Stripe, Nagad,<br/>telephony, Meta Ads<br/>(simulators by default)"]
    console --> core
    ops --> core
    checkout --> core
    core --> pg
    core <--> nats
    core --> brain
    core -.-> ext
```

* **One Go binary, twenty modules** (`identity`, `ops`, `payments`, `billing`, `connect`, `notify`, `books`, `stock`, `crm`, `sales`, `checkout`, `shield`, `closer`, `live`, `pulse`, `try`, `play`, `edu`, `pos`, `pilot`), grouped into the five products in the table above and the Owletly parent (`connect` is Owletly connect, *Apps & channels*: stores, marketplaces and catalogs through official APIs, [ADR-0025](kb/adr/0025-owletly-connect-commerce-platforms.md); `notify` is Owletly's own email and SMS, owners' alerts and in-app feedback, [ADR-0026](kb/adr/0026-alpha-on-production-and-sovereign-stack.md); `pos` is owlERP POS at the counter, [ADR-0029](kb/adr/0029-branches-branch-scoped-roles-and-pos.md); `pilot` is the owlKEEPER autopilot, [ADR-0030](kb/adr/0030-agent-runtime-and-owner-policies.md)).
  A module owns its Postgres schema and its migrations, never imports another module, and talks to others through typed ports
  (`internal/contracts`) and events ([ADR-0002](kb/adr/0002-go-modular-monolith.md)).
* **Tenancy by row-level security**: every tenant table has `tenant_id` and *forced* RLS; the runtime role is not a superuser
  ([ADR-0003](kb/adr/0003-postgres-schema-per-module-forced-rls.md)).
* **Events through a transactional outbox** to NATS JetStream with idempotent consumers
  ([ADR-0005](kb/adr/0005-transactional-outbox-nats-jetstream.md), [catalog](kb/architecture/event-catalog.md)).
* **Money is integer minor units**, the ledger is immutable and balanced by a database trigger
  ([ADR-0007](kb/adr/0007-money-integer-minor-units.md), [ADR-0008](kb/adr/0008-immutable-double-entry-ledger.md)).
* **Integrations are ports with simulators first**: `OWLETLY_INTEGRATIONS_MODE=simulator` (the default) makes a real outbound call impossible
  ([ADR-0012](kb/adr/0012-integration-ports-and-simulators.md)).
* **Everything is operable from the ops console** without module-specific UI: settings, flags, actions, kill switches, tenants, jobs, events, audit,
  incidents, maintenance mode and this knowledge base ([ADR-0014](kb/adr/0014-manifest-driven-ops-control-plane.md)).
* **owletly-brain** understands Bengali, English and Banglish, answers only with facts from the catalog, and works with no API key
  ([ADR-0011](kb/adr/0011-owletly-brain-ai-service.md)).

Details: [architecture overview](kb/architecture/overview.md) (§10 is the as-built state; §10.2 counts each module's permissions, settings, flags, actions and events) · [data model](kb/architecture/data-model.md).

## Repository map

| Path | What is in it |
|---|---|
| `services/core/` | **owletly-core**: Go API and workers; `cmd/owletly` (CLI), `cmd/owletly-core` (server), `internal/platform` (kernel), `internal/contracts` (ports), `internal/integrations` (providers + simulators), `internal/modules/<id>` (the 20 modules). Guide: [`services/core/README.md`](services/core/README.md) |
| `services/brain/` | **owletly-brain**: Python FastAPI NLU, replies, embeddings and voice scripts. Guide: [`services/brain/README.md`](services/brain/README.md) |
| `apps/console` | the merchant console: every Owletly product, plus the owlEDU academy |
| `apps/ops` | Owletly ops, the operations control plane (also where the Owletly team writes the academy) |
| `apps/checkout` | the shopper pages, in the business owner's name: checkout, advance fee, order status, play, try |
| `packages/ui`, `packages/sdk` | the design system on the brand tokens (`@owletly/ui`: marks, owl motion, components) and the typed API client (`@owletly/sdk`) |
| `brand/` | the owl identity: generated logos, the founders' source art, `tokens.json`, `legacy-sola/` (the retired identity) ([`brand/README.md`](brand/README.md)) |
| `kb/` | the knowledge base: contract, ADRs, decisions, logbook, runbooks, PRD and roadmap |
| `docker-compose.yml`, `Makefile`, `.env.example` | local infrastructure, developer tasks, dev configuration |
| `Project SOLA Draft.docx`, `owletly PRD v2.docx` | the founders' original PRD (v1; a dated record that keeps the former name) and the Word edition of PRD v2, generated from [`kb/product/prd-v2.md`](kb/product/prd-v2.md) by `kb/product/tools/prd_docx.py` (edit the Markdown, never the Word file) |

## Knowledge base

Start with the [KB index](kb/README.md) (a reading order for new engineers and a map of every file).

* **Binding spec:** [architecture contract](kb/architecture/00-architecture-contract.md) · [Shield Risk Score v2](kb/architecture/fraud-scoring.md)
* **Architecture:** [overview](kb/architecture/overview.md) · [data model](kb/architecture/data-model.md) · [event catalog](kb/architecture/event-catalog.md) · [security](kb/architecture/security.md) · [AI](kb/architecture/ai.md) · [module documents](kb/architecture/modules/README.md) · [provider research](kb/architecture/integrations/README.md) (SSLCommerz; Stripe and Bangladeshi cardholders)
* **Decisions:** [ADRs](kb/README.md#3-adr-index) (including the accepted [payment rails ADR-0021](kb/adr/0021-payment-providers.md), [tax per market ADR-0022](kb/adr/0022-tax-per-market-country-locked.md) and the [rebrand to Owletly ADR-0023](kb/adr/0023-rebrand-to-owletly.md)) · [decision log](kb/decisions/decision-log.md) · [changelog](kb/changelog.md)
* **Operating it:** [local dev](kb/runbooks/local-dev.md) · [migrations](kb/runbooks/migrations.md) · [jobs](kb/runbooks/jobs.md) · [outbox and events](kb/runbooks/outbox-and-events.md) · [kill switches](kb/runbooks/kill-switch.md) · [simulators and live mode](kb/runbooks/integrations-simulator.md) · [payments and billing](kb/runbooks/payments.md) · [tax per market](kb/runbooks/tax.md) · [incident response](kb/runbooks/incident-response.md)
* **Product:** [PRD v2](kb/product/prd-v2.md) · [roadmap](kb/product/roadmap.md) · [evaluation of v1](kb/product/evaluation-v1.md) · [competitive analysis vs Odoo](kb/product/competitive-analysis-odoo.md) · [glossary](kb/product/glossary.md)
* **Legal and regulatory research (not advice, not reviewed by counsel):** [`kb/legal/`](kb/legal/README.md) · [Bangladesh payments and bKash](kb/legal/bangladesh-payments-and-bkash.md) · [tax per market](kb/legal/tax-per-market.md)
* **Brand:** [brand guidelines](kb/brand/brand-guidelines.md) · [owl motion language](kb/brand/motion.md) · [owlEDU module](kb/architecture/modules/edu.md)
* **Quality:** [bug log](kb/logbook/bugs.md) · [incidents](kb/logbook/incidents/README.md) · [founders' open questions](kb/product/founder-questions-v0.3.md)

Whoever changes behaviour updates the KB in the same change ([contract §12](kb/architecture/00-architecture-contract.md)); the review checklist is in
[`kb/README.md`](kb/README.md#5-how-to-contribute). Dev credentials in this repository are deliberately fake and documented in `.env.example`.
