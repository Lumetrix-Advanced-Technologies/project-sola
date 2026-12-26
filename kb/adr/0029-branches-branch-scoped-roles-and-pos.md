---
status: "accepted"
date: 2026-12-25
accepted: 2026-12-25
decision-makers: ["Platform architect", "owlERP lead"]
consulted: ["Product (decisions 3, 4 and 13 of the beta plan)", "Billing lead", "Security reviewer"]
informed: ["All engineers", "Support"]
supersedes: []
superseded-by: ""
tags: [branches, rbac, pos, counter-sales, offline, payments, record-only, mushak, efd, public-beta]
---

# ADR-0029: Branches as a dimension, branch-scoped roles and owlERP POS as a sales channel

> **Accepted 2026-12-25** with the public beta's track B (beta plan B1-B9). It records the architecture of three
> decisions the product already took — D-1679 (counter payments are record-only), D-1680 (the offline rule) and
> D-1689 (no fiscal device) — and adds the 19th module, `pos`. Corrected before its first merge (KB README §4.1 rule 7)
> as tracks B4 to B9 landed on `feat/beta-pos`: the offline bounds, counter payments end to end, transfers, branch prices,
> the receipt's seller as the customer was given it and the POS outlet count.

## Context and Problem Statement

Bangladeshi retailers that sell online also run one to five outlets. Until the beta a workspace had one implicit
location: orders, stock moves and journal lines had no notion of *where*, every member saw everything, and the billing
catalogue sold "branches and warehouses" and a POS that did not exist. Three things were needed at once: a branch
dimension every module can carry without reading stock's tables; staff who see and work only their branch (a cashier,
a branch manager); and a point of sale that rings up counter sales without becoming a second order system, keeps
selling when the network drops (D-1680), never touches the merchant's money (D-587) and does not claim a fiscal
compliance nobody has confirmed (D-1689).

## Decision Drivers

* Contract §4: no module reads another's schema; cross-module facts travel through ports and events (D-048).
* One order system: stock, COGS, revenue and VAT must post for a counter sale exactly as for any order.
* Reports by branch must not join across schemas, and history must land on a branch without a data migration per module.
* Tenancy comes from the credential alone (contract §10); a branch limit may only narrow what RBAC allows.
* D-587 / D-1679: Owletly never initiates, holds or settles a counter payment; Nagad stays off (D-1120).
* D-1680: POS on Android, tablets and Chrome; offline sales replay in order; an oversell past the last synced stock is
  flagged, never silently accepted.
* D-1689: no fiscal device; receipts carry the Mushak-6.3 fields; POS is offered to outlets outside the NBR's EFD
  categories until an adviser answers.

## Considered Options

* **A. Branch dimension owned by stock, denormalised onto each module's rows, scope in the platform, POS as a sales
  channel** (chosen).
* B. Branches as separate workspaces (one tenant per outlet).
* C. A POS module with its own orders, stock and postings.
* D. Branch-level row-level security (a branch GUC beside the tenant one) instead of a scope helper.

## Decision Outcome

Chosen option: **A**.

1. **Branches (B1).** `stock.branches` owns the dimension (code, name, address, trade licence, optional BIN, phone,
   opening hours, time zone; `contracts.Branches`, events `stock.branch.created/updated`). Every workspace has exactly one
   default branch under a **deterministic id** — a UUID v3 of a fixed namespace and the tenant id, computed by
   `platform.default_branch_id(tenant_id)` in SQL (platform migration 0005) and by `contracts.DefaultBranchID` in Go —
   so books, sales and pulse, which migrate before stock and may not read its schema, backfill their history to that id
   and stock creates the branch under it. Each branch has one default warehouse; every warehouse belongs to a branch.
   **Denormalisation.** `branch_id` is a column of each module's own rows, never a cross-schema foreign key:
   `sales.orders` (stamped by the writing command: the named branch or the default), `stock.operations` (decided when
   the operation is planned: the named branch, else its warehouse's, else the default; `branch_mismatch` for a line in
   another branch's warehouse), `books.journal_entries` and `books.invoices` (the order's, the operation's, the origin's,
   else the default), `pulse.order_economics` (from the order's events). `books.journal_lines.branch_id` is the one column
   a **trigger** fills — the existing before-insert trigger that already copies the entry's company and date — because
   lines are immutable and reports read them without the header. Branch-to-branch **transfers** move goods source →
   `VIRTUAL/TRANSIT` → destination as ordinary double-entry operations (B6, flag `stock.branch_transfers`), and **branch
   prices and promotions** override a product's price at a branch in `QuotePrice` (B7, flag `stock.branch_pricing`;
   online channels pass no branch).
2. **Branch-scoped roles (B2).** `identity.membership_branches` narrows a membership (no rows = every branch) and
   `api_keys.branch_ids` a key (narrowed again by its creator's current branches on every use); the authenticator puts
   them on `Principal.BranchIDs`. The roles `cashier` and `branch_manager`; owners and admins are never narrowed. The
   platform helper **`httpx.BranchScope`** is the one rule every branch-aware surface applies: `Narrow` for lists (a
   requested `?branch_id` checked, none = the scope's branches; a scope with no branch is refused rather than answered
   empty), `Check` for every get and write (the row's branch, before anything changes), `One` for single-branch figures
   (the profit and loss, the pulse overview) and `RequireUnscoped` for figures with no branch form (the balance sheet, the
   trial balance) and for the workspace's knobs (opening a branch, moving the default, archiving one). Refusals are 403
   `branch_forbidden`. A new order is checked on its resolved branch (none named = the default branch) before anything is written, so a
   caller scoped away from the default branch must name one of theirs in `POST /sales/orders`. Jobs and event handlers have no
   principal and see every branch.
3. **owlERP POS (B3, module `pos`, suite tier, product `erp`).** A counter sale **is a sales order**: `pos` calls
   `Orders.CreateOrder` with channel `pos` and `source.pos_sale_id`, the register's branch and the register's warehouse
   on every line, then walks the order to delivered through `Orders.Transition`. Sales treats such a *counter sale* as
   handed over at the counter (no delivery charge, no address or phone required, approved at confirmation whatever
   `verification_mode` says); shield neither assesses it nor books a courier for it.
   Counter payments are **recorded** against the till and the order — `Orders.RecordPayment` and
   `Invoicing.RecordPayment` under one method and reference — never initiated (D-1679). The cashier shows the merchant's
   own bKash QR or merchant number, or takes the card on the merchant's own terminal, and records the TrxID or approval
   code, which becomes the books payment's statement reference: books settles the wallet (1150) and card (1154)
   receivables from the merchant's own statement imports, a wallet TrxID is recorded once per workspace, and the **POS
   day** (`contracts.POSDays`, B5) reconciles till cash plus recorded receipts against the sales. Nagad counter recording
   is built behind `pos.nagad_counter` (off). The pos package imports no payment or wallet integration.
   Returns go through sales' returns (`contracts.OrderReturns`) and the till's refund through books' `PaymentRefunds`, the
   way the customer paid. A session's cash variance is posted at the close; a cash movement is posted only to an expense or
   a configured cash transfer account. Keys: `pos.read`, `pos.sell`, `pos.return`, `pos.register.manage`,
   `pos.session.manage`; the cashier holds all but `pos.register.manage`, the branch manager all.
4. **The offline rule (D-1680).** A sale is idempotent on the till's `client_id` per register: whatever the till sends
   again answers the first sale, in one transaction that either records the whole sale or nothing, so a queue can be
   replayed in order. A register may sell past its stock (`allow_negative`, carried to stock as
   `ReserveRequest.AllowNegative` for that reservation only); such a sale is stored **oversold** — decided once the
   reservation holds the warehouse's stock locked, so concurrent registers cannot slip past the flag — and flagged in
   its event, the session report and `GET /v1/pos/sales?oversold=true` for the manager. A register that does not is
   refused before anything is written.
   The POS app (B4) is the console's `/pos` route tree with a service worker that answers `/pos` navigations only and an
   IndexedDB store. A sale names the session it was rung up in (`session_id`) and its `sold_at` must fall within that
   session: a sale replayed after its shift was counted and closed is recorded in that session as *late* — its expected
   cash and variance restated by a correcting entry — and never in the session open now; outside its session's time it
   is refused (422 `sold_outside_session`) and held for the manager. A counter sale is priced as of its `sold_at`. The
   till queues every sale before sending it, replays the queue in order, stops at an unreachable server and holds what the
   server refuses, and counts its last synced stock less what it queued, so an oversell is refused or, on an
   `allow_negative` register, confirmed by the cashier and flagged. A sale older than `max_offline_hours` (72) is refused
   (`sold_too_long_ago`), and pricing a sale at an earlier instant (`priced_at`) is the branch manager's alone.
5. **Receipts and the EFD position (D-1689).** The receipt carries the Mushak-6.3 fields (seller, address, BIN, number,
   time, items, VAT split) whenever the branch has a BIN, and is a cash memo otherwise. The till prints its own receipt
   before the server answers (online or offline) and sends the seller block it printed; the sale keeps it
   (`pos.sales.seller`, B9), so a reprint is the receipt the customer holds — an offline cash memo synced after the branch
   registered stays a cash memo. A printed block that is not the branch as read at recording is kept and flagged
   `seller_differs` for the manager, the oversell rule of D-1680 applied to the seller. A receipt given
   offline carries the till's provisional number (`<code>-P<device>-00001`), which the sale keeps and its real receipt
   prints beside its own. **No fiscal-device port is built**: whether the beta's outlets need an NBR EFD or SDC, how a
   merchant's own POS coexists with one, the form of a counter receipt below the BIN threshold and what a receipt must
   carry are the question pack of [`legal/research/retail-vat-and-efd.md`](../legal/research/retail-vat-and-efd.md)
   (B8). If an adviser confirms integration, an adapter of a new integration kind behind a port with a simulator
   (ADR-0012) is sized at 8-10 days there; until then POS is offered to outlets outside the EFD categories.
6. **Billing.** The legacy v1 module `pos` ("owlERP POS") is available and switches the `pos` module; ERP Pro includes
   one POS outlet. POS outlets are **counted** (B9) for the warn-first `pos_outlets` limit — branches with a register
   not archived, counted by pos through the `contracts.UsageCounter` extension of `POSDays`, against the outlets the
   tiers include plus the outlets bought; nothing is refused (D-1059). The v2 outlet add-on stays coming soon until the
   founders put it on sale.

### Consequences

* Good, because one order, one stock and one ledger serve every channel: pulse, books and crm see counter sales with
  no code of their own, and a branch filter works everywhere.
* Good, because the deterministic default branch id let five modules backfill history in their own migrations, in any
  order, without reading stock.
* Good, because the till can retry or replay without double-selling, and no counter flow can move money.
* Bad, because a counter sale runs the whole order path (reservation, three transitions, two payment records) in one
  transaction: slower than a dedicated till ledger, acceptable at counter volumes.
* Bad, because the counter-sale rules live in sales (`source.pos_sale_id`), a second channel-specific branch next to
  marketplace imports.
* Bad, because the branch scope is applied in code, surface by surface, not by the database: a new branch-aware
  surface that forgets `Check` or `Narrow` leaks within the tenant (never across tenants: RLS still holds). The
  `TestBranchScoped*Isolation` tests per module are the guard, and products, quants, purchase orders, invoices and crm
  stay workspace-wide for every reader.
* Bad, because an order-driven stock operation is reported under the warehouse it ships from: a sale of another
  branch's stock carries revenue in one branch and its cost of sales in the other (stock.md §3); transfers first are the
  way around it.
* Neutral: card and wallet receipts sit on the merchant's wallet and card-terminal accounts until books settles them
  from the merchant's own statement imports.
* Neutral: the receipt makes no fiscal claim beyond the Mushak-6.3 fields; the 2018 EFD categories cover most retail
  formats, so the market D-1689 leaves may be narrow until the question pack is answered (research §6).

### Confirmation

`services/core/internal/modules/pos/pos_integration_test.go` (the order, stock and books effects of a sale, the replay,
oversell, returns, the close, branch scope, RLS, the receipt's seller as the till printed it and the `seller_differs` flag, the outlet count), `httpx` branch-scope
tests (`TestBranchScope`), identity `TestBranchScopedMembers` and `TestBranchScopedAPIKeys`, the `TestBranchScoped*Isolation`
tests of stock, sales, books and pulse, stock `TestDefaultBranchIDMatchesTheDatabase`, `TestBranchTransfer*` and
`TestBranchPricesAndPromotions`, `kb_contract_test.go` (the 19 modules). With B4: `app_integration_test.go` (the catalogue
sync, the offline replay and the late restatement) and the app's vitest suite (`apps/console/src/pos`: the sale flow,
the receipt, the queue's replay order, the oversell flag). With B5: `payments_integration_test.go` (the seeded day
reconciled and its statements matched, TrxIDs telling equal receipts apart and recorded once, no payment attempt, Nagad
behind its flag) and `imports_test.go` (the pos package imports no payment or wallet integration and calls no provider).
With B9: billing `TestTierEntitlementsCountPOSOutlets` and `modules/all` `TestUsageCountersOnTheRealModules`.

## Pros and Cons of the Options

### A. Branch dimension owned by stock, denormalised, scope helper, POS as a sales channel (chosen)

* Good, because every report filters its own rows by branch with no join across schemas.
* Good, because a counter sale reuses the sales command path, so VAT, COGS, returns and erasure work unchanged.
* Bad, because the scope is a discipline in code (Consequences) and the dimension is copied onto five tables.

### B. Branches as separate workspaces

* Good, because RLS would isolate outlets for free.
* Bad, because it splits one stock pool, one ledger, one customer base and one subscription; transfers would cross
  tenants, which the contract forbids.

### C. A POS module with its own orders, stock and postings

* Good, because a till ledger is faster and simpler per sale.
* Bad, because sales, stock and books would each need a second path, the two would disagree, and every downstream
  consumer (pulse, crm, VAT reports) would need to learn counter sales.

### D. Branch-level row-level security

* Good, because the database would enforce the branch like the tenant.
* Bad, because a member's branches change at run time (assignments, keys narrowed by their creator), most tables have
  no branch, jobs and event handlers must see every branch, and company-wide figures need a deliberate refusal rather
  than an empty answer; a second GUC multiplies the policies of every branch-aware table for a narrowing RBAC already
  owns.

## More Information

Module doc: [modules/pos.md](../architecture/modules/pos.md); stock's branches, transfers and branch prices:
[modules/stock.md](../architecture/modules/stock.md); roles and the scope: [modules/identity.md](../architecture/modules/identity.md)
§8; billing's outlet count: [modules/billing.md](../architecture/modules/billing.md) §3.11.8; threats:
[security.md](../architecture/security.md) §2.1.3 and §3.3; the fiscal-device research:
[legal/research/retail-vat-and-efd.md](../legal/research/retail-vat-and-efd.md); plan: [beta-plan.md](../product/beta-plan.md)
track B; roadmap: POS moved to Horizon 1 ([roadmap.md](../product/roadmap.md) §3.2, §4.2).
