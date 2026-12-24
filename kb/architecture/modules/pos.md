# pos — owlERP · POS (point of sale at the counter)

> Status: Living · Owner: owlERP team · Created 2026-12-25 · Last reviewed 2026-12-25 (phase 3b follow-ups: back-dated sales never cheaper than now, the till account checked against books, `pos.session.restated`, the till's sign-in kept; before them track B9)
> Manifest: `services/core/internal/modules/pos/module.go` · Version: 0.1.0 · Tier: suite
> Decisions: D-587 (Owletly never holds the merchant's money), D-1679 (counter payments are record-only), D-1680 (POS on
> Android, tablets and Chrome; offline replay and the oversell flag), D-1689 (no fiscal device; Mushak-6.3 fields on
> the receipt; the question pack: [retail VAT and fiscal devices](../../legal/research/retail-vat-and-efd.md)), D-1120 (Nagad
> held) · [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md)
> Code: `services/core/internal/modules/pos`, the app `apps/console/src/pos` (§12) · ports consumed: `Branches`, `Inventory`,
> `Catalog` and its `CatalogFeed` (stock), `Orders`, `OrderReturns`, `CounterPricing` (sales), `Invoicing` and its `MethodAccounts`, `Ledger`, `PaymentRefunds`,
> `PaymentStatements` (books), `Contacts` (crm), `Workspace` (identity) · port provided: `POSDays` (ops; with the `UsageCounter`
> extension for billing's `pos_outlets`, B9) · Runbook:
> [`runbooks/pos.md`](../../runbooks/pos.md)

## 1. Purpose

owlERP POS sells at the counter of a shop or outlet: a **register** per till of a branch, a cashier's **session** from
the opening float to the counted cash, **counter sales** that a till may send again without selling twice, **cash paid
in and out** with a reason, and **counter returns** with the refund paid out of the till. It is the public beta's
track B3 ([beta plan](../../product/beta-plan.md)); the POS web app (B4: offline queue, catalogue sync, barcode, printing, §12)
is built on this API, and counter payments are reconciled end to end (B5, §3.1): books settles the wallet and card
receivables from the merchant's own statement import, and the **POS day** reconciles the tills against the sales.

A counter sale is not a second order system: it **is a sales order** (channel `pos`) rung up through the Orders port and
walked to delivered at once, so stock, COGS, revenue and VAT post exactly as for every order. Counter payments are
**recorded, never initiated, held or settled** by Owletly (D-587, D-1679): the cashier takes them on the merchant's own
bKash QR or merchant number, or the merchant's own card terminal, and records the method and the reference (bKash
TrxID, approval code). Out of scope: card or wallet APIs at the counter (off until the Bangla QR research closes; the
package imports no payment or wallet integration, §3.1), fiscal devices (D-1689), credit sales (a counter sale is paid in
full), cross-branch returns.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `pos` / `erp` / `owlERP · POS` |
| Colour | `#228041` (owlERP green) |
| DependsOn | `identity` (the workspace's currency and name), `stock` (branches, the register's warehouse, availability), `sales` (the order of every sale, returns), `books` (payments, refunds, the variance), `crm` (customer lookup by phone) — every port resolved at call time |
| Permissions | `pos.read` (registers, sessions, sales, receipts, reports), `pos.sell` (sell, customer lookup), `pos.return` (counter returns), `pos.register.manage` (registers), `pos.session.manage` (open a session, cash paid in and out, count the till and close). The `branch_manager` role holds `pos.*`; the `cashier` role every key but `pos.register.manage` — whether a register sells past its stock and which methods it takes are the manager's (rbac.Grants); both always within the branches of their membership; owners and admins hold everything. `pos.return` is a fifth key beside the four of the beta plan: a refund pays money out, so a custom role can sell without it |
| Settings | `walk_in_name` ("Walk-in customer"), `till_account_code` (1101), `card_terminal_account_code` (1154, created when missing), `variance_account_code` (6990), `cash_transfer_account_codes` (1102, 1110, 1111), `max_clock_skew_minutes` (10), `max_offline_hours` (72) — §8 |
| Flags | `pos.nagad_counter` — record Nagad payments at the counter — default **off** (D-1679, D-1120) |
| Actions | None: a stuck session is closed with `POST /sessions/{id}/close` by a manager; nothing needs an operator's hand yet |
| Publishes | `pos.sale.recorded`, `pos.session.closed`, `pos.session.restated` (→ [event catalog](../event-catalog.md) §3.19) |
| Consumes | None: everything a sale causes downstream travels on sales', stock's and books' own events |
| Integrations | None (record-only payments; no device or wallet API: `TestPosCallsNoPaymentAPI`, §3.1) |
| Metrics | `pos_sales_recorded_total{mix,oversold}`, `pos_sessions_closed_total{variance}` |

## 3. Domain model

```mermaid
stateDiagram-v2
    [*] --> open: POST /registers/{id}/sessions (float)
    open --> open: sales, returns, cash in/out
    open --> closed: POST /sessions/{id}/close (counted cash, variance posted)
    closed --> [*]
```

- **Register**: one branch; sells from the branch's **default warehouse** as it was when the register was created
  (`warehouse_id`); receipt header and footer, the receipt paper (`receipt_width_mm` 58 or 80, default 80) and the optional
  "Owletly" footer (`receipt_owletly_footer`, default off, D-1081); the payment methods it takes (`cash`, `merchant_bkash_qr`,
  `merchant_card_terminal`, `merchant_nagad`; default the first three); the merchant's **own** bKash merchant number
  (`bkash_merchant_number`, stored `01XXXXXXXXX`) and the text of their own bKash QR (`bkash_qr_payload`, at most 1000 printable
  characters), which the app shows the customer (record-only, D-1679); `allow_negative` (sell past the stock on hand);
  gapless receipt numbers `<code>-000001` under the register's row lock; archived only without an open session.
- **Session**: at most **one open session per register** (unique index); opening float and currency (the workspace's);
  at the close the **expected cash** = float + cash taken on sales (after change) − cash paid back on returns + cash
  paid in − cash paid out, the **counted** cash and the **variance** = counted − expected (negative = short).
- **Sale**: idempotent on `(register, client_id)` — the till's own id of the sale; the same id again answers the first
  sale (`replayed: true`, HTTP 200) whatever else the body says. One transaction (`sell.go`):
  1. the register row is locked (its sales serialise; the number stays gapless) and the sale's **session** read, locked:
     the one the till names (`session_id`: the POS app always sends it, so an offline sale replayed later keeps its own) or
     else the register's open one (409 `no_open_session` when none). A session of another register is 422 `session_mismatch`.
     `sold_at` must fall within the session — not before it opened, not after it closed, give or take
     `max_clock_skew_minutes` — or the sale is 422 `sold_outside_session` (`soldWithin`): an offline sale replayed after its
     shift was counted and closed never lands in the session open now (closing B3's gap). A sale whose named session is
     **closed** is recorded in it as **late** (`late: true`): the cash it took was not in the expected cash of the close, so
     the session's expected cash grows by it and its variance shrinks by it (`restateLate`), and a correcting entry
     (Dr `variance_account_code` / Cr till, `pos:session:<id>:late:<sale>`, the sale's `late_entry_id`) gives back the over the
     close posted when the cash was in the drawer — or leaves the session short by it when it never reached the drawer;
     `pos.session.restated` carries the session's new expected cash and variance (`pos.session.closed` carried the
     figures of the close).
     **Bounds** (B4 review): a sale whose `sold_at` is older than `max_offline_hours` (72 by default) is 422
     `sold_too_long_ago` — checked after the `client_id` dedupe, so a sale already recorded is still answered — so a till
     (or a cashier calling the API) cannot reach back into a long-closed session nor take a long-ended price; the app holds
     it and the manager rings it up again. A sale is priced at its `sold_at` (`PricedAt`, sales prices nothing more than 30
     days back), or at an earlier `priced_at` only when the caller holds `pos.register.manage` (the branch manager ringing
     a held sale up again at the price the customer paid; 403 `priced_at_forbidden` otherwise; never after `sold_at`, within
     the same bound). **A back-dated sale is never cheaper than now** unless a manager rings it (BUG-1343): when a caller
     without `pos.register.manage` states a `sold_at` earlier than now (beyond `max_clock_skew_minutes`) — an offline
     replay, or a cashier calling the API — and the sale would cost more now (sales' `QuoteOrder` at `sold_at` and now), it
     is priced now (`backdatedPrice`); a till that showed the old price is refused `price_changed`, holds the sale, and
     the branch manager rings it up again at the price paid. A price that fell since (an Eid price begun after the
     sale) keeps the `sold_at` price; the manager's own sale keeps its `sold_at`. The till's `provisional_number` (the number of the receipt it printed before the server answered) is
     kept with the sale;
  2. methods are checked against the register (422 `method_unavailable`; `merchant_nagad` also needs the flag);
     every method but cash needs its reference; a bKash or Nagad TrxID already recorded at any counter of the workspace
     (any case), or twice in the sale, is 409 `reference_taken` (§3.1);
  3. **oversell**: what the lines ask of a stock-tracked product beyond what the register's warehouse has available is
     refused (422 `insufficient_stock`, before anything is written) unless the register has `allow_negative`; then the
     sale goes through and is recorded **oversold** with the products listed (step 4b), the stock goes below zero, and
     the event, the session report and `GET /sales?oversold=true` carry the flag for the manager (D-1680: never
     silently accepted);
  4. `Orders.CreateOrder` — channel `pos`, `source.pos_sale_id`, the register's branch, every line from the register's
     warehouse, `submit`, `allow_negative_stock` = the register's, `priced_at` = the sale's `sold_at` — prices, VAT, the
     voucher rules and the reservation are sales' (a shown `unit_price_minor` must be the catalogue's **as of `sold_at`**: 422
     `price_changed`; an Eid price that began between an offline sale and its replay does not refuse it, sales.md §3). A counter sale has no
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
     counts once on the order (sales' dedupe key `<method>:<reference>`); the TrxID or approval code goes to books as the
     payment's `statement_ref` (§3.1);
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
- **The till's account** (`till_account_code`) is books' account of cash payments (books `payment_method_accounts.cash`,
  read through books' optional `contracts.MethodAccounts`): while the two differ, nothing is posted against the till —
  a session does not open, a posted cash movement, a variance and a late sale's correction are refused (409
  `till_account_mismatch`, naming both codes; checked after the register's own checks, so an unknown register is still
  404 and another branch's 403) — so the cash sales and the till's own entries never land on two accounts (BUG-1320). A
  late sale refused this way is written nowhere: the till holds it for the manager, who sends it again once the accounts
  agree (the held list says what to set).
  Nothing more is sold, returned or moved in a closed session (409 `session_closed` / `no_open_session`).

Invariants and the tests that check them: a sale's applied payments sum to its total and tendered − change = total
(`TestSettleChange`); expected cash and variance (`TestCashVariance`); a refund never exceeds what its method took
(`TestRefundParts`, `TestRefundOverASplitSale`) and a split sale is refundable in full (`TestSplitSaleRefundedEveryWay`);
a replayed `client_id` creates no second order and moves no stock again (`TestCounterSaleEffects`); an oversold sale
exists only on an `allow_negative` register and the flag survives concurrent sales (`TestCounterSaleOversold`,
`TestConcurrentOversellIsFlagged`); a posted cash movement names an allowed account (`TestMovementAccountAllowed`); a sale
lands in its own session, never one it was not rung up in, and a late sale restates its closed session so the till account
holds its cash once (`TestSoldWithin`, `TestOfflineSaleReplay`); a back-dated sale by a cashier is never cheaper than now
(`TestBackdatedSaleIsNeverCheaperThanNow`); the till posts only to books' cash account (`TestTillAccountIsBooksCashAccount`).

### 3.1 Payments (B5: record-only, end to end)

Counter payments are **recorded, never initiated, held or settled** by Owletly (D-587, D-1679). The cashier takes the
money on the merchant's own bKash QR or merchant number (the register's `bkash_merchant_number` and `bkash_qr_payload`),
on the merchant's own card terminal, or in cash, and records the **method, the amount and the reference**: the bKash
TrxID from the customer's screen, the terminal's approval code. Nothing at the counter calls a payment or wallet API:
the package imports no `internal/integrations` package (`integrations/payment`, `integrations/wallet` …) nor the online
`payments` module, never reaches the integrations hub (`Deps.Integr`) and makes no outbound HTTP call
(`TestPosCallsNoPaymentAPI`, which parses every file of the package). Any counter-side payment API stays off until the
Bangla QR research closes.

| Method | Books method and money account | What the merchant's statement is | Settled by |
|---|---|---|---|
| `cash` | `cash`, the till 1101 | — | the count at the close (the variance, §3 Close) and posted cash movements (a deposit to the bank) |
| `merchant_bkash_qr` | `bkash`, the bKash merchant wallet 1150 | the merchant's bKash statement (each receipt with its TrxID, the transfers to the bank, the fees) | its import on 1150 |
| `merchant_card_terminal` | `card`, the terminal's clearing account (`card_terminal_account_code`, 1154) | the acquirer's settlement report (each sale with its approval code, the fee, the net payout) | its import on 1154 |
| `merchant_nagad` | `nagad`, the Nagad merchant wallet 1151 | the merchant's Nagad statement | its import on 1151; **built, held** behind `pos.nagad_counter` (off, D-1120, decision 3) |

- **The statement reference.** Each non-cash payment is recorded in books (`Invoicing.RecordPayment`) with its reference as
  the payment's `statement_ref` (`contracts.PaymentInput.StatementRef`, books migration 0046). books' statement matcher
  scores a statement line naming it as a whole word of its reference or description as the payment's own
  ([books.md §3.10](books.md)): importing the bKash statement or the settlement report with `auto_match` matches every
  receipt to its sale's payment, two receipts of the same amount on the same day included, which amount and date alone
  leave ambiguous. The payouts and fees on the same statement are reconciled with their counterpart (the bank 1110,
  gateway fees 6310), so the wallet and the clearing account come back to what is still owed: the receivable is settled
  by the merchant's own statement, never by Owletly.
- **A TrxID is recorded once.** A bKash or Nagad TrxID names one transfer of the customer's money: a second counter sale
  under it (a typo, the same screen shown twice) is refused before anything is written (409 `reference_taken`, checked in
  the sale's transaction after the `client_id` dedupe, so a replay is still answered; indexed by migration 0006). There is
  no unique index (rows recorded before B5 could fail it): the sale takes a transaction lock on each wallet TrxID it names
  (`pg_advisory_xact_lock`, in sorted order) before the check, so two tills replaying the same TrxID at once wait on each
  other and the second is refused (`TestConcurrentTrxIDIsRecordedOnce`). A card approval code may repeat (across days and
  terminals) and is not checked. The POS app holds such a sale for the manager with the reason and offers only **Give up**:
  sending it again or ringing it up again would send the same TrxID (runbook §5).
- **Nagad.** `merchant_nagad` is built end to end (books method `nagad`, wallet 1151, the TrxID as statement reference, the
  POS day) and refused while `pos.nagad_counter` is off (422 `method_unavailable` with `flag` in its meta), whatever the
  register lists (`TestNagadCounterRecordingIsBehindItsFlag`).
- **The POS day** (`GET /v1/pos/day?date=&branch_id=`, `contracts.POSDays` for ops' tenant page, `day.go`): the sessions
  **opened** on a calendar date of the workspace's time zone (a shift past midnight stays whole in the day it opened; a
  sale synced late counts in its own session's day), per branch of the caller's scope and in total. It **reconciles**
  when the **till's cash** (cash taken on sales after change, less cash paid back; the float and cash paid in or out are
  not sales) plus the **recorded wallet and card receipts** (less what they paid back) equal the **sales less the
  refunds** (`difference_minor` 0, `reconciled`). It also gives, per method, what the merchant's statement has
  **confirmed** (`confirmed_*`: the payment's ledger line is reconciled with a statement line,
  `contracts.PaymentStatements` from books) and what is still **awaiting** one (`awaiting_*`), and the tills' expected
  and counted cash and the variance of the closed sessions. Without books' port every non-cash receipt shows as awaiting
  (`statements_available: false`); books answers at most 5000 payment ids a call, so a day with more is asked in batches
  (`statementMatched`, `TestStatementMatchedInBatches`, BUG-1354). Pure arithmetic: `aggregateDay` (`TestAggregateDay`).

**The receipt** (`GET /sales/{id}/receipt`): the register's header and footer, the seller (the workspace's name; the
branch's name, address, BIN, trade licence and phone), the number and time, the cashier, each line with quantity, price,
discount and VAT, the totals, the payments, tendered and change; with a BIN it is a Mushak-6.3 VAT invoice
(`mushak_6_3: true`, the VAT split by rate from the order), without one a cash memo. **The seller is the one on the
customer's receipt** (track B9 and its review): the till prints its own receipt before the server answers, online or
offline, from its copy of the branch, and sends that seller block with the sale (`seller`); the sale keeps it in
`pos.sales.seller` (migration 0007). So a sale rung up offline as a cash memo and synced after the branch's BIN was added
reprints as that cash memo, and a reprint after the branch's BIN, name or address changed is the receipt the customer
holds. When the printed block is not the branch as read at recording (stock's Branches port and identity's profile, in
the sale's transaction) — a sale synced after the branch changed, or a till whose copy was stale — the sale is flagged
`seller_differs` for the manager (`GET /sales?seller_differs=true`, the app's Manager view), as an oversell is (D-1680):
recorded, never refused, never silently accepted. The two blocks are compared cleaned (every field trimmed and cut to
300 runes, as the till's block is on the way in), because stock keeps a branch's address as typed: a branch saved with
"Mirpur " never flags a current till's sale. A sale sent without a seller block (an API client printing the server's
receipt) keeps the branch as read at recording, and keeps none when the branch or identity's profile cannot be read; a
sale without a block (or recorded before B9) reads the branch at print time, and that reprint keeps the BIN and address
when identity fails (only the workspace's name is missing). There is no fiscal device
(D-1689): what the receipt must carry, the per-register numbering, the provisional offline serial and whether an outlet
needs an NBR device are the open questions of [the retail VAT research](../../legal/research/retail-vat-and-efd.md) (B8,
Q1 to Q22). "Owletly" appears on a receipt only as the optional footer of the POS app (B4, D-1081).

## 4. Data

| Table | Purpose | Notes (RLS enrolled? unique keys, volume) |
|---|---|---|
| `pos.registers` | Tills: branch, warehouse, receipt texts, paper and footer, methods, the merchant's bKash number and QR text, `allow_negative`, `next_sale_no` | forced RLS; unique `(tenant_id, code)`; a few per branch |
| `pos.sessions` | Shifts: float, expected / counted cash, variance, its journal entry | forced RLS; unique open session per register (partial index); one or two per register a day |
| `pos.sales` | Counter sales: the order, the contact id (never the customer's name or phone), totals, tendered, change, refunded, oversold, cashier, the till's `sold_at`, `late` and its `late_entry_id`, the till's `provisional_number`, the `seller` of the customer's receipt and `seller_differs` (B9) | forced RLS; unique `(tenant_id, register_id, client_id)` and `(…, number)`; one row per sale |
| `pos.sale_lines` | Lines as the order priced them | forced RLS; unique `(tenant_id, sale_id, position)` |
| `pos.payments` | Money taken (`payment`) or paid back (`refund`, `refund_of` the payment) by method, with the reference and the books payment | forced RLS; unique `(tenant_id, books_method, books_ref)` |
| `pos.returns` | Counter returns: the sales return, the refund and its method (`split` when it went back by several; the refund payments hold each part) | forced RLS; unique `(tenant_id, register_id, client_id)` |
| `pos.cash_movements` | Cash paid in or out with a reason and an optional posting | forced RLS |

Migrations: `0001_schema.sql` creates the schema; `0002_core.sql` the seven tables; `0003_split_refunds.sql` allows
`refund_method = 'split'` and indexes the oversold sales; `0004_app.sql` (B4) adds the register's bKash number and QR text,
receipt paper and footer, and the sale's `late` and `late_entry_id` with an index of the late sales; `0005_provisional_numbers.sql`
(B4 review) the sale's `provisional_number` with the indexes `?number=` reads; `0006_counter_payments.sql` (B5) indexes the
wallet TrxIDs (`reference_taken`) and the sessions by `opened_at` (the POS day); `0007_receipt_seller.sql` (B9) the
sale's `seller` (jsonb, NULL on older rows). Ids of other modules (branch,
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
| `POST /registers/{id}/sales` | `pos.sell` | **by `client_id`** (201 new, 200 `replayed`) | Ring up a sale (§3): `client_id`, `session_id` (the session it was rung up in), `sold_at` (within `max_offline_hours`), `lines` [{product_id, qty, unit_price_minor, discount_minor}], `discount_minor`, `payments`, `customer` or `contact_id`, `notes`, `provisional_number` (the till's offline receipt), `priced_at` (`pos.register.manage` only), `seller` (the seller block the till printed: kept with the sale; one that is not the branch now flags it `seller_differs`; omitted = the branch as read now) |
| `GET /registers/{id}/catalogue` (`?updated_since`, `?cursor`, `?limit` 1-500) | `pos.read` | n/a | The till's offline catalogue (§12): every sellable product with its price now at the register's branch (`price_minor`, `rule`, `event_name`, `valid_until`; stock's branch prices and branch promotions when `stock.branch_pricing` is on, B7 — the counter order sales records is priced at the same branch), the VAT rate sales applies, the register warehouse's `available`; with `updated_since` (the `as_of` of the last complete sync) only what changed and `stock` [{product_id, available}] for the stock that moved; `full: true` when a price event, a branch price of the register's branch or a switch of branch pricing since made it everything again; `pricing` (sales' terms: `vat_inclusive`, `rounding`, `default_tax_bps`, `tax_forbidden`); `max_offline_hours` (the till warns before its queue gets that old) |
| `GET /sessions` (`?branch_id`, `?register_id`, `?status`, `?limit`) · `GET /sessions/{id}` | `pos.read` | n/a | Sessions |
| `POST /sessions/{id}/close` | `pos.session.manage` | header | Count the till (`counted_cash_minor`, `note`) and close |
| `GET /sessions/{id}/report` | `pos.read` | n/a | Sales count and totals, VAT, discounts, oversold sales, returns, payments and refunds by method (`by_method`: `count` the payments, `refund_count` the refunds), the cash summary, counted and variance, the cash movements |
| `GET /sessions/{id}/cash-movements` · `POST …` | `pos.read` · `pos.session.manage` | n/a · header | Cash paid in or out (`kind`, `amount_minor`, `reason`, `account_code`: an allowed account, §3) |
| `GET /sales` (`?branch_id`, `?register_id`, `?session_id`, `?oversold`, `?late`, `?seller_differs`, `?number`, `?limit`) · `GET /sales/{id}` | `pos.read` | n/a | Sales with lines and payments; `?oversold=true` is the manager's list of sales sold past the stock, `?late=true` of sales synced after their session closed, `?seller_differs=true` of sales whose receipt shows another seller than the branch had when they were recorded (B9); `?number=` the sale a receipt names (its number, the till's provisional number or the order number; exact, any case) |
| `GET /sales/{id}/receipt` | `pos.read` | n/a | The printable receipt (§3), with the `provisional_number` it replaces |
| `GET /sales/{id}/returns` · `POST /sales/{id}/returns` | `pos.read` · `pos.return` | n/a · **by `client_id`** | Counter returns (`lines` [{product_id, qty}], `reason`, `restock`, `refunds` [{method, amount_minor}] or `refund_method`, `refund_minor`, `register_id`); the answer lists `refunds` by method |
| `GET /day` (`?date` YYYY-MM-DD, default today in the workspace's time zone; `?branch_id`) | `pos.read` | n/a | The POS day (§3.1): the sessions opened that day, per branch of the caller's scope and in total — sales, refunds, till cash, recorded receipts, the difference and `reconciled`, by method what a statement confirmed and what awaits one, expected and counted cash, the variance |
| `POST /customers/lookup` | `pos.sell` | n/a | The crm contact of a phone number (`{"phone"}` in the body, never in a URL; 404 when none) |

No public routes or hooks. Error codes introduced: `no_open_session`, `session_open`, `session_closed`,
`register_archived`, `register_code_taken`, `branch_without_warehouse`, `underpaid`, `change_without_cash`,
`method_unavailable`, `refund_exceeds_method`, `refund_split_mismatch`, `insufficient_cash`, `account_not_allowed`,
`other_branch`, `order_conflict`, `session_mismatch`, `sold_outside_session`, `sold_too_long_ago`, `priced_at_forbidden` (B4),
`reference_taken` (B5), `till_account_mismatch`,
`dependency_unavailable`; sales', stock's and books' codes pass through (`insufficient_stock`, `price_changed`,
`returns_disabled`, `exceeds_remaining`, …).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Branches` | consumes (stock) | the register's branch and default warehouse; the receipt's seller block |
| `contracts.Inventory`, `contracts.Catalog` | consumes (stock) | availability at the register's warehouse (oversell); which products are stock-tracked |
| `contracts.CatalogFeed` | consumes (stock; new with B4, implemented by the Catalog port and type-asserted) | the till's catalogue: products changed since a sync, their quote at the register's branch (`BranchID`, B7) and the warehouse's availability, the stock that moved, whether pricing changed (a branch price of the register's branch and a switch of branch pricing included) |
| `contracts.CounterPricing` | consumes (sales; new with B4) | the workspace's pricing terms, sent with the catalogue so the app prices offline exactly as sales will |
| `contracts.Orders` | consumes (sales) | `CreateOrder` (channel `pos`, `source.pos_sale_id`, `allow_negative_stock`, `priced_at`), `RecordPayment`, `Transition`, `GetOrder`, `QuoteOrder` (seed) |
| `contracts.OrderReturns` | consumes (sales; new with B3) | `ReturnAtCounter`: a return received and refunded in one step |
| `contracts.Invoicing`, `contracts.Ledger`, `contracts.PaymentRefunds` | consumes (books) | the payments (`RecordPayment`, with the TrxID or approval code as `StatementRef`, B5), the card terminal's account (`EnsureAccount`), the variance and cash movements (`Post`), refunds (`RefundRecordedPayment`); the cash method's account through `contracts.MethodAccounts` (optional, implemented by the Invoicing port: the till's account must be it, §3) |
| `contracts.PaymentStatements` | consumes (books; new with B5, optional) | `StatementMatches`: which of the day's non-cash receipts a line of the merchant's own statement was matched to (the POS day) |
| `contracts.Contacts` | consumes (crm) | `FindByPhone` for the customer lookup |
| `contracts.Workspace` | consumes (identity) | the currency and the seller's name |

pos provides **`contracts.POSDays`** (B5): `POSDay(date, branch)`, the POS day of §3.1 for ops' tenant page
(`GET /ops/v1/tenants/{id}/pos/day`, audited with the operator's reason). The same port implements the
**`contracts.UsageCounter`** extension (B9, `usage.go`): billing's warn-first `pos_outlets` limit is the branches with
at least one register not archived — an outlet is a shop, not a till — against ERP Pro's one included outlet plus the
outlets bought ([billing.md §3.11.8](billing.md)); nothing is refused. Every port pos consumes is resolved at call
time; without stock, sales or books a sale is refused with 503 `dependency_unavailable` and Health reports degraded.

## 7. Events

| Event | Meaning |
|---|---|
| `pos.sale.recorded` | a counter sale was recorded (published once, in the sale's transaction; a replay publishes nothing); `late: true` when it was synced after its session closed (the session's cash was restated) |
| `pos.session.closed` | a session was counted and closed, with its expected and counted cash and the variance |
| `pos.session.restated` | a late sale restated a closed session: its expected cash and variance now (superseding the figures of `pos.session.closed`) |

Payloads: [event catalog](../event-catalog.md) §3.19 only. Neither carries the customer's name or phone. pos consumes
nothing; what a sale causes downstream — books' invoice, COGS and payment allocation, stock's moves, pulse's profit,
crm's purchase history — runs on sales', stock's and books' own events. shield books no courier for a counter sale
(`sales.order.ready_for_dispatch` with `source.pos_sale_id`), and closer sends no chat order update for one.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `walk_in_name` | setting | "Walk-in customer" | the customer name of a sale naming nobody | 1-80 characters |
| `till_account_code` | setting | `1101` | the till's books account: the variance, posted cash movements and late-sale corrections | must be books' account of the cash method (books `payment_method_accounts.cash`): while they differ nothing is posted against the till (409 `till_account_mismatch`, a session does not open); change both together |
| `card_terminal_account_code` | setting | `1154` | where card-terminal payments wait for the acquirer's settlement; created when it is the default and missing | another code must exist in the chart |
| `variance_account_code` | setting | `6990` | where cash over and short is posted | an expense or income account |
| `cash_transfer_account_codes` | setting | `1102`, `1110`, `1111` | the accounts a posted cash movement may move cash to (out) or from (in) besides an expense (out only) | cash and bank accounts only: anything listed here can be posted against the till by whoever holds `pos.session.manage` |
| `max_clock_skew_minutes` | setting | 10 | how far ahead a till's `sold_at` may be | 0-1440 |
| `max_offline_hours` | setting | 72 | how old a till's sale may be when it reaches the server (`sold_at`, and a manager's `priced_at`): older is 422 `sold_too_long_ago`, held on the till for the manager | 1-720; longer lets a replay restate an older closed session and take an older price |
| `pos.nagad_counter` | flag | off | `merchant_nagad` is accepted at a register that lists it | keep off until decision 3 (D-1679, D-1120) |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: `db` ok and the ports a sale needs (`branches`, `orders`, `invoicing`, `inventory`, `catalog`) present; degraded names the missing one. Metrics `pos_sales_recorded_total`, `pos_sessions_closed_total{variance="short"}` |
| What are the usual failure modes? | 409 `no_open_session`: open one (or the manager closed it). 422 `insufficient_stock` at the counter: receive the stock, or set `allow_negative` on the register and follow the oversold sales in the session report. 422 `price_changed`: the till's catalogue is stale (refresh it, B4). A till that times out sends the sale again with the same `client_id`: answered 200 `replayed`, never sold twice |
| What does the kill switch do here? | `/v1/pos` answers 503 `module_killed`; sales, stock and books keep running; tills keep their queue (B4) and replay it after the release |
| How do I replay or repair? | A sale is one transaction: it exists whole or not at all. A stuck open session: count the till and close it. A wrong variance: post a correcting manual entry in books (the variance entry is idempotent per session) |
| How do I reconcile a day? | `GET /v1/pos/day?date=` (or the ops tenant page's POS day): `reconciled` false means the counter's own records disagree (a defect: report it). Receipts `awaiting` a statement are matched once the merchant imports their bKash statement (account 1150) or the acquirer's settlement report (1154) in books with `auto_match`, then reconciles the payout and fee lines with the bank 1110 and fees 6310 ([runbook §2.1](../../runbooks/pos.md)) |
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
revenue, equity or receivables. The customer lookup takes the phone in the body (no phone in access logs). The POS app (§12) keeps the register's catalogue, the member's
name and permissions and the queue of unsent sales in that browser's IndexedDB; a queued sale holds the customer's phone or name
only when the cashier typed one, and leaves the device once sent (the till keeps the receipt of its last 100 sales for reprints).
The console's `Permissions-Policy` allows the camera and WebUSB for its own origin only, for the till's barcode scanning
and its receipt printer (B4); printer bytes go from the page to the device, never through Owletly. A late replay is bounded
by `max_offline_hours`, an earlier price than the sale's own instant is the branch manager's alone, and a back-dated sale
of anyone else is never cheaper than now (§3). STRIDE: [security.md](../security.md) (POS rows with track B9).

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
accounts, the report, the variance posting and the event), `TestCatalogueSync` (a full sync in pages, the delta of the stock a
sale moved, a price event turning a delta into a full sync, the branch scope; B4), `TestOfflineSaleReplay` (the register's
bKash number and QR, receipt paper and footer; an offline sale replayed after its shift closed lands in it as late with the
session restated and the till account holding its cash once, priced as it was sold; refused outside its session or naming
another register's; B4), `TestOfflineReplayBounds` (B4 review: `sold_too_long_ago` past `max_offline_hours` and the setting,
a recorded sale still answered, `priced_at` refused to a cashier, after `sold_at` or past the bound and honoured for the
owner and for the branch's own scoped branch manager, refused to another branch's manager by the branch scope, a manager's sale
without `priced_at` priced now, the provisional number kept, on the receipt and found by `?number=`), `TestPosBranchScope` (cashier and branch manager of CTG
against MAIN; the cashier cannot change a register, moves cash and closes), `TestPosRowLevelSecurity`,
`TestPosSeedDemoIsIdempotent`; B5: `TestPosDayReconcilesTheSeededDay` (the demo's seeded day with a cash, a bKash and a card
sale reconciles; the bKash statement and the acquirer's report confirm both receipts and settle 1150 and 1154; ops' port
answers the same day; an empty day; a bad date), `TestCounterReceiptsMatchTheMerchantStatement` (two equal bKash receipts
told apart by their TrxIDs, `reference_taken` across registers and within a sale with nothing written, a card approval
code repeating, the replay still answered, a return by bKash keeping the day reconciled, the cashier's branch scope),
`TestNagadCounterRecordingIsBehindItsFlag`, unit `TestAggregateDay`, `TestStatementMatchedInBatches` and `TestPosCallsNoPaymentAPI`; books
`TestScoreMatchStatementRef`, `TestStatementRefMatchesCounterReceipts`; ops `TestOpsTenantPOSDay`. Also stock `TestReserveAllowNegativePerReservation` and `TestCatalogFeed` (B4), sales `TestCounterReturnLines`,
`TestCounterSalesThroughThePort` (approved at confirmation in every verification mode) and
`TestCounterPricingTermsAndPricedAt` (B4), shield `TestCounterSalesAreNeverBooked` (nor assessed). B9:
`TestReceiptKeepsTheSellerItWasSoldUnder` (without a printed block: a reprint after the branch's BIN, name and address
changed shows the seller as recorded, a sale rung up before the BIN stays a cash memo, a sale without a seller block reads
the branch now), `TestReceiptKeepsTheSellerTheTillPrinted` (B9 review: a cash memo printed offline and synced after the
BIN was added reprints as that cash memo and is flagged `seller_differs`, a replay keeps the first block, a till that
refreshed its copy prints the VAT invoice unflagged, a branch whose address has spaces or a 320-rune field does not flag a
current till's sale, the manager's list and the audit entry; and, in `TestReceiptKeepsTheSellerItWasSoldUnder`, a reprint
with identity failing keeps the BIN), unit `TestSoldSeller` (compared cleaned),
`TestPOSOutletsCounted` (two registers of a branch are one outlet, an archived register's branch none, another workspace's
none, other keys not counted); billing `TestTierEntitlementsCountPOSOutlets`, `TestUsageCountersWarnFirst` and
`modules/all` `TestUsageCountersOnTheRealModules`. Phase 3b follow-ups: `TestBackdatedSaleIsNeverCheaperThanNow` (a cashier's sale stated as sold during an ended flash price is
priced now — refused `price_changed` with the old price shown, into the open session and a closed one, nothing restated —,
the manager's keeps its `sold_at`, a price that fell since keeps the `sold_at` price), `TestTillAccountIsBooksCashAccount`,
the restatement event in `TestOfflineSaleReplay`, `by_method` counts in `TestCounterReturnAndSessionClose`; sales
`TestCounterPricingTermsAndPricedAt` (the quote priced at `PricedAt` as the order is). The app's tests are §12. Run:
`go test -p 1 ./internal/modules/pos/...`.

## 12. The POS app (track B4)

The point of sale is the console's `/pos` route tree (`apps/console/src/pos`): full-screen, keyboard-first, outside the
console's frame (no sidebar), on the console's sign-in, API client and design system, so no second web app is built, deployed
or secured. Runbook: [`runbooks/pos.md`](../../runbooks/pos.md). Screens: the register picker (the registers of my branches,
the active branch's when one is chosen; number keys open them), registers set-up (`/pos/setup`, `pos.register.manage`), and per
register (`/pos/r/{id}`) open a session, sell, returns, the session report with cash in and out, close, and the manager's view.

| Concern | How |
|---|---|
| Runs on | Chrome on Android, tablets and computers (D-1680); installable from the console's web manifest (its "Point of sale" shortcut opens `/pos`) |
| Language | Bangla and English (`src/pos/lib/i18n.ts`): বাংলা / English on the register picker and the till's bar, remembered on the device; every screen, the receipt and the printed receipt follow it (the page's `lang`, the Bengali font); product names show their Bangla name too. Money keeps Latin digits; counts in Bangla sentences use Bangla digits |
| Offline shell | `vite-plugin-pwa` (added to the console for B4) generates a Workbox service worker that precaches `index.html`, the styles, the icons and only the scripts the `/pos` tree needs (`src/pos/precache.ts` picks them from the bundle, the dynamic imports of POS chunks too, such as the zxing reader: not the whole console); other assets are cached as they are used. The worker answers **navigations under `/pos` only** (`navigateFallbackAllowlist`, no directory index): every other console page loads `index.html` from the network, so a deploy reaches it at once. A new version waits; it takes over when the POS app starts and finds one waiting (nothing is rung up yet) or when "Update now" is pressed (the register picker, the till's bar), never by itself mid-sale; the till looks for one hourly. A chunk of an older version that is gone after a deploy reloads the page once (`src/app/chunkRecovery.ts`, the whole console). API calls are never cached; the shareable demo registers none. Hosting notes: [web-hosting.md §6](../../runbooks/web-hosting.md) |
| Sign-in | The console's session (a token that runs out after identity's `session_ttl_hours`, 12 by default, with no refresh). While online the till renews it once a tenth of its life has passed (`src/pos/lib/signin.ts`: identity's switch-tenant to its own workspace, every 5 minutes and on reconnecting; the server re-checks the member as at every switch), so a till that is online now and then stays signed in and one that goes offline has nearly the whole session ahead. A sign-in that runs out while the till is offline does not stop it (`RequireTillAuth`): it keeps selling into its queue, the bar says so, for up to 72 hours after the expiry; online again, the sign-in page says the till's sign-in expired and the queue is sent once the cashier signs in. The till marks the moment the SDK's auth store stops counting the session as signed in (`AuthStore.endsAt`: the expiry less the store's 30 s skew), since the store drops the session on whatever reads it inside that window; a session that ends at the mark ran out. A sign-out (or a refusal) before the mark is never a lapse: the till goes to the sign-in page, offline too (BUG-1333) |
| The till's data | IndexedDB `owletly-pos` (`src/pos/lib/db.ts`): the register, its branch (the receipt's seller block), the open session, the member (name, permissions), the catalogue with its meta (`as_of`, the pricing terms, `max_offline_hours`), the queue and the device's tag, keyed by register so one device can serve several. `PosStore.update` reads and writes a value in one transaction (atomic across the till's tabs) |
| Catalogue | `GET /registers/{id}/catalogue`: a full sync first, once a day and when a held price's `valid_until` has passed, otherwise a delta from the last `as_of` (`src/pos/lib/catalogue.ts`); the server lags `as_of` by two minutes so a write in flight is fetched again, never missed. What synced sales took is a ledger beside the server's figures (`<register>:taken`), not written into them: a sync drops from it only the sales answered before the sync began, so a sync racing the queue's replay never overstates the stock (at worst it understates it until the next sync) |
| Pricing offline | `src/pos/lib/pricing.ts` is sales' `computePricing` in TypeScript (BigInt; the order discount allocated by largest remainder; VAT inclusive or not; the regime's rounding), with the rate sales applies per item and the workspace's terms from the catalogue; `tender.ts` is the server's `settle` (change from cash only) |
| The sale | Search by name (English or Bangla), SKU, barcode or live code; `3*` before a code adds three; quantities, line and sale discounts; the totals with the VAT split by rate when the branch has a BIN; F2 search, F4 discount, F8 clear, F9 pay |
| Payments | Cash with change and quick notes; the merchant's own bKash QR (drawn from `bkash_qr_payload`) and merchant number, the TrxID required; the merchant's own card terminal, the approval code required; split payments; an optional customer phone looked up through crm: the contact found goes with the sale (its `contact_id` and name on the receipt) only while the phone is still the number looked up, so a cashier who types another number without "Find" sends that phone alone, and a lookup answered after the number changed is ignored (record-only: D-587, D-1679) |
| The queue | Every sale is queued first (`src/pos/lib/queue.ts`) with its `client_id`, `session_id`, `sold_at` and `provisional_number`, under a sequence taken atomically (`PosStore.update`), then sent at once when online; offline it waits and is replayed **in order** on reconnect, every minute and on "Sync now". No answer, 401, 408, 429 or 5xx stops the replay there (the order is kept); any other refusal **holds** the sale for the manager and the replay goes on. The bar warns once the oldest waiting sale is half of `max_offline_hours` old |
| Oversell | The till counts the last synced availability less the ledger of synced sales and what the queue still sends (`oversell.ts`): past it, a register without `allow_negative` refuses the sale; with it, the cashier confirms and the queued sale carries the flag; the server flags it `oversold` too. Never silently accepted (D-1680) |
| Manager | Held sales with the server's code: send again; ring up again in the open session (its time becomes now, its note keeps when it was sold; a branch manager rings it up **at the price paid**, `priced_at` = when it was sold, so a price changed since does not refuse it again after the customer has a receipt at the old price; a cashier's re-ring is priced now); or give up by hand. The till's sales past the stock; what waits to be sent; the server's `?oversold=true`, `?late=true` and `?seller_differs=true` lists |
| Barcodes | A keyboard-wedge scanner first (`barcode.ts`: a burst of keys a few ms apart ended by Enter, caught outside text fields too); then the camera: the browser's `BarcodeDetector` where it reads the till's formats (Chrome on Android), **zxing** everywhere else (`lib/zxing.ts`, `@zxing/library`, pure JavaScript, loaded when the camera first opens and precached: desktop Chrome, Firefox, Safari, Windows tablets). The console's `Permissions-Policy` allows `camera=(self)` (web-hosting.md §1). Without a camera the button is not shown and the code is typed |
| Receipt | `ReceiptView`: 58 or 80 mm (the register's paper), black on white; a Mushak-6.3 VAT invoice when the branch has a BIN (seller name, address, BIN, number and time, each item with its VAT rate and VAT, the split by rate, the total; D-1689), a cash memo otherwise; "Owletly" only as the register's optional footer (D-1081). Offline it is composed on the till with a **provisional number** `<code>-P<device>-00001` (the register's code, the device's four-character tag, the queue's sequence: two devices of one register never print the same one); the sale sends it, the server keeps it (`provisional_number`), the real receipt prints it beside its own number ("replaces the provisional receipt …") and `GET /sales?number=` and Returns find the sale by it, so a receipt the customer holds always leads to the sale in the books. A sale the server **refused** (held) has no receipt to print: the dialog says why and the manager settles it |
| Printing | Through the system print dialog (`window.print`, only the receipt shows; D-1680) by default. Second step: an **ESC/POS** thermal printer connected to the till directly (`lib/printer.ts`, `lib/escpos.ts`; the printer button of the till's bar): over **WebUSB** (Chrome remembers the printer and the till reconnects by itself; the console allows `usb=(self)`) or **Web Bluetooth** (BLE printers; "Reconnect" after a browser restart), printing at once with no dialog, the receipt laid out on the paper's 32 or 48 columns, text as ASCII and any line in Bangla drawn with the Bengali font as a raster image (GS v 0). The **cash drawer** plugged into the printer opens after a cash sale (ESC p, when the cashier turns it on) and from "Open the drawer"; a printer that does not answer falls back to the dialog. The choice is the device's (localStorage), not the register's |
| Returns, sessions, report | Online only: a return by receipt number (the provisional one too) with the quantities left to return and the refund the way the customer paid; open with the float; close only once the queue is sent (held sales warned); the report prints |

Tests (vitest, `apps/console/src/pos`): `pages/Sell.test.tsx` (the sale flow: search, wedge scan, `2*`, the totals and the VAT
split, the bKash QR and number, cash with change, the request with `session_id` and `sold_at`, the receipt and its print; the
oversell refusal; the confirmed, flagged and queued oversell offline with its provisional number; a refused sale held with no
receipt to print; two offline sales leaving in order on "Sync now"; the till in Bangla and back; the ESC/POS printer printing
without the dialog and the drawer opened after a cash sale; the warning before a waiting sale gets too old; the customer a
lookup found sent only while the phone is the number looked up), `pages/Manager.test.tsx` (a held sale rung up again: at the
price paid by a branch manager, priced now by a cashier and for a sale held as `sold_too_long_ago`), `lib/db.browser.test.ts`
(the IndexedDB store in a real Chromium, Playwright's own, skipped where it is not installed like the demo's walk test: the
tables, prefixes and key order, cloning and a reload; `update` never losing a write nor repeating a value under concurrent
updates in one tab and in two, where a get then a put does; a change that throws writing nothing),
`lib/signin.test.tsx` (the renewal through switch-tenant once due, a renewal that cannot be had keeping the token, a lapse
only by running out, the gate keeping a lapsed till selling offline and sending it to the sign-in page with the reason
once online, a signed-out till to the sign-in page offline too), `lib/queue.test.ts` (replay order, stop and resume, the server's dedupe, held sales and the manager's actions, one replay at a
time, provisional numbers by device and never twice under concurrent sales, the re-ring at the price paid),
`lib/catalogue.test.ts` (full and delta sync, search, the oversell count, a sync racing the replay never overstating),
`lib/pricing.test.ts` (sales' cases), `components/ReceiptView.test.tsx` (Mushak-6.3 fields, the provisional number and the one
a real receipt replaces, the cash memo, the footer, the paper, printing, Bangla labels), `lib/escpos.test.ts` (the commands,
raster bands, ASCII, the receipt's layout and columns, the drawer kick, Bangla lines drawn), `lib/printer.test.ts` (WebUSB
endpoint and pieces, BLE writes, connect once and come back, a failing printer dropped), `lib/zxing.test.ts` (an EAN-13 and
the bKash QR decoded, the native reader or zxing chosen), `lib/sw.test.ts` (a waiting version taking over at start, an update
waiting for the cashier, hourly checks), `lib/barcode.test.ts`, `precache.test.ts` (the shell, a POS chunk's dynamic imports,
`/pos` navigations only); `src/app/chunkRecovery.test.ts`; the SDK's `modules/pos.test.ts`.

## 13. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking (BUG-NNNN / issue / ADR) |
|---|---|---|---|
| A provisional receipt is a Mushak-6.3 VAT invoice under a serial the till makes (`<code>-P<device>-00001`); the books' receipt number comes when it syncs, and both are kept on the sale | whether the NBR accepts a provisional serial on a VAT invoice given offline is open (D-1689); until then the real receipt prints the provisional number it replaces | owlERP | [retail VAT research](../../legal/research/retail-vat-and-efd.md) Q18 |
| Receipt numbers are one unbroken series per register, never reset; no buyer address or BIN is taken at the counter; a counter return prints no credit note of its own (books issues it) | whether a counter VAT invoice must be numbered per fiscal year, carry the buyer's BIN above Tk 25,000 or print a Mushak-6.7 at the till is open; the product keeps its default until an adviser answers (D-1678) | owlERP | retail VAT research Q16, Q17, Q20 |
| No fiscal device (EFD / SDC) is supported, and owlERP POS is offered to outlets outside the NBR's EFD categories (D-1689) | the 2018 list of EFD business types covers most retail formats; an outlet that has an NBR device keeps it. An adapter behind a port with a simulator is sized at 8-10 days if integration is confirmed | owlERP / founders | retail VAT research §5, Q1 to Q12 |
| Web Bluetooth forgets the printer when Chrome restarts unless the browser keeps it (getDevices) | the cashier presses the bar's printer button and "Reconnect" once a day; receipts print through the dialog until then | owlERP | — |
| A Bangla line on an ESC/POS printer is drawn with the page's Bengali font; offline, the web font may not be loaded | the device's own Bengali font is used (Android has Noto Sans Bengali); on a device without one the line prints in the fallback font | owlERP | — |
| Silent printing through the system dialog (no dialog at all) is Chrome's kiosk mode, not the app's | a till that prints through the dialog confirms each receipt; ESC/POS printers print at once | owlERP | — |
| Returns, opening and closing a session and cash in and out need the network | a till that is offline sells but cannot take a sale back | owlERP | — |
| An offline sale is priced at its `sold_at`, but a list price changed in between (not an event) still refuses it (`price_changed`), and a cashier's till replaying a sale whose price has risen since (a flash price that ended while it was offline) is refused too (a back-dated sale is never cheaper than now, BUG-1343) | the branch manager rings it up again at the price paid (§12); a till synced within a flash price's run never meets it | owlERP | — |
| A sale older than `max_offline_hours` is refused even when the till was honestly offline that long | the manager rings it up again in the open session (at today's price: `priced_at` has the same bound) | owlERP | — |
| The till's queue lives in the browser's IndexedDB | clearing the site data of a till with sales waiting loses them (the bar says "N to sync"; runbook §3) | owlERP | — |
| A wallet or card receipt is confirmed only once the merchant imports their own statement in books (no bKash or acquirer API, D-587) | until then the POS day lists it as awaiting and 1150 / 1154 hold it; a receipt recorded without a matching statement line (a typed-wrong TrxID) stays awaiting and is matched by hand | owlERP | — |
| Only receipts are followed to a statement: a wallet or card refund paid back at the counter has no `confirmed` / `awaiting` state in the POS day | the outbound bKash or card refund line on the merchant's statement is reconciled by hand with its ledger line on 1150 / 1154 (runbook §2.1); the day's figures still count the refund | owlERP | reported with the B5 review |
| A card approval code is not checked for reuse (it repeats across days and terminals) | a card sale recorded twice under one code is caught by the settlement report (one line, two receipts), not at the counter | owlERP | — |
| The POS day counts a session in the day it opened | a shift left open over several days reports all its sales in its first day | owlERP | — |
| Returns only at a register of the selling branch; a refund only by the methods the sale was paid with | a customer who paid by card is refunded to the card terminal, not in cash | owlERP | — |
| Branch prices and promotions (stock B7) apply only while `stock.branch_pricing` is on (a beta flag, off by default) | with it off every counter sale takes the workspace's price; a switch either way makes every till's next delta a full sync (stock's `pricing_state`), so no held sale is refused for it | owlERP | beta flag |
| The v2 POS outlet add-on (`pos_outlet`, per outlet; product "owlERP POS outlets") stays coming soon although outlets are counted since B9 (`pos_outlets`, warn-first) | owlERP POS is sold as the v1 module (no outlet limit) and with ERP Pro's entitlement ("One POS outlet included"); a workspace over its outlets is warned, never refused; extra outlets go on sale when the founders put the add-on on sale | billing | founders |
| A sale recorded before track B9 has no seller block (`seller` NULL) | its receipt still reads the branch's BIN and address at print time, so a reprint after a change shows the branch as it is now | owlERP | B9 (migration 0007) |
| The server cannot check a printed seller block against the branch's past (stock keeps no history of a branch's BIN or address) | a block that is not the branch now is kept as printed and flagged `seller_differs`; the manager compares it with the branch's change in the audit log (`stock.branch.updated`), so a cashier's forged block is visible, not prevented (security.md §2.1.3) | owlERP | B9 review |
| Nothing consumes `pos.sale.recorded`'s oversold or late flags (no notification), and `seller_differs` is not in the event | the manager reads the app's Manager view, the session report or `GET /sales?oversold=true` / `?late=true` / `?seller_differs=true` | owlERP | — |
| A till offline for longer than its session (12 hours by default) comes back signed out (the token cannot be renewed once it has run out) | it keeps selling offline meanwhile, and the cashier signs in again to send the queue, which survives in IndexedDB (§12 Sign-in) | owlERP | BUG-1333 |

## 14. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-25 | Created: registers, sessions, idempotent counter sales through the Orders port, record-only payments, counter returns, cash movements, the session report, the receipt and the demo seed (public beta track B3) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Review of B3: `pos.session.manage` (open, cash, close) replaces `pos.session.close`, the cashier loses `pos.register.manage`; a split sale is refunded across its methods (`refunds`, `refund_method: split`, migration 0003) and a cash refund is bounded by the till; posted cash movements reach expense and cash transfer accounts only; oversold is decided after the reservation (concurrency-safe) and listed by `?oversold`; counter sales skip verification in every mode; the customer lookup is `POST /customers/lookup` | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | The POS app (track B4, §12): the `/pos` route tree in the console with the precached shell, the till's IndexedDB catalogue synced by `updated_since` (`GET /registers/{id}/catalogue`, stock's `CatalogFeed`, sales' `CounterPricing`), the offline queue replayed in order, the oversell flag, barcodes and the printable receipt; a sale names its session (`session_id`, `sold_at` within it: `session_mismatch`, `sold_outside_session`) and a late one restates its closed session (migration 0004, `late`, `?late`); counter sales priced at `sold_at` (`priced_at`); the register's bKash number and QR, receipt paper and footer | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Review of B4: the zxing camera fallback, ESC/POS over WebUSB and Web Bluetooth with the cash-drawer kick (the console allows `usb=(self)`), the app in Bangla and English; the service worker answers `/pos` navigations only, a waiting version takes over at the app's start, and a gone chunk reloads once; a replay is bounded by `max_offline_hours` (`sold_too_long_ago`) and an earlier price (`priced_at`) is the branch manager's; the till's provisional receipt number is kept with the sale (migration 0005, `?number=`, on the receipt), a refused sale prints no receipt; the stock taken by synced sales is a ledger beside the server's figures; receipt numbers are taken atomically | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Second review of B4: the customer a phone lookup found goes with the sale only while the phone is the number looked up; tests of the IndexedDB store in a real browser (`db.browser.test.ts`), of the manager's re-ring and of `priced_at` for a scoped branch manager; back-dating within an open session recorded as open (§13) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Counter payments end to end (track B5, §3.1): the TrxID or approval code is the books payment's statement reference, so the merchant's bKash statement and the acquirer's settlement report settle 1150 and 1154 line by line; a wallet TrxID is recorded once (`reference_taken`, migration 0006); the POS day (`GET /v1/pos/day`, `contracts.POSDays` for ops' tenant page) reconciles till cash + recorded receipts against the sales and shows what awaits a statement; Nagad tested behind its flag; the seed adds a card sale; a test asserts the package calls no payment API | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Review of B5: a wallet TrxID is locked for the sale's transaction, so concurrent replays record it once; a sale held for `reference_taken` offers only Give up in the app (a resend repeats the TrxID); the matcher also finds a reference joined by `- . _` (`TrxID-9KJ2M4X7Q1`); refunds are not followed to a statement (§13) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Track B9: the sale keeps the receipt's seller block as it was rung up (`pos.sales.seller`, migration 0007), so a reprint after the branch's BIN, name or address changed is the invoice the customer was given; POS outlets are counted for billing's warn-first `pos_outlets` limit (`contracts.UsageCounter` on the POSDays port, `usage.go`); the retail VAT and fiscal-device research (B8) linked from §3 and §13 | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Review of B9: the seller kept is the one on the customer's receipt — the till sends the seller block it printed (`seller`), so an offline cash memo synced after the branch registered never reprints as a VAT invoice; a block that is not the branch at recording flags the sale `seller_differs` for the manager (`?seller_differs=true`, the Manager view; migration 0007 gains the column before its first release), the two blocks compared cleaned so a branch's address typed with spaces never flags a current till, and a reprint without a kept block keeps the BIN when identity fails; POS outlets are never "near" their limit (billing) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-25 | Phase 3b follow-ups: a back-dated sale of anyone without `pos.register.manage` is never cheaper than now (`backdatedPrice`, sales' quote priced at `PricedAt`; BUG-1343, BUG-1337); the till's account must be books' cash account (`till_account_mismatch`, books' `MethodAccounts`; BUG-1320); `pos.session.restated` after a late sale (BUG-1334); the session report's `by_method` counts payments and refunds apart (BUG-1345); the POS day asks books in batches of 5000 (BUG-1354); the till renews its sign-in while online and keeps selling offline once it ran out (BUG-1333); the payment dialog's lookup message follows the number (BUG-1344) | [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
