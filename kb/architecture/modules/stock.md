# stock — owlERP · Stock module

> Status: Living · Owner: stock team · Created 2026-11-18 · Last reviewed 2026-11-21 (adversarial review)
> Manifest: `services/core/internal/modules/stock/module.go` · Version: 0.1.0 · Tier: core

## 1. Purpose

stock is the merchant's catalog and the single source of truth for **what can be sold, at what price, and how much
is on the shelf**. It owns products (with size/colour variants, Bangla names and short live/chat codes such as `A12`),
seasonal and festival pricing (`QuotePrice`), warehouses with Odoo-style double-entry stock moves, race-safe
reservations for Facebook Live / chat orders, lots and serials, reorder rules and purchase orders. It provides the
`contracts.Catalog` and `contracts.Inventory` ports that sales, closer, live, checkout and try call.

Out of scope: customer orders and order pricing totals (sales), accounting entries (books posts COGS / GRNI from
stock events), supplier master data (suppliers are crm contacts referenced by id), messaging (closer).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `stock` / `erp` / `owlERP · Stock` |
| Colour | `#4D7C0F` |
| DependsOn | `identity` (tenants exist; `contracts.Workspace` gives the default currency, §3). Everything else is reached through events; stock calls no other port. |
| Permissions | `stock.read` (every role incl. viewer) · `stock.product.manage` · `stock.pricing.manage` · `stock.move.manage` · `stock.purchase.manage` (warehouse role holds `stock.*`; admin, owner) |
| Settings | `default_warehouse_code` "MAIN" · `reservation_ttl_minutes` 30 · `allow_negative_stock` false · `low_stock_threshold` 5 · `season_alert_days_before` 14 · `pricing_timezone` "Asia/Dhaka" · `search_vector_weight` 0.5 · `search_min_similarity` 0.15 · `search_vector_min_similarity` 0.3 · `event_price_rounding_minor` 100 · `tick_interval_minutes` 60 · `auto_return_on_refusal` true · `restock_customer_returns` true (§8) |
| Flags | `stock.lots_serials` (off) · `stock.purchase_orders` (on) · `stock.vector_search` (on) |
| Actions | `stock.expire_reservations` · `stock.reindex_embeddings` · `stock.run_reorder_rules` · `stock.recompute_quants` (**dangerous**) · `stock.run_season_alerts` · `stock.run_tick` · `stock.provision_tenant` — all tenant-scoped |
| Publishes | `stock.product.created`, `stock.product.updated`, `stock.product.archived`, `stock.price_rule.changed`, `stock.reservation.created`, `stock.reservation.committed`, `stock.reservation.released`, `stock.reservation.expired`, `stock.move.completed`, `stock.reorder.triggered`, `stock.purchase_order.created`, `stock.purchase_order.received`, `stock.season.starting` ([catalog §3.4](../event-catalog.md)) |
| Consumes | `identity.tenant.created`, `ops.tenant.created` → `stock__provision_tenant` · `sales.order.cancelled` → `stock__release_or_rereserve` · `sales.order.refused`, `sales.order.returned` → `stock__return_on_refusal` · `sales.return.received` → `stock__restock_return` |
| Integrations | `brain.embed` (owletly-brain `/v1/embed`; the client falls back to the local `core-hash-384` embedder) |
| Metrics | `stock_reservations_total{result}`, `stock_reserve_seconds{result}`, `stock_moves_done_total{kind}`, `stock_searches_total{mode}`, `stock_embeddings_total{result}`, `stock_reservations_expired_total` |

## 3. Domain model

**Catalog.** A *product* is either standalone, a *template* (it has variants) or a *variant* (`parent_id` set). Variants
are full products (own SKU, barcode, codes, price, stock) that inherit every field they do not set from the template
at creation; template edits to season, category and type propagate to variants, and a list-price change propagates to
variants still on the old price (`apply_to_variants`, default true). Only leaves hold stock: reserving or purchasing a
template returns `variant_required`. Types: `stockable` (enforced), `consumable` (moves recorded, never enforced),
`service` (no stock); `contracts.Product.Tracked` is true for stockable and consumable products. Type and tracking
cannot change while the product — or, for a template whose change propagates, any of its variants — holds stock or
reservations (`product_has_stock`). Every update path (PATCH, bulk import with `update_existing`) runs the same
`updateProductTx` (guard, variant propagation, season events, embeddings, audit). Codes are upper-case with Bangla
digits mapped to ASCII ("A১২" = `A12`), unique per tenant among live products (`stock.product_codes`, maintained by
a trigger; archiving frees them).

**Currency.** A product, bulk-import row, channel-imported product (`Catalog.CreateProduct`), price event or
purchase order that names no currency takes the **workspace's operating currency** (`contracts.Workspace` →
`Profile.Currency`, the country pack's; resolved before the transaction opens) — an Australian workspace's products,
and the orders and card payments priced from them, are AUD (BUG-0490). Variants keep their template's currency; a
product-scoped price event without one takes its product's (a fixed price in another currency never applies). BDT
only when no module provides `contracts.Workspace` (a build without identity has no country pack); when the profile
cannot be read the request is refused with 503 `workspace_unavailable`, never stored in a guessed currency. An
explicit currency always wins. Callers that know no currency pass none (connect's channel and supplier imports, the
console's product, price-event and purchase-order forms) so this default applies. The console types and shows those
forms' amounts in the same currency: the record's own, else the workspace's (`/me` `tenant.currency`), with its sign
(৳, A$) and its decimals (none for JPY), never a fixed ৳ (BUG-1024; `apps/console/src/lib/money.ts`).

**Pricing** (`pricing.go`, pure, table-tested). `QuotePrice(product, at)`:

1. Season at `at` in the tenant's `pricing_timezone` (month membership in a set of months, so Nov–Feb is simply
   `{11,12,1,2}`): not seasonal → list price, rule `base`; in season → list price, `season`; off season → behaviour:
   `hide` (Available=false), `off_season_price` (input alias `show_off_price`; the off-season price or list price,
   rule `off_season`), `pre_order` (list price, PreOrder=true, rule `pre_order`).
2. The best **active** price event overlays the price: highest `priority`, then most specific scope (the product >
   its template > its category > ancestor categories > all), then the latest start. Rule `event:<code>`; `Detail`
   and `EventName` carry the human text ("Eid ul-Fitr 2027: 15% off"). Store-wide (`all`) events never resurrect a
   hidden off-season product; product/category events do (deliberate early-bird targeting).
3. Percent-off prices are rounded half away from zero to `event_price_rounding_minor` (৳1). `ValidUntil` is the next
   instant the quote changes (event end/start, season flip).

**Branches (public beta, track B1).** A *branch* is a shop, outlet or office of the workspace: the dimension orders
(`sales.orders.branch_id`), stock operations (`stock.operations.branch_id`) and journal lines
(`books.journal_lines.branch_id`) are reported by, and the unit the POS, branch-scoped roles and branch transfers of
the beta build on. Every workspace has exactly one *default* branch (code `MAIN`, the implicit main outlet of a
single-shop workspace), created by migration `0003_branches.sql` for every existing tenant and by provisioning
(`identity.tenant.created`, the `stock.provision` action, or the first `Branches.DefaultBranch` call) for a new one,
under the **deterministic id** `contracts.DefaultBranchID(tenant)` = `platform.default_branch_id(tenant_id)` (a UUID v3
of a fixed namespace and the tenant id, platform migration `0005_default_branch.sql`): books, sales and pulse migrate
before stock and may not read its schema (D-048), so they backfill their rows to that id and stock creates the branch
under it; `TestDefaultBranchIDMatchesTheDatabase` keeps the Go and SQL computations equal. Every warehouse belongs to
a branch (`warehouses.branch_id`; the existing ones joined the default branch) and each branch has one *default
warehouse* (`branches.default_warehouse_id`): where its sales ship from and where `POST /moves` lines that name no
location land. A branch carries code, name, address, trade licence, optional BIN (VAT registration), phone, opening
hours (`{"sat": "10:00-21:00", "fri": "closed"}`) and IANA time zone. Invariants: exactly one default branch per
tenant (partial unique index), the default branch is never archived (CHECK) and cannot be un-defaulted — make another
branch the default instead; a branch whose warehouses hold stock or reservations cannot be archived
(`branch_has_stock`); an archived branch takes no new warehouse, operation or order (`branch_archived`); a warehouse
that is its branch's default cannot be archived or adopted by another branch (`branch_default_warehouse`). An
operation's branch is decided when it is planned — the explicit `branch_id` of `POST /moves` (whose default warehouse
takes lines without a location; any line whose warehouse — the one it counts, receives into, writes off from or, for a
transfer, leaves from — is in another branch is `branch_mismatch`, whichever line it is, while a transfer may send goods
to another branch's warehouse), else its warehouse's,
else the default branch — and written by `recordOperation`, not by a trigger; `stock.move.completed` carries it so
books posts COGS, write-offs and returns under the right branch. An order-driven operation (a reservation commit, a
return) is therefore reported under the warehouse it ships from or returns to, not under the order's branch: a line of a
CTG order that names MAIN's warehouse ships from MAIN, and its COGS posts under MAIN while sales' revenue posts under CTG,
so a branch P&L can carry revenue without its cost of sales — the default (lines without a warehouse ship from the
order's branch default warehouse) keeps the two together, and moving the goods first (B6 transfers) is the way to sell
another branch's stock. Billing's warn-first `locations` limit (the ERP tiers' "1 location" / "up to 3 locations",
D-1059) is counted by the Branches port (`usage.go`, `contracts.UsageCounter`): the warehouses not archived, each live
branch having a live default warehouse; nothing is refused. Channel orders (marketplace imports) belong to the
default branch. The demo gives Dhaka Threads two outlets: the default branch becomes "Dhaka Mirpur" (licence, BIN,
hours) and `CTG` "Chattogram Agrabad" adopts the Chattogram warehouse; every fourth demo order whose products the
outlet has in stock is taken there.

**Inventory (double entry).** Every quantity change is a *move* from one location to another inside an *operation*
(Odoo "picking"): receipt (vendors → stock), outgoing (stock → customers), return, adjustment (virtual adjustment ↔
stock), transfer (stock → stock), write-off (stock → scrap). Only `internal` and `transit` locations hold *quants*
(on-hand per product × location × lot). Quants are written **only** by applying moves (`applyMoves`) and reserved_qty
**only** by reservations, so `stock.recompute_quants` can rebuild them by replaying done moves and active reservations.

**Reservations** (`contracts.Inventory`). `Reserve` is idempotent by `ref`, all-or-nothing across lines and race-safe:
inside one transaction it locks the candidate quants with `SELECT … FOR UPDATE` in ascending id order (no deadlocks
between opposite line orders), computes available = qty − reserved_qty, and writes nothing unless every line is met.
A concurrent Reserve of the same ref that committed while this one waited for the locks is replayed, never reported as
`insufficient_stock`. Warehouse: a line with `warehouse_id` is served from that warehouse only; a line without one is
served by stock — the default warehouse when it can serve the whole line, else the first other active warehouse (by
code) that can (one parcel), else split across warehouses default first — so `Reserve(nil)` agrees with
`Available(nil)`, which sums every warehouse. Allocation order inside a warehouse: primary location, untracked before
lots, then FEFO/FIFO. `Commit` turns the hold into an outgoing
operation per warehouse (quants decremented, reserved released) and is idempotent; `Release` is idempotent.
A reservation asked with `ReserveRequest.AllowNegative` (2026-12-25, public beta track B3: a POS register that sells past
its stock) holds what the stock cannot cover on the warehouse's primary location, as `allow_negative_stock` does for
every reservation, and its commit may take the quant below zero; the flag is the reservation's own
(`stock.reservations.allow_negative`, migration `0004_reservation_allow_negative.sql`, kept on revive), the tenant's
setting is untouched. Test: `TestReserveAllowNegativePerReservation`.

**Lock order** (deadlock-free by construction): reservation row → quants, and every statement that locks quants takes
ALL the rows it will need in one ascending-id pass: `Reserve` locks the products' quants in every candidate location,
an operation (`applyMoves`) locks its products × stock-holding locations before anything else, `Release`/expiry lock
every quant of the reservation's products (callers release and re-reserve in one transaction). Product rows are locked
`FOR NO KEY UPDATE` (cost updates, edits) so they never conflict with the `FOR KEY SHARE` locks of foreign-key checks
when reservation lines and moves referencing the product are inserted. A per-reservation job
expires it at `expires_at`; the tenant sweep is the fallback.

```mermaid
stateDiagram-v2
  [*] --> active: Reserve(ref)
  active --> committed: Commit (outgoing moves)
  active --> released: Release / sales.order.cancelled
  active --> expired: TTL job or sweep
  released --> active: Reserve(same ref) revives
  expired --> active: Reserve(same ref) revives
  committed --> committed: Commit (no-op)
  committed --> [*]: sales.order.refused/returned → return operation (once)
```

**Purchasing.** PO `draft → sent → received` (`cancelled` from draft/sent). Partial receipts keep it `sent`; each
receipt is one operation and one `stock.purchase_order.received` with that receipt's lines. Receipts from vendors update
the **moving-average cost**: `new = (on_hand × cost + Σ qty × unit_cost) / (on_hand + Σ qty)` (on hand ≤ 0 → receipt
average). Reorder rules fire when forecast (= on hand − reserved + open PO qty) < min: `stock.reorder.triggered` plus a
line on the vendor's draft reorder PO, rounded up to `multiple_qty` towards `max_qty`; they re-arm once the forecast is
back ≥ min. "The vendor's draft" is keyed by warehouse, currency and vendor — the crm contact when the rule has one,
else the vendor name (trimmed, case-insensitive), so name-only vendors never share a PO. Serial-tracked products
receive exactly one unit per serial, and a serial already on hand cannot be received again (`serial_in_stock`). Products without a rule raise `stock.reorder.triggered` (source `low_stock_threshold`) once per dip below
`low_stock_threshold`.

| Invariant | Enforced by | Test |
|---|---|---|
| Concurrent reservations never oversell (50 viewers, 10 units → exactly 10) | row locks + check-before-write | `TestReserveConcurrencyLastUnits` |
| Concurrent retries of one ref all get the same reservation (even on the last unit) | re-read after the quant locks | `TestReviewConcurrentSameRefReserveIsIdempotent` |
| A receipt's cost update never blocks or deadlocks reservations of the product | `FOR NO KEY UPDATE` | `TestReviewProductCostLockDoesNotBlockReservations` |
| Opposite transfers / release + re-reserve in one tx do not deadlock | one ascending lock pass per statement set | `TestReviewOppositeLotTransfersDoNotDeadlock`, `TestReviewReleaseThenReserveInOneTransactionDoesNotDeadlock` |
| One valued `stock.move.completed` per commit / return, whatever the number of warehouses | merged events | `TestReviewMultiWarehouseCommitPublishesOneValuedMovePerOrder` |
| Adjustment losses are negative, gains positive, never netted | one event per direction | `TestReviewAdjustmentLossIsSignedAndDirectionsAreSplit` |
| Reorder rules / thresholds fire once under concurrent runs | conditional claim (`UPDATE … WHERE NOT triggered`, flag INSERT) | `TestReviewConcurrentReorderRunsFireOnce` |
| Customer returns restock once and never more than was shipped | idem key `rma:<return>:<warehouse>`, shipped − returned cap | `TestReviewCustomerReturnIsRestockedOnce` |
| Every stock table is RLS enabled + forced; another tenant sees and touches nothing | `platform.enable_tenant_rls` | `TestReviewEveryStockTableIsTenantIsolated` |
| A retried tenant tick never forks the chain | successor only when no future `tick_next_at` (row-locked) | `TestReviewTickRetriesDoNotForkTheChain` |
| Template season edits announce `stock.price_rule.changed` for every affected variant | `propagateToVariants` | `TestReviewSeasonEditOnTemplateAnnouncesVariantPriceRules` |
| Opposite multi-line orders do not deadlock and stay all-or-nothing | ascending-id lock order | `TestReserveConcurrentMultiLineNoDeadlock` |
| quants.qty ≥ 0 unless negative stock was allowed | `quants_qty_ck` (`allow_negative` column) | `TestOperationsTransferAdjustWriteOffAndNegativeStock` |
| quants = replay of done moves + active reservations | single write path; `stock.recompute_quants` | `TestRecomputeQuantsReportsAndRepairsDrift`, `TestSeedDemoTenant` |
| No two live events overlap for the same scope target and priority | `price_events_no_overlap` EXCLUDE (btree_gist) | `TestPriceEventsAndQuotes` |
| Season months evaluated in the tenant zone; wrap-around works | `evalSeason` | `TestSeasonWrapAround`, `TestSeasonalQuotesInTenantTimezone` |
| Return on refusal happens once per reservation | `returned_operation_id` | `TestOrderEventsReleaseAndReturn` |
| An operation is valued in one currency | `currency_mismatch` (422) | `TestReviewOperationsNeverMixCurrencies` |
| New products, price events and POs without a currency are in the workspace's (variants: the template's) | `workspaceCurrency`, `buildProduct` | `TestNewRecordsTakeTheWorkspaceCurrency`, `TestBuildProductVariantInheritance` |
| Seeder is idempotent | natural keys per step | `TestSeedDemoTenant` (runs twice) |
| An interrupted seed resumes every step (opening stock per warehouse) | per-warehouse ref check | `TestReviewSeedResumesOpeningStockPerWarehouse` |
| Type/tracking never change under stock, through a template or an import | `updateProductTx` guard over variants | `TestReview2TemplateTypeChangeIsBlockedWhileVariantsHoldStock`, `TestReview2ImportUpdateFollowsTheProductRules` |
| Optional JSON bodies are read whatever the Content-Length (chunked) | `decodeOptional` | `TestReview2StreamedBodiesAreNotIgnored` |
| Name-only vendors get their own draft reorder PO | vendor key = contact or normalised name + currency | `TestReview2ReorderPOsAreNotSharedBetweenNamedVendors` |
| A serial number is one unit in stock at most | `checkIncomingSerials`, qty = 1 on receipts | `TestReview2SerialNumbersStaySingleUnits` |
| Free-text limits are checked in characters with field errors | `validatePOText`, `validatePriceEvent` | `TestReview2LongTextIsValidatedNotA500` |

## 4. Data

All tables have `tenant_id` right after the key and are enrolled with `platform.enable_tenant_rls`. Intra-schema foreign
keys are **composite** `(tenant_id, x_id) → (tenant_id, id)` (FK checks bypass RLS, so single-column FKs would let a
tenant reference another tenant's row by guessing its UUID). Money is `bigint` minor + `currency`; quantities
`numeric(18,4)`. No FKs leave the schema (D-048): `vendor_contact_id` is a crm contact id.

| Table | Purpose | Notes |
|---|---|---|
| `stock.categories` | nested categories | unique `(tenant_id, code)` |
| `stock.products` | products, templates, variants | unique SKU; partial-unique barcode; trigram GiST on name/name_bn; `active_months smallint[]`; `version` |
| `stock.product_codes` | live/chat code → product | PK `(tenant_id, code)`; trigger-maintained from `products.codes` |
| `stock.product_embeddings` | `vector(384)` + `embedding_model` + `content_hash` | D-038; HNSW deferred (D-066) |
| `stock.price_events` | festival/flash/season overlays, `period tstzrange` | EXCLUDE on `(tenant, scope, scope_key, priority, period &&)` for live rows |
| `stock.branches` | shops, outlets and offices: the branch dimension (B1) | one default per tenant (partial unique), never archived (CHECK); unique `(tenant_id, code)`; `default_warehouse_id` FK to warehouses; address and `opening_hours` jsonb |
| `stock.warehouses`, `stock.locations` | sites and ledger nodes | every warehouse in a branch (`branch_id`, composite FK); one default warehouse; one primary location per warehouse |
| `stock.lots` | lot / serial numbers | unique `(tenant, product, code)` |
| `stock.operations`, `stock.moves` | double-entry history | append-only; `moves.qty > 0`; `operations.branch_id` (B1, filled by `recordOperation`) |
| `stock.quants` | on-hand per product × location × lot | `UNIQUE NULLS NOT DISTINCT`; hot rows during live sales |
| `stock.reservations`, `stock.reservation_lines` | holds | unique `(tenant_id, ref)`; lines point at the quant they reserve |
| `stock.reorder_rules`, `stock.low_stock_flags` | replenishment | one rule per product × warehouse |
| `stock.purchase_orders`, `stock.purchase_order_lines` | purchasing | number `PO-<year>-NNNN` from `stock.sequences` |
| `stock.season_alerts` | one `stock.season.starting` per product × season start | |
| `stock.tenant_state` | tick-chain bookkeeping | one row per tenant |
| `stock.sequences` | human-readable numbers | |

Migrations: `0001_schema.sql` — creates the schema; `0002_init.sql` — `CREATE EXTENSION IF NOT EXISTS btree_gist`, every
table above, RLS enrolment, the codes trigger; `0003_branches.sql` (2026-12-23, B1) — `stock.branches`, the default
branch of every existing tenant under `platform.default_branch_id(tenant_id)` (named after its default warehouse),
`warehouses.branch_id` and `operations.branch_id` backfilled (the warehouse's branch, else the default branch), their
indexes and composite FKs. Conventions: [data-model §3](../data-model.md).
Volume: catalog 10²–10⁴ products per tenant; moves grow with orders (~3 per order); partition `stock.moves` by month
when a tenant passes ~10⁷ rows (not needed for v0.1).

### 4.1 Demo data and coordination keys (seeder)

`owletly seed` creates "Dhaka Threads Ltd." stock data (idempotent; every step keyed by a natural key):

- **Ids:** product id = `uuid.NewSHA1(stock.SeedNamespace, "<tenant_id>:stock-product:<SKU>")` for templates **and**
  variants (`stock.SeedNamespace = 5d0c3a71-9b2e-5f4a-8c17-73746f636b00`; helper `stock.SeedProductID`).
- **SKUs / codes:** 25 templates `DT-<LINE>-NNN` with live codes `A1`…`A25`; variants `<SKU>-<SIZE>[-<COLOUR>]`
  (e.g. `DT-HOOD-001-M-BLACK`) with codes `<code>-<size>[-<colour abbrev>]` (`A2-M-BLK`); EAN-13 barcodes `2026…`.
- **Lines:** winter (thermal set A1, hoodie A2, puffer A3, shawl A4, muffler A5 — months Nov–Feb, off-season price),
  panjabi (A6, silk A7, wedding sherwani A8 Dec–Feb, Eid 2027 pre-order A9), sarees (Tangail taant A10, Puja jamdani
  A11, katan A12), three-piece (A13, A14), hijab/abaya (A15–A17), kids (A18–A20 incl. winter romper), monsoon raincoat
  A21 (Jun–Sep, **hidden** off season), umbrella A22, menswear (A23, A24), gift wrapping A25 (service).
- **Warehouses:** `MAIN` "Dhaka-Mirpur Main" (default) and `CTG` "Chattogram Hub"; opening stock as receipts
  `SEED-OPENING-MAIN/CTG`, plus a transfer, a cycle count and a write-off.
- **Price events** (next occurrence after the seed date): Winter Sale (Dec, winter −20 %), Eid ul-Fitr (panjabi −15 %,
  silk panjabi fixed ৳3,450), Pohela Boishakh (store-wide −10 %, 14 Apr), Eid ul-Adha (panjabi −10 %), Durga Puja
  (sarees −12 %), and `hijab_flash_week` running at seed time (Jersey Hijab ৳299).
- **Purchasing:** received PO (panjabi restock, Rangpur Panjabi Karkhana), sent PO (Puja/wedding sarees) and a **draft**
  reorder PO, both to crm demo contact 39 "Tangail Tant Weavers Co." (id `uuid.NewSHA1(crm.SeedNamespace,
  "<tenant_id>:contact:39")`); reorder rules on the taant saree (below min → the draft PO), jersey hijab, hoodie, tee.
- **Signals a fresh demo shows:** muffler low at MAIN (3 < 5) and the saree rule → `stock.reorder.triggered`;
  sherwani season starts 1 Dec → `stock.season.starting` (closer re-engagement).
- Other seeders read this through the ports: `Catalog.SearchProducts(ctx, tid, "", n)` browses sellable leaves in SKU
  order (sales' seeder uses it), `GetProductByCode`, `GetProductBySKU`.

## 5. API

All routes are under `/v1/stock`, tenant from the credential, `Idempotency-Key` honoured on POST.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /categories` · `POST /categories` · `PATCH /categories/{id}` | read · product.manage | categories |
| `GET /products` (`q, category_id, parent_id, type, seasonal, include_variants, include_archived`, cursor) | read | list |
| `POST /products` (with `variants[]`) · `GET/PATCH/DELETE /products/{id}` · `POST /products/{id}/restore` | product.manage | CRUD, archive/restore, optimistic `version` |
| `GET/POST /products/{id}/variants` · `PUT /products/{id}/codes` | read · product.manage | variants, live codes |
| `POST /products/import` (`products[], update_existing, dry_run`, ≤ 500 rows) | product.manage | bulk import, per-row results |
| `GET /products/{id}/quote` · `GET /quote?product_id&at` | read | quote preview (`at` RFC 3339 or YYYY-MM-DD, tenant zone) |
| `GET /products/{id}/stock` · `GET /stock-levels?product_id=a,b` · `GET /available?product_id&warehouse_id` | read | levels (incl. incoming PO qty) |
| `GET /lookup?code=` · `GET /barcodes/{barcode}` · `GET /search?q&limit` | read | code / barcode lookup, hybrid search |
| `GET/POST /price-events` · `GET/PATCH/DELETE /price-events/{id}` | read · pricing.manage | price events |
| `GET /branches` (`include_archived`) · `POST /branches` (`warehouse_id` adopts a warehouse as the default, else one is created with the branch's code) · `GET/PATCH /branches/{id}` (`archived: true` archives, never deletes; `is_default: true` moves the default) | read · move.manage | branches (B1) |
| `GET/POST /warehouses` · `GET/PATCH /warehouses/{id}` (`branch_id`) · `GET/POST /locations` | read · move.manage | sites and locations |
| `GET /quants` · `GET /moves` (`branch_id`) · `POST /moves` (transfer, adjustment, write_off, receipt; `branch_id`) · `GET /operations[/{id}]` (`branch_id`) | read · move.manage | stock and history |
| `GET/POST /reservations` · `GET /reservations/{id}` · `POST /reservations/{id}/release` · `POST /reservations/{id}/commit` | read · move.manage | holds (manual refs may not start with `order:` / `live:` — those belong to sales and live) |
| `GET/POST /lots` | read · move.manage | lots / serials (`stock.lots_serials`) |
| `GET/POST /reorder-rules` · `PATCH/DELETE /reorder-rules/{id}` · `POST /reorder-rules/run` | read · purchase.manage | replenishment |
| `GET/POST /purchase-orders` · `GET/PATCH /purchase-orders/{id}` · `POST …/{id}/send` · `…/receive` · `…/cancel` | read · purchase.manage | POs (`stock.purchase_orders`) |

No public routes or hooks. Error codes introduced: `insufficient_stock` (422, meta `shortages[]`), `variant_required`,
`reservation_not_active`, `reservation_expired` (409), `reservation_ref_taken`, `sku_taken`, `code_taken`,
`barcode_taken`, `price_event_overlap`, `version_conflict`, `product_has_stock`, `product_archived`,
`variant_of_variant`, `too_many_variants`, `warehouse_has_stock`, `warehouse_archived`, `no_warehouse`,
`branch_code_taken` (409), `default_branch_exists` (409), `default_branch`, `default_required`, `branch_archived`,
`branch_has_stock`, `branch_mismatch`, `branch_default_warehouse` (422; B1),
`nothing_to_move`, `nothing_to_receive`, `po_not_draft`, `po_not_receivable`, `po_received`, `po_empty`,
`vendor_required`, `not_replenishable`, `currency_mismatch` (422, one currency per operation), `serial_in_stock` (422),
`reserved_ref` (400),
`feature_disabled` (403),
`brain_unavailable`, `embedding_failed` (503).
SDK: `packages/sdk/src/modules/stock.ts` (`stock`, `stockKeys`).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Catalog` | provides | `GetProduct`, `GetProductBySKU`, `GetProductByCode` (code or barcode), `ListVariants`, `SearchProducts` (empty `q` = browse sellable leaves), `QuotePrice`, `UnitCost` (moving average) |
| `contracts.CatalogFeed` | provides (2026-12-25, for the POS app, B4; implemented by the Catalog port, type-asserted; `catalog_feed.go`) | `CatalogChanges`: one page (≤ 500) in `(updated_at, id)` order of the sellable products (live, not a template with live variants; services included) with their quote at an instant and what one warehouse has available (on hand − reserved in its internal locations); with `Since`, every product whose row changed after it (archived ones and templates too, `Sellable` false), and on the first page the products whose quants at the warehouse moved since and whether pricing changed (a price event written, begun or ended, or a category changed) so the caller syncs everything again. Test: `TestCatalogFeed` |
| `contracts.Inventory` | provides | `Reserve` (`TTL: ReserveDefaultTTL` = setting, 0 = none), `Release`, `Commit`, `Available`, `GetReservation`; sentinels `ErrInsufficientStock`, `ErrVariantRequired`, `ErrReservationNotActive`, `ErrReservationExpired`. Also `contracts.ReservationExpirer.ExpireReservation` (optional, type-asserted): ends an active reservation as `expired` / `ttl_elapsed` for the owner of its lifetime (live's lock expiry), like the TTL job (BUG-0561) |
| `contracts.Branches` | provides | `ListBranches` (live, default first), `GetBranch` (archived included; `ErrBranchNotFound`), `DefaultBranch` (provisions the workspace when it has none). sales resolves an order's branch and the warehouse its lines ship from through it; books and pulse carry the branch from the events and fall back to `contracts.DefaultBranchID` (B1). The port also implements `contracts.UsageCounter` for billing's warn-first `locations` limit: the warehouses not archived (`usage.go`) |
| `brain.embed` | consumes | 384-d vectors per template (name, Bangla name, description, category, attributes, codes); content-hashed; failures degrade search to trigram, never fail it |

## 7. Events

Payloads are documented only in the [event catalog §3.4](../event-catalog.md). Meaning:
`stock.product.*` catalog changes · `stock.price_rule.changed` a price event or a product's season changed ·
`stock.reservation.*` hold lifecycle (refs `order:<id>`, `live:<session>:<comment>`) · `stock.move.completed` one per
operation, valued at moving-average cost (books posts COGS / write-offs / returns; receipts post nothing — they are
valued by `stock.purchase_order.received`), with two refinements from the review (additive fields): a reservation
committed or returned from several warehouses (one operation each) is ONE event (`operation_ids[]`,
`warehouse_ids[]`, lines of all warehouses, one total) because consumers key their effect per order; an adjustment
publishes one event per direction (`direction` `gain`|`loss`; loss lines carry negative `qty` and `line_cost_minor`
and a negative `total_cost_minor`) so shrinkage is never posted as a gain nor netted against found stock · `stock.reorder.triggered` (`source` rule or threshold) ·
`stock.purchase_order.created/received` (received: one per receipt, `receipt_id` = operation id) ·
`stock.season.starting` a seasonal product's season starts within `season_alert_days_before` days ·
`stock.branch.created` / `stock.branch.updated` a branch was created (the default one at provisioning included) or
edited, re-defaulted, archived or restored (B1; `stock.move.completed` carries the operation's `branch_id`). A
template's season edit publishes `stock.price_rule.changed` for the template and for each variant whose season changed.

Consumer idempotency: cancel → `Release` is a no-op on released/expired/unknown refs; refusal/return → at most one return
operation per reservation (`returned_operation_id`; the courier's `reason` / `refusal_reason` goes into the note);
customer return (`sales.return.received`, `restock = true`, setting `restock_customer_returns`) → a `return` operation
per warehouse under ref `order:<order_id>:rma:<return_id>` (idem key `rma:<return_id>:<warehouse_id>`), capped at what
stock shipped for the order minus what already came back (history orders are never restocked from nothing), valued at
the outgoing cost; tenant-created → provisioning is a no-op when a warehouse exists.
Ordering: none assumed (a refusal before the commit is ignored; the commit path does not depend on order events).

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `default_warehouse_code` | setting | `MAIN` | warehouse for reservations/POs/rules without one; created by provisioning | must exist, else the flagged default is used |
| `reservation_ttl_minutes` | setting | 30 | TTL when callers pass `ReserveDefaultTTL` (live locks, carts); 0 = never expire | 5–120 for live selling |
| `allow_negative_stock` | setting | false | moves/reservations may exceed on-hand (quants go negative) | **oversell risk**; turn on only for drop-ship/pre-order workflows |
| `low_stock_threshold` | setting | 5 | products without a rule alert below this available qty; 0 = off | |
| `season_alert_days_before` | setting | 14 | horizon for `stock.season.starting` | 0–120 |
| `pricing_timezone` | setting | Asia/Dhaka | zone for season months and date-only inputs | IANA name; unknown → Dhaka |
| `search_vector_weight` | setting | 0.5 | weight of cosine vs trigram in hybrid search | 0 = trigram only |
| `search_min_similarity` / `search_vector_min_similarity` | setting | 0.15 / 0.3 | hit thresholds | raising hides fuzzy matches |
| `event_price_rounding_minor` | setting | 100 | rounding step for percent-off prices | 1 = exact paisa |
| `tick_interval_minutes` | setting | 60 | per-tenant sweep cadence | 5–1440 |
| `auto_return_on_refusal` | setting | true | book refused/returned parcels back into stock | off when returns are inspected first (use a manual receipt) |
| `restock_customer_returns` | setting | true | book customer RMAs (`sales.return.received` with `restock`) back into stock, up to what was shipped | off when the warehouse books returns by hand |
| `stock.lots_serials` | flag | off | lot codes on receipts, lot-aware allocation | |
| `stock.purchase_orders` | flag | on | PO API and automatic draft reorder POs (rules still alert when off) | |
| `stock.vector_search` | flag | on | hybrid search | off = trigram only |
| `stock.expire_reservations` | action | `{limit}` | expires overdue holds now | safe |
| `stock.reindex_embeddings` | action | `{force}` | re-embeds changed (or all) templates | calls brain |
| `stock.run_reorder_rules` / `stock.run_season_alerts` / `stock.run_tick` | action | `{}` | run sweeps now; `run_tick` also restarts a dead tick chain | safe, idempotent |
| `stock.recompute_quants` | action | `{dry_run}` | rebuild quants from moves + reservations, report drift | **dangerous**: locks every quant of the tenant; run `dry_run` first |
| `stock.provision_tenant` | action | `{}` | default warehouse + standard locations | idempotent |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()` → `db`, `brain` (advisory), `catalog_port`/`inventory_port`, per-job-kind pending/failed/dead. Degraded when any stock job is dead. Watch `stock_reserve_seconds` p99 (< 100 ms) and `stock_reservations_total{result="error"}`. |
| Live sale shows "out of stock" but shelves are full | Holds not expiring: check `stock.reservations` where `state='active' AND expires_at < now()`; run `stock.expire_reservations`; check `stock.expire_reservation` jobs (dead?). Then `stock.run_tick` to restart the sweep. |
| On-hand looks wrong | Run `stock.recompute_quants` with `{"dry_run": true}`; drift means a write bypassed the move path (bug — file it). Re-run without dry_run (confirm) to repair; the audit log records the drift. |
| Reserve latency spikes during a live session | Hot quant rows: confirm transactions are short (no external calls inside), check lock waits in `pg_stat_activity`; consider `lock_timeout` for the runtime role (security.md §D). |
| Search ignores meaning | `stock_searches_total{mode="trigram"}` rising = brain down or flag off; run `stock.reindex_embeddings` after a model change (D-038). |
| What does the kill switch do here? | `/v1/stock` returns 503 `module_killed`; consumers and jobs pause (D-059). Ports keep working (open question D-064) — sales can still reserve. Events published before the kill are delivered on release. |
| How do I replay or repair? | Re-deliver consumer events with the relay's replay (handlers are idempotent); all actions are idempotent. |
| Which jobs run? | `stock.expire_reservation` (one per TTL'd hold, at `expires_at`, 20 attempts) · `stock.tenant_tick` (per tenant, every `tick_interval_minutes`: expiry sweep, reorder rules, season alerts; self-rescheduling, restarted when stale) · `stock.reorder_check` (debounced 1 min after stock decreases) · `stock.embed_product` (per changed template, coalesced: an edit made while it runs gets exactly one follow-up run that embeds the new text, BUG-0120). See [jobs runbook](../../runbooks/jobs.md). |
| What can wake someone up? | Dead `stock.expire_reservation` jobs during a live sale (stock locked); `stock_reservations_total{result="error"}` > 1 % — both SEV-2. |

## 10. Security and privacy

No customer PII is stored (reservation refs carry order/comment ids only; suppliers are crm contact ids plus a display
name). Every table is RLS-enrolled; composite tenant FKs prevent cross-tenant references. All SQL is parameterised
(search escapes `LIKE` metacharacters). Image URLs are restricted to http(s) or absolute paths. Abuse cases: order-spam
bots exhausting live stock locks (security.md §D) are bounded by `reservation_ttl_minutes` and the callers' rate
limits; long transactions on hot rows are avoided by locking only the needed quants in id order.

**Branch scoping (public beta B2, 2026-12-24).** A member or key narrowed to branches
([identity.md](identity.md) §8) sees and writes only those branches here: `/branches` lists theirs (opening a branch,
making one the default or archiving one needs a caller who sees every branch — a branch manager who made their own
branch the default would pull every un-branched order and receipt to it; editing one needs it in scope),
`/warehouses` lists their branches' warehouses, `/operations` and `/moves` narrow to their branches (`?branch_id`
outside them is 403 `branch_forbidden`), and an operation whose branch — decided by its lines' warehouse — is
outside the scope is rolled back with the same answer. A credential scoped to no branch at all is refused every list
(403) rather than answered an empty page. Products, prices, quants, stock levels and purchase orders are not
branch-aware yet and stay workspace-wide for every reader. `TestBranchScopedStockIsolation` proves it.

## 11. Testing

`go test -p 2 ./internal/modules/stock/...` (integration tests need `OWLETLY_TEST_DATABASE_URL`).

- Unit (package `stock`): `pricing_test.go` (season wrap-around, time zones, precedence, half-open boundaries,
  rounding, `ValidUntil`), `domain_test.go` (manifest/settings defaults, validation, variant inheritance, moving
  average, reorder quantities, TTLs, seed catalog and festival-window invariants, EAN-13).
- Integration (package `stock_test`, testkit): `inventory_integration_test.go` (50-goroutine last-10-units race,
  deadlock-free multi-line, idempotency, commit/release, TTL expiry job + action, transfers/adjustments/write-offs,
  negative stock, recompute drift, order-event consumers, tenant isolation, lots flag), `catalog_integration_test.go`
  (CRUD, variants, codes, lookup, import, RBAC, price events + EXCLUDE, quotes in tenant zone, hybrid search, port
  browse), `purchase_integration_test.go` (PO lifecycle, moving average, books-facing payloads, reorder rules,
  low-stock, season alerts, tick chain, provisioning, health), `seed_integration_test.go` (seeder twice + demo story),
  `review_integration_test.go` / `review_internal_test.go` (adversarial-review regressions: same-ref concurrency,
  warehouse fallback, lock compatibility and deadlock freedom, merged and signed valuation events, rune-safe reasons,
  concurrent reorder runs, customer-return restock, RLS on every table, currency guard).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| data-model.md §4.3 still describes the original sketch (`product_variants`, `stock_levels`, `price_rules`); the implementation uses variant products, quants and price events | KB drift | Architecture (consolidation) | reported in the stock delivery |
| `sales.order.amended` re-reservation is not consumed (sales re-reserves through the port) | none today | stock | — |
| `default_warehouse_code` (setting, "MAIN") wins over the warehouse `is_default` flag; switching the default in the console has no effect while the coded warehouse exists | confusing for merchants | stock + ops | review 2026-11-21 |
| books keys COGS reversal per order (`order:<id>:cogs_return`): a second partial customer return of the same order is restocked but its cost reversal is skipped by books | P&L overstates COGS on multi-RMA orders | books | review 2026-11-21 |
| `stock.season.starting` and the additive `stock.move.completed` fields (`operation_ids`, `warehouse_ids`, `direction`, signed adjustment lines) are not yet in event-catalog §3.4 | KB drift | Architecture (consolidation) | review 2026-11-21 |
| HNSW index on `stock.product_embeddings` not created (exact scan) | slower vector search beyond ~10k templates/tenant | stock + Platform | D-066 |
| ~~Killed-module ports still accept mutations~~ **Resolved 2026-12-01** (D-064: Reserve / Release / Commit refuse with `module_killed`) | sales can reserve while stock is killed | Platform | D-064 |
| Serials: "one unit, never received twice" is checked before the quant locks, so two CONCURRENT receipts of the same new serial can both pass | duplicate serial under a race (flag `stock.lots_serials` is off by default) | stock | review 2026-11-21 (pass 2) |
| Two concurrent reorder runs triggering different rules of the same vendor can each open a draft reorder PO (rules are claimed per rule, the PO per vendor is not locked) | two drafts to merge by hand | stock | review 2026-11-21 (pass 2) |
| Re-parenting a category changes which category-scoped price events apply but publishes no `stock.price_rule.changed` | closer quote caches stale until expiry | stock | review 2026-11-21 (pass 2) |

### 12.1 Changes from the UI review (2026-12-01)

- **`GET /v1/stock/low-stock[?warehouse_id=]`** (stock.read): stockable products below their reorder point —
  forecast < `min_qty` for products with a rule, available < `low_stock_threshold` otherwise — with on hand,
  reserved, available, incoming, threshold, source, suggested quantity and the tenant's `low_stock_threshold`.
  Read-only (`POST /reorder-rules/run` is the action that raises events and POs).
- **`ReorderResult.checked`** counts product × warehouse stock levels evaluated, not rules (documented in Go and
  the SDK).
- **Quote `valid_until`** of a product hidden off-season skips store-wide events (they never un-hide it) and points
  at the next boundary that matters (a targeted event or the season start).
- **Demo seed** no longer stores `/demo/stock/<sku>.jpg` images (nothing serves them); fresh seeds have no images
  and the apps show their monograms.
- **D-064**: `Inventory.Reserve`, `Release`, `Commit` and `ExpireReservation` refuse with `module_killed` while stock is killed (row
  below resolved); `Available`, `GetReservation` and the Catalog keep working.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-19 | v0.1.0: catalog, pricing, double-entry inventory, reservations, purchasing, search, seeder | — |
| 2026-11-21 | Adversarial review, pass 2: template type/tracking guard covers variants; bulk import updates go through the same update path (guard, propagation, season events); `decodeOptional` for optional bodies (chunked partial PO receipts were booked in full); draft reorder POs keyed by vendor name when there is no crm contact (and by currency); serial numbers single-unit on PO receipts and never received twice; Bangla digits in live codes; character-based limits with field errors (price event `name_bn`, PO vendor/note on create and edit, reorder rule vendor, operation note); seeder opening stock resumes per warehouse; cached time-zone lookups | — |
| 2026-11-21 | Adversarial review: product lock `FOR NO KEY UPDATE`; same-ref concurrent Reserve replays; nil-warehouse lines fall back beyond the default warehouse; single-pass quant locking (operations, release); one valued move per multi-warehouse commit/return; signed per-direction adjustment events; rune-safe reason truncation and the courier `reason`; reorder claim pattern; `sales.return.received` restock consumer + setting `restock_customer_returns`; single-currency operations; RLS test over every table; tick retries no longer fork the per-tenant chain; variant season changes announced; manual reservations cannot use `order:`/`live:` refs | — |
| 2026-12-01 | UI review: low-stock endpoint, valid_until for hidden products, seed images removed, D-064 | §12.1 |
| 2026-12-25 | Public beta, track B4: `contracts.CatalogFeed` for the POS app's offline catalogue (pos consumes it through the Catalog port) | §6, [pos.md](pos.md) §12 |
| 2026-12-25 | Public beta, track B3: `ReserveRequest.AllowNegative` (per reservation, `stock.reservations.allow_negative`, migration 0004) for POS registers that sell past their stock; the `Branches` and `Inventory` ports gain pos as a consumer | §3, [pos.md](pos.md) |
| 2026-12-07 | Port `contracts.ProductTaxRates.ReplaceTaxRate` (books' scheduled statutory rate switch, P2-11): moves the workspace's products from the old numeric rate to the new one, prices unchanged, audited `stock.product.tax_rate_switched`; `TestReplaceProductTaxRate` | P2-11, D-1096, [books.md](books.md) |
| 2026-12-12 | BUG-0490: products (create, variants, import, `Catalog.CreateProduct`), price events and purchase orders without a currency take the workspace's operating currency instead of BDT; product-scoped price events take their product's; an unreadable workspace profile is 503 `workspace_unavailable` instead of a BDT guess | §3 |
| 2026-12-12 | BUG-0120: `stock.embed_product` is coalesced per product (an edit made while it runs gets exactly one follow-up run). BUG-0561: `contracts.ReservationExpirer.ExpireReservation` on the Inventory port (state `expired`, reason `ttl_elapsed`, kill switch like `Release`); `TestEmbedJobRerunsForAnEditMadeWhileItRuns`, `TestExpireReservationEndsAsExpired` | BUG-0120, BUG-0561 |
| 2026-12-23 | Public beta, track B1 — the branch entity and dimension: `stock.branches` (migration 0003; the default branch of every tenant under the deterministic `platform.default_branch_id`, platform 0005), `warehouses.branch_id`, `operations.branch_id` (filled by `recordOperation`), `/v1/stock/branches` CRUD (archive, never delete), `branch_id` on `POST /moves`, `/moves` and `/operations`, the `contracts.Branches` port, events `stock.branch.created` / `updated`, `branch_id` on `stock.move.completed`; sales (`orders.branch_id`, lines ship from the branch's warehouse), books (`journal_entries` / `journal_lines` / `invoices.branch_id`, branch P&L) and pulse (`order_economics.branch_id`, branch orders and overview) carry the dimension; the demo's second outlet CTG; console Branches page, branch picker on New order, branch filters and columns on Orders, Moves, Order economics, Profit and the P&L; `TestDefaultBranchIDMatchesTheDatabase`, `TestProvisioningCreatesTheDefaultBranch`, `TestBranchCRUD`, `TestOperationsCarryTheirBranch`, `TestBranchMigrationBackfillsASeededDatabase`, sales `TestOrdersCarryTheirBranch`, books `TestEntriesCarryTheirBranch`, pulse `TestOrderEconomicsCarryTheBranch` | §3, §4, §5, §6, §7 |
| 2026-12-24 | Public beta, track B1 review fixes: `branch_mismatch` is checked on every line of a branch operation (the first line decides the operation's warehouse; a later line in another branch's warehouse was accepted and recorded under the explicit branch), a transfer may still send goods to another branch's warehouse; the `locations` usage counter on the Branches port for billing's warn-first ERP limit (`usage.go`, `contracts.LimitLocations`); the rule that an order-driven operation and its COGS follow the warehouse, not the order's branch, written down (§3). Tests `TestOperationsCarryTheirBranch`, `TestBranchesCountLocations`, `modules/all` `TestUsageCountersOnTheRealModules` | §3, §4, §5, §6, §7 |
