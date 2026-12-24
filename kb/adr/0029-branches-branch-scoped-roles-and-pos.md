---
status: "accepted"
date: 2026-12-25
accepted: 2026-12-25
decision-makers: ["Platform architect", "owlERP lead"]
consulted: ["Product (decisions 3, 4 and 13 of the beta plan)", "Billing lead", "Security reviewer"]
informed: ["All engineers", "Support"]
supersedes: []
superseded-by: ""
tags: [branches, rbac, pos, counter-sales, offline, payments, record-only, mushak, public-beta]
---

# ADR-0029: Branches as a dimension, branch-scoped roles and owlERP POS as a sales channel

> **Accepted 2026-12-25** with the public beta's track B (beta plan B1-B3). It records the architecture of three
> decisions the product already took — D-1679 (counter payments are record-only), D-1680 (the offline rule) and
> D-1689 (no fiscal device) — and adds the 19th module, `pos`.

## Context and Problem Statement

Bangladeshi retailers that sell online also run one to five outlets. Until the beta a workspace had one implicit
location: orders, stock moves and journal lines had no notion of *where*, every member saw everything, and the billing
catalogue sold "branches and warehouses" and a POS that did not exist. Three things were needed at once: a branch
dimension every module can carry without reading stock's tables; staff who see and work only their branch (a cashier,
a branch manager); and a point of sale that rings up counter sales without becoming a second order system, keeps
selling when the network drops (D-1680) and never touches the merchant's money (D-587).

## Decision Drivers

* Contract §4: no module reads another's schema; cross-module facts travel through ports and events.
* One order system: stock, COGS, revenue and VAT must post for a counter sale exactly as for any order.
* D-587 / D-1679: Owletly never initiates, holds or settles a counter payment; Nagad stays off (D-1120).
* D-1680: offline sales replay in order; an oversell past the last synced stock is flagged, never silently accepted.
* D-1689: no fiscal device; receipts carry the Mushak-6.3 fields.

## Considered Options

* **A. Branch dimension owned by stock, scope in the platform, POS as a sales channel** (chosen).
* B. Branches as separate workspaces (one tenant per outlet): breaks one stock pool, one ledger and one customer base.
* C. A POS module with its own orders, stock and postings: duplicates sales and books and lets the two disagree.

## Decision Outcome

Chosen option: **A**.

1. **Branches (B1).** `stock.branches` owns the dimension (contracts.Branches). Every workspace has exactly one default
   branch under a deterministic id (`contracts.DefaultBranchID`, `platform.default_branch_id`), so books, sales and pulse
   stamp `branch_id` on their rows — orders, operations, journal lines — and backfill history without calling stock.
   Each branch has one default warehouse; every warehouse belongs to a branch.
2. **Branch-scoped roles (B2).** `identity.membership_branches` narrows a membership (none = every branch); the roles
   `cashier` and `branch_manager`; owners and admins are never narrowed. The platform helper `httpx.BranchScope` is the
   one rule every branch-aware list (Narrow), read and write (Check), single-branch report (One) and company-wide figure
   (RequireUnscoped) applies; refusals are 403 `branch_forbidden`.
3. **owlERP POS (B3, module `pos`, suite tier, product `erp`).** A counter sale **is a sales order**: `pos` calls
   `Orders.CreateOrder` with channel `pos` and `source.pos_sale_id`, the register's branch and the register's warehouse
   on every line, then walks the order to delivered through `Orders.Transition`. Sales treats such a *counter sale* as
   handed over at the counter (no delivery charge, no address or phone required, approved at confirmation whatever
   `verification_mode` says); shield neither assesses it nor books a courier for it.
   Counter payments are **recorded** against the till and the order — `Orders.RecordPayment` and
   `Invoicing.RecordPayment` under one method and reference — never initiated (D-1679). Returns go through sales'
   returns (`contracts.OrderReturns`, new) and the till's refund through books' `PaymentRefunds`, the way the customer
   paid (a sale taken by several methods is paid back by each, up to what each took). A session's cash variance is
   posted at the close; a cash movement is posted only to an expense or a configured cash transfer account. Keys:
   `pos.read`, `pos.sell`, `pos.return`, `pos.register.manage`, `pos.session.manage`; the cashier holds all but
   `pos.register.manage`, the branch manager all.
4. **The offline rule (D-1680).** A sale is idempotent on the till's `client_id` per register: whatever the till sends
   again answers the first sale, in one transaction that either records the whole sale or nothing, so a queue can be
   replayed in order. A register may sell past its stock (`allow_negative`, carried to stock as
   `ReserveRequest.AllowNegative` for that reservation only); such a sale is stored **oversold** — decided once the
   reservation holds the warehouse's stock locked, so concurrent registers cannot slip past the flag — and flagged in
   its event, the session report and `GET /v1/pos/sales?oversold=true` for the manager. A register that does not is
   refused before anything is written.
   **Added with the POS app (B4, 2026-12-25).** A sale names the session it was rung up in (`session_id`) and its
   `sold_at` must fall within that session: a sale replayed after its shift was counted and closed is recorded in that
   session as *late* — its expected cash and variance restated, a correcting entry giving back the over the close posted
   — and never in the session open now; outside its session's time it is refused (422 `sold_outside_session`) and the
   till holds it for the manager, who rings it up again in the open session. A counter sale is priced as of its
   `sold_at` (sales' `PricedAt`). The till queues every sale before sending it, replays the queue in order, stops at an
   unreachable server and holds what the server refuses, and counts its last synced stock less what it queued, so an
   oversell is refused or, on an `allow_negative` register, confirmed by the cashier and flagged
   ([modules/pos.md](../architecture/modules/pos.md) §3, §12). The review of B4 bounded the replay: a sale older than
   the pos setting `max_offline_hours` (72) is refused (`sold_too_long_ago`), so a replay cannot restate a long-closed
   session nor reach a long-ended price, and pricing a sale at an instant before its own (`priced_at`: a held sale rung
   up again at the price the customer paid) is the branch manager's alone (`pos.register.manage`).
5. **Receipts (D-1689).** The receipt carries the Mushak-6.3 fields (seller, address, BIN, number, time, items, VAT
   split) whenever the branch has a BIN; no fiscal-device port is built until the question pack is answered (B8). A
   receipt given offline carries the till's provisional number (`<code>-P<device>-00001`), which the sale keeps and its
   real receipt prints beside its own (B4 review); whether that serial is acceptable on an offline VAT invoice is one of
   B8's questions.

### Consequences

* Good, because one order, one stock and one ledger serve every channel: pulse, books and crm see counter sales with
  no code of their own, and a branch filter works everywhere.
* Good, because the till can retry or replay without double-selling, and no counter flow can move money.
* Bad, because a counter sale runs the whole order path (reservation, three transitions, two payment records) in one
  transaction: slower than a dedicated till ledger, acceptable at counter volumes.
* Bad, because the counter-sale rules live in sales (`source.pos_sale_id`), a second channel-specific branch next to
  marketplace imports.
* Neutral: card and wallet receipts sit on the merchant's wallet and card-terminal accounts until books settles them
  from the merchant's own statement imports (B5: the TrxID or approval code the cashier recorded is the books payment's
  statement reference, which the statement matcher scores; the POS day reconciles till cash plus the recorded receipts
  against the sales; [pos.md §3.1](../architecture/modules/pos.md)).

### Confirmation

`services/core/internal/modules/pos/pos_integration_test.go` (the order, stock and books effects of a sale, the replay,
oversell, returns, the close, branch scope, RLS), `httpx` branch-scope tests, `kb_contract_test.go` (the 19 modules). With B4:
`app_integration_test.go` (the catalogue sync, the offline replay and the late restatement) and the app's vitest suite
(`apps/console/src/pos`: the sale flow, the receipt, the queue's replay order, the oversell flag). With B5:
`payments_integration_test.go` (the seeded day reconciled and its statements matched, TrxIDs telling equal receipts apart and
recorded once, no payment attempt, Nagad behind its flag) and `imports_test.go` (the pos package imports no payment or wallet
integration and calls no provider).

## More Information

Module doc: [modules/pos.md](../architecture/modules/pos.md); stock's branches: [modules/stock.md](../architecture/modules/stock.md);
roles: [modules/identity.md](../architecture/modules/identity.md); plan: [beta-plan.md](../product/beta-plan.md) track B.
The POS web app (B4), the counter-payment screens (B5), branch transfers (B6) and branch prices (B7) build on this record.
