# Owletly — Architecture overview (C4)

> **Renamed to Owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), [ADR-0024](../adr/0024-full-rename-to-owletly.md)).** Product and brand names below are the current ones (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR); since 2026-12-04 the internal identifiers carry the name too (`owletly-core`, `owletly-brain`, `OWLETLY_*`, stream `OWLETLY`, D-738). The as-built state of the rebrand is §10.10.

> Status: **Living document** · Owner: Architecture · Created 2026-11-17 · Revised 2026-12-05 (v0.6 Owletly connect: the `connect` module, the `commerce` integration kind, the vault, Meta connect, the open platform: **as built §10.11**); 2026-12-04 (v0.5 Owletly rebrand and the owlEDU module: §10.10); 2026-12-02 (v0.2 Payments: `payment` integration kind, `payments` and `billing` modules, country-pack rails, flows 6.5 and 6.6, **as built §10.7**); 2026-12-01 (Genesis v0.1: **as-built state in §10**, ports and kill-switch flow corrected); 2026-11-18 (flow 6.3, SLO alignment with PRD v2 §8.1, kill-switch scopes)
> Binding rules are in [`00-architecture-contract.md`](00-architecture-contract.md); this document explains
> and visualises them. Where they disagree, the contract wins and this file must be fixed.
> Diagrams are Mermaid (`flowchart`, `sequenceDiagram`, `stateDiagram-v2`) so they diff in Git and render
> in GitHub and in the ops console (ADR-0020).

Contents: 1 System context (C4 L1) · 2 Containers (C4 L2) · 3 owletly-core components (C4 L3) ·
4 Module dependency graph · 5 Cross-cutting mechanics · 6 Key runtime flows · 7 Deployment ·
8 Scaling notes · 9 Quality attributes · 10 As built (Genesis v0.1, updated through v0.6 Owletly connect)

---

## 1. System context (C4 Level 1)

Owletly is an AI-native business operating system — ERP + CRM — for conversation-driven,
cash-on-delivery-heavy commerce (Bangladesh first, ADR-0019).

```mermaid
flowchart TB
    merchant["Merchant staff<br/>(owner, sales, accountant, warehouse, marketer)"]
    shopper["Shopper / end customer<br/>(chats, comments on live, pays, answers calls)"]
    platformops["Owletly platform operators<br/>(ops, support, trust & safety)"]

    owletly(["Owletly<br/>AI-native ERP + CRM<br/>owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR"])

    meta["Meta platforms<br/>Messenger, Instagram, WhatsApp Cloud API,<br/>Graph API (live comments, private replies)"]
    metaads["Meta Marketing API<br/>(ad spend, campaigns)"]
    couriers["Couriers<br/>Steadfast, Pathao, RedX"]
    wallets["Mobile wallets<br/>bKash, Nagad"]
    cards["International processors<br/>Stripe: Checkout, Billing, Connect<br/>(Visa, Mastercard)"]
    telephony["Telephony gateway<br/>SIP / PSTN"]
    llm["LLM provider<br/>Anthropic Claude (optional)"]

    merchant -->|"manages business in console"| owletly
    platformops -->|"operates modules in ops console"| owletly
    shopper -->|"messages, comments"| meta
    meta -->|"signed webhooks"| owletly
    owletly -->|"replies, private replies"| meta
    shopper -->|"opens the shop's checkout link"| owletly
    owletly -->|"parcel booking, tracking, customer history"| couriers
    couriers -->|"status / settlement webhooks"| owletly
    owletly -->|"create / execute payment"| wallets
    wallets -->|"payment callbacks"| owletly
    shopper -->|"pays on the provider's hosted page"| cards
    merchant -->|"pays the Owletly subscription"| cards
    owletly -->|"hosted sessions, subscriptions, refunds, payouts"| cards
    cards -->|"signed webhooks"| owletly
    owletly -->|"place confirmation call"| telephony
    telephony -->|"call result webhook"| owletly
    telephony -->|"Bengali voice call"| shopper
    owletly -->|"fetch spend"| metaads
    owletly -->|"understand / reply (via owletly-brain)"| llm
```

| External actor/system | Interaction | Trust |
|---|---|---|
| Merchant staff | Console SPA, JWT; API keys for their integrations | authenticated, RBAC per role |
| Shopper | Through Meta channels; public checkout pages via signed expiring links; voice calls | untrusted input (prompt injection — security.md §8) |
| Owletly operators | Ops SPA, platform-admin JWT (`pa=true`) | privileged, audited |
| Meta platforms | Inbound webhooks (`X-Hub-Signature-256`), outbound Graph API | verified per ADR-0013 |
| Couriers / wallets / telephony | Outbound API, inbound webhooks (provider-specific signatures/tokens) | verified per provider; simulators in dev (ADR-0012) |
| Payment providers (bKash, Stripe) | Outbound API for hosted sessions, refunds and payouts; inbound `Stripe-Signature` webhooks and unsigned bKash callbacks (pulled to verify) | rails follow the tenant's country pack; card data never reaches Owletly (SAQ A); simulator by default, live gated (ADR-0021) |
| Meta Marketing API | Outbound pulls of spend | read-only |
| LLM provider | Outbound from owletly-brain only; customer text is data, never instructions | optional; deterministic fallback (ADR-0011) |

## 2. Containers (C4 Level 2)

```mermaid
flowchart LR
    subgraph clients["Browsers / devices"]
        console["apps/console<br/>Merchant workspace SPA<br/>React + Vite (5173)"]
        opsui["apps/ops<br/>Operations control plane SPA<br/>(5174)"]
        checkout["apps/checkout<br/>Public mobile checkout SPA<br/>(5175)"]
    end

    subgraph core["owletly-core (Go, single binary, roles)"]
        api["API role<br/>/v1, /public/v1, /hooks, /ops/v1<br/>:8080"]
        worker["Worker role<br/>outbox relay, NATS consumers,<br/>job runners, module Starters"]
    end

    brain["owletly-brain<br/>Python FastAPI :8090<br/>understand, reply, embed,<br/>voice script, STT/TTS"]
    pg[("PostgreSQL 17 + pgvector<br/>schema per module, forced RLS<br/>:55432")]
    nats[["NATS JetStream<br/>stream OWLETLY, subjects owletly.><br/>:54222"]]
    redis[("Redis<br/>cache, rate limits<br/>:56379 (optional)")]
    ext["External providers<br/>Meta, couriers, wallets, payment processors,<br/>telephony, Meta Ads"]
    llm["LLM provider (optional)"]

    console -->|"HTTPS JSON /v1 (@owletly/sdk)"| api
    opsui -->|"HTTPS JSON /ops/v1"| api
    checkout -->|"HTTPS JSON /public/v1 (signed token)"| api
    ext -->|"webhooks /hooks/{module}"| api
    api --> pg
    api --> redis
    api -->|"brain client"| brain
    worker --> pg
    worker <-->|"publish / consume"| nats
    worker --> redis
    worker -->|"brain client"| brain
    worker -->|"provider adapters"| ext
    api -->|"provider adapters (sync calls)"| ext
    brain -->|"optional"| llm
```

| Container | Responsibility | State | Scales by |
|---|---|---|---|
| `apps/console` | Merchant UI for every Owletly product (owlKEEPER inbox and orders, owlERP order risk, books, stock and profit, owlLIVE room, owlEDU academy) | none (browser) | CDN |
| `apps/ops` | Platform-admin UI ("Owletly ops") rendered from module manifests (ADR-0014); owlEDU authoring; KB viewer | none | CDN |
| `apps/checkout` | Public pages opened from chat, in the merchant's name (order, advance fee, status, play, try); tiny bundle (ADR-0016) | none | CDN |
| owletly-core `api` | HTTP: auth, tenancy, RBAC, module guard, handlers, webhooks (verify → persist → ack) | stateless | horizontal replicas |
| owletly-core `worker` | Outbox relay, JetStream durable consumers, `platform.jobs` runners, recurring jobs, module `Starter` loops | stateless (claims via DB locks) | replicas; SKIP LOCKED |
| owletly-brain | NLP/LLM/embeddings/voice; stateless; provider abstraction + deterministic fallback (ADR-0011) | none (caches) | horizontal; optional GPU pool for STT |
| PostgreSQL + pgvector | System of record; schemas per module; RLS; outbox/inbox/jobs; vectors | durable | vertical + read replicas |
| NATS JetStream | Durable event streams, fan-out to module consumers (ADR-0005) | durable (file) | 3-node cluster |
| Redis | Cache, rate-limit buckets, short-lived locks; optional (in-memory fallback) | ephemeral | managed |

`owletly-core` runs as `--role=api`, `--role=worker` or `--role=all` (dev). In dev with `OWLETLY_NATS_URL`
empty the relay dispatches in-process; with `OWLETLY_REDIS_URL` empty caches/limits are in memory.

## 3. owletly-core components (C4 Level 3)

```mermaid
flowchart TB
    subgraph http["HTTP edge (internal/platform/httpx)"]
        mw["Middleware chain:<br/>request id → recover → logging/metrics →<br/>rate limit → auth (JWT / owletly_sk_) → tenant →<br/>module guard (enabled? killed?) → RBAC Require()"]
        routers["Mounts per module:<br/>/v1/{id} Router · /public/v1/{id} PublicRouter ·<br/>/hooks/{id} HookRouter · /ops/v1 (ops)"]
    end

    subgraph platform["internal/platform (shared kernel)"]
        config["config"]
        dbp["db<br/>InTenantTx / InPlatformTx"]
        auth["auth"]
        tenancy["tenancy"]
        events["events<br/>Bus.PublishTx"]
        outbox["outbox relay"]
        jobs["jobs<br/>EnqueueTx / Register / Every"]
        settings["settings<br/>Effective / Decode"]
        flags["flags"]
        audit["audit"]
        money["money"]
        ids["ids (UUIDv7)"]
        clock["clock (Asia/Dhaka helpers)"]
        telemetry["telemetry (Prometheus, slog)"]
        registry["module registry<br/>(topological init)"]
        countrypack["countrypack<br/>(per-market defaults, payment rails)"]
        testkit["testkit (NewDB per package)"]
    end

    subgraph contracts["internal/contracts (ports + shared DTOs)"]
        ports["Catalog · Inventory · Ledger · Invoicing · Orders ·<br/>Contacts · Risk · Links · Messenger · Vouchers ·<br/>Workspace · Payments · Billing<br/>+ OrderStatus, Channel, Line, Address, NormalizePhone"]
    end

    subgraph modules["internal/modules/{id}"]
        m1["identity · ops · billing"]
        m2["books · stock · crm · sales · payments"]
        m3["closer · checkout · shield · live"]
        m4["pulse · try · play"]
    end

    subgraph integrations["internal/integrations/{kind}"]
        hub["integrations.Hub<br/>(simulator | live per tenant)"]
        kinds["courier · wallet · telephony · channel · ads · brain · payment"]
    end

    mw --> routers --> modules
    modules -->|"provide / resolve (lazy)"| contracts
    modules --> platform
    modules -->|"typed provider access"| hub --> kinds
    registry -->|"Init(ctx, Deps) in DependsOn order"| modules
    events --> outbox
```

Rules that keep the monolith modular (contract §4): a module never imports another module's package;
cross-module calls go through `contracts` ports (resolved lazily from `Deps.Ports` when the provider is
not a declared dependency) or through events; a module touches only its own schema and `platform.*` via
platform APIs; tunables are manifest settings/flags; all modules are registered once in
`internal/modules/all/all.go`.

Module directory layout: `module.go`, `domain.go`, `store.go`, `service.go`, `http.go`, `events.go`,
`migrations/NNNN_*.sql`, `*_test.go`. Each module documents itself in `kb/architecture/modules/<id>.md`
(template: [`modules/README.md`](modules/README.md)).

## 4. Module dependency graph

Declared `DependsOn` (contract stub; edges point from dependent to dependency). Initialisation and
migrations run in a topological order of this DAG.

```mermaid
flowchart BT
    identity["identity<br/>(platform)"]
    ops["ops<br/>(platform)"]
    books["books"]
    stock["stock"]
    crm["crm"]
    sales["sales"]
    checkout["checkout"]
    payments["payments<br/>(core)"]
    billing["billing<br/>(platform)"]
    shield["shield"]
    closer["closer"]
    live["live"]
    pulse["pulse"]
    try["try"]
    play["play"]

    books --> identity
    stock --> identity
    crm --> identity
    ops --> identity
    payments --> identity
    billing --> identity
    sales --> stock
    sales --> books
    sales --> crm
    checkout --> sales
    shield --> sales
    shield --> crm
    closer --> crm
    closer --> stock
    closer --> sales
    closer --> checkout
    live --> stock
    live --> sales
    live --> checkout
    live --> closer
    pulse --> sales
    pulse --> books
    try --> stock
    play --> crm
```

| Module | DependsOn | Provides ports | Main consumers of its ports/events |
|---|---|---|---|
| identity | — | `httpx.Authenticator` (JWT / API-key principals); `Workspace` (tenant profile and country pack) | all (every request); payments, billing, checkout (`Workspace`) |
| ops | identity | `httpx.ModuleChecker` (guard: maintenance → kill switch → tenant status → enablement); decorates the authenticator for maintenance mode | the router, every module's mutating port methods (`RefuseIfKilled`) |
| books | identity | `Ledger`, `Invoicing` (and the later ports of §10.3) | connect (clearing accounts, payouts, settlements), crm (an erasure's unpaid-invoice blockers), pos (counter payments, the till's accounts); sales posts through events. connect and pos call them inside their own transaction (§10.3.1), so books cannot be extracted on its own (corrected 2026-12-28, hosting-topology MOD-11; ADR-0002's extraction path) |
| stock | identity | `Catalog`, `Inventory` | sales, closer, live, play, pulse, try, checkout (`Catalog`); sales, closer, live (`Inventory`) |
| crm | identity | `Contacts` | sales, closer, shield, play, live, books, pulse, try, checkout |
| sales | stock, books, crm | `Orders` | checkout, shield, closer, live, pulse, crm, play, payments |
| checkout | sales | `Links` | closer, live, shield, try |
| payments | identity | `Payments` (Flow B); the `payment` integration kind, shared with billing | checkout (pay-first orders), sales (refunds of returns), ops (provider state) |
| billing | identity | `Billing` (subscription summary, entitlements) | ops (tenant billing, overview MRR) |
| shield | sales, crm | `Risk` | sales (`Risk.Assess` at confirmation) |
| closer | crm, stock, sales, checkout | `Messenger` | shield, live |
| live | stock, sales, checkout, closer | — | — |
| pulse | sales, books | — | — |
| try | stock | — | — (closer reaches its links through `Links`) |
| play | crm | `Vouchers` | sales (price and redeem), closer (deliver the code in chat) |

One valid topological order (the registration order in `internal/modules/all/all.go`): `identity → books → stock → crm → sales → checkout → payments →
shield → closer → live → pulse → try → play → ops → billing`. Ports provided by modules that are **not** declared dependencies
(e.g. shield using `contracts.Messenger` from closer, `contracts.Links` from checkout, or checkout, sales and ops using `contracts.Payments`
and `contracts.Billing`) are resolved lazily at call time. `payments` and `billing` declare only `identity`: they reach tenant data through
`contracts.Workspace` and the orders they charge for through `contracts.Orders`, and they never import another module.

## 5. Cross-cutting mechanics (one-paragraph summaries)

* **Tenancy** (ADR-0003): every tenant table has `tenant_id` + forced RLS; `InTenantTx` sets `app.tenant_id`
  transaction-locally; the runtime DB role is non-superuser; missing tenant ⇒ zero rows.
* **Events** (ADR-0005): `Bus.PublishTx` writes to `platform.outbox` in the business tx; relay ships to
  `owletly.<type>` on stream `OWLETLY`; consumers `<module>__<handler>` dedupe via `platform.inbox`.
  Catalogue: [`event-catalog.md`](event-catalog.md).
* **Jobs** (ADR-0006): `EnqueueTx` into `platform.jobs`; claimed with `FOR UPDATE SKIP LOCKED`; retries
  with backoff; dead jobs visible in ops.
* **Money** (ADR-0007): `bigint` minor units + ISO-4217; API `<name>_minor`.
* **Ledger** (ADR-0008): immutable, balanced at commit by a deferred constraint trigger, corrections by reversal.
* **Integrations** (ADR-0012): `integrations.Hub` chooses simulator or live adapter per tenant; simulator by default.
* **AI** (ADR-0011): owletly-brain; facts-only guardrail; deterministic fallback. Details: [`ai.md`](ai.md).
* **Ops control plane** (ADR-0014): manifests → settings/flags/actions/kill switches/health in `apps/ops`.
* **Security** (ADR-0010/0013/0018): HMAC phones, webhook signatures, signed links, rate limits in core.
  Details: [`security.md`](security.md).

## 6. Key runtime flows

### 6.1 Chat → AI agent → quote → checkout link → order → Shield → voice / bKash advance → courier → delivery or refusal → ledger + network reputation

```mermaid
sequenceDiagram
    autonumber
    actor C as Customer
    participant M as Meta (Messenger/IG/WA)
    participant CL as closer (core)
    participant B as owletly-brain
    participant ST as stock (Catalog/Inventory)
    participant CK as checkout
    participant SA as sales
    participant SH as shield
    participant TEL as telephony
    participant W as wallet (bKash)
    participant CR as courier
    participant BK as books

    C->>M: "Panjabi M size koto?" (Banglish)
    M->>CL: POST /hooks/closer/messenger (X-Hub-Signature-256)
    CL->>CL: verify HMAC, dedupe message id, persist, ack 200
    CL->>B: POST /v1/understand {text}
    B-->>CL: intent=price_inquiry, entities{product_codes, size=M}
    CL->>ST: Catalog.SearchProducts + QuotePrice(product, now)
    ST-->>CL: Quote{price 1150.00 BDT, rule=eid_2027, available}
    CL->>B: POST /v1/reply {intent, language=banglish, facts{price, stock, delivery}}
    B-->>CL: text (validated: only facts-backed numbers)
    CL->>M: Send reply with quote
    C->>M: "order korbo"
    M->>CL: webhook (order_intent)
    CL->>CK: Links.IssueOrderLink(cart, contact)
    CK-->>CL: signed expiring URL
    CL->>M: Send checkout link
    C->>CK: open link, confirm phone/address, submit (Idempotency-Key)
    CK->>SA: Orders.CreateOrder(lines, contact, address, channel)
    SA->>ST: Inventory.Reserve(ref=order, lines, TTL)
    SA->>SA: draft -> pending_verification (outbox: sales.order.pending_verification)
    SA-->>SH: event sales.order.pending_verification
    SH->>CR: CustomerHistory(phone) per courier (cached 24h)
    SH->>SH: network + local + blacklist + velocity aggregates, SRS-2 score
    SH-->>SH: outbox shield.assessment.completed

    alt decision = auto_approve
        SH->>SA: Orders.Transition(ready_for_dispatch)
    else decision = voice_confirm
        SH->>SA: Orders.Transition(voice_confirming)
        SH->>B: POST /v1/voice/script {order, language=bn}
        SH->>TEL: PlaceCall (job, outside quiet hours)
        TEL-->>SH: result webhook: confirmed
        SH->>SA: Orders.Transition(ready_for_dispatch)
    else decision = advance_fee
        SH->>SA: Orders.Transition(advance_required)
        SH->>W: CreatePayment(fee 120.00 BDT, idempotency key)
        SH->>CK: Links.IssueOrderLink(purpose=advance_fee)
        SH->>CL: Messenger.SendToContact(link)
        C->>W: pays in bKash
        W-->>SH: callback, then server-side Execute/Verify
        SH-->>BK: event shield.advance_fee.paid (Dr bKash clearing / Cr customer advances)
        SH->>SA: Orders.Transition(ready_for_dispatch)
    end

    SH->>CR: CreateParcel (courier booking)
    SH->>SA: Orders.AttachTracking + Transition(dispatched)
    SA->>ST: Inventory.Commit(ref) (outgoing stock move)
    SA-->>BK: event sales.order.dispatched -> invoice (AR / revenue / VAT)
    ST-->>BK: event stock.move.completed -> COGS (COGS / inventory)
    CR-->>SH: status webhook: delivered OR refused
    alt delivered
        SH->>SA: Orders.Transition(delivered)
        SA-->>BK: sales.order.delivered -> Dr courier receivable / Cr AR
        SA-->>SH: sales.order.delivered -> network outcome (phone_hmac, delivered) + local outcome
    else refused
        SH->>SA: Orders.Transition(refused)
        SA-->>BK: sales.order.refused -> credit note (reversal)
        SA-->>ST: sales.order.refused -> return move (stock back)
        SH-->>BK: shield.parcel.returned -> return-fee expense
        SA-->>SH: sales.order.refused -> network outcome (refused) + local outcome
    end
    CR-->>SH: settlement report (later)
    SH-->>BK: shield.parcel.settled -> bank / courier fees / COD charge vs courier receivable
```

Notes: every arrow that crosses modules is either a `contracts.*` port call inside the caller's
transaction or an event delivered via outbox → NATS → inbox. All provider calls run in jobs with
idempotency keys. The shield voice/advance-fee sub-flows are specified precisely in
[`fraud-scoring.md`](fraud-scoring.md) §10.

### 6.2 Facebook Live: comment code → timed stock lock → private reply with checkout link → order or lock expiry

```mermaid
sequenceDiagram
    autonumber
    actor V as Viewer
    participant M as Meta Graph (live video)
    participant LV as live (core)
    participant ST as stock (Inventory)
    participant CK as checkout
    participant CL as closer (Messenger port)
    participant SA as sales
    participant J as platform.jobs

    Note over LV: Session started by merchant in console, codes mapped (e.g. "C12" -> SKU PJ-12-M)
    V->>M: comments "C12 M" on the live video
    M->>LV: POST /hooks/live/meta (X-Hub-Signature-256)
    LV->>LV: verify, dedupe comment id, persist, ack 200 (fast path)
    LV->>LV: parse code + variant (Bengali/Latin digits, typos), match session mapping
    LV->>ST: Inventory.Reserve(ref=live:comment_id, lines, TTL=lock_ttl e.g. 10 min)
    alt reserved
        ST-->>LV: Reservation (expires_at)
        LV->>J: EnqueueTx live.lock_expiry at expires_at (same tx)
        LV->>CK: Links.IssueOrderLink(reservation ref, expires_at)
        CK-->>LV: signed URL (expires with the lock)
        LV->>CL: Messenger PrivateReply(comment_id, link) (one private reply per comment)
        CL->>M: Private Replies API
        M-->>V: private message with checkout link
        alt viewer completes checkout before expiry
            V->>CK: open link, submit
            CK->>SA: Orders.CreateOrder(reservation ref)
            SA->>SA: reservation adopted by order (no double reserve)
            Note over SA: continues as flow 6.1 from pending_verification
            LV-->>LV: live.lock.converted
        else lock expires
            J->>LV: live.lock_expiry fires
            LV->>ST: Inventory.Release(ref)
            LV-->>LV: outbox live.lock.expired (link now invalid)
            LV->>CL: optional "sold out / waitlist" message
        end
    else insufficient stock
        ST-->>LV: insufficient_stock
        LV->>CL: PrivateReply "stock shesh / waitlist"
    end
```

Burst handling: a popular live can produce hundreds of comments per second. The webhook path does only
verify → dedupe → persist → ack; parsing and reservations run in workers. Reservation of a hot SKU
serialises on its stock row — see §8.

### 6.3 Quote-to-cash ledger postings (worked example)

Illustrative order: 2 × Khadi Panjabi at ৳1,000.00 net each (goods ৳2,000.00), VAT 15 % (illustrative
rate — real rates come from the BD country pack, ADR-0019) ৳300.00, delivery charge ৳100.00 (treated as
delivery income without VAT for simplicity), **total due ৳2,400.00**; unit cost ৳550.00 (COGS
৳1,100.00); courier Steadfast charges ৳60.00 delivery + 1 % COD charge (৳24.00) on delivery, and
৳60.00 + ৳30.00 return charge on refusal (illustrative). Account codes are from the illustrative BD COA template.

```mermaid
sequenceDiagram
    autonumber
    participant SA as sales
    participant ST as stock
    participant SH as shield
    participant CR as courier (Steadfast)
    participant BK as books (Invoicing / Ledger)

    SA-->>BK: sales.order.dispatched
    BK->>BK: Invoicing.InvoiceFromOrder (invoice-at-dispatch)
    Note over BK: 1 Invoice - Dr 1120 AR 2,400 / Cr 4100 Revenue 2,000, Cr 4150 Delivery income 100, Cr 2210 VAT payable 300
    ST-->>BK: stock.move.completed (outgoing, valued at cost)
    Note over BK: 2 COGS - Dr 5100 COGS 1,100 / Cr 1140 Inventory 1,100
    alt delivered (customer pays cash to the courier)
        CR-->>SH: status webhook delivered
        SH->>SA: Orders.Transition(delivered)
        SA-->>BK: sales.order.delivered
        Note over BK: 3a COD collection - Dr 1131 Courier receivable 2,400 / Cr 1120 AR 2,400
        CR-->>SH: settlement report (payout net of fees)
        SH-->>BK: shield.parcel.settled
        Note over BK: 4a Settlement - Dr 1110 Bank 2,316, Dr 6110 Delivery expense 60, Dr 6115 COD charge 24 / Cr 1131 Courier receivable 2,400
    else refused at the door
        CR-->>SH: status webhook refused (parcel returning)
        SH->>SA: Orders.Transition(refused)
        SA-->>BK: sales.order.refused
        Note over BK: 3b Credit note (reversal of 1) - Dr 4100 2,000, Dr 4150 100, Dr 2210 300 / Cr 1120 AR 2,400
        SA-->>ST: sales.order.refused
        ST->>ST: return move into stock (or write-off if damaged)
        ST-->>BK: stock.move.completed (return)
        Note over BK: 4b Stock return - Dr 1140 Inventory 1,100 / Cr 5100 COGS 1,100
        SH-->>BK: shield.parcel.returned (return fee)
        Note over BK: 5b Return fee - Dr 6120 Refusal and return losses 90 / Cr 1131 Courier receivable 90
    end
```

Every posting goes through `contracts.Ledger.Post` / `contracts.Invoicing` inside the consuming handler's
transaction with idempotency key `(source_module, source_ref)`; books never reads the `sales`, `stock` or
`shield` schemas — each event carries the amounts it needs (event-catalog.md).

| # | Trigger (event → books) | Entry | Dr | Cr | Amount ৳ |
|---|---|---|---|---|---|
| 1 | `sales.order.dispatched` → `Invoicing.InvoiceFromOrder` | Invoice | 1120 Accounts receivable | | 2,400.00 |
| | | | | 4100 Sales revenue | 2,000.00 |
| | | | | 4150 Delivery income | 100.00 |
| | | | | 2210 VAT payable (output) | 300.00 |
| 2 | `stock.move.completed` (outgoing, valued) | COGS | 5100 Cost of goods sold | | 1,100.00 |
| | | | | 1140 Inventory | 1,100.00 |
| 3a | `sales.order.delivered` (courier collected cash) | COD collection | 1131 Courier receivable — Steadfast | | 2,400.00 |
| | | | | 1120 Accounts receivable | 2,400.00 |
| 4a | `shield.parcel.settled` (payout net of fees) | Settlement | 1110 Bank / merchant wallet | | 2,316.00 |
| | | | 6110 Courier delivery expense | | 60.00 |
| | | | 6115 COD collection charge | | 24.00 |
| | | | | 1131 Courier receivable — Steadfast | 2,400.00 |
| 3b | `sales.order.refused` → credit note (reversal of #1) | Reversal | 4100 Sales revenue | | 2,000.00 |
| | | | 4150 Delivery income | | 100.00 |
| | | | 2210 VAT payable | | 300.00 |
| | | | | 1120 Accounts receivable | 2,400.00 |
| 4b | `stock.move.completed` (return to stock) → reversal of #2 | Stock return | 1140 Inventory | | 1,100.00 |
| | | | | 5100 Cost of goods sold | 1,100.00 |
| 5b | `shield.parcel.returned` (courier return fee, netted from next payout) | Return fee | 6120 Refusal & return losses | | 90.00 |
| | | | | 1131 Courier receivable — Steadfast | 90.00 |

Every entry balances (Σ Dr = Σ Cr), enforced at commit by the deferred constraint trigger (ADR-0008).
Each posting carries an idempotency key `(source_module, source_ref)` (e.g. `sales`, `order:<id>:invoice`).
Damaged returns post `Dr 6130 Inventory write-off / Cr 1140 Inventory` instead of #4b.

**With an advance fee of ৳120.00 (Shield decision `advance_fee`):**

| # | Trigger | Dr | Cr | ৳ |
|---|---|---|---|---|
| A1 | `shield.advance_fee.paid` | 1150 bKash clearing | 2310 Customer advances (liability) | 120.00 |
| A2 | at invoice (#1) — advance applied | 2310 Customer advances | 1120 Accounts receivable | 120.00 |
| A3 | delivered: courier collects the remaining ৳2,280.00 | 1131 Courier receivable | 1120 Accounts receivable | 2,280.00 |
| A4 | refused, merchant policy *retain*: after reversal #3b AR shows a ৳120.00 credit | 1120 Accounts receivable | 4900 Forfeited advances (other income) | 120.00 |
| A4′ | refused, merchant policy *refund* | 1120 Accounts receivable | 1150 bKash clearing | 120.00 |

Revenue-recognition point is a books setting; the table shows invoice-at-dispatch (v0.1 default).
With recognition on delivery, entry #1 moves to `sales.order.delivered` and refusals need only #4b and #5b.

### 6.4 Ops engages a kill switch

```mermaid
sequenceDiagram
    autonumber
    actor O as Operator (platform admin)
    participant UI as apps/ops
    participant OPS as ops module (/ops/v1)
    participant DB as Postgres (platform.*)
    participant G as module guard (every API replica)
    participant W as worker (consumers, jobs, Starters)
    participant MOD as target module (e.g. closer)

    O->>UI: Engage kill switch on "closer" (reason, incident INC-0007)
    UI->>OPS: POST /ops/v1/modules/closer/kill-switch {reason}
    OPS->>OPS: require pa=true, validate
    OPS->>DB: InPlatformTx: insert platform.kill_switches, audit_log row, outbox ops.kill_switch.engaged
    DB-->>OPS: commit
    OPS-->>UI: 200 {engaged_at, engaged_by}
    G->>DB: snapshot of kill switches, enablement and tenant status (TTL 5 s, no event needed)
    G->>G: within 5 s: /v1/closer/* and /public/v1/closer/* -> 503 problem+json code=module_killed
    W->>MOD: consumers and jobs call closer ports -> RefuseIfKilled -> module_killed -> paused, retried, never dead-lettered
    Note over MOD: /hooks/closer still verifies and persists webhooks (recommended) so Meta does not disable the subscription, processing resumes on release
    O->>UI: Release kill switch after mitigation
    UI->>OPS: DELETE /ops/v1/modules/closer/kill-switch
    OPS->>DB: delete the platform.kill_switches row, audit_log row, outbox ops.kill_switch.released
    W->>MOD: next retry succeeds, the backlog drains, the inbox dedupes
```

Kill switches are scoped **globally** (all tenants) or **per tenant** (`platform.kill_switches.tenant_id`
NULL = global, as implemented in the platform migration); the flow is identical, the guard checks both
scopes. As built (D-064, 2026-12-01) the `ops.kill_switch.*` events are *not* what stops work: every API replica
reads the switches from the database through a snapshot cache with a 5-second TTL, and a provider module's mutating port methods
refuse with `module_killed`, which the relay and job queue treat as "paused" (retry after release, no dead letter). Procedure, verification and blast-radius notes: [`../runbooks/kill-switch.md`](../runbooks/kill-switch.md).

### 6.5 Flow B: a shopper pays the merchant online (pay-first checkout, ADR-0021)

Cash on delivery stays the default in Bangladesh and needs none of this. When a store offers an online method, the checkout page lists the
choices its **country pack** allows (bKash or Nagad in Bangladesh, card in every other country; **in Bangladesh also card through the merchant's own SSLCommerz store, but only while the dormant card contingency is switched on**, §10.9) and a payments provider that is enabled and ready.
Owletly is never a party to the money: it goes to the merchant's own bKash, Nagad or SSLCommerz store, or the merchant's own Stripe account.

```mermaid
sequenceDiagram
    autonumber
    actor S as Shopper
    participant CK as checkout
    participant SA as sales
    participant PM as payments
    participant PR as Provider (bKash, Nagad, SSLCommerz or Stripe)
    participant EV as outbox and NATS
    participant BK as books
    participant SH as shield

    S->>CK: submit the checkout link with an online method
    CK->>SA: create a draft order (priced by sales) and hold its stock
    CK->>PM: CreatePayment for sales.order (amount comes from the order, idempotency key)
    PM->>PR: hosted session on the merchant's own account (SAQ A)
    PM-->>CK: next action: redirect URL (the TEST page in simulator mode)
    CK-->>S: redirect to the provider page
    S->>PR: pays (card data goes to Stripe only)
    PR->>PM: Stripe-Signature webhook, or an unsigned bKash, Nagad or SSLCommerz notification
    PM->>PM: verify the signature before parsing, or treat the callback as a hint
    PM->>PR: pull to verify (retrieve, bKash execute, SSLCommerz validation), amount and currency must match
    PM->>EV: payments.payment.captured in the same transaction as the attempt
    EV->>SA: record the payment on the order
    EV->>CK: confirm the draft order and pin the stock hold
    EV->>BK: Dr provider clearing, Cr customer advances
    SA->>SH: order is confirmed and paid in full
    SH->>SH: approve as PREPAID, no call and no advance fee
    PR-->>S: redirect back to the order status page (a hint, never proof)
```

Invariants (tests: [`modules/payments.md`](modules/payments.md) §3 and §11, [`modules/checkout.md`](modules/checkout.md) §3.5): an attempt is paid only after a
verified webhook or a server-side pull, never on the shopper's redirect; the amount comes from the order, never from the client; every provider call
carries `owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]` as its idempotency key; a failed or expired attempt releases the stock hold and offers a retry or
cash on delivery; refunds, chargebacks and payouts reach books as events (§10.7), never as ledger writes by `payments`.

### 6.6 Flow A: a merchant pays Owletly (subscriptions, dunning, suspension)

`billing` owns one subscription per workspace. The **rail follows the workspace's country pack**: a Bangladesh workspace is invoiced in BDT and pays each
invoice by bKash or Nagad into patiHash's merchant accounts (`owletly_managed`: Owletly runs the reminders; VAT is on the invoice, [ADR-0022](../adr/0022-tax-per-market-country-locked.md)); any other workspace subscribes through Stripe Billing on the
team's Stripe account (`provider_managed`: Stripe charges and retries, billing mirrors verified webhooks). Entity names appear only as the legal issuer on the
invoice. **Dormant exception (card contingency, §10.9):** while an operator switch is on, a Bangladeshi workspace may instead move its whole subscription to Stripe Billing on Lumetrix's account. Non-payment ends in the existing `tenant_suspended` path.

```mermaid
sequenceDiagram
    autonumber
    actor O as Merchant owner
    participant BL as billing
    participant PR as Provider (bKash or Stripe)
    participant PL as platform.tenants
    participant EV as outbox and NATS

    EV->>BL: identity.tenant.created starts the trial
    O->>BL: choose a plan
    alt Bangladesh pack (bKash, owletly_managed)
        BL->>BL: issue a gapless BDT invoice with a stable pay link
        O->>PR: pay on the bKash page (pay link)
        PR->>BL: unsigned return, the attempt is pulled and executed
    else other packs (Stripe, provider_managed)
        BL->>PR: create customer and subscription checkout
        O->>PR: pay on Stripe-hosted Checkout
        PR->>BL: signed webhook, the subscription is pulled and mirrored
    end
    BL->>PL: plan label updated on the tenant (its modules too when entitlements are enforced)
    BL->>EV: billing.invoice.paid and billing.subscription.started
    Note over BL,PR: next cycle: renewal invoice (bKash) or Stripe charge (card)
    BL->>BL: sweep every hour, reminders on days 0, 3 and 7, then grace_days
    BL->>PL: still unpaid after grace, status suspended (tenant_suspended)
    O->>BL: pays the public pay link (works while suspended)
    BL->>PL: lift a billing suspension, billing.subscription.reactivated
```

```mermaid
stateDiagram-v2
    [*] --> trialing: identity.tenant.created
    trialing --> active: plan bought, or trial ends on the free plan
    active --> active: renewal paid
    active --> past_due: invoice unpaid one day after its due date
    past_due --> grace: last reminder sent
    grace --> suspended: grace_days elapsed
    past_due --> active: payment
    grace --> active: payment
    suspended --> active: payment lifts the billing suspension
    suspended --> grace: ops reactivation with extra days
    active --> cancelled: cancel at period end
    cancelled --> active: a plan is bought again
```

Rules that matter operationally: a payment ends dunning at any stage; a suspension made by an operator for another reason is never lifted by billing;
flag `billing.suspend_on_nonpayment` off stops dunning at `grace`; `billing.enforce_entitlements` (off by default) makes the plan's modules the workspace's
enabled modules. Details and tests: [`modules/billing.md`](modules/billing.md) §3 and §11; operator procedures: [`../runbooks/payments.md`](../runbooks/payments.md).

## 7. Deployment view

### 7.1 Development (laptop, docker compose)

```mermaid
flowchart LR
    subgraph laptop["Developer laptop"]
        subgraph compose["docker compose"]
            pg[("postgres pgvector:pg17<br/>localhost:55432")]
            rd[("redis<br/>localhost:56379")]
            nt[["nats -js<br/>localhost:54222 / 58222"]]
        end
        core["owletly-core --role=all<br/>localhost:8080<br/>OWLETLY_INTEGRATIONS_MODE=simulator"]
        br["owletly-brain (uvicorn)<br/>localhost:8090<br/>fallback provider unless ANTHROPIC_API_KEY"]
        vite["Vite dev servers<br/>console 5173 · ops 5174 · checkout 5175"]
    end
    core --> pg
    core --> rd
    core --> nt
    core --> br
    vite --> core
```

Steps: [`../runbooks/local-dev.md`](../runbooks/local-dev.md). Redis and NATS are optional in dev
(in-memory fallbacks), which keeps RAM use low.

### 7.2 Production (Kubernetes or VMs)

```mermaid
flowchart TB
    internet((Internet))
    cdn["CDN / object storage<br/>console, ops, checkout static builds"]
    lb["Managed L7 LB or Envoy<br/>TLS, HTTP/2, coarse IP limits, body caps<br/>(ADR-0018)"]
    subgraph cluster["Kubernetes cluster (or VM group)"]
        apid["owletly-core api<br/>Deployment, HPA 2..N"]
        wrkd["owletly-core worker<br/>Deployment, 2..N"]
        brd["owletly-brain<br/>Deployment, HPA 2..N"]
    end
    subgraph data["Managed data services"]
        pgp[("PostgreSQL 17 primary<br/>+ synchronous standby, PITR")]
        pgr[("read replica<br/>pulse / analytics")]
        natsc[["NATS JetStream cluster<br/>3 nodes, R3 file storage"]]
        rdm[("Managed Redis")]
        obj[("Object storage<br/>try 3D assets, call recordings")]
    end
    sec["Secret manager<br/>JWT, PII pepper, link secret, provider creds"]
    obs["Observability<br/>Prometheus + Grafana, logs, alerts"]

    internet --> cdn
    internet --> lb --> apid
    apid --> pgp
    wrkd --> pgp
    apid --> rdm
    wrkd --> natsc
    apid --> brd
    wrkd --> brd
    pgp --> pgr
    wrkd --> obj
    apid -.-> sec
    wrkd -.-> sec
    apid -.-> obs
    wrkd -.-> obs
    brd -.-> obs
```

* Ops host (`ops.`) is additionally restricted at the edge (VPN / zero-trust proxy / IP allow-list).
* **The API needs its own origin** (a host such as `api.<domain>`, never a path such as `https://example.com/api`):
  `/v1`, `/public`, `/hooks`, `/ops/v1`, `/oauth`, `/.well-known` and `/mcp` are mounted at the root, the OAuth issuer
  has no path, and connect's callback base cannot carry one. `OWLETLY_PUBLIC_API_URL` names it, is required in prod and
  is refused with a path (hosting-topology EDGE-8, EDGE-13). The web apps live on any other host against that origin:
  every link back into them comes from `OWLETLY_CONSOLE_URL`, `OWLETLY_OPS_URL` and `OWLETLY_PUBLIC_BASE_URL`, never from
  a request's `Host` ([deploy §1.7](../runbooks/deploy.md#17-public-origins-the-api-the-web-apps-and-cors)).
* **Behind the load balancer** (hosting-topology EDGE-1, EDGE-5, EDGE-11; [deploy §1.8](../runbooks/deploy.md#18-behind-a-load-balancer-or-a-cdn-client-address-probes-and-draining)):
  `OWLETLY_TRUSTED_PROXIES` lists the LB's addresses and `OWLETLY_CLIENT_IP_HEADER` its header (`X-Forwarded-For` is
  read from the right, so a client cannot pick its own address for the per-IP limits, audit rows and the ops network
  allow-list); `OWLETLY_ADMIN_ADDR` serves `/readyz` and `/metrics` on a port of their own, off the listener the LB
  forwards to (which keeps `/healthz` for liveness); `OWLETLY_DRAIN_DELAY` answers `/readyz` 503 `draining` after
  SIGTERM for at least the LB's health-check interval times its threshold before the listener closes (keep the pod's
  termination grace period above it plus `OWLETLY_SHUTDOWN_TIMEOUT`).
* Runtime DB role is non-superuser (ADR-0003); migrations run as a separate job with the owner role before rollout.
* `OWLETLY_INTEGRATIONS_MODE=live` only in production; staging stays `simulator` unless explicitly overridden.
* Region: the cloud region nearest Bangladesh that satisfies data-residency advice (confirm with counsel);
  backups encrypted, cross-region copy.
* Zero-downtime deploys: forward-only, backward-compatible migrations (expand → migrate → contract across
  releases); api and worker roll independently.

### 7.3 Hosting roles (ADR-0034)

The founder decided on 2026-12-28 to host the front end and the back end apart
([ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md); [deploy §1.10](../runbooks/deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack)).
The roles, and what each must stay together with:

| Role | Runs | Stays together with |
|---|---|---|
| **web stack** | an edge of its own serving the console, the checkout and the site (and ops when asked) as static builds, pointed at the API at deploy time (`deploy/web/stack`) | nothing: another server, a second compose project on the API's host, or (for the ungated apps) a static host or a CDN |
| **admin edge** | the API server's Caddy: `api.`, `auth.`, `mon.`, `status.`, `mta-sts.`, `mail.`, `ops.` by default (`ops-api.` for an ops console on the web stack), the sign-in gate, monitoring | one machine: the gate's sessions and TOTP devices are local, Grafana trusts the gate's user only from that Caddy, the status page reads the local VictoriaMetrics (hosting-topology DEP-7) |
| **api**, **worker** | `owletly-core --role=api` and `--role=worker` (one process, role `all`, in the alpha's simulator mode: DEP-3) | Postgres, Redis and NATS; all twenty modules in each process |
| **data** | Postgres, Redis, NATS | the API server's private network today (DEP-1) |
| **brain** | owletly-brain and the AI slot | core's network (DEP-10) |
| **voice** | the voice gateway (`deploy/voice`) | can already run elsewhere |

Ops is same-origin only (A-13; hosting-topology WEB-3, EDGE-4, DEP-5): whatever serves `ops.` forwards `/ops/v1`, `/v1`
and `/public` to core (the admin edge) or to the gated `ops-api.<domain>` (the web stack) and runs the gate. The
backend's modules stay **one process group on one database**: the ports of §10.3.1 share the caller's transaction.
Module groups, per-module services and splitting the backend across hosts were left out by the founder on 2026-12-28.

## 8. Scaling notes

| Pressure point | Approach |
|---|---|
| HTTP traffic | `api` is stateless → HPA on CPU/RPS; rate limits per tenant/key/IP in Redis |
| Webhook bursts (Meta, live comments) | Verify → dedupe → persist → ack in the request; everything else in workers; per-page/per-session ingestion queues |
| Hot SKU during live sales | Reservation updates serialise on one row per (product, warehouse); keep the transaction tiny (no network calls inside), consider per-session pre-allocated stock buckets and a short `lock_timeout`; measure before optimising |
| Outbox / jobs throughput | `SKIP LOCKED` batch claims; partial indexes on unpublished/queued rows; retention jobs; scale workers horizontally; split worker pools by module/kind if one module dominates |
| Large tables (`closer.messages`, `platform.outbox`, `platform.audit_log`, `shield.network_*`) | Time-based partitioning (monthly) when > ~50M rows; retention policies |
| Analytics (pulse) | Read replica; pre-aggregated daily tables; never long-running queries on the primary |
| Vector search | HNSW indexes, per-tenant filtering; re-embed jobs rate-limited (ADR-0004) |
| LLM cost/latency | Caching, deterministic fast paths, model routing by task (ai.md §7) |
| Connection limits | pgxpool sizing per replica; PgBouncer in transaction mode is compatible with `set_config(..., true)` (tx-local) — use pgx's exec/describe statement-cache mode with transaction pooling |
| Extraction | A module with independent scaling needs moves behind its existing port into its own service (ADR-0002) |

## 9. Quality attributes (targets for v1 GA)

The product SLOs are owned by PRD v2 §8.1 (`kb/product/prd-v2.md`); this table restates them with the
architectural mechanism that serves each. Where the two ever disagree, PRD v2 wins and this table is fixed.

| Attribute | Target | Mechanism |
|---|---|---|
| API availability | 99.9 % monthly for `/v1` and `/public/v1` (H1 pilot 99.5 %) | stateless `api` replicas, managed Postgres HA |
| Webhook ingest | 99.95 % acknowledged; p99 ≤ 500 ms | verify → dedupe → persist → ack; work in workers |
| Checkout page | 99.9 %; first-load JS ≤ 100 KB gz; usable on slow 3G | static SPA on CDN (ADR-0016) |
| closer reply (end to end) | deterministic path p95 ≤ 1 s; LLM path p50 ≤ 3 s, p95 ≤ 8 s | owletly-brain `/v1/reply` itself p95 < 1.5 s with LLM, < 50 ms fallback (ADR-0011) |
| `QuotePrice` / Ledger `Post` | p95 ≤ 50 ms / ≤ 100 ms | in-process ports, indexed lookups |
| Shield assessment | p95 ≤ 300 ms with cached telemetry; courier lookups 2–2.5 s timeout | fraud-scoring.md §3.2, §13 |
| Event delivery | outbox relay lag p95 ≤ 2 s, alert at 30 s; no loss (outbox + inbox) | ADR-0005, runbook outbox-and-events.md |
| Job pickup | p95 ≤ 5 s | ADR-0006, runbook jobs.md |
| Live comment → private checkout link | p95 ≤ 5 s | §6.2 burst handling |
| Data isolation | zero cross-tenant reads (RLS tests in CI) | ADR-0003 |
| RPO / RTO | RPO ≤ 5 min (PITR), RTO ≤ 1 h; restore drill monthly | managed Postgres PITR |

## 10. As built — Genesis v0.1 (2026-12-01), updated for v0.2 Payments, v0.3 Tax, revenue & advance fee (2026-12-02), v0.4 Bangladesh card contingency (2026-12-03), the v0.5 Owletly rebrand with owlEDU (2026-12-04) and v0.6 Owletly connect (2026-12-05)

Everything above is the architecture; this section records what actually exists in the repository today, derived from the
module manifests (`go run ./cmd/owletly modules --json` in `services/core`), the migrations, the integration registries and a
running stack. Where an earlier section describes something that is not built, this section says so. §10.1 to §10.6 were written for Genesis v0.1 and
updated on 2026-12-02 for the two modules and the integration kind that ADR-0021 added and for v0.3 (country-locked tax, revenue reporting, shield's advance fee on payments, Nagad); §10.7 is the payments-specific as-built view, §10.8 the tax-and-revenue one and §10.9 the Bangladesh card contingency (built dormant on 2026-12-03), §10.10 the Owletly rebrand and owlEDU (2026-12-04) and §10.11 Owletly connect (2026-12-05; §10.2 to §10.4 and §10.6 updated for it). §10.2 was re-derived on 2026-12-13 for the alpha's `notify` module (BUG-0795), and §10.3 on 2026-12-19 for the alpha's and the fix round's ports (BUG-1063).

### 10.1 What runs where

```mermaid
flowchart LR
    subgraph web["Vite dev servers (npm workspaces)"]
        console["apps/console :5173<br/>merchant workspace"]
        opsui["apps/ops :5174<br/>operations control plane"]
        checkout["apps/checkout :5175<br/>public mobile checkout, 3D / AR / play pages"]
    end
    core["owletly-core :8080<br/>Go 1.27, --role=all (api + worker)<br/>20 modules, schema per module"]
    brain["owletly-brain :8090<br/>FastAPI, offline-capable NLU, replies,<br/>embeddings, voice scripts"]
    pg[("PostgreSQL 17 + pgvector :55432")]
    nats[["NATS JetStream :54222<br/>monitor :58222"]]
    redis[("Redis :56379")]
    console --> core
    opsui --> core
    checkout --> core
    core --> pg
    core --> nats
    core --> redis
    core --> brain
```

| Component | Start | Health | Notes |
|---|---|---|---|
| Postgres, Redis, NATS | `make up` (docker compose) | `make ps` | ports are non-default on purpose (contract §3); volumes survive `make down` |
| owletly-core | `make migrate seed run` | `GET :8080/readyz` (postgres, nats and redis critical; brain non-critical; on `OWLETLY_ADMIN_ADDR` instead when set), `/healthz`, `/metrics` | `OWLETLY_NATS_URL` empty → in-process event relay; `OWLETLY_REDIS_URL` empty → in-memory cache and limits |
| owletly-brain | `make brain-venv brain-run` | `GET :8090/healthz`, `GET /v1/info` | works with no network and no key: deterministic NLU, template replies and hash embeddings; Claude phrasing only with `ANTHROPIC_API_KEY` and a fact guardrail (ADR-0011) |
| console, ops, checkout | `make web-install` then `make web-dev-console` / `web-dev-ops` / `web-dev-checkout` | the page | Vite proxies `/v1`, `/public`, `/hooks` (and `/ops`) to `:8080`; production builds with `make web-build` |

### 10.2 The twenty modules

`internal/modules/all/all.go` registers **20 modules**: the 12 Genesis modules documented in [`modules/`](modules/README.md), `identity`
(platform tier, [document](modules/identity.md)), since ADR-0021 `payments` (core tier, [document](modules/payments.md)) and `billing` (platform tier,
[document](modules/billing.md)), since ADR-0023 `edu` (owlEDU, suite tier, [document](modules/edu.md)), since ADR-0025 `connect` (Owletly connect, suite tier, [document](modules/connect.md))
since ADR-0026 `notify` (Owletly parent, platform tier: Owletly's own email and SMS, owners' alerts, in-app feedback, [document](modules/notify.md))
since ADR-0029 `pos` (owlERP · POS, suite tier: counter sales per branch as sales orders, cash sessions, record-only counter payments, [document](modules/pos.md))
and since ADR-0030 `pilot` (owlKEEPER · Autopilot, suite tier: the closed action catalogue run as the workspace's agent principal through the in-process router, off at launch, [document](modules/pilot.md)).
Counts are from the manifests, re-derived on 2026-12-25 from `go run ./cmd/owletly modules --json` and checked by
`TestOverviewModuleTableMatchesManifests` (`internal/modules/all`; Settings is the settings schema's properties); the
Product column is the manifest's `Product` id (`owletly` parent, `erp` owlERP, `keeper` owlKEEPER, `live` owlLIVE, `edu` owlEDU, `xr` owlXR, [contract §1](00-architecture-contract.md)).

| Module | Product | Tier | Ver | DependsOn | Perms | Settings | Flags | Actions | Publishes | Consumes |
|---|---|---|---|---|---:|---:|---:|---:|---:|---:|
| `identity` | owletly | platform | 0.1.0 | — | 9 | 8 | 2 | 15 | 6 | 0 |
| `books` | erp | core | 0.2.0 | identity | 7 | 40 | 2 | 6 | 10 | 19 |
| `stock` | erp | core | 0.1.0 | identity | 6 | 13 | 5 | 7 | 17 | 6 |
| `crm` | keeper | core | 0.2.0 | identity | 5 | 9 | 2 | 5 | 9 | 8 |
| `sales` | keeper | core | 0.2.0 | stock, books, crm | 5 | 24 | 2 | 3 | 16 | 15 |
| `checkout` | keeper | suite | 0.2.0 | sales | 3 | 20 | 1 | 2 | 6 | 10 |
| `payments` | owletly | core | 0.1.0 | identity | 3 | 8 | 7 | 10 | 11 | 0 |
| `shield` | erp | suite | 0.4.0 | sales, crm | 6 | 83 | 5 | 13 | 23 | 15 |
| `closer` | keeper | suite | 0.2.0 | crm, stock, sales, checkout | 4 | 44 | 9 | 9 | 11 | 11 |
| `live` | live | suite | 0.2.0 | stock, sales, checkout, closer | 2 | 18 | 2 | 3 | 6 | 5 |
| `pulse` | erp | suite | 0.2.0 | sales, books | 2 | 21 | 2 | 3 | 4 | 27 |
| `try` | xr | extension | 0.2.0 | stock | 3 | 20 | 2 | 2 | 4 | 4 |
| `play` | keeper | extension | 0.2.0 | crm | 2 | 11 | 2 | 3 | 7 | 5 |
| `ops` | owletly | platform | 1.0.0 | identity | 25 | 24 | 3 | 7 | 13 | 0 |
| `billing` | owletly | platform | 0.4.1 | identity | 2 | 33 | 18 | 33 | 15 | 3 |
| `edu` | edu | suite | 0.1.0 | identity | 2 | 5 | 2 | 2 | 2 | 0 |
| `connect` | owletly | suite | 0.6.0 | identity, stock, sales, books | 4 | 26 | 14 | 17 | 19 | 44 |
| `notify` | owletly | platform | 0.1.0 | identity | 1 | 12 | 4 | 16 | 4 | 11 |
| `pos` | erp | suite | 0.1.0 | identity, stock, sales, books, crm | 5 | 7 | 1 | 0 | 3 | 0 |
| `pilot` | keeper | suite | 0.4.0 | identity | 4 | 0 | 1 | 0 | 0 | 4 |
| **Total** | | | | | **100** | **426** | **86** | **156** | **186** | **187** |

*Settings, flags and actions are what the ops control plane renders without module-specific code (ADR-0014): 419 tunables,
84 flags and 155 actions are reachable from `apps/ops`. "Consumes" counts type patterns (a wildcard such as `sales.order.*`
counts once). Genesis v0.1 totals were 13 modules, 72 / 295 / 30 / 54, 123 published and 100 consumed; v0.2 Payments 77 / 324 / 37 / 66, 144 and 116; v0.3 78 / 338 / 40 / 72, 147 and 121; v0.4 (re-derived 2026-12-03 from `go run ./cmd/owletly modules --json`) 78 / 341 / 43 / 73, 147 and 121: it added 3 settings (books `capture_fee_providers`, billing `bd_card_contingency_counsel_cleared` and `bd_card_contingency_currency`) and 3 flags (`payments.bd_card_contingency`, `payments.provider.sslcommerz.enabled`, `billing.bd_card_contingency`); the one action more than the v0.3 count is shield's `shield.expire_advances` (D-581), not a v0.4 addition. v0.5 Owletly rebrand (re-derived 2026-12-04) 83 / 346 / 45 / 75, 149 and 121: the new `edu` module (2 permissions, 4 settings, 2 flags, 2 actions, 2 events), checkout's permission `checkout.settings.manage` and setting `show_powered_by`, and ops's permissions `ops.edu.read` and `ops.edu.manage`; the rebrand changed no other count. v0.6 Owletly connect (re-derived 2026-12-05) 87 / 376 / 58 / 92, 167 and 170: the new `connect` module (4 permissions, 19 settings, 11 flags — one per platform plus `connect.open_platform.webhooks`, `connect.open_platform.mcp` and `connect.listing_ai` —, 12 actions, 18 events; it consumes 48 type patterns because outbound webhooks subscribe to the events they relay), sales' setting `marketplace_cod_verification`, payments' action `payments.seal_credentials`, and closer's Meta connect (10 settings such as `meta_app_id`, `meta_login_config_id`, `whatsapp_signup_config_id`, `meta_public_base_url` and the `capi_*` ones; flags `closer.meta_connect` and `closer.capi`; actions `closer.meta_resubscribe`, `closer.meta_refresh_tokens`, `closer.meta_disconnect` and `closer.capi_resend`; one more consumed pattern). v0.7 alpha (re-derived 2026-12-13) 88 / 408 / 78 / 147, 176 and 179: the new `notify` module (1 permission, 12 settings, 4 flags, 16 actions, 4 events, 11 consumed patterns), and the alpha's additions elsewhere, mostly billing's v2 pricing and action tokens (now 31 settings, 18 flags, 33 actions, 15 events), connect (0.6.0: 26 settings, 14 flags, 17 actions) and identity's access list, two-step login and OAuth clients (12 actions). Public beta track B3 (2026-12-25): the new `pos` row (5 permissions, 6 settings, 1 flag, no action, 2 events, nothing consumed) is added to the 2026-12-13 totals; the other rows were as re-derived on 2026-12-13. Phase 3b follow-ups (2026-12-25, BUG-1319): every row re-derived from the manifests, 95 / 419 / 82 / 155, 184 and 182 — the branch events, transfers and pricing switch of B1, B6 and B7 (stock 17 events, 5 flags, `stock.branch_price.manage`), the roles, settings and actions the alpha's fix rounds added since 2026-12-13 (identity 8 settings and 15 actions, sales 24 settings, payments 10 actions; closer and live gave up the settings that moved to the server `.env`, D-1676), pos's `max_offline_hours` and `pos.session.restated`; a test now compares the table with the manifests, so a manifest change without its row fails. Public beta track C1/C2 (2026-12-25): the new `pilot` row (4 permissions, no setting, the flag `pilot.enabled`, no action, no event), 99 / 419 / 83 / 155, 184 and 182. Track C4 (2026-12-25): pilot's runtime consumes the 4 source events of its rules, and connect publishes `connect.listing_draft.approved` for one of them, 99 / 419 / 83 / 155, 185 and 186 (188 until the C4 review dropped the rules on shield's review and closer's handoff, [pilot](modules/pilot.md) §7). Tracks C6 and C7 (2026-12-25): pilot 0.3.0 (the digest, the stops and the anomaly stop add jobs, routes and a table, no permission, setting, flag, action or event), the totals unchanged. Tracks C8 to C10 (2026-12-25): pilot 0.4.0 (three live gates, no permission, setting, flag, action or event), the totals unchanged. Track D1 (2026-12-25): shield's platform-wide setting `network_notice_version` (the shopper fraud-check notice recorded as current, D-1686), 99 / 420 / 83 / 155, 185 and 186.*

### 10.3 Ports: provided and consumed

Fifty-five business ports live in `internal/contracts`, each provided by one module through `ports.ProvideAs`: fifteen up to
ADR-0023 (ten from Genesis, plus `Workspace`, `Payments` and `Billing` from ADR-0021, `TaxRegimes` from ADR-0022 and `Academy` from
ADR-0023), thirteen from ADR-0025 (Owletly connect; `contracts.Connect` was removed on 2026-12-05, no module called it), eight from
the alpha (ADR-0026 and ADR-0027, 2026-12-07 to 12-11), two from the fix round of 2026-12-18 (`OrderDelivery`, `Shipping`) and seventeen
from the public beta (`PrivacyOps`, 2026-12-23; `Branches`, track B1, 2026-12-23; `OrderReturns`, track B3, 2026-12-25; `CounterPricing`, track B4, 2026-12-25; `PaymentStatements` and `POSDays`, track B5, 2026-12-25; `AgentPrincipals`, track C2, 2026-12-25; `WorkspaceMembers`, track C5, 2026-12-25; `Incidents`, track C7, 2026-12-25; `SMSReach`, track C9, 2026-12-25; `PurchaseOrders`, the C9 review, 2026-12-25; `ShopperNotices`, track D1, 2026-12-25; `RiskCalibration`, track D6, 2026-12-25; `TrainingPolicy`, `ConversationTrainingSource`, `OrderTrainingSource` and `ListingTrainingSource`, track D5, 2026-12-25), each in its own table below; plus two platform ports in `httpx` and identity's `APIKeyScopesFunc` (the last rows of the first table). A
module resolves a port it does not declare as a dependency lazily (`ports.Get`), so a missing optional provider degrades instead of
failing start-up. Re-derived on 2026-12-19 (BUG-1063) from the `ports.ProvideAs` calls and every module's `ports.Get` / `MustGet` /
`Has` callers outside tests; `TestOverviewListsEveryProvidedPort` (`services/core/internal/modules/all`) fails when a
provided port has no row here, a row names a port no module provides, a row leaves out a provider or a module that resolves the port
(asides in parentheses do not count), or the count above is wrong.

| Port | Provided by | Consumed by |
|---|---|---|
| `Catalog` | stock | sales (counter and branch orders priced at their branch through stock's optional `BranchQuoter`, which the Catalog port implements, B7), closer, live, checkout, play, pulse, try, connect, pos (which products a counter sale oversells; the till's offline catalogue through stock's optional `CatalogFeed`, which the Catalog port implements: the products changed since the last sync with their price at the register's branch and the register warehouse's stock, B4, B7) |
| `Inventory` | stock | sales, closer, live, connect, pos (the register's warehouse before a counter sale, the seed), checkout (the stock check of an online payment) |
| `Contacts` | crm | sales, closer, shield, live, checkout, play, pulse, try, books, pos (the counter's customer lookup by phone), payments (the demo seed's payments) |
| `Orders` | sales | checkout, closer, shield, live, play, pulse, crm, payments (amount validation, payment links), connect (marketplace imports, `ImportOrder`), billing (the orders-per-month usage count), pos (every counter sale is an order: created, paid and delivered through the port; B3), pilot (reads only: whether an order its rule is about is still a draft or ready without a parcel; track C4) |
| `Links` | checkout | closer, live, shield, try, connect (catalog landing links), play (the game page's seller header, `MerchantBrand`) |
| `Messenger` | closer | live, shield, billing (the AI-conversation usage count) |
| `Risk` | shield | sales, billing (the shield-check usage count) |
| `Vouchers` | play | sales, closer |
| `Ledger`, `Invoicing` | books | connect (since ADR-0025: clearing accounts, channel payouts and platform-collected payments), crm (an erasure request's blockers: unpaid invoices of the contact's recent orders, Track E), pos (counter payments, the card terminal's account, the session variance and posted cash movements, B3; and books' optional `MethodAccounts`, which the Invoicing port implements: the cash method's account, which pos's till account must be before anything is posted against the till, BUG-1320); other modules use events |
| `Workspace` | identity | payments, billing, checkout, connect, books, crm (its time zone, for the tasks' today and segment dates; BUG-1043), edu, live (its time zone, for the stats' dates; BUG-1043), notify, ops, play, pos (the currency and the receipt's seller name), pulse, sales, shield, stock, try, pilot (the currency of a policy's limits and the zone of its quiet hours and days, track C3): the tenant's profile (country, currency, plan, status) and **country pack**, plus its owners, so no module reads `platform.tenants` |
| `Payments` | payments | checkout (pay-first orders), sales (refunds of paid returns), ops (provider state per tenant), **shield (advance fees, since 2026-12-02)** |
| `Billing` | billing | ops (a tenant's subscription and entitlements, MRR in the overview; **revenue and tax reports**, platform-wide, `/ops/v1/billing/revenue` and `/tax-summary`), identity (how the owner pays what a billing suspension is for), checkout (whether the plan is paid, for hiding "Powered by Owletly", B-08), pilot (the product tiers a workspace holds, `contracts.ProductTiers`: the autopilot's `act` mode is for the ERP tier and above, D-1681; track C3) |
| `TaxRegimes` | books | sales (the workspace's regime defaults), billing (the effective registry with operator rate overrides), identity (the company's BIN from books), checkout (tax label through sales) — country-locked tax, [ADR-0022](../adr/0022-tax-per-market-country-locked.md) |
| `Academy` | edu | ops (owlEDU authoring: `/ops/v1/edu/*`, platform administrators only; global content, no `tenantID`) — [ADR-0023](../adr/0023-rebrand-to-owletly.md), [`modules/edu.md`](modules/edu.md) |
| `httpx.Authenticator` | identity (ops decorates it for maintenance mode, and provides a JWT-only one when identity is absent) | the HTTP router; connect (the MCP server falls back to it when `APIKeyScopesFunc` is missing) |
| `httpx.ModuleChecker` | ops (`Guard`) | the router: maintenance → kill switch → tenant status → module enablement; also `/public` and `/hooks` |
| `APIKeyScopesFunc` (an unnamed function type declared in identity, outside `contracts`) | identity | connect (the MCP server at `/mcp` authenticates API keys and OAuth access tokens with their scopes; a port of its own because ops' decorator hides the authenticator's extra methods) |

**Owletly connect ports (ADR-0025, 2026-12-04 / 05).**

| Port | Provided by | Consumed by |
|---|---|---|
| `ConnectOps` | connect | ops (`/ops/v1/connect/*` and `/ops/v1/tenants/{tid}/connect/*`, read-only, audited) |
| `MetaApp`, `MetaCatalogReview` | connect | closer (Owletly's one Meta app; flagging Meta catalog connections on a data deletion request) |
| `MetaChannels`, `MetaPrivacy` | closer | connect (the owner's `/v1/connect/meta/*`), ops (Meta reads) |
| `MetaSealedSecrets`, `PaymentsSealedSecrets` (both `SealedSecrets`) | closer, payments | connect (`connect.rewrap_secrets`, the platform-wide re-seal) |
| `OrderRedaction`, `MarketplaceOrderReducer` | sales | connect (privacy erasure; lowering an imported order the channel reduced) |
| `ChannelContactErasure` | crm | connect (contacts that came only from a channel) |
| `PaymentRefunds`, `OrderCredits` | books | connect (a channel refund out of the clearing account; crediting a dispatched order's invoice), pos (`PaymentRefunds`: the till's refund of a counter return, B3) |
| `APIKeyDirectory` | identity | ops (a workspace's API keys) |

`Orders` gained `ImportOrder` (idempotent marketplace import), and connect also uses `Inventory`, `Catalog`, `Links`,
`Ledger`, `Invoicing` and `Workspace` (the rows above).

**Alpha ports (ADR-0026, ADR-0027, 2026-12-07 to 11).**

| Port | Provided by | Consumed by |
|---|---|---|
| `Notifier` | notify | billing (token-pack and withholding-certificate notices), books (the tax-rate switch), connect (last-unit decisions, ops decisions, privacy review, settlement reports, WooCommerce verification), identity (the two-step lock notice), pilot (an approval request to each owner and admin with their own signed link, `pilot_approval`, email and SMS; track C5) |
| `Invitations` | notify | identity (one-time passwords of new operators and members, password resets, the two-step reset notice; without notify the creator passes the password on, A-27) |
| `FeedbackDesk` | notify | ops (the in-app feedback board, A-19) |
| `Tokens` | billing | closer (AI conversations and auto-replies), shield (risk checks): action-token metering, [ADR-0027](../adr/0027-action-tokens.md) |
| `ProductTaxRates` | stock | books (the scheduled tax-rate switch moves products to the new rate, P2-11) |
| `Branches` | stock | sales (the branch an order is taken for — the default branch when none is named — and the default warehouse its lines ship from; public beta, track B1. books and pulse carry the branch from sales' and stock's events and fall back to `contracts.DefaultBranchID`, a deterministic id, without the port), billing (the warn-first `locations` usage limit is counted through it, `contracts.UsageCounter`), identity (the branch ids a membership or API key is narrowed to are checked against it when stock is registered; public beta, track B2), pos (a register's branch and warehouse, the receipt's seller block; track B3), pilot (a branch's own autopilot policy must name a live branch; track C3) |
| `MarketplaceReservations` | sales | connect (the last unit's tie-break winner gets its reservation, P2g) |
| `ConnectPolicies` | connect | shield (whether auto-dispatch may book a courier for a marketplace order, P2j) |
| `IdentitySealedSecrets` (`SealedSecrets`) | identity | connect (`connect.rewrap_secrets` re-seals the two-step login secrets too) |

**Fix-round ports (2026-12-18; separate ports so existing `Orders` fakes are unaffected).**

| Port | Provided by | Consumed by |
|---|---|---|
| `OrderDelivery` | sales | shield (a delivered parcel records the COD the courier collected, BUG-1010) |
| `Shipping` | sales | checkout (the delivery policy the page offers and validates: countries shipped to, pickup; BUG-0490) |

**Public-beta ports (Track E, 2026-12-23; tracks B3, B4, B5, C2, C5, C7, C9, D1 and D5, 2026-12-25).**

| Port | Provided by | Consumed by |
|---|---|---|
| `PrivacyOps` | identity | ops (the operators' Privacy page: scheduled and purging workspace closures, ready exports and cancelling a closure on the merchant's request, `/ops/v1/privacy/*`, audited) |
| `OrderReturns` | sales | pos (a return taken back at the counter, received and refunded in one step through sales' returns; [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md)) |
| `CounterPricing` | sales | pos (the workspace's pricing terms — VAT inclusive, the regime's rounding, the default rate — sent with the till's catalogue so the POS app prices an offline sale as sales will; B4) |
| `PaymentStatements` | books | pos (which counter wallet and card receipts a line of the merchant's own imported statement was matched to, for the POS day; counter payments are record-only, D-1679; B5) |
| `POSDays` | pos | ops (a workspace's POS day on the tenant page — whether till cash plus the recorded receipts equal the sales, what awaits a statement — `/ops/v1/tenants/{tid}/pos/day`, audited; B5), billing (the warn-first `pos_outlets` usage limit — branches with a register not archived — is counted through it, `contracts.UsageCounter`; B9) |
| `AgentPrincipals` | identity | pilot (the workspace's autopilot principal "pilot@<workspace>": an API-key row with no secret holding exactly the permissions of the enabled actions, never a role; synced when an action is switched on or off, resolved — narrowed to its last giver's current permissions and branches, refused once revoked on the API keys page — before every action; track C2, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md)) |
| `WorkspaceMembers` | identity | notify (a notice to one member who is not an owner, `NoticeUser`: an admin who approves the autopilot), pilot (the approvers of an approval, the workspace's active owners and admins, and a link's approver when it is used: still an active owner or admin; track C5) |
| `Incidents` | ops | pilot (the anomaly stop opens an ops incident when it pauses an action after an unusual day: ops validates it, writes it with source `module`, audits `ops.incident.opened` and publishes the event, as for an operator's; the pause holds without it; track C7, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md) §7) |
| `SMSReach` | notify | pilot (the live gate `pilot.owner_phone_verified_for_money_out`: whether an owner of each workspace whose autopilot may ask to send money out has a verified number with SMS alerts on that is not suppressed (a STOP reply), never the number; track C9, [modules/pilot.md](modules/pilot.md) §11) |
| `PurchaseOrders` | stock | pilot (the reorder rule reads a reorder purchase order — its origin, its state and the branch of the warehouse it is received into — so its proposal is decided by that branch's policy and never from the event's copy; the C9 review, [modules/pilot.md](modules/pilot.md) §7) |
| `ShopperNotices` | checkout | shield (the shopper fraud-check notice version the checkout page showed when the order was taken, from the order's consent record, and since track D6 the device pseudonym recorded with it for `DEVICE_REUSE`, ADR-0031: an order reaches the Owletly network only when it is the version recorded as current; without checkout no order carries one and nothing is shared; track D1, D-1686, [modules/shield.md](modules/shield.md) §10.2) |
| `RiskCalibration` | shield | ops (the daily calibration snapshots' metrics, aggregates only: the network view added up and one workspace's view, audited; track D6, [ADR-0031](../adr/0031-device-reuse-signal-and-calibration.md), [modules/shield.md](modules/shield.md) §10.3) |
| `TrainingPolicy` | closer | sales, connect (whether the workspace is opted in to the training-data programme — the flag `closer.training_opt_in` and the owner's consent row in `closer.training_consents` — as an order or a listing draft is written, so a first-party record is consented then; never a platform's record), ops (which workspaces the training export reads; track D5, D-1693, [modules/closer.md](modules/closer.md) §15) |
| `ConversationTrainingSource`, `OrderTrainingSource`, `ListingTrainingSource` (each a `TrainingSource`) | closer, sales, connect | ops (the de-identified training export, `POST /ops/v1/training/exports`: each module's consented first-party records — sandbox chat messages, orders taken on Owletly's own non-Meta surfaces, listing drafts of products kept in Owletly and written by Owletly — checked again for provenance `owletly` and consent `granted`, D-746, D-1685; track D5) |

`Vouchers` was not in the original contract (it carries play's voucher quote and redeem calls) and `Risk` is consumed by sales
at order confirmation. Mutating port methods of a killed provider return 503 `module_killed` (`RefuseIfKilled`, D-064).

#### 10.3.1 Transaction-coupled ports (hosting-topology MOD-1; ADR-0034)

These port calls pass a context that carries the **caller's own database transaction** (`db.WithTx`), so the provider's
reads and writes join it (`db.InTenantTx` joins a transaction of the same tenant): an order, its stock reservation,
its ledger posting and their outbox events commit or roll back together (ADR-0002). They are why the backend stays one
process group ([ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)): none of them can become a network call
without a saga, a hold or an outbox posting in its place, and their providers and callers must keep sharing one
Postgres. Every other row of §10.3 is resolved per call and could, in principle, be served elsewhere; events already
cross processes over NATS. Derived on 2026-12-28 by `TestOverviewListsEveryTransactionCoupledPort`
(`services/core/internal/modules/all`), which scans the modules' code for a port method called with such a context
(directly, through a variable it was assigned to, or one function deep into the module's own helpers, matched by name)
and fails when a port, or a module calling it so, is missing here, or when a row names a port no module provides. The
scan errs on the side of listing; a row may name a caller the scan cannot see.

| Port | Provided by | Called inside the caller's transaction by |
|---|---|---|
| `Orders` | sales | checkout (the public submit: the order exists exactly when the link is marked used), connect (marketplace imports and their settlement), live (claims turned into orders), pos (every counter sale), shield (verification, dispatch and advance-fee results) |
| `OrderDelivery` | sales | shield (the COD a delivered parcel collected) |
| `OrderRedaction` | sales | connect (privacy erasure of a channel's orders) |
| `OrderReturns` | sales | pos (a return at the counter) |
| `Catalog` | stock | checkout, pos, sales (prices and products read in the order's transaction) |
| `Inventory` | stock | checkout, live, pos, sales (reservations and their release) |
| `Branches` | stock | pos (the register's branch and warehouse) |
| `Ledger` | books | connect (clearing, payouts and settlements), pos (counter payments, the session variance) |
| `Invoicing` | books | pos (the cash method's account) |
| `PaymentRefunds` | books | pos (the till's refund of a counter return) |
| `TaxRegimes` | books | sales (the workspace's regime defaults on an order) |
| `Links` | checkout | live (the claim's checkout link), shield (the advance-fee link) |
| `Vouchers` | play | sales (price and redeem at confirmation) |
| `ChannelContactErasure` | crm | connect (privacy erasure of contacts that came only from a channel) |
| `Workspace` | identity | pos, sales (the tenant's profile, read through the caller's transaction) |

### 10.4 Integrations: live adapters versus simulators

`OWLETLY_INTEGRATIONS_MODE=simulator` (the default and the only mode ever run in Genesis) resolves **every** provider name to that
kind's deterministic simulator, so no outbound call to a real provider is possible. `live` builds the registered adapter with
the tenant's credentials and fails with 422 `integration_not_configured` if one is missing (ADR-0012).

| Kind | Simulator | Live adapters implemented (registered in `init()`) | Verified how |
|---|---|---|---|
| `courier` | yes (deterministic statuses, signed webhooks) | `steadfast`, `pathao`, `redx` | `httptest` fakes only |
| `wallet` | yes | `bkash` (tokenized checkout v1.2.0-beta: token grant, create, execute, query, refund), `nagad` | `httptest` fakes only; callbacks are unsigned, so shield pulls to verify (D-057) |
| `telephony` | yes | `gateway` (generic HTTP gateway for any SIP/PSTN provider fronted by a small adapter, HMAC-signed result webhook) | `httptest` fake only |
| `channel` | yes (inbound webhook generator; since 2026-12-04 also a simulated Meta world for one-click connect) | `messenger`, `instagram`, `whatsapp` via the Meta Graph API (signature verification per ADR-0013); Meta **connect** onboarding (Facebook Login for Business, WhatsApp Embedded Signup v4, `meta_connect.go`) | `httptest` fakes only |
| `ads` | yes (+ a demo mode) | `meta` (Marketing API, read-only spend) and, since 2026-12-04, the **Conversions API** (`capi.go`: Purchase / InitiateCheckout / LeadSubmitted, hashed customer data) | `httptest` fake only |
| `commerce` *(ADR-0025)* | yes: one simulator plays every platform profile (deterministic catalog, orders, payouts, signed webhooks, a TEST consent page; state kept under `OWLETLY_SIM_STATE_DIR` in dev / test) | `shopify` (GraphQL Admin API), `woocommerce` (REST v3, key grant), `daraz` (Open Platform, HMAC-SHA256), `amazon` (SP-API), `whop` (OAuth 2.1 + PKCE or a pasted key), `google_merchant` (Merchant API), `meta_catalog` (Catalog Batch API), `aliexpress` (dropshipping sourcing) | `httptest` contract tests against recorded official request / response shapes; **no run against any platform** (gates F-1..F-6) |
| `brain` | local heuristic client | HTTP client to owletly-brain `/v1/*` | integration tests against the FastAPI app |
| `payment` *(ADR-0021)* | yes, one per provider name, mimicking that provider's capabilities; its hosted page is the checkout app's labelled **TEST page** `/pay/sim/<token>` and its webhooks are signed and delivered to `POST /hooks/<owner>/simulator` | `bkash` (wraps the wallet kind's tokenized-checkout client; unsigned callbacks, pull-to-verify), `nagad` (2026-12-02; wraps the wallet kind's Nagad client; no refund API), `sslcommerz` (2026-12-03, **dormant**: the merchant's own SSLCommerz store, raw HTTPS, hosted redirect only, IPN as a hint then the Order Validation API), `stripe` (raw HTTPS, no SDK: Checkout Sessions, Billing, Connect onboarding of the merchant's own full account, payouts and disputes, pinned `Stripe-Version`, `Stripe-Signature` verified before parsing) | `httptest` fakes of bKash and of Stripe's HTTP API with recorded request shapes and forged, expired, tampered and replayed webhook fixtures; **no run against Stripe test mode or the bKash sandbox is recorded** |

No run against a real provider sandbox is recorded in the logbook; treat every live adapter as **unproven until a sandbox
credential run** (roadmap, Next horizon). Credentials are tenant settings stored in `platform.module_settings`; ops masks them
(BUG-0201) and `GET /ops/v1/integrations` shows presence only. The `payment` kind ([ADR-0021](../adr/0021-payment-providers.md), accepted
2026-12-01) is the general payment-provider port for both money flows; the `wallet` kind is **deprecated** since shield's advance fee moved to
`payments` (staged plan, step 4, 2026-12-02): only advances requested before then still finish on it. Payment credentials come in two layers: **merchant-owned** bKash and Nagad credentials (tenant settings,
Flow B) and the **team's platform accounts** (global, secret, ops-managed settings: the bKash and Nagad merchant accounts held by patiHash and the Stripe account
held by Lumetrix, which is also the Stripe Connect platform for Flow B). Live payment credentials are refused unless the adapter's `live_enabled`
is set, which happens only when the module's `live_mode` flag is on **and** the setting `mode` is `live` (§10.7).

### 10.5 The ops control plane (`ops` + `apps/ops`)

`ops` mounts `/ops/v1` behind platform-admin authentication (API keys refused) with 21 granular permissions; read-only
operators hold only the `*.read` keys. Capabilities, all audited with before/after and an `ops.*` event in the same transaction:

| Area | What an operator can do |
|---|---|
| Overview | tenants by status, orders today across tenants, events per minute, outbox and job backlogs, module health matrix, integration modes, kill switches, maintenance state |
| Modules | per module: manifest, health, **settings** (JSON-Schema-validated form, global and per-tenant layers, optimistic version, secrets masked), **flags**, **actions** (dangerous ones need `confirm: true`), **kill switch** (global needs a second approver outside an incident; `identity` and `ops` can never be killed), events (published / consumed), jobs, metrics |
| Tenants | create (optionally with an owner), suspend / reactivate / archive, change plan and locale, enable or disable modules with dependency checks, usage |
| Events and jobs | recent events, outbox lag, dead letters with replay, job lists with retry and cancel |
| Maintenance | global maintenance mode with message and `Retry-After`, enforced for `/v1`, `/public` and `/hooks` |
| Incidents | open / update / resolve, timeline, automatic draft incident when a kill switch is engaged, `INC-NNNN` codes |
| Audit and tenant data | audit log search; every operator read of tenant data is itself audited (`ops.tenant_data.viewed`) |
| Knowledge base | `GET /ops/v1/kb` serves this `kb/` tree read-only with Mermaid rendering; files are opened through `os.Root`, so traversal (including percent-encoded, BUG-0130) and symlink escapes are rejected |
| System | versions, uptime, postgres / nats / redis / brain status, counters |
| Payments and billing *(ADR-0021)* | per tenant: subscription, entitlements and good standing (`GET /ops/v1/tenants/{tid}/billing`); each payment provider's country-pack availability, enablement, readiness, mode and **masked** credential presence (`GET /ops/v1/integrations?tenant_id=`); billing counts and MRR per currency in the overview; manifest actions `payments.*` and `billing.*` (dangerous ones need `confirm: true`); per-provider kill flags `payments.provider.<name>.enabled`; the team's platform credentials in the global settings layer |

`apps/ops` renders all of it (overview, modules with settings / flags / actions / health / kill-switch panels, tenants with
module enablement, events, jobs, audit, incidents, KB viewer, system). Details: [`modules/ops.md`](modules/ops.md),
[ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md), [kill-switch runbook](../runbooks/kill-switch.md).

### 10.6 Known gaps against this document

| Gap | Where it matters | Tracking |
|---|---|---|
| Runtime pool still connects as an owner role and relies on `SET ROLE owletly_app` | production deploy is **blocked** (D-066) | BUG-0015 |
| No live-provider adapter has run against a real sandbox, **including the Stripe, bKash, Nagad and SSLCommerz `payment` adapters** | every external flow; payments live traffic is gated on it (ADR-0021) | roadmap Next, Payments track |
| Counsel items of ADR-0021 (indirect tax per rail, revenue attribution across the two settlement accounts, bKash subscription terms, licensing, PCI, chargeback liability) are open | no live money on any rail | ADR-0021 More Information |
| The `wallet` kind is deprecated, not retired: advances requested before 2026-12-02 finish on it, so bKash and Nagad each exist as two code paths until `shield.migrate_advance_payments` has moved the stragglers | duplication, one-off action | ADR-0021 note (v0.3), [`modules/shield.md`](modules/shield.md) §3.1 |
| Tax: only Bangladesh (VAT) and Australia (GST) have regimes; every rate is unverified by an adviser; stored books tax codes are not migrated when a rate changes; a workspace's country change is not guarded | live tax invoices and any non-BD / non-AU market | ADR-0022, [`runbooks/tax.md`](../runbooks/tax.md) §12 |
| Bangladeshi shoppers can pay by card **only while the dormant card contingency is switched on** (SSLCommerz on the merchant's own store; never run against SSLCommerz's sandbox), and Bangladeshi merchants can pay Owletly by card through Stripe only under a second switch, refused in live mode until counsel's clearance is recorded | live use of the contingency; counsel Q14, Q19 to Q22 and the provider questions | [ADR-0021 v0.4 note](../adr/0021-payment-providers.md), §10.9, [`integrations/`](integrations/README.md) |
| `payments.webhook_events` has no retention job; no auto-drafted incident when a provider's error rate crosses a threshold (ADR-0021 §10) | table growth; operators watch health and metrics | [`modules/payments.md`](modules/payments.md) §12 |
| Suspended workspaces cannot open the console (they pay through the public pay link in their notices) | dunning UX | [`modules/billing.md`](modules/billing.md) §12 |
| `identity` has no module document and its events carry a PII exception | KB completeness, event-catalog §2.5 | event-catalog §3.2 |
| `identity.company.created` and `sales.quote.*` have subscribers but no publisher | dead subscriptions | event-catalog §4 |
| `scripts/kb-lint` is not built; links, anchors and Mermaid are checked by hand (D-067) | KB drift | README §7 |
| No Bangla speech server is served yet: owletly-brain's self-hosted TTS and STT adapters, their simulators and the word-accuracy evaluation are built (A13 part 2, [ADR-0032](../adr/0032-telephony-gateway-and-bangla-speech.md)), the server and its run are a server step, so both providers stay `none` and Owletly's voice gateway (`services/telephony-gateway`, Asterisk) speaks with espeak-ng; it is tested against a softphone only: no SIP trunk (gate G2), `shield.voice_enabled` off (D-1683) | shield voice flow | [`services/brain/README.md`](../../services/brain/README.md), [runbooks/voice.md](../runbooks/voice.md) §9 |
| HNSW index for embeddings deferred (sequential scan is fine at catalog size; D-066 forbids `CREATE INDEX CONCURRENTLY` in the runner) | stock search at scale | [`modules/stock.md`](modules/stock.md) §12 |
| Owletly connect: no commerce adapter and no Meta connect flow has run against a real platform; each waits for its gate (F-1..F-6) | every live channel | §10.11, [`modules/connect.md`](modules/connect.md) §13 |
| One Meta version pin serves the Graph API (about 2-year lifetime) and the Marketing API (Conversions API, catalog, insights: about 12-13 months); nothing warns before the Marketing version expires and the settings accept any `vNN.NN` | CAPI, Meta catalog and pulse ad spend stop together around mid/late 2027 | [`integrations/meta.md`](integrations/meta.md) §2 |
| The console's CSP is a build-time meta tag that admits Meta's JS SDK; `frame-ancestors` and COOP must come from the host, which is not configured | clickjacking protection and the Meta popup in production | [`security.md`](security.md) §2.1.1 |

### 10.7 Payments as built (v0.2 Payments, 2026-12-02)

[ADR-0021](../adr/0021-payment-providers.md) is built end to end **in simulator mode and against HTTP fakes of the providers**; no live money can move
(gates below). Two money flows, one provider port, rails chosen by the tenant's country pack:

```mermaid
flowchart LR
    subgraph bd["Country pack BD (Bangladesh)"]
        bdA["Flow A: merchant pays Owletly<br/>BDT invoice, bKash or Nagad pay link<br/>into the patiHash merchant accounts"]
        bdB["Flow B: shopper pays merchant<br/>the merchant's own bKash or Nagad account<br/>cash on delivery stays the default"]
    end
    subgraph intl["Country pack INTL (every other country)"]
        inA["Flow A: merchant pays Owletly<br/>Stripe Billing on the<br/>team's Stripe account"]
        inB["Flow B: shopper pays merchant<br/>the merchant's own full Stripe account<br/>Stripe-hosted Checkout, SAQ A"]
    end
    pack["internal/platform/countrypack<br/>via contracts.Workspace"]
    billing["billing module<br/>plans, invoices, dunning"]
    payments["payments module<br/>attempts, refunds, disputes, settlements"]
    port["integration kind payment<br/>one Provider port, simulator by default"]
    books["books<br/>clearing, fees, refunds, chargebacks"]
    ops["ops control plane<br/>enablement, masked credentials, kill flags"]
    pack --> billing
    pack --> payments
    billing --> port
    payments --> port
    port --> bdA
    port --> bdB
    port --> inA
    port --> inB
    payments -->|"payments.* events"| books
    billing -->|"suspension through tenant_suspended"| ops
    ops -.-> port
```

**Rails per country pack** (`internal/platform/countrypack`, version `2026.12.3.2`; a country without its own pack resolves to `INTL`):

| Pack | Checkout methods (default first) | Flow B provider | Flow A rail, collection, currency | Legal issuer on invoices (a setting, counsel item 1) |
|---|---|---|---|---|
| `BD` | cash on delivery, bKash, Nagad; **plus `card` while the dormant contingency is on** (§10.9) | `bkash` and `nagad` (both first-class, enabled by default since the founders' decision of 2026-12-02): the merchant's own bKash or Nagad merchant account; **gated:** `sslcommerz`, the merchant's own SSLCommerz store | `bkash` rail, `owletly_managed` (invoice and pay link per cycle, Owletly-run dunning), BDT, paid by **bKash or Nagad** (the payer's choice) into patiHash's two merchant accounts | Lumetrix · Owletly team (the internal entity, holder of the two accounts, is patiHash; B-01, D-1218) |
| `INTL` (any other country) | card (Visa, Mastercard and other Stripe methods) | `stripe`: the merchant's own full Stripe account connected to the team's Connect platform (Standard-equivalent, no application fee) | `stripe`, `provider_managed` (Stripe charges and retries; billing mirrors verified webhooks), USD (AUD for an Australian workspace) | Lumetrix · Owletly team |

A tenant can enable only the providers its pack offers (422 `provider_unavailable` otherwise); Bangladeshi shoppers are never offered a card **unless the dormant card contingency is switched on** (§10.9).
Adding a market is a pack literal plus, if needed, one adapter ([`countrypack.go`](../../services/core/internal/platform/countrypack/countrypack.go) lists the steps).

**Adapters, live versus simulator.** Simulator mode (`OWLETLY_INTEGRATIONS_MODE=simulator`, the default everywhere) resolves every provider name to the
`payment` simulator; a hub test asserts it never constructs a live Stripe or bKash client.

| Adapter | Capabilities | Webhook authenticity | Idempotency | Verified how today |
|---|---|---|---|---|
| `simulator` (named `bkash`, `stripe` or anything else) | mimics the named provider; `Dispute`, `Payout`, `Renew`, `CompleteOnboarding`, `FailWith` for tests and demos | `X-Owletly-Signature` HMAC, key derived from `OWLETLY_LINK_SECRET` | the same keys | contract tests per behaviour |
| `bkash` | no auth / capture, no void, no recurring, partial refunds, no settlements API, **unsigned callbacks** (a hint; Owletly executes and queries), BDT | none: pull-to-verify (D-057) | `owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]` | `httptest` fake of the tokenized-checkout API |
| `nagad` *(2026-12-02)* | no execute step (verify is authoritative), no void, no recurring, **no refund API** (a refund is a pending manual refund the merchant makes in the Nagad merchant panel and confirms in Owletly), unsigned callbacks, BDT | none: pull-to-verify (D-057) | the same keys | `httptest` fake of the Nagad check-out API; Nagad's merchant terms are not researched |
| `sslcommerz` *(2026-12-03, dormant)* | the merchant's own store; hosted redirect only (never "Easy Checkout"), BDT 10.00 to 500,000.00, 3-D Secure on the hosted page, partial refunds by API that stay pending until a status query says `refunded`, **no** auth / capture, void, recurring, settlement or dispute API | `verify_sign` (MD5) is only a **filter**: every notification is a hint and the payment is pulled from the transaction query and the Order Validation API with the merchant's credentials (D-588) | refund id derived from the idempotency key | `httptest` fake built from SSLCommerz's documentation; **never run against its sandbox** |
| `stripe` | Checkout Sessions, auth / capture, void, partial refunds, recurring (Billing), 3-D Secure on the hosted page, Connect onboarding of the merchant's own full account (Standard controller properties, no application fee, D-587), payouts and balance lines, disputes | `Stripe-Signature` (HMAC-SHA256 over `t.body`, 5-minute tolerance, comma-separated secrets for rotation) verified **before** parsing | `Idempotency-Key` on every POST | `httptest` fake of Stripe's HTTP API; **never run against Stripe test mode yet** |

**Live is gated four times:** (1) `OWLETLY_INTEGRATIONS_MODE=live` builds live adapters at all (production only, ADR-0012); (2) the credential
`mode` setting must say `live` (the default is `test`); (3) the flag `payments.live_mode` or `billing.live_mode` must be on (default **off**); (4) the adapter
refuses live keys unless `live_enabled=true`, which the module sets only when (2) and (3) hold. Turning (3) on is a decision for after the ADR-0021
counsel items and a recorded sandbox run for that rail.

**Webhook endpoints** (all verify before parse, persist under the provider's event id, then pull the object): `POST /hooks/payments/stripe` (Stripe Connect events of
the team's platform account; `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` in the server `.env`, D-1676), `/hooks/payments/bkash`, `/hooks/payments/nagad` (unsigned), `/hooks/payments/bkash/ipn/{workspace}` (bKash's IPN, optional: AWS SNS signature and the workspace's topic verified, still a hint; BUG-0501) and `/hooks/payments/sslcommerz` (an IPN: `verify_sign` filter, still a hint), `/hooks/payments/simulator`; `POST /hooks/billing/stripe`
(Stripe Billing events; `OWLETLY_STRIPE_WEBHOOK_SECRET` — billing's sealed `stripe.webhook_secret` setting until billing overlays the hub, reported 2026-12-22), `/hooks/billing/bkash`, `/hooks/billing/simulator`. The shopper's browser returns through
`/public/v1/payments/return/{token}` and the merchant through `/public/v1/billing/return/{token}`; both pull before redirecting and the redirect is only a hint.

**Posting to books** (ADR-0021 §9; accounts per the BD chart): a capture is Dr bKash merchant wallet `1150` or card processor clearing `1156` / Cr customer
advances `2310` (or the order's open invoice); a refund pays an open credit note, else reverses the advance; a chargeback moves the money to payments held in
disputes `1157` and, if lost, pays the capture back from it; a payout is Dr bank `1110` + Dr payment gateway fees `6310` / Cr clearing. Posting keys are
`(payments, attempt:<id>:captured | refund:<id> | dispute:<id>:<step> | settlement:<id>)`, so every duplicate is a no-op ([`modules/books.md`](modules/books.md)).
Owletly's own subscription revenue is **not** booked in any tenant's books.

**Where the demo data is.** `make seed` enables the pack default provider for "Dhaka Threads Ltd." (bKash, simulator mode, TEST badge), records historical
attempts against the seeded prepaid orders and puts the workspace on the v2 product tiers owlKEEPER Pro, owlERP, owlCONNECT,
owlLIVE and owlXR (plan `modules`; the legacy Growth plan only while the v2 catalogue is not approved), bKash rail, paid up
with three paid invoices of one line per tier
([root `README.md`](../../README.md) shows the demo flows; operator procedures are in [`../runbooks/payments.md`](../runbooks/payments.md)).


### 10.8 Tax per market and revenue as built (v0.3 Tax, revenue & advance fee, 2026-12-02)

[ADR-0022](../adr/0022-tax-per-market-country-locked.md) is built **in simulator mode and against local databases**; **nothing is verified by a tax adviser** and no live tax invoice has been issued. A workspace's tax follows its country and nothing else:

```mermaid
flowchart LR
    ws["workspace country<br/>platform.tenants.country"]
    pack["country pack<br/>names the regime"]
    engine["internal/platform/taxpack<br/>BD_VAT, AU_GST, UNCONFIGURED"]
    books["books<br/>codes, documents, lock triggers"]
    sales["sales<br/>pricing and rate codes"]
    billing["billing<br/>Owletly invoices by issuing entity"]
    ops["ops control plane<br/>rate overrides, Revenue, Tax"]
    ws --> pack
    pack --> engine
    engine --> books
    engine --> sales
    engine --> billing
    ops -.->|"tax_rate_overrides"| books
    billing -->|"revenue and tax summary"| ops
```

* **Merchant side (Flow B).** `books` seeds the regime's codes, holds the company's registration (status, BIN or ABN), refuses another country's codes in the API (422 `tax_country_locked`) **and** in the database (`BK006` triggers, a CHECK) and renders the tax document
  (Mushak-6.3 for a registered Bangladeshi merchant, "Tax invoice" for an Australian one, plain "Invoice" otherwise); `sales` prices with the regime's defaults, rounding and rate codes; `checkout` returns the tax label. `UNCONFIGURED` countries compute no tax.
* **Owletly's own invoices (Flow A).** `billing` taxes by the **issuing entity**: patiHash (Bangladeshi VAT on the bKash and Nagad rail, default `VAT15`, Mushak-6.3, VAT withheld at source accepted as settlement) or Lumetrix (Australian GST on the Stripe rail; `GST_EXPORT`
  for a documented business abroad). Credit notes record refunds; a frozen `tax` snapshot makes a rate change never rewrite an issued invoice.
* **Revenue.** `GET /ops/v1/billing/revenue` reports Owletly's own subscription revenue **per settlement account** (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix) and **per holder entity** (patiHash, Lumetrix), per currency, **net of VAT / GST**, with a converted total labelled a
  management view (a dated FX table) and a reconciliation of the levels; `GET /ops/v1/billing/tax-summary` is the filing-support view. Both need `ops.billing.read`; the ops console's **Revenue** and **Tax** pages render them.
* **Configuration, not code, and sourced.** Rates are built-in data plus operator overrides (`tax_rate_overrides`, books global setting) that must cite a source and carry `verified_by_adviser`; operating procedures are in [`../runbooks/tax.md`](../runbooks/tax.md), the research in [`../legal/`](../legal/README.md).
* **Same pattern for Bangladeshi law that is not tax:** shield's advance-fee rules (Digital Commerce Operation Guidelines 2021) are country-locked, sourced shield settings, and the advance fee itself is collected through `contracts.Payments` ([`modules/shield.md`](modules/shield.md) §3.1).

### 10.9 The Bangladesh card contingency as built (v0.4, 2026-12-03; dormant)

Founders' decisions D-585, D-586, D-587 ([ADR-0021 v0.4 note](../adr/0021-payment-providers.md)). bKash and Nagad stay the Bangladesh rails; if either rejects Owletly, operators switch it off from the ops console and Visa / Mastercard carry the load. **Everything below is built and off by default**; nothing changes for anyone until an operator turns a switch on, and the contingency exists only for Bangladeshi workspaces.
**Owletly's role does not change** (binding): a dashboard for business owners. A shopper's payment goes straight into the **business owner's own** SSLCommerz store; Owletly never takes, holds, routes or forwards it, takes no cut and is never the merchant of record. Owletly's own revenue is the owners' subscriptions, which the card path pays to Lumetrix's Stripe account.

```mermaid
flowchart TB
    reject["bKash or Nagad rejects Owletly"]
    kill["Operator kills the rejected wallet<br/>payments.provider.name.enabled<br/>billing.provider.name.enabled"]
    shopper["payments.bd_card_contingency on<br/>globally or for one workspace"]
    sub["billing.bd_card_contingency on<br/>globally or for one workspace"]
    gate{"Live mode?"}
    cleared{"Counsel clearance recorded?"}
    refuse["422 counsel_not_cleared<br/>audited as ops.flag.refused"]
    offerS["Bangladeshi workspaces may connect their own SSLCommerz store<br/>checkout and the advance page offer the card"]
    offerA["Bangladeshi workspaces may pay Owletly by card<br/>the subscription moves to the Lumetrix Stripe rail"]
    reject --> kill
    kill --> shopper
    kill --> sub
    shopper --> offerS
    sub --> gate
    gate -->|"no: simulator or test"| offerA
    gate -->|"yes"| cleared
    cleared -->|"no"| refuse
    cleared -->|"yes"| offerA
```

```mermaid
stateDiagram-v2
    [*] --> BangladeshRail: Bangladeshi workspace signs up
    BangladeshRail --> CardRail: card checkout paid and the subscription verified by a pull from Stripe
    CardRail --> CardRail: renewals, failures and 3-D Secure confirmations as for any Stripe subscription
    CardRail --> BangladeshRail: the card subscription ends, free plan, contingency marker cleared
```

* **One gate per side.** Shopper side: the `BD` pack lists `sslcommerz` and the `card` method as **gated** data; `payments` alone applies them (`Pack.WithCheckoutContingency()`), and only while `payments.bd_card_contingency` is on for the workspace; checkout and shield never read the flag, they offer the card only when payments reports a usable provider (D-598). Subscription side: the pack lists `stripe` in `BillingProvidersGated`; billing offers it only while `billing.bd_card_contingency` is on **and** the counsel gate passes.
  Switches are manifest flags, visible and audited in ops; the **Bangladesh contingency panel** (`GET /ops/v1/payments/contingency`) shows all of them with defaults and per-workspace overrides, and procedures live in runbook §3.3.
* **Shopper side (Flow B).** The merchant connects **its own** SSLCommerz store (credentials are tenant settings, masked, writable only while the switch is on); payments creates the hosted session with the merchant's credentials; the shopper pays on SSLCommerz's page; SSLCommerz settles to the merchant's bank. An IPN or a browser return is only a **hint**: payments pulls the transaction query and the **Order Validation API** with the merchant's credentials and applies the payment only on an exact `tran_id`, BDT and amount match.
  Books posts the capture to `1155` (card and gateway clearing) and SSLCommerz's fee at capture (Dr 6310 / Cr 1155); a refund is pending until SSLCommerz reports it; chargebacks and payouts stay in the merchant's SSLCommerz panel (no API).
* **Subscription side (Flow A).** While the switch is on, a Bangladeshi workspace may buy a plan by card on Stripe's hosted page. Once billing has **pulled** the subscription from Stripe (verify before trust), the **whole subscription moves** to the card rail: issuer and holder **Lumetrix**, USD, `OWL-INT` numbering (`OWL-INT` before the v0.5 rebrand), `provider_managed`; Australian GST is treated as an export only with documented evidence, otherwise the purchase is held for review (never the domestic fallback). The card never pays a BDT invoice. When the card subscription ends the workspace returns to the Bangladesh rail.
  The one relaxation of the country lock ([ADR-0022 v0.4 note](../adr/0022-tax-per-market-country-locked.md)) is exactly this pair. A card renewal that needs 3-D Secure shows the owner Stripe's hosted invoice page (BUG-0567).
* **Counsel gate.** In live mode (live integrations, settings `mode = live` and `billing.live_mode`) ops refuses to switch `billing.bd_card_contingency` on, and billing hides the card, unless the global setting `bd_card_contingency_counsel_cleared` is true; ops requires a reason to set it. Simulator and test modes need no clearance.
* **Provider research and open questions:** [`integrations/`](integrations/README.md) (SSLCommerz; Stripe and Bangladeshi cardholders), [`legal/`](../legal/README.md) Q19 to Q22. **No run against SSLCommerz's sandbox or Stripe's test mode exists.** Module detail: [`modules/payments.md`](modules/payments.md) §14, [`modules/billing.md`](modules/billing.md) §3.10, [`modules/ops.md`](modules/ops.md) §5.

### 10.10 The Owletly rebrand and owlEDU as built (v0.5, 2026-12-04)

Founders' decisions D-661 to D-664 ([ADR-0023](../adr/0023-rebrand-to-owletly.md), which supersedes ADR-0017). What changed, and what deliberately did not:

* **One identity, five products.** The owl identity and the family map live in `brand/tokens.json` and [contract §1](00-architecture-contract.md); the apps get them from `@owletly/ui` (the npm name is an internal identifier). Every module manifest carries a product id (`owletly`, `erp`, `keeper`, `live`, `edu`, `xr`), a name of the form "<product> · <module>" and the product's colour, and ops groups modules by product (D-665, D-707). **Module ids, schemas, ports, events and URLs did not change.**
* **The rename is user-facing only.** Text, titles, favicons, colours, demo logins, example domains, problem types (`urn:owletly:problem:<code>`) and the numbers of *new* platform invoices (`OWL-BD-…`, `OWL-INT-…`) changed; the kept identifiers and the reason for each are in [ADR-0023 §6](../adr/0023-rebrand-to-owletly.md). Nothing in the ports, the outbox or the database was renamed, so a deployment needs no data migration beyond the new `edu` schema.
* **Shopper pages present the merchant (D-587).** `apps/checkout` shows the merchant's name and colour (neutral ink on mist without one) and no mascot; an optional "Powered by Owletly" line is the checkout setting `show_powered_by` (default on; `PUT /v1/checkout/settings` with `checkout.settings.manage`, accepts only that key and is audited). The AI agent speaks as the shop's assistant (closer `persona_name` empty), and owletly-brain's guardrail `vendor_named` rejects a reply that names the vendor. Flow B is unchanged: the money still goes straight to the merchant's own account. Since 2026-12-19 (BUG-0600) every checkout page also carries the shop's own legal name, address, contacts, registration number and published terms, refund, privacy and delivery policies from its settings, and a shopper paying online ticks an unchecked box agreeing to them first ([checkout.md §3.7](modules/checkout.md)).
* **owlEDU (`edu`).** A suite-tier module with eight tables (§4.16 of the data model), two events ([event catalog §3.16](event-catalog.md)), the `contracts.Academy` port that ops calls for authoring on `/ops/v1/edu/*`, and a starter academy installed by seed, by an action and on worker start. Global content is readable by every workspace under two RLS policies and writable only inside a platform transaction ([`modules/edu.md`](modules/edu.md) §4).
* **Motion.** The owl-mascot motion language is CSS and SVG in `@owletly/ui` ([motion](../brand/motion.md)): transform and opacity only, reduced motion respected, no animation library, so the checkout's critical path stays under its 100 KB gzipped JavaScript budget (98.1 KB on 2026-12-03).
* **Numbers.** 16 modules, 155 tables in 17 schemas, 55 migrations, 149 published event types, 83 permissions, 346 settings, 45 flags and 75 actions (§10.2), re-derived on 2026-12-04 from `go run ./cmd/owletly modules --json` and the migrated development database.

### 10.11 Owletly connect as built (v0.6, 2026-12-05)

[ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md) (decisions from D-739) is built end to end **in simulator
mode** on the branch `feat/owletly-connect` (five build-and-review runs, 2026-12-04 / 05); nothing is deployed and no
adapter has called a real platform. Module document: [`modules/connect.md`](modules/connect.md); operator runbook:
[`runbooks/connect.md`](../runbooks/connect.md); per-platform notes: [`integrations/`](integrations/README.md) §1.1.

```mermaid
flowchart LR
    subgraph channels["Stores, marketplaces, catalogs (official APIs only)"]
        shop["Shopify · WooCommerce · Daraz<br/>Amazon · Whop"]
        cat["Meta catalog · Google Merchant"]
        src["AliExpress (sourcing)"]
    end
    meta["Meta Pages · Instagram · WhatsApp"]
    commerce["integrations/commerce<br/>8 adapters + 1 simulator"]
    connect["connect module<br/>connections · links · sync engine<br/>payouts · privacy · sourcing"]
    vault["platform/vault<br/>AES-256-GCM, key ids"]
    open["open platform<br/>scoped API keys · signed webhooks out · /mcp"]
    closer["closer<br/>Meta connect · CAPI · inbox"]
    core["stock · sales · crm · books · checkout<br/>(contracts only)"]
    ops["ops /ops/v1/connect/*<br/>flags · actions · reads"]
    shop <--> commerce
    cat <--> commerce
    src <--> commerce
    commerce <--> connect
    connect --> core
    connect --> vault
    closer --> vault
    meta <--> closer
    connect --- open
    connect <--> closer
    ops --> connect
```

* **Shape.** A suite-tier module `connect` in the Owletly parent family ("Owletly connect" → *Apps & channels*), the
  integration kind `commerce` (one `Provider` interface with declared capabilities, normalised types, OAuth 2.0 / 2.1
  PKCE helper, per-platform webhook verification, rate-limit hints) and `platform/vault` (AES-256-GCM envelope sealing,
  `OWLETLY_VAULT_KEY`, previous keys decrypt-only, one platform-wide `connect.rewrap_secrets`). Tokens, app secrets,
  webhook-endpoint secrets, closer's Meta tokens and WhatsApp PINs and payments' provider credentials are all sealed by
  it; none is ever returned, logged or published. connect talks to stock, sales, crm, books, checkout and closer only
  through `contracts` (§10.3).
* **Who leads what.** Owletly leads catalog (per connection `catalog_source`) and **always stock** (one pool, `available
  − buffer` pushed to every linked listing, debounced, channel-held FBA / FBD listings never pushed, the oversell guard
  pauses a product everywhere); the channel leads orders (imported idempotently into sales, channel `marketplace`,
  the channel's prices and tax kept), money and customers ([`modules/connect.md`](modules/connect.md) §2).
* **Money (D-587).** Channel-collected money is recorded, never held: a per-connection clearing account `1158.<id>`,
  payouts booked only when paid (reversed and reposted when they change), per-order channel fees, refunds and
  channel reductions (partial refunds, cancelled lines) applied per order, marketplace-facilitator tax (Amazon) kept out
  of the merchant's revenue, Daraz COD owed by the channel rather than the buyer, and a clearing view of what each
  channel still owes, aged. Supplier (AliExpress) orders are placed, never paid, by Owletly.
* **Meta.** One-click connect of Pages, Instagram and WhatsApp (Facebook Login for Business, Embedded Signup v4) lives
  in closer, exposed to the owner at `/v1/connect/meta/*` through `contracts.MetaChannels`; Owletly runs one Meta app
  (`contracts.MetaApp`), answers Meta's data deletion callback, sends Conversions API events and enforces the
  messaging window (capped at Meta's 24 hours) ([`integrations/meta.md`](integrations/meta.md)).
* **Open platform.** API keys carry scopes (`read`, `write`, `webhooks:manage`, `mcp:read`, `mcp:write`) and a key can only create keys
  narrower than itself (revoking it revokes them); signed, retried, auto-disabled outbound webhooks; an MCP server at
  `/mcp` for the owner's own AI assistant; the AI listing writer (owletly-brain `POST /v1/listing/write`, facts-only)
  ([`open-platform.md`](open-platform.md)). Console: `/apps`, `/apps/connections/:id`, `/apps/meta`, `/developer`; ops:
  connect pages and the tenant Connect panel.
* **Security reviews built in.** Consent binding of the OAuth and key-grant callbacks (a consent link sent to another
  shop owner cannot land that shop in the sender's workspace, [`security.md`](security.md) §3.7); SSRF guard on
  merchant URLs with the development exception only under `OWLETLY_ENV` dev / test; secrets never stored by the
  idempotency layer (`httpx.NoReplay`); the console CSP admits only Meta's SDK as third-party script (§2.1.1 there).
* **Reliability.** Coalesced "Sync now"; per-connection serialised token refresh; shipments owed to a channel and
  confirmed supplier orders caught up by the tick; privacy webhooks reach disconnected connections; Amazon buyer data
  erased 30 days after the order closes; reconnect in place and "connect the same account again" revives the old
  connection (no double import); the simulator's state is shared safely by the CLI and the server.
* **Numbers.** 17 modules, 181 tables in 18 schemas, 76 migration files, 167 published event types, 87 permissions,
  376 settings, 58 flags and 92 actions (§10.2), re-derived on 2026-12-05 from `go run ./cmd/owletly modules --json`
  and the migrated development database.
* **Verified (2026-12-05).** `make test` (49 Go packages, run uncached), `make e2e` (22 scenarios against a running
  stack, including `TestConnect` and `TestOpenPlatform`), owletly-brain 444 tests and ruff, and the web workspaces'
  typecheck, lint, build and tests.
* **Not done.** No live run against any platform (gates F-1..F-6); Shopify App Store installs and embedded token
  exchange; Amazon notifications (polling only); FBA as a channel warehouse; autopilot rules (ADR-0025 §5); OAuth for
  `/mcp`; a guard on the Meta Marketing API version lifetime; orders a channel *raises* after import are not followed
  ([`modules/connect.md`](modules/connect.md) §13).
