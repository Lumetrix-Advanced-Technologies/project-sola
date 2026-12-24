# pos — owlERP · POS (point of sale at the counter)

> Status: Living · Owner: owlERP team · Created 2026-12-25 · Last reviewed 2026-12-25
> Manifest: `services/core/internal/modules/pos/module.go` · Version: 0.1.0 · Tier: suite
> Decisions: D-587 (Owletly never holds the merchant's money), D-1679 (counter payments are record-only), D-1680 (POS on
> Android, tablets and Chrome; offline replay and the oversell flag), D-1689 (no fiscal device; Mushak-6.3 fields on
> the receipt), D-1120 (Nagad held) · [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md)
> Code: `services/core/internal/modules/pos` · ports consumed: `Branches`, `Inventory`, `Catalog` (stock), `Orders`,
> `OrderReturns` (sales), `Invoicing`, `Ledger`, `PaymentRefunds` (books), `Contacts` (crm), `Workspace` (identity)

## 1. Purpose

owlERP POS sells at the counter of a shop or outlet: a **register** per till of a branch, a cashier's **session** from
the opening float to the counted cash, **counter sales** that a till may send again without selling twice, **cash paid
in and out** with a reason, and **counter returns** with the refund paid out of the till. It is the public beta's
track B3 ([beta plan](../../product/beta-plan.md)); the POS web app (offline queue, barcode, printing: B4) and the
counter-payment screens (B5) build on this API.

A counter sale is not a second order system: it **is a sales order** (channel `pos`) rung up through the Orders port and
walked to delivered at once, so stock, COGS, revenue and VAT post exactly as for every order. Counter payments are
**recorded, never initiated, held or settled** by Owletly (D-587, D-1679): the cashier takes them on the merchant's own
bKash QR or merchant number, or the merchant's own card terminal, and records the method and the reference (bKash
TrxID, approval code). Out of scope: card or wallet APIs at the counter (off until the Bangla QR research closes, B5),
fiscal devices (D-1689), credit sales (a counter sale is paid in full), cross-branch returns.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `pos` / `erp` / `owlERP · POS` |
| Colour | `#228041` (owlERP green) |
| DependsOn | `identity` (the workspace's currency and name), `stock` (branches, the register's warehouse, availability), `sales` (the order of every sale, returns), `books` (payments, refunds, the variance), `crm` (customer lookup by phone) — every port resolved at call time |
| Permissions | `pos.read` (registers, sessions, sales, receipts, reports), `pos.sell` (sell, customer lookup), `pos.return` (counter returns), `pos.register.manage` (registers), `pos.session.manage` (open a session, cash paid in and out, count the till and close). The `branch_manager` role holds `pos.*`; the `cashier` role every key but `pos.register.manage` — whether a register sells past its stock and which methods it takes are the manager's (rbac.Grants); both always within the branches of their membership; owners and admins hold everything. `pos.return` is a fifth key beside the four of the beta plan: a refund pays money out, so a custom role can sell without it |
| Settings | `walk_in_name` ("Walk-in customer"), `till_account_code` (1101), `card_terminal_account_code` (1154, created when missing), `variance_account_code` (6990), `cash_transfer_account_codes` (1102, 1110, 1111), `max_clock_skew_minutes` (10) — §8 |
| Flags | `pos.nagad_counter` — record Nagad payments at the counter — default **off** (D-1679, D-1120) |
| Actions | None: a stuck session is closed with `POST /sessions/{id}/close` by a manager; nothing needs an operator's hand yet |
| Publishes | `pos.sale.recorded`, `pos.session.closed` (→ [event catalog](../event-catalog.md) §3.19) |
| Consumes | None: everything a sale causes downstream travels on sales', stock's and books' own events |
| Integrations | None (record-only payments; no device or wallet API) |
| Metrics | `pos_sales_recorded_total{mix,oversold}`, `pos_sessions_closed_total{variance}` |

## 3. Domain model

```mermaid
stateDiagram-v2
    [*] --> open: POST /registers/{id}/sessions (float)
    open --> open: sales, returns, cash in/out
    open --> closed: POST /sessions/{id}/close (counted cash; variance posted)
    closed --> [*]
```

- **Register**: one branch; sells from the branch's **default warehouse** as it was when the register was created
  (`warehouse_id`); receipt header and footer; the payment methods it takes (`cash`, `merchant_bkash_qr`,
  `merchant_card_terminal`, `merchant_nagad`; default the first three); `allow_negative` (sell past the stock on hand);
  gapless receipt numbers `<code>-000001` under the register's row lock; archived only without an open session.
- **Session**: at most **one open session per register** (unique index); opening float and currency (the workspace's);
  at the close the **expected cash** = float + cash taken on sales (after change) − cash paid back on returns + cash
  paid in − cash paid out, the **counted** cash and the **variance** = counted − expected (negative = short).
- **Sale**: idempotent on `(register, client_id)` — the till's own id of the sale; the same id again answers the first
  sale (`replayed: true`, HTTP 200) whatever else the body says. One transaction (`sell.go`):
  1. the register row is locked (its sales serialise; the number stays gapless) and its open session read (409
     `no_open_session` otherwise);
  2. methods are checked against the register (422 `method_unavailable`; `merchant_nagad` also needs the flag);
     every method but cash needs its reference;
  3. **oversell**: what the lines ask of a stock-tracked product beyond what the register's warehouse has available is
     refused (422 `insufficient_stock`, before anything is written) unless the register has `allow_negative`; then the
     sale goes through and is recorded **oversold** with the products listed (step 4b), the stock goes below zero, and
     the event, the session report and `GET /sales?oversold=true` carry the flag for the manager (D-1680: never
     silently accepted);
  4. `Orders.CreateOrder` — channel `pos`, `source.pos_sale_id`, the register's branch, every line from the register's
     warehouse, `submit`, `allow_negative_stock` = the register's — prices, VAT, the voucher rules and the reservation
     are sales' (a shown `unit_price_minor` must be the catalogue's: 422 `price_changed`). A counter sale has no
     delivery charge, needs neither a shipping address nor a phone, and sales approves it at confirmation whatever
     `verification_mode` says — shield never assesses it (sales.md §3);
  4b. on an `allow_negative` register, the products the warehouse is **below zero** of once the reservation is held are
     the oversold ones: the reservation keeps the warehouse's quants of them locked until the sale commits, so a
     concurrent sale at another register of the same warehouse waits and sees this one — exactly one of two sales of
     the last unit is flagged (`TestConcurrentOversellIsFlagged`); a check before the order could not tell;
  5. the payments are **settled** against the order's total (`settle`, pure): card and wallet payments count at face
     value and may not exceed what is due (422 `change_without_cash`); cash covers the rest and its surplus is the
     change, taken from the last cash payment first; less than the total is 422 `underpaid`;
  6. each applied payment is recorded **twice, never taken**: on the order (`Orders.RecordPayment`, kind `payment`) and
     in books (`Invoicing.RecordPayment` with the order id: Cr customer advances until books invoices the order, then
     applied), under the same books method and reference `pos:<sale>:<n>`, so books' echo `books.payment.recorded`
     counts once on the order (sales' dedupe key `<method>:<reference>`);
  7. the order moves on to `dispatched → delivered` (from wherever sales left it: `ready_for_dispatch`) with the reason
     `counter sale <number>`: dispatch
     commits the reservation (stock moves the goods to the customer; books posts COGS from stock's event), books
     invoices the order from `sales.order.dispatched` and applies the payments; the order's `cod_collected_minor` is 0
     (it was paid);
  8. the sale, its lines (as the order priced them) and payments are stored; `pos.sale.recorded` is published.
- **Return**: idempotent on `(register, client_id)`; at a register of the sale's branch (422 `other_branch`) with an
  open session. `OrderReturns.ReturnAtCounter` records a sales return of the delivered order — received (stock books
  the goods back when restocked, the default) and refunded (books issues the credit note from `sales.return.refunded`)
  in one step. The refund goes back **the way the customer paid**, each payment at most what it still holds (its amount
  less earlier refunds of it; 422 `refund_exceeds_method`): by default over the sale's payments **newest first, across
  methods**, so a sale taken by card and cash is paid back by both (`refund_method: "split"`, `refunds` lists each
  method's part); `refunds` [{method, amount_minor}] names the amounts (they are the refund; 422
  `refund_split_mismatch` when `refund_minor` or sales' cap says otherwise); `refund_method` sends it all back by one
  method. Each part goes through `PaymentRefunds.RefundRecordedPayment` (an outbound payment `refund_of` the sale's
  payment, from the same money account; books' echo lowers the order's paid amount). The cash part leaves the till of
  the session taking the return and may not exceed the cash it should hold (422 `insufficient_cash`, checked in the return's
  transaction, so a refusal rolls back the sales return too: pay cash in first).
- **Cash movement**: paid in or out of the open session's till with a reason; out may not exceed the expected cash (422
  `insufficient_cash`). With `account_code` it is posted (out: Dr the account / Cr till; in: Dr till / Cr the account)
  to an **allowed account only** (422 `account_not_allowed`): paid out to an expense account or one of
  `cash_transfer_account_codes` (petty cash, the bank: a deposit of the takings), paid in from one of those only (a
  float from the bank); never the till itself, an archived account, revenue, equity or a receivable — whoever holds
  `pos.session.manage` holds no `books.journal.post`. Without `account_code` it is money moved within the shop's cash
  in hand (the safe) and posts nothing.
- **Close**: `counted_cash_minor` is required; a non-zero variance is posted (over: Dr till / Cr `variance_account_code`;
  short: Dr variance / Cr till), idempotently per session (`pos:session:<id>:variance`), under the register's branch.
  Nothing more is sold, returned or moved in a closed session (409 `session_closed` / `no_open_session`).

Invariants and the tests that check them: a sale's applied payments sum to its total and tendered − change = total
(`TestSettleChange`); expected cash and variance (`TestCashVariance`); a refund never exceeds what its method took
(`TestRefundParts`, `TestRefundOverASplitSale`) and a split sale is refundable in full (`TestSplitSaleRefundedEveryWay`);
a replayed `client_id` creates no second order and moves no stock again (`TestCounterSaleEffects`); an oversold sale
exists only on an `allow_negative` register and the flag survives concurrent sales (`TestCounterSaleOversold`,
`TestConcurrentOversellIsFlagged`); a posted cash movement names an allowed account (`TestMovementAccountAllowed`).

**The receipt** (`GET /sales/{id}/receipt`): the register's header and footer, the seller (the workspace's name; the
branch's name, address, BIN, trade licence and phone), the number and time, the cashier, each line with quantity, price,
discount and VAT, the totals, the payments, tendered and change; with a BIN it is a Mushak-6.3 VAT invoice
(`mushak_6_3: true`, the VAT split by rate from the order). There is no fiscal device (D-1689); "Owletly" appears on a
receipt only as the optional footer of the POS app (B4, D-1081).

## 4. Data

| Table | Purpose | Notes (RLS enrolled? unique keys, volume) |
|---|---|---|
| `pos.registers` | Tills: branch, warehouse, receipt texts, methods, `allow_negative`, `next_sale_no` | forced RLS; unique `(tenant_id, code)`; a few per branch |
| `pos.sessions` | Shifts: float, expected / counted cash, variance, its journal entry | forced RLS; unique open session per register (partial index); one or two per register a day |
| `pos.sales` | Counter sales: the order, the contact id (never the customer's name or phone), totals, tendered, change, refunded, oversold, cashier, the till's `sold_at` | forced RLS; unique `(tenant_id, register_id, client_id)` and `(…, number)`; one row per sale |
| `pos.sale_lines` | Lines as the order priced them | forced RLS; unique `(tenant_id, sale_id, position)` |
| `pos.payments` | Money taken (`payment`) or paid back (`refund`, `refund_of` the payment) by method, with the reference and the books payment | forced RLS; unique `(tenant_id, books_method, books_ref)` |
| `pos.returns` | Counter returns: the sales return, the refund and its method (`split` when it went back by several; the refund payments hold each part) | forced RLS; unique `(tenant_id, register_id, client_id)` |
| `pos.cash_movements` | Cash paid in or out with a reason and an optional posting | forced RLS |

Migrations: `0001_schema.sql` creates the schema; `0002_core.sql` the seven tables; `0003_split_refunds.sql` allows
`refund_method = 'split'` and indexes the oversold sales. Ids of other modules (branch,
warehouse, order, contact, product, user, journal entry, books payment, sales return) are soft references; foreign
keys stay inside schema `pos`. Every timestamp comes from the application clock. Conventions:
[data-model §3](../data-model.md); rows: [data-model](../data-model.md) §2 (pos). Volume: a busy outlet rings up a few
hundred sales a day; no partitioning is planned before 10 million sales.

## 5. API

Mounted at `/v1/pos`. Every surface is branch-scoped (`httpx.BranchScope`, B2): lists narrow to the caller's branches,
every read and write checks the row's branch (403 `branch_forbidden`), and a cashier sells only at a register of their
branch — checked before a replay is answered and before anything is written.

| Method and path | Permission | Idempotent (`Idempotency-Key`)? | Purpose |
|---|---|---|---|
| `GET /registers` (`?branch_id`, `?archived`) | `pos.read` | n/a | The registers of the caller's branches, with their open session |
| `POST /registers` | `pos.register.manage` | header | A register of a branch (`code`, `name`, receipt texts, `payment_methods`, `allow_negative`); the warehouse is the branch's default |
| `GET /registers/{id}` · `PATCH /registers/{id}` | `pos.read` · `pos.register.manage` | n/a · header | Read; change name, receipt texts, methods, `allow_negative`, `archived` |
| `POST /registers/{id}/sessions` | `pos.session.manage` | header | Open a session (`opening_float_minor`); 409 `session_open` |
| `POST /registers/{id}/sales` | `pos.sell` | **by `client_id`** (201 new, 200 `replayed`) | Ring up a sale (§3) |
| `GET /sessions` (`?branch_id`, `?register_id`, `?status`, `?limit`) · `GET /sessions/{id}` | `pos.read` | n/a | Sessions |
| `POST /sessions/{id}/close` | `pos.session.manage` | header | Count the till (`counted_cash_minor`, `note`) and close |
| `GET /sessions/{id}/report` | `pos.read` | n/a | Sales count and totals, VAT, discounts, oversold sales, returns, payments and refunds by method, the cash summary, counted and variance, the cash movements |
| `GET /sessions/{id}/cash-movements` · `POST …` | `pos.read` · `pos.session.manage` | n/a · header | Cash paid in or out (`kind`, `amount_minor`, `reason`, `account_code`: an allowed account, §3) |
| `GET /sales` (`?branch_id`, `?register_id`, `?session_id`, `?oversold`, `?limit`) · `GET /sales/{id}` | `pos.read` | n/a | Sales with lines and payments; `?oversold=true` is the manager's list of sales sold past the stock |
| `GET /sales/{id}/receipt` | `pos.read` | n/a | The printable receipt (§3) |
| `GET /sales/{id}/returns` · `POST /sales/{id}/returns` | `pos.read` · `pos.return` | n/a · **by `client_id`** | Counter returns (`lines` [{product_id, qty}], `reason`, `restock`, `refunds` [{method, amount_minor}] or `refund_method`, `refund_minor`, `register_id`); the answer lists `refunds` by method |
| `POST /customers/lookup` | `pos.sell` | n/a | The crm contact of a phone number (`{"phone"}` in the body, never in a URL; 404 when none) |

No public routes or hooks. Error codes introduced: `no_open_session`, `session_open`, `session_closed`,
`register_archived`, `register_code_taken`, `branch_without_warehouse`, `underpaid`, `change_without_cash`,
`method_unavailable`, `refund_exceeds_method`, `refund_split_mismatch`, `insufficient_cash`, `account_not_allowed`,
`other_branch`, `order_conflict`,
`dependency_unavailable`; sales', stock's and books' codes pass through (`insufficient_stock`, `price_changed`,
`returns_disabled`, `exceeds_remaining`, …).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Branches` | consumes (stock) | the register's branch and default warehouse; the receipt's seller block |
| `contracts.Inventory`, `contracts.Catalog` | consumes (stock) | availability at the register's warehouse (oversell); which products are stock-tracked |
| `contracts.Orders` | consumes (sales) | `CreateOrder` (channel `pos`, `source.pos_sale_id`, `allow_negative_stock`), `RecordPayment`, `Transition`, `GetOrder`, `QuoteOrder` (seed) |
| `contracts.OrderReturns` | consumes (sales; new with B3) | `ReturnAtCounter`: a return received and refunded in one step |
| `contracts.Invoicing`, `contracts.Ledger`, `contracts.PaymentRefunds` | consumes (books) | the payments (`RecordPayment`), the card terminal's account (`EnsureAccount`), the variance and cash movements (`Post`), refunds (`RefundRecordedPayment`) |
| `contracts.Contacts` | consumes (crm) | `FindByPhone` for the customer lookup |
| `contracts.Workspace` | consumes (identity) | the currency and the seller's name |

pos provides no port. Every port is resolved at call time; without stock, sales or books a sale is refused with 503
`dependency_unavailable` and Health reports degraded.

## 7. Events

| Event | Meaning |
|---|---|
| `pos.sale.recorded` | a counter sale was recorded (published once, in the sale's transaction; a replay publishes nothing) |
| `pos.session.closed` | a session was counted and closed, with its expected and counted cash and the variance |

Payloads: [event catalog](../event-catalog.md) §3.19 only. Neither carries the customer's name or phone. pos consumes
nothing; what a sale causes downstream — books' invoice, COGS and payment allocation, stock's moves, pulse's profit,
crm's purchase history — runs on sales', stock's and books' own events. shield books no courier for a counter sale
(`sales.order.ready_for_dispatch` with `source.pos_sale_id`), and closer sends no chat order update for one.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `walk_in_name` | setting | "Walk-in customer" | the customer name of a sale naming nobody | 1-80 characters |
| `till_account_code` | setting | `1101` | the till's books account: the variance and posted cash movements | must be books' account of the cash method (books `payment_method_accounts.cash`), or the till and the cash sales post to different accounts |
| `card_terminal_account_code` | setting | `1154` | where card-terminal payments wait for the acquirer's settlement; created when it is the default and missing | another code must exist in the chart |
| `variance_account_code` | setting | `6990` | where cash over and short is posted | an expense or income account |
| `cash_transfer_account_codes` | setting | `1102`, `1110`, `1111` | the accounts a posted cash movement may move cash to (out) or from (in) besides an expense (out only) | cash and bank accounts only: anything listed here can be posted against the till by whoever holds `pos.session.manage` |
| `max_clock_skew_minutes` | setting | 10 | how far ahead a till's `sold_at` may be | 0-1440 |
| `pos.nagad_counter` | flag | off | `merchant_nagad` is accepted at a register that lists it | keep off until decision 3 (D-1679, D-1120) |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: `db` ok and the ports a sale needs (`branches`, `orders`, `invoicing`, `inventory`, `catalog`) present; degraded names the missing one. Metrics `pos_sales_recorded_total`, `pos_sessions_closed_total{variance="short"}` |
| What are the usual failure modes? | 409 `no_open_session`: open one (or the manager closed it). 422 `insufficient_stock` at the counter: receive the stock, or set `allow_negative` on the register and follow the oversold sales in the session report. 422 `price_changed`: the till's catalogue is stale (refresh it, B4). A till that times out sends the sale again with the same `client_id`: answered 200 `replayed`, never sold twice |
| What does the kill switch do here? | `/v1/pos` answers 503 `module_killed`; sales, stock and books keep running; tills keep their queue (B4) and replay it after the release |
| How do I replay or repair? | A sale is one transaction: it exists whole or not at all. A stuck open session: count the till and close it. A wrong variance: post a correcting manual entry in books (the variance entry is idempotent per session) |
| Which jobs run? | None; books, stock and pulse react to the order's events |
| What can wake someone up? | Nothing pages yet; a run of short sessions or oversold sales is a manager's report, not an incident |

## 10. Security and privacy

PII: a sale stores only the crm contact id; the customer's name, phone and email stay on the order and the contact, so
sales' and crm's privacy erasure covers counter sales too (the receipt reads the name from the order). Cashier names are
staff data of the workspace. Every table has forced RLS. Card numbers are never asked for: the cashier records the terminal's
approval code. A cashier works only their branch's registers (B2 scope, before any write), cannot see the books or other
branches, cannot change a register (selling past the stock, its methods), and a replayed `client_id` of another
branch's register answers 403 like a new sale. Abuse: a tampered till cannot price a sale (prices are the catalogue's)
nor take money (record-only); refunds are bounded by what each of the sale's methods took and the cash in the till; a
posted cash movement reaches only an expense or a configured cash transfer account, so the counter is no way to post
revenue, equity or receivables. The customer lookup takes the phone in the body (no phone in access logs). STRIDE: [security.md](../security.md) (POS rows with track B9).

## 11. Testing

Unit (`domain_test.go`): change and split payments, expected cash and variance, refund splitting by method and across
methods, the refund plan, the cash movement allow-list, the walk to delivered, register rules and books methods, input
normalisation. Integration (`testkit`, real identity, books, stock, crm, sales and pos; shield too in one test):
`TestCounterSaleEffects` (the order, its branch, warehouse, delivered status, no delivery charge, stock, the invoice,
COGS, the till account once despite books' echo, the replay, the split card/bKash payments, refusals change nothing),
`TestCounterSaleOversold` (and `?oversold`), `TestConcurrentOversellIsFlagged`, `TestCounterSaleWhileOrdersAreVerified`
(shield registered, `verification_mode` shield and manual: delivered at once, never assessed; the customer lookup),
`TestSplitSaleRefundedEveryWay` (card + cash paid back in full, a planned split, the till's cash bound, cash transfers),
`TestCounterReturnAndSessionClose` (sales return, restock, credit note, refund by method, cash movements and refused
accounts, the report, the variance posting and the event), `TestPosBranchScope` (cashier and branch manager of CTG
against MAIN; the cashier cannot change a register, moves cash and closes), `TestPosRowLevelSecurity`,
`TestPosSeedDemoIsIdempotent`. Also stock `TestReserveAllowNegativePerReservation`, sales `TestCounterReturnLines` and
`TestCounterSalesThroughThePort` (approved at confirmation in every verification mode), shield
`TestCounterSalesAreNeverBooked` (nor assessed). Run:
`go test -p 1 ./internal/modules/pos/...`.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking (BUG-NNNN / issue / ADR) |
|---|---|---|---|
| No POS web app yet: offline queue, catalogue sync, barcode, printing | tills use the API (B4 builds the app on it) | owlERP | beta plan B4 |
| bKash and card payments are matched to the merchant's statements by hand; books settles the wallet and terminal receivables from the statement import | the 1150 / 1154 balances wait for the import | owlERP | beta plan B5 |
| Returns only at a register of the selling branch; a refund only by the methods the sale was paid with | a customer who paid by card is refunded to the card terminal, not in cash | owlERP | — |
| Branch prices: a counter sale takes the product price (no branch price yet) | branches with their own prices wait | owlERP | beta plan B7 |
| The v2 POS outlet add-on (`pos_outlet`, per outlet; product "owlERP POS outlets") stays coming soon until outlets are counted | owlERP POS is sold as the v1 module and with ERP Pro's entitlement ("One POS outlet included") | billing | beta plan B9 |
| A sale carries no session id and its sold_at is not checked against the session's opened_at | an offline sale replayed after its shift closed lands in the session open now (that till's expected cash is then off), or gets 409 `no_open_session` | owlERP | beta plan B4 (the offline replay) |
| The receipt reads the branch's BIN and address at print time, not at sale time | a reprint after a BIN change shows other Mushak-6.3 seller data than the original | owlERP | beta plan B9 |
| Nothing consumes `pos.sale.recorded`'s oversold flag yet (no notification) | the manager reads the session report or `GET /sales?oversold=true` | owlERP | beta plan B4 (the app's manager view) |

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-25 | Created: registers, sessions, idempotent counter sales through the Orders port, record-only payments, counter returns, cash movements, the session report, the receipt and the demo seed (public beta track B3) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Review of B3: `pos.session.manage` (open, cash, close) replaces `pos.session.close`, the cashier loses `pos.register.manage`; a split sale is refunded across its methods (`refunds`, `refund_method: split`, migration 0003) and a cash refund is bounded by the till; posted cash movements reach expense and cash transfer accounts only; oversold is decided after the reservation (concurrency-safe) and listed by `?oversold`; counter sales skip verification in every mode; the customer lookup is `POST /customers/lookup` | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
