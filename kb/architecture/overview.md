# Sola — Architecture overview (C4)

> Status: **Living document** · Owner: Architecture · Created 2026-11-17 · Revised 2026-11-18 (flow 6.3 sequence diagram, SLO alignment with PRD v2 §8.1, kill-switch scopes)
> Binding rules are in [`00-architecture-contract.md`](00-architecture-contract.md); this document explains
> and visualises them. Where they disagree, the contract wins and this file must be fixed.
> Diagrams are Mermaid (`flowchart`, `sequenceDiagram`, `stateDiagram-v2`) so they diff in Git and render
> in GitHub and in the ops console (ADR-0020).

Contents: 1 System context (C4 L1) · 2 Containers (C4 L2) · 3 sola-core components (C4 L3) ·
4 Module dependency graph · 5 Cross-cutting mechanics · 6 Key runtime flows · 7 Deployment ·
8 Scaling notes · 9 Quality attributes

---

## 1. System context (C4 Level 1)

Sola is an AI-native business operating system — ERP + CRM — for conversation-driven,
cash-on-delivery-heavy commerce (Bangladesh first, ADR-0019).

```mermaid
flowchart TB
    merchant["Merchant staff<br/>(owner, sales, accountant, warehouse, marketer)"]
    shopper["Shopper / end customer<br/>(chats, comments on live, pays, answers calls)"]
    platformops["Sola platform operators<br/>(ops, support, trust & safety)"]

    sola(["SOLA<br/>AI-native ERP + CRM<br/>books, stock, closer, shield, live, pulse, try, play"])

    meta["Meta platforms<br/>Messenger, Instagram, WhatsApp Cloud API,<br/>Graph API (live comments, private replies)"]
    metaads["Meta Marketing API<br/>(ad spend, campaigns)"]
    couriers["Couriers<br/>Steadfast, Pathao, RedX"]
    wallets["Mobile wallets<br/>bKash, Nagad"]
    telephony["Telephony gateway<br/>SIP / PSTN"]
    llm["LLM provider<br/>Anthropic Claude (optional)"]

    merchant -->|"manages business in console"| sola
    platformops -->|"operates modules in ops console"| sola
    shopper -->|"messages, comments"| meta
    meta -->|"signed webhooks"| sola
    sola -->|"replies, private replies"| meta
    shopper -->|"opens checkout link, pays advance"| sola
    sola -->|"parcel booking, tracking, customer history"| couriers
    couriers -->|"status / settlement webhooks"| sola
    sola -->|"create / execute payment"| wallets
    wallets -->|"payment callbacks"| sola
    sola -->|"place confirmation call"| telephony
    telephony -->|"call result webhook"| sola
    telephony -->|"Bengali voice call"| shopper
    sola -->|"fetch spend"| metaads
    sola -->|"understand / reply (via sola-brain)"| llm
```

| External actor/system | Interaction | Trust |
|---|---|---|
| Merchant staff | Console SPA, JWT; API keys for their integrations | authenticated, RBAC per role |
| Shopper | Through Meta channels; public checkout pages via signed expiring links; voice calls | untrusted input (prompt injection — security.md §8) |
| Sola operators | Ops SPA, platform-admin JWT (`pa=true`) | privileged, audited |
| Meta platforms | Inbound webhooks (`X-Hub-Signature-256`), outbound Graph API | verified per ADR-0013 |
| Couriers / wallets / telephony | Outbound API, inbound webhooks (provider-specific signatures/tokens) | verified per provider; simulators in dev (ADR-0012) |
| Meta Marketing API | Outbound pulls of spend | read-only |
| LLM provider | Outbound from sola-brain only; customer text is data, never instructions | optional; deterministic fallback (ADR-0011) |

## 2. Containers (C4 Level 2)

```mermaid
flowchart LR
    subgraph clients["Browsers / devices"]
        console["apps/console<br/>Merchant workspace SPA<br/>React + Vite (5173)"]
        opsui["apps/ops<br/>Operations control plane SPA<br/>(5174)"]
        checkout["apps/checkout<br/>Public mobile checkout SPA<br/>(5175)"]
    end

    subgraph core["sola-core (Go, single binary, roles)"]
        api["API role<br/>/v1, /public/v1, /hooks, /ops/v1<br/>:8080"]
        worker["Worker role<br/>outbox relay, NATS consumers,<br/>job runners, module Starters"]
    end

    brain["sola-brain<br/>Python FastAPI :8090<br/>understand, reply, embed,<br/>voice script, STT/TTS"]
    pg[("PostgreSQL 17 + pgvector<br/>schema per module, forced RLS<br/>:55432")]
    nats[["NATS JetStream<br/>stream SOLA, subjects sola.><br/>:54222"]]
    redis[("Redis<br/>cache, rate limits<br/>:56379 (optional)")]
    ext["External providers<br/>Meta, couriers, wallets,<br/>telephony, Meta Ads"]
    llm["LLM provider (optional)"]

    console -->|"HTTPS JSON /v1 (@sola/sdk)"| api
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
| `apps/console` | Merchant UI for every sola product (inbox, orders, shield queue, live room, books, stock, pulse) | none (browser) | CDN |
| `apps/ops` | Platform-admin UI rendered from module manifests (ADR-0014); KB viewer | none | CDN |
| `apps/checkout` | Public order/advance-fee pages opened from chat; tiny bundle (ADR-0016) | none | CDN |
| sola-core `api` | HTTP: auth, tenancy, RBAC, module guard, handlers, webhooks (verify → persist → ack) | stateless | horizontal replicas |
| sola-core `worker` | Outbox relay, JetStream durable consumers, `platform.jobs` runners, recurring jobs, module `Starter` loops | stateless (claims via DB locks) | replicas; SKIP LOCKED |
| sola-brain | NLP/LLM/embeddings/voice; stateless; provider abstraction + deterministic fallback (ADR-0011) | none (caches) | horizontal; optional GPU pool for STT |
| PostgreSQL + pgvector | System of record; schemas per module; RLS; outbox/inbox/jobs; vectors | durable | vertical + read replicas |
| NATS JetStream | Durable event streams, fan-out to module consumers (ADR-0005) | durable (file) | 3-node cluster |
| Redis | Cache, rate-limit buckets, short-lived locks; optional (in-memory fallback) | ephemeral | managed |

`sola-core` runs as `--role=api`, `--role=worker` or `--role=all` (dev). In dev with `SOLA_NATS_URL`
empty the relay dispatches in-process; with `SOLA_REDIS_URL` empty caches/limits are in memory.

## 3. sola-core components (C4 Level 3)

```mermaid
flowchart TB
    subgraph http["HTTP edge (internal/platform/httpx)"]
        mw["Middleware chain:<br/>request id → recover → logging/metrics →<br/>rate limit → auth (JWT / sola_sk_) → tenant →<br/>module guard (enabled? killed?) → RBAC Require()"]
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
        testkit["testkit (NewDB per package)"]
    end

    subgraph contracts["internal/contracts (ports + shared DTOs)"]
        ports["Catalog · Inventory · Ledger · Invoicing · Orders ·<br/>Contacts · Risk · Links · Messenger<br/>+ OrderStatus, Channel, Line, Address, NormalizePhone"]
    end

    subgraph modules["internal/modules/{id}"]
        m1["identity · ops"]
        m2["books · stock · crm · sales"]
        m3["closer · checkout · shield · live"]
        m4["pulse · try · play"]
    end

    subgraph integrations["internal/integrations/{kind}"]
        hub["integrations.Hub<br/>(simulator | live per tenant)"]
        kinds["courier · wallet · telephony · channel · ads · brain"]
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
| identity | — | (auth, users, roles, API keys — platform-level) | all |
| ops | identity | — (control plane over platform tables) | operators |
| books | identity | `Ledger`, `Invoicing` | sales, shield, pulse (events) |
| stock | identity | `Catalog`, `Inventory` | sales, closer, live, try |
| crm | identity | `Contacts` | sales, closer, shield, play |
| sales | stock, books, crm | `Orders` | checkout, shield, closer, live, pulse |
| checkout | sales | `Links` | closer, live, shield |
| shield | sales, crm | `Risk` | (drives verification itself via events) |
| closer | crm, stock, sales, checkout | `Messenger` | shield, live, play (lazy resolution) |
| live | stock, sales, checkout, closer | — | — |
| pulse | sales, books | — | — |
| try | stock | — | closer (links in chat) |
| play | crm | — | closer |

One valid topological order: `identity → books → stock → crm → ops → sales → checkout → shield →
closer → live → pulse → try → play`. Ports provided by modules that are **not** declared dependencies
(e.g. shield using `contracts.Messenger` from closer, or `contracts.Links` from checkout) are resolved
lazily at call time.

## 5. Cross-cutting mechanics (one-paragraph summaries)

* **Tenancy** (ADR-0003): every tenant table has `tenant_id` + forced RLS; `InTenantTx` sets `app.tenant_id`
  transaction-locally; the runtime DB role is non-superuser; missing tenant ⇒ zero rows.
* **Events** (ADR-0005): `Bus.PublishTx` writes to `platform.outbox` in the business tx; relay ships to
  `sola.<type>` on stream `SOLA`; consumers `<module>__<handler>` dedupe via `platform.inbox`.
  Catalogue: [`event-catalog.md`](event-catalog.md).
* **Jobs** (ADR-0006): `EnqueueTx` into `platform.jobs`; claimed with `FOR UPDATE SKIP LOCKED`; retries
  with backoff; dead jobs visible in ops.
* **Money** (ADR-0007): `bigint` minor units + ISO-4217; API `<name>_minor`.
* **Ledger** (ADR-0008): immutable, balanced at commit by a deferred constraint trigger, corrections by reversal.
* **Integrations** (ADR-0012): `integrations.Hub` chooses simulator or live adapter per tenant; simulator by default.
* **AI** (ADR-0011): sola-brain; facts-only guardrail; deterministic fallback. Details: [`ai.md`](ai.md).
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
    participant B as sola-brain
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
    OPS-->>G: cache invalidation (event / short TTL poll)
    G->>G: /v1/closer/* and /public/v1/closer/* -> 503 problem+json code=module_killed
    OPS-->>W: ops.kill_switch.engaged
    W->>MOD: stop Starter loops, pause closer consumers (messages stay in JetStream), skip closer.* job kinds
    Note over MOD: /hooks/closer still verifies and persists webhooks (recommended) so Meta does not disable the subscription, processing resumes on release
    O->>UI: Release kill switch after mitigation
    UI->>OPS: DELETE /ops/v1/modules/closer/kill-switch
    OPS->>DB: delete the platform.kill_switches row, audit_log row, outbox ops.kill_switch.released
    W->>MOD: resume consumers and jobs (backlog drains, inbox dedupes)
```

Kill switches are scoped **globally** (all tenants) or **per tenant** (`platform.kill_switches.tenant_id`
NULL = global, as implemented in the platform migration); the flow is identical, the guard checks both
scopes. Procedure, verification and blast-radius notes: [`../runbooks/kill-switch.md`](../runbooks/kill-switch.md).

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
        core["sola-core --role=all<br/>localhost:8080<br/>SOLA_INTEGRATIONS_MODE=simulator"]
        br["sola-brain (uvicorn)<br/>localhost:8090<br/>fallback provider unless ANTHROPIC_API_KEY"]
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
        apid["sola-core api<br/>Deployment, HPA 2..N"]
        wrkd["sola-core worker<br/>Deployment, 2..N"]
        brd["sola-brain<br/>Deployment, HPA 2..N"]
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
* Runtime DB role is non-superuser (ADR-0003); migrations run as a separate job with the owner role before rollout.
* `SOLA_INTEGRATIONS_MODE=live` only in production; staging stays `simulator` unless explicitly overridden.
* Region: the cloud region nearest Bangladesh that satisfies data-residency advice (confirm with counsel);
  backups encrypted, cross-region copy.
* Zero-downtime deploys: forward-only, backward-compatible migrations (expand → migrate → contract across
  releases); api and worker roll independently.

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
| closer reply (end to end) | deterministic path p95 ≤ 1 s; LLM path p50 ≤ 3 s, p95 ≤ 8 s | sola-brain `/v1/reply` itself p95 < 1.5 s with LLM, < 50 ms fallback (ADR-0011) |
| `QuotePrice` / Ledger `Post` | p95 ≤ 50 ms / ≤ 100 ms | in-process ports, indexed lookups |
| Shield assessment | p95 ≤ 300 ms with cached telemetry; courier lookups 2–2.5 s timeout | fraud-scoring.md §3.2, §13 |
| Event delivery | outbox relay lag p95 ≤ 2 s, alert at 30 s; no loss (outbox + inbox) | ADR-0005, runbook outbox-and-events.md |
| Job pickup | p95 ≤ 5 s | ADR-0006, runbook jobs.md |
| Live comment → private checkout link | p95 ≤ 5 s | §6.2 burst handling |
| Data isolation | zero cross-tenant reads (RLS tests in CI) | ADR-0003 |
| RPO / RTO | RPO ≤ 5 min (PITR), RTO ≤ 1 h; restore drill monthly | managed Postgres PITR |
