# sales — owlKEEPER · Sales module (quote → order → invoice, returns)

> Status: Living · Owner: Sales team · Created 2026-11-18 · Last reviewed 2026-12-02 (country-locked tax, §3.2.1)
> Manifest: `services/core/internal/modules/sales/module.go` · Version: 0.2.0 · Tier: core

## 1. Purpose

`sales` owns the **order**: it prices orders from the catalog (the client never dictates a price), numbers them per
tenant (`SO-2026-000123`), runs the binding order state machine (contract §7, D-044, D-047), reserves / commits /
releases stock through `contracts.Inventory`, records returns, and emits one `sales.order.<status>` event per status
entered so books (invoices), shield (verification, outcomes), pulse (attribution, profit), crm and closer react without
calling back. It provides `contracts.Orders` to closer, checkout, live and shield.

Out of scope: payment capture (shield advance fees, books payments — sales only mirrors amounts it is told about),
invoices and credit notes (books), courier booking (shield), stock valuation (stock), quotes as a separate document
(`sales.quotes` in data-model §4.5 is not built yet — a draft order + `POST /quote` covers the COD use case).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `sales` / `keeper` / `owlKEEPER · Sales` |
| Colour | `#F26B0F` |
| DependsOn | `stock` (catalog + inventory ports), `books` (consumes its invoice/payment events), `crm` (contacts port) — D-027 |
| Permissions | `sales.read` (viewer and every role), `sales.order.manage`, `sales.order.transition`, `sales.return.manage` (sales, admin, owner) |
| Settings | see §8 (pricing, numbering, reservation TTL, auto-cancel, verification mode) |
| Flags | `sales.returns` (default on), `sales.vouchers` (default on; also needs the play module, owlKEEPER vouchers) |
| Actions | `sales.cancel_stale_orders` (tenant), `sales.recalculate_order` (tenant), `sales.force_transition` (tenant, **dangerous**) |
| Publishes | `sales.order.created`, `sales.order.<status>` for the 9 non-draft statuses, `sales.order.amended`, `sales.order.tracking_attached`, `sales.return.requested/received/refunded/rejected` |
| Consumes | `payments.payment.captured` / `.refunded` + `payments.dispute.closed` (`sales__apply_online_payment`, ADR-0021, §3.4), `books.invoice.issued` (`sales__attach_invoice`), `books.payment.recorded` (except books' echo of online payments, `source_module: "payments"`) + `shield.advance_fee.paid` (`sales__apply_payment`; deprecated wallet-kind advances only — rail `payments` is recorded from `payments.payment.captured`, §3.4; an `unallocated` one is held on either rail), `shield.advance_fee.allocated` (`sales__release_advance_hold`, BUG-1009), `shield.advance_fee.expired` (`sales__advance_fee_expired`), `shield.assessment.completed` (`sales__record_assessment`), `stock.reservation.expired` (`sales__reservation_expired`), `crm.contact.merged` (`sales__repoint_contact`), `crm.contact.archived` (`sales__erase_contact`, reason `erasure` only), `ops.module.enabled` / `ops.module.disabled` (`sales__track_modules`) |
| Integrations | none (couriers are shield's) |
| Metrics | `sales_orders_created_total{channel}`, `sales_order_transitions_total{to,forced}`, `sales_stale_orders_cancelled_total{kind}` |

## 3. Domain model

### 3.1 Order state machine (contract §7 + D-044)

```mermaid
stateDiagram-v2
    [*] --> draft
    draft --> pending_verification: confirm (reserve stock, redeem voucher)
    draft --> cancelled
    pending_verification --> voice_confirming
    pending_verification --> advance_required
    pending_verification --> ready_for_dispatch: auto approve
    voice_confirming --> ready_for_dispatch
    voice_confirming --> advance_required: D-044
    advance_required --> ready_for_dispatch
    pending_verification --> cancelled
    voice_confirming --> cancelled
    advance_required --> cancelled
    ready_for_dispatch --> cancelled
    ready_for_dispatch --> dispatched: commit stock
    dispatched --> delivered
    dispatched --> refused
    dispatched --> returned: courier return record
```

`contracts.AllowedTransitions` (platform-owned) is the single source; sales calls `contracts.CheckTransition`. Moving
to the current status is a no-op (idempotent retries). `sales.force_transition` bypasses the guard but still writes
history (`forced = true`), audit (`sales.order.force_transition`) and the normal event (`forced: true` in the payload).

Side effects of entering a status (all in the same transaction as the status change, history, audit and outbox):

| Entering | Side effect |
|---|---|
| `pending_verification` (confirm) | validate phone + address (Line1, District); re-quote prices (`reprice_on_confirm`); snapshot unit cost when the catalog exposes it; redeem voucher; `Inventory.Reserve(ref "order:<id>", tracked non-pre-order lines, TTL order_reservation_ttl_minutes)` (skipped when the order adopted a reservation, e.g. a live lock); set `confirmed_at`; then auto-approve to `ready_for_dispatch` when `verification_mode = auto_approve`, or `shield` mode while no module provides `contracts.Risk` or shield is disabled for the tenant (mirrored from `ops.module.enabled/disabled` into `sales.peer_modules` — business modules may not read platform enablement; no record = enabled) |
| `dispatched` | `Inventory.Commit(ref)`; if the hold expired or vanished, re-reserve (no TTL) and commit under `order:<id>:d<version>`; optional `courier`/`tracking_id` in the same call |
| `delivered` | `cod_collected_minor = total − paid`; through `contracts.OrderDelivery.MarkDelivered` (shield, at the parcel's delivery) what the courier actually collected instead (the parcel's `cod_collected_minor`, capped at the total), so books' COD collection equals what `shield.parcel.settled` later credits (BUG-1010). Nothing for a platform-collected marketplace order |
| `delivered` / `refused` / `returned` **forced** without a dispatch | the reservation is settled as dispatch would (`Inventory.Commit`, re-reserve + commit if the hold expired; best effort), so forced repairs never leave stock held; stock's `return_on_refusal` books refused/returned goods back |
| `returned` | courier return record (`origin = courier`, state `received`, `restock = restock_courier_returns`) |
| `cancelled` | `Inventory.Release(ref)` unless committed; `Vouchers.Release` if redeemed; `cancel_reason`, `cancelled_at` |
| any final status (`delivered`, `refused`, `returned`, `cancelled`) | if the customer's crm contact was erased while the order was in flight, the order is anonymised now, before the event is built (§10) |

### 3.2 Pricing (pure, `pricing.go`)

```
gross_i      = unit_price_i × qty_i                    (catalog QuotePrice at order time; banker's rounding)
amount_i     = gross_i − line_discount_i
D            = manual order discount + voucher discount  (≤ Σ amount_i)
alloc_i      = D allocated ∝ amount_i                    (largest remainder, money.Allocate)
tax_i        = inclusive ? (amount_i − alloc_i)·r/(10000+r) : (amount_i − alloc_i)·r/10000   (per line; the regime's
               rounding — half up for BD and AU; banker's only when the regime is unknown, §3.2.1)
line_total_i = inclusive ? amount_i − tax_i : amount_i  (contract OrderLine.LineTotal, excl. VAT)
subtotal     = Σ line_total_i ;  tax = Σ tax_i
delivery     = override ?? (voucher free delivery | free_delivery_over_minor reached ? 0 : zone charge)
total        = subtotal − D + tax + delivery             (DB CHECK constraint)
```

Zone: the shipping district (case-insensitive, " district"/" city"/" zila"… suffixes ignored) in
`inside_dhaka_districts` → `delivery_charge_inside_dhaka_minor`, else outside. Outside Bangladesh the merchant's own
shipping replaces the zones (§3.2.2): zone `shipping` = `shipping_flat_rate_minor` per order (free over
`free_delivery_over_minor`, or with a free-delivery voucher), zone `pickup` = 0. VAT rate per line = product
`tax_rate_bp`, or `default_tax_bps` when the product has none. With inclusive VAT the customer pays
`Σ amount − D + delivery` whatever the rate. Invariants checked in `pricing_test.go`: total identity, Σ alloc = D,
inclusive VAT never changes the customer total, half-even rounding per line (legacy path).

#### 3.2.1 Country-locked tax (2026-12-02)

Tax is chosen by the workspace country only (`taxpack`, `kb/legal/tax-per-market.md`; not tax advice). `settings()`
loads the workspace's position from books' `contracts.TaxRegimes` (fallback: the built-in regime of the
`contracts.Workspace` country; neither reachable → legacy behaviour) and derives:

- `vat_inclusive` = the regime's consumer default (BD and AU: tax-inclusive) unless an operator set it;
- `default_tax_bps` = the declared registration status's default code (BD `registered_vat` → 1500, AU
  `registered_gst` → 1000, non-charging statuses → 0) unless an operator set it; undeclared keeps the setting
  (0 = VAT-exempt SME);
- **no tax at all** (every catalog line at 0 %, `default_tax_bps` 0) for an UNCONFIGURED country or a declared status
  that charges none (`below_enlistment`, `enlisted_turnover_tax`, `not_registered`, C-LOCK-4 / C-AU-4) — product
  rates are ignored. Stored lines keep their agreed rate on re-pricing;
- rounding per line with the regime's mode (`taxpack.TaxOn`, half up: A$10.05 ex GST → A$1.01; banker's gave A$1.00,
  tax-per-market §7.1);
- each line stores the regime's rate code in `order_lines.tax_code` (migration 0005): `VAT15`, `VAT7_5`, `VATEX`
  (0 % in BD), `GST10`, `GST_FREE` (0 % in AU), `NO_TAX` where no regime is configured **and for a declared status
  that charges no tax** (AU `not_registered`, BD `below_enlistment` / `enlisted_turnover_tax`: no supply under the
  regime, never GST-free / exempt — C-AU-4; a BD `registered_startup_exempt` keeps its own `VATEX`). `tax_rule_code`
  and the order's `taxes[].code` use it; legacy rows keep `VAT<rate>`. books maps codes back to rates (it prefers
  `tax_rate_bp`);
- **a rate outside the regime is refused** (adversarial review 2026-12-02): where the regime computes tax, a newly
  priced catalog line whose rate (the product's `tax_rate_bp`, else `default_tax_bps`) is not one of the regime's
  sales rates in force today — 15 % in an Australian workspace, 10 % in a Bangladeshi one — is 422
  `tax_country_locked` (meta `field`, `product_id`, `line`, `rate_bps`, `regime`, `country`). It used to be charged
  under an invented label (`GST15`), and books then created that code. Stored lines keep their agreed rate. An
  operator rate change (books `tax_rate_overrides`) therefore refuses products that still carry the old explicit rate
  from its effective date until the merchant updates them (products at 0 % follow the status default).

`GET /meta` adds `settings.tax_regime`, `tax_name` ("VAT" / "GST" / ""), `tax_computed` and `tax_warnings`.

Catalog rules: `QuotePrice` decides the unit price and rule (`base`, `season`, `off_season`, `pre_order`,
`event:<code>`). A counter sale (`pos`) or an order keyed in for a branch (`manual`) is quoted at its branch
(`contracts.QuoteAt` → stock's `BranchQuoter`, public beta B7: the branch's price and the promotions limited to it,
when `stock.branch_pricing` is on) on create, on `POST /v1/sales/quote` and on every re-price; the online channels are
quoted without a branch, so they sell at the workspace's prices whichever branch ships the parcel (`pricingBranch`,
`TestPricingBranch`). `Available = false` and `PreOrder = false` (off-season hide) → 422 `product_unavailable`.
`PreOrder` lines are flagged (`pre_order`, `has_pre_order`; `contracts.OrderSnapshot.HasPreOrder` since 2026-12-12, which
shield reads to cap the advance of goods not ready to ship, BUG-0502) and never reserved. A marketplace import recorded
oversold (no stock reserved) is marked `has_pre_order` too, until `ReserveImportedOrder` holds its stock (BUG-1014,
2026-12-18: a merchant-shipped COD import shield verifies counted as ready to ship). The flag is derived, not set once:
every re-price and every other edit (`syncPreOrder`) sets it from the pre-order lines and from whether a confirmed
import still holds no reservation for its stock-tracked lines, so an address, discount or delivery edit, a channel's
reduction (`ReduceImportedOrder`) or a re-reservation that fails for want of stock keeps it (2026-12-19 review). Variants are catalog products with
`ParentID`: a template with `VariantCount > 0` is 422 `variant_required`; a variant line keeps `parent_product_id`. Products with `unit = pcs` reject
fractional quantities. An `expected_unit_price_minor` (HTTP) / `OrderLineInput.UnitPrice` (port) that differs from the
quote is 422 `price_changed`. It is in the order's `currency`, or, when the request names none (the console never
does; `PUT /orders/{id}/lines` has no currency), in the line's own price currency — never assumed taka (BUG-0490: an
AUD product's shown price was refused as `price_changed`).

Order currency: the request's `currency`, else the first line's price currency (every line must match:
`currency_mismatch`). An order with neither — a draft created without lines, a marketplace order (`ImportOrder`) the
channel sent without a currency and whose lines name none — is in the **workspace's operating currency**
(`contracts.Workspace` → `Profile.Currency`), so an Australian draft accepts its AUD products later (BUG-0490: it was
stored in BDT and then refused them as `currency_mismatch`). A marketplace order without a currency takes its lines'
currency first. BDT only when no module provides `contracts.Workspace`; an unreadable profile is 503
`workspace_unavailable` rather than an order in a guessed currency. The console's new-order form, delivery-charge
dialog and returns type their amounts (discounts, advance, delivery charge, refund) in the same currency, the order's or
its lines' (the workspace's before a line is added), labelled with its sign and parsed with its decimals, never as taka
(BUG-1024).

#### 3.2.2 Address and delivery outside Bangladesh (2026-12-18, BUG-0490)

Founders' default of 2026-12-18 under D-1097, built complete **behind the country pack** (on for every non-Bangladeshi
pack, `countrypack.Pack.AddressModel` / `DeliveryModel`, ADR-0019; read through `contracts.Workspace` in
`applyDelivery`; Bangladesh's model where no module provides the port). When identity is there but the profile cannot
be read, nothing about delivery is guessed: create, quote, edits of the customer / address / delivery, every re-price,
`GET` / `PUT /settings/shipping` and the port `contracts.Shipping` answer 503 `workspace_unavailable` (checkout then
ships to the workspace's own country without pickup, never Bangladesh only); `GET /meta` and `GET /stats` still answer
but name no model (`address_model` / `delivery_model` / `delivery_charge.model` ""). Bangladesh is exactly as before.

| | Bangladesh (`bd_district` / `bd_zones`) | Every other country (`international` / `merchant_shipping`) |
|---|---|---|
| Address | Line1 + one of the 64 districts to confirm | Line1 + a **city** to confirm (`contracts.Address.Validate`: `line2`, `city`, `region` are additive fields; an address naming no country is the workspace's own) |
| Phone | a Bangladeshi mobile, required to confirm | optional; any number in E.164 (`addressform.NormalizePhone`: international form, or the national form of a country whose calling code the platform knows, read in the address's country) |
| Delivery charge | inside / outside Dhaka (operator-set settings) | the merchant's own shipping: `shipping_flat_rate_minor` per order, free once `free_delivery_over_minor` is reached; `delivery_method: pickup` (when `pickup_enabled`) is free and needs no address; zones `shipping` / `pickup` (migration `0008_merchant_shipping.sql` widens `orders.delivery_zone`) |
| Who sets it | the Owletly team (operator settings) | the merchant: `GET` / `PUT /v1/sales/settings/shipping` (permission `sales.settings.manage`; keys `shipping_flat_rate_minor`, `free_delivery_over_minor`, `pickup_enabled`, `pickup_instructions` ≤ 300 characters, `ship_to_countries`; any other key 403 `setting_operator_only`; a Bangladeshi workspace 422 `shipping_operator_set`); audited `sales.shipping_settings.updated` |

`delivery_method` (`ship` default, `pickup`) is accepted on create, quote, `PATCH` (before dispatch; a confirmed order
switched back to shipping needs its address) and `contracts.CreateOrderInput`; anywhere pickup is not offered it is 422
`pickup_unavailable`. Every re-price keeps the method (the zone is stored), and `OrderSnapshot.DeliveryMethod` reports
it. A customer phone that is not Bangladeshi is not linked to a crm contact (crm keys contacts by a Bangladeshi mobile):
the order keeps the customer snapshot. Phones elsewhere are read the same way as on the order: `GET /orders?q=` finds
an order by its number as staff type it (`0412 345 678` → `+61412345678`, `orderFilter.QPhone`), and a marketplace
import keeps the buyer's phone in E.164 (Bangladesh keeps dropping a phone that is not a Bangladeshi mobile) and files
an address naming no country, like a contact's default address, in the workspace's own country. `GET /meta` adds `address_model`, `delivery_model`, `shipping_flat_rate_minor`,
`pickup_enabled`, `ship_to_countries` and, for the international model, `address_countries` (each country's address
rules, for the console's address form). The port `contracts.Shipping.ShippingPolicy` gives checkout the policy (model,
currency, flat rate, threshold, pickup and its instructions, countries shipped to, own country first); the charge itself
always comes from `QuoteOrder`. Shipping amounts are in the workspace currency; an order in another currency is charged
the same minor amounts (as the Dhaka zones were). `GET /stats` `delivery_charge` follows the model too: `model`,
`currency` and only that model's amounts (`inside_dhaka_minor` / `outside_dhaka_minor` in Bangladesh;
`shipping_flat_rate_minor`, `free_delivery_over_minor`, `pickup_enabled` elsewhere), so the console's sales dashboard
names the shop's shipping and sends the merchant to the Checkout links page (where `ShippingSetting` edits it) instead
of quoting the Dhaka charges. Tests: `TestMerchantShippingOutsideBangladesh`, `TestMerchantShippingPricing`,
`TestShippingIsNotGuessedWithoutTheWorkspace`, `TestInternationalPhonesAreSearchedAndImported`; through the real modules (identity, stock, sales, checkout)
checkout's `TestInternationalCheckoutThroughTheRealModules`; console `intlOrder.test.tsx`.

### 3.3 Other invariants

* Numbers are gapless per tenant and series (`<prefix>-<Dhaka year>`), allocated under a row lock in the business tx.
* Every write bumps `version`; edits/transitions accept `version` and return 409 `version_conflict` when stale.
* Draft-only edits: voucher code, payment method, channel. Pre-dispatch edits: customer, address (re-prices delivery),
  notes, discount, delivery override, lines (re-quoted, re-reserved). Confirmed edits emit `sales.order.amended`.
* Line edits re-quote prices; a voucher already redeemed (confirmed order) keeps its stored terms, capped at the new items
  total (play would reject re-validating it). A gift-product voucher's zero-priced line is managed by sales: it is
  re-added on every re-pricing and must not be sent in `PUT /lines`. At confirmation (`reprice_on_confirm`) a voucher is
  validated afresh when the re-quoted prices changed.
* Dispatched and later orders are immutable except by transition (books has invoiced them).
* Returns (`requested → received → refunded`, `requested → rejected`) only on `delivered` orders; Σ returned qty per
  line ≤ ordered qty (rejected returns don't count); default refund = what the customer paid for those units, capped at
  what is still refundable. **Σ refund of an order's non-rejected returns ≤ the order total** (create, `PATCH` and
  `/refund` all check it under the order's row lock; 400 `validation_failed`, field code `exceeds_refundable`).
* Automatic cancellations (stale sweep, `shield.advance_fee.expired` with `action = cancel`) re-check their condition on
  the locked order (`transitionOpts.Guard`): an order paid, verified or edited after it was selected is left alone
  (`order_moved_on`, counted neither as cancelled nor as failed).
* Unit cost is snapshotted from `Catalog.UnitCost` at confirmation, also when `reprice_on_confirm = false` (prices are
  then kept, costs refreshed).
* **Counter sales** (owlERP POS, 2026-12-25, public beta track B3): an order of channel `pos` whose `source.pos_sale_id`
  names a pos sale is handed over at the counter — no delivery charge whatever the zone (the override is fixed at 0), no
  shipping address and no phone required to confirm it, and it is approved to `ready_for_dispatch` at confirmation
  whatever `verification_mode` says (paid at the till: no COD risk to verify; reason `counter_sale`); with
  `CreateOrderInput.AllowNegativeStock` its reservation may
  go past the stock on hand (`ReserveRequest.AllowNegative`; the register sells past its stock and pos flags the sale).
  With `CreateOrderInput.PricedAt` (B4) its lines are priced at the instant the till sold it rather than now — an
  offline sale replayed later is priced as the till showed it, so a price event that began in between does not refuse it
  as `price_changed`; an instant ahead of now, or more than 30 days back (`counterPriceMaxAge`), is priced now, and pos
  bounds it tighter by the sale's session and its `max_offline_hours`. `QuoteOrder` prices at the same instant
  (`createInput.pricedAt`), so pos can compare a back-dated sale's price then and now (a cashier's back-dated sale is
  never cheaper than now, [pos.md](pos.md) §3; BUG-1343). Only the Orders port sets `source.pos_sale_id` (`POST /orders` drops it); a pos-channel order without it is an
  ordinary order. pos walks it to delivered through `Transition` and records its payments with `RecordPayment`, so
  stock, COGS, revenue and VAT post as for every order ([pos.md](pos.md) §3).

### 3.4 Money on the order: online payments, due and refund due (2026-12-01, ADR-0021)

* **Online payments are recorded from payments' events** (`payments.go`): `payments.payment.captured` (purpose
  `order_prepayment` → kind `prepaid`, `advance_fee` → `advance`; ref `sales.order`) adds a row with dedupe key
  `payments:<attempt id>`; `payments.payment.refunded` a `refund` row `payments:refund:<refund id>`;
  `payments.dispute.closed` with outcome `lost` a `refund` row `payments:dispute:<dispute id>`. `books.payment.recorded`
  with `source_module: "payments"` is books' echo of the same money and is ignored. Idempotent by dedupe key.
* **shield's advance fee (2026-12-02, ADR-0021 step 4)** is collected through payments: its capture arrives as
  `payments.payment.captured` (purpose `advance_fee`, kind `advance`, `payments:<attempt>`) and its refund as
  `payments.payment.refunded`. `shield.advance_fee.paid` with `rail: "payments"` (or a `payment_attempt_id`) is
  therefore **ignored** (it announces the same money); only deprecated wallet-kind advances (`rail` `wallet` or no
  rail) are still recorded from it (`advance:<id>` / `<wallet>:<trx>`). One row per advance however often either event
  is redelivered (`shield/advance_books_integration_test.go`).
* **Held advances (2026-12-18, BUG-1009).** A late, duplicate or mismatching advance (`shield.advance_fee.paid` with
  `unallocated: true`, either rail) is money shield holds to refund to the shopper, not a payment of the order.
  `sales.payment_holds` records the hold under what links it to the money's rows (`order_payments.hold_ref`):
  `attempt:<id>` for an advance collected through payments (its capture, refunds and lost chargebacks carry the
  attempt), `advance:<id>` on the wallet rail (shield's row and books' echoes of it and of its refunds,
  `books.payment.recorded` `source_ref`). While held, those rows count in neither `paid_minor`, `advance_paid_minor`
  nor `due_minor`; `held_minor` (API) and `Totals.Held` (snapshot) show the held money net of its refunds.
  `shield.advance_fee.allocated` (the merchant reinstated the order) releases the hold for good: the money then
  counts as paid. The hold and the money arrive in any order (a release seen first wins). A return refunded through
  payments never refunds from a held attempt (shield refunds it itself) and `onlineHeld` leaves it out
  (`payment_holds_integration_test.go`). books' echo of a wallet advance without a trx id now shares shield's
  `advance:<id>` row instead of adding a second one (`books:<payment id>`; it was counted twice).
* **`Orders.RecordPayment`** (additive) records a payment row with the caller's dedupe key inside the caller's
  transaction; checkout records a capture with the same `payments:<attempt>` key before confirming a pay-first order,
  so the money is on the order before shield assesses it, and sales' consumer later counts it once.
  **`Orders.SetPaymentMethod`** (additive) changes a draft's method (the pay-first COD fallback).
* **`due_minor`** (API, snapshot `Totals.Due`, every event's `due_minor`) is what is still to be collected from the
  customer: `total − paid` while the order is open; **0 for refused, returned and cancelled orders** (nothing will be
  collected — the E2E found refused orders still owing their total); for delivered orders what neither the prepayment
  nor the COD collection covered (normally 0) — books' echo of the collection (`books.payment.recorded`, method
  `cod_courier`) is in `paid_minor`, so only the rest of `cod_collected_minor` is subtracted (**`cod_paid_minor`**, the
  collection already recorded as a payment, derived from the payment rows; migration 0009, BUG-1084: a partial
  collection's rest vanished once books had posted it; migration 0010 derived it once for the orders books had
  echoed before the column existed, under `SET LOCAL app.bypass_rls` because RLS is forced for the owner too; the
  SDK's `Order.cod_paid_minor` is optional for older servers). **`refund_due_minor`** (API) is the money held that the outcome does not
  justify: everything still paid on a refused / returned / cancelled order, any overpayment otherwise (two online
  attempts both paid, a capture after the COD switch). Refunds recorded on the order (online refunds, lost
  chargebacks) reduce `paid_minor`, so `refund_due_minor` reaches 0 once the money went back. (books' advance policy
  may *retain* an advance fee as income — an accounting choice; the customer-facing figure stays here.)
  `OrderSnapshot.IsPrepaid()` now reads `paid ≥ total` (it read `due = 0`, which is also true for those closed orders).
* **Marketplace orders whose money the channel collects** (2026-12-05, Owletly connect run 4; BUG-0704):
  `source.marketplace.platform_collected` (Shopify Payments, every Daraz order — cash on delivery included — Amazon,
  Whop) means the buyer pays the channel, not the merchant: **`due_minor` is 0** (snapshot `Totals.Due` and events'
  `due_minor` too: never courier COD, never "to collect") and **`channel_due_minor`** (API) is what the channel owes: the
  total while the order stands (open or delivered), 0 once cancelled, refused or returned. It is paid out through the
  connection's clearing account (connect's order link shows the payout that settled it). `payment_method` stays
  `prepaid` (the merchant's courier collects nothing); how the buyer pays the channel is
  `source.marketplace.payment_method` (`cod` for a Daraz COD order). Before, a Daraz COD order showed "prepaid" and a
  full "to collect" at once. Merchant-shipped COD marketplace orders (WooCommerce COD: not platform-collected) keep their
  due as before.
* **Returns of orders paid online are refunded through payments**: refunding a return (`POST /returns/{id}/refund`)
  of an order holding online money enqueues `sales.refund_online_payment` in the same transaction. The job refunds
  the return's amount (at most what is held online; the rest is a cash refund outside payments) through
  `contracts.Payments.Refund`, newest captured attempt first, one refund per return and attempt
  (`sales.online_refunds`). Every refund is recorded `requested` before payments is called; a retry first settles
  rows whose outcome is unknown by reading the attempt (its refunded amount grew by the row's amount → done) and
  counts an unknown ask as asked, so money is never refunded twice. The outcome comes back as
  `payments.payment.refunded` (paid goes down; books pays the return's credit note).

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `sales.number_series` | per-tenant counters `SO-2026`, `RET-2026` | RLS; `UNIQUE (tenant_id, series)` |
| `sales.orders` | the order (status, customer snapshot incl. raw phone, address jsonb, money, risk, courier, reservation, source jsonb, voucher, invoice link, lifecycle timestamps, `version`, `branch_id` — the branch it was taken for, `stock.branches` without an FK, public beta B1) | RLS; `UNIQUE (tenant_id, number)`, partial unique `(tenant_id, idempotency_key)`; total CHECK |
| `sales.order_lines` | priced lines with snapshots (sku, name, attributes, variant template `parent_product_id`, unit price/cost, discounts, VAT, price rule, pre-order) | RLS; FK to orders |
| `sales.order_status_history` | every transition (from, to, reason, actor, forced, at) | RLS |
| `sales.order_payments` | money applied to an order: `prepaid` at creation, `advance` fees, books `payment`s, and books `refund`s (outbound payments, subtracted); `hold_ref` links the rows of an advance shield may hold (BUG-1009) | RLS; `UNIQUE (tenant_id, dedupe_key)` — consumer idempotency; `paid_minor = Σ received − Σ refunded` over rows not held (≥ 0), `advance_paid_minor ≤ paid_minor`, `held_minor` = the held rows' net |
| `sales.payment_holds` | advances shield holds to refund (`held`) or reinstated (released, final), keyed `attempt:<id>` / `advance:<id>` (migration 0007, BUG-1009) | RLS; PK `(tenant_id, ref)` |
| `sales.returns`, `sales.return_lines` | customer RMAs and courier returns | RLS; one courier return per order |
| `sales.peer_modules` | other modules' per-tenant enablement mirrored from `ops.module.enabled/disabled` (only `shield` is read today) | RLS; `UNIQUE (tenant_id, module_id)`; older events ignored (`changed_at`) |
| `sales.online_refunds` | refunds sales asked payments for when a return of an order paid online was refunded (return, attempt, amount, refunded-before, payments refund id, status requested / pending / succeeded / failed) | RLS; `UNIQUE (tenant_id, return_id, attempt_id)` |

Online payments use `sales.order_payments` with `payments:*` dedupe keys (§3.4).

Migrations: `0001_schema.sql` (schema, platform stub) · `0002_orders.sql` (everything above) · `0003_refunds_erasure.sql`
(payment kind `refund`; `orders.pii_erasure_requested_at`, `orders.pii_erased_at`) · `0004_online_payments.sql`
(`sales.online_refunds`) · `0008_merchant_shipping.sql` (`orders.delivery_zone` also `shipping` / `pickup`, §3.2.2) ·
`0011_branch.sql` (2026-12-23, B1: `orders.branch_id`, every existing order backfilled to its workspace's default branch,
`platform.default_branch_id(tenant_id)`; the create command fills it through `contracts.Branches`, or with
`contracts.DefaultBranchID` when stock's port is absent).
Applied migrations are never edited: add a new one. No FKs to other schemas (D-048). Volume: one row per order + ~1.5 lines + ~5 history rows; indexes lead with `tenant_id`.

## 5. API

All under `/v1/sales`, tenant from the credential, `Idempotency-Key` honoured on POST by the platform.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /orders?status=a,b&channel=&contact_id=&platform=&connection_id=&branch_id=&from=&to=&q=&limit=&cursor=` | `sales.read` | list (newest first; `branch_id` = one branch's orders (B1); `from`/`to` are dates of the workspace's zone, the dashboard's business days (BUG-1043), or RFC 3339; `q` = number/name/phone; 2026-12-05: `platform` = marketplace orders of one channel platform (`source.marketplace.platform`, e.g. `daraz`), `connection_id` = of one connect connection) |
| `GET /orders/{id}` · `GET /orders/by-number/{number}` | `sales.read` | order with lines, taxes, history, `allowed_transitions` |
| `POST /quote` | `sales.order.manage` | price without saving (same body as create) |
| `POST /orders` | `sales.order.manage` | create a draft (`submit: true` confirms at once). `branch_id` (B1): the branch the order is taken for, default the workspace's default branch; lines without a `warehouse_id` ship from the branch's default warehouse (default-branch orders keep stock's own fallback); a line that names another branch's warehouse ships from there, and stock reports that shipment and books its COGS under the warehouse's branch, not the order's (stock.md §3); 400 for an unknown branch, 422 `branch_archived` |
| `PATCH /orders/{id}` | `sales.order.manage` | edit header fields (see §3.3) |
| `PUT /orders/{id}/lines` | `sales.order.manage` | replace lines (re-quoted) |
| `POST /orders/{id}/confirm` · `/cancel` | `sales.order.manage` | draft → pending_verification · → cancelled |
| `POST /orders/{id}/recalculate` | `sales.order.manage` | same as the action |
| `POST /orders/{id}/transition` `{to, reason, version, courier?, tracking_id?}` | `sales.order.transition` | any allowed transition; **409 `channel_fulfilled`** (2026-12-05) for `to: dispatched` ("hand to courier") and — since the reliability review — `to: delivered` ("Mark delivered") of a channel-fulfilled marketplace order (Daraz delivery, Amazon FBA): the channel ships and delivers it — the owner marks it packed with connect's ready-to-ship and the channel's status sync moves it (through `contracts.Orders.Transition`, which is not refused). Forced transitions (`sales.force_transition`) are not refused |
| `POST /orders/{id}/tracking` | `sales.order.transition` | attach courier + tracking id; **409 `channel_fulfilled`** for a channel-fulfilled marketplace order (2026-12-05: the channel's carrier and tracking come through connect, `contracts.Orders.AttachTracking`, which is not refused) |
| `GET /returns?state=&order_id=` · `GET /returns/{id}` | `sales.read` | returns |
| `POST /returns` · `PATCH /returns/{id}` | `sales.return.manage` | create / edit a requested return |
| `POST /returns/{id}/receive` · `/refund` · `/reject` | `sales.return.manage` | return state machine (no hard delete: reject keeps the audit trail) |
| `GET /stats` (`branch_id`) | `sales.read` | dashboard: today / 7 d / 30 d windows of the workspace's business days (`timezone`, `business_date`), counts by status, GMV, AOV, delivery rate, by channel, all in the workspace's operating currency (`currency`); the whole workspace's, one branch's (`branch_id`) or — for a branch-scoped caller — their branches' only (B2; the answer's `branch_ids` says which, absent for the workspace; a branch outside the scope is 403 `branch_forbidden`); orders in other currencies counted and summed apart per window (`other_currencies`: `orders`, `gmv_minor` and `by_channel` per currency, never added in; BUG-1025). Pages that count every order (the console home page's Orders today and channel mix) add the counts and keep each currency's value apart. BDT and Asia/Dhaka where the workspace profile names none or cannot be read (the answer says so); `delivery_charge` by the workspace's delivery model (§3.2.2) |
| `GET /meta` | `sales.read` | statuses, transitions, channels, pricing settings (and the address / delivery model, §3.2.2), feature switches for the console |
| `GET /settings/shipping` · `PUT /settings/shipping` | `sales.read` · `sales.settings.manage` | the workspace's delivery model and, outside Bangladesh, the merchant's own shipping (§3.2.2); `editable` false in Bangladesh, where `PUT` is 422 `shipping_operator_set`; both 503 `workspace_unavailable` while the workspace's model cannot be read |

Error codes: `invalid_transition` (409), `version_conflict` (409), `idempotency_conflict` (409), `product_unavailable`,
`price_changed`, `insufficient_stock` (from stock), `currency_mismatch`, `order_empty`, `order_not_draft`,
`order_not_editable`, `manual_discounts_disabled`, `vouchers_unavailable`, `voucher_*` (play's typed errors),
`tracking_not_allowed`, `returns_disabled`, `order_not_delivered`, `nothing_to_return`, `invalid_return_transition`,
`return_not_editable`, `pickup_unavailable`, `shipping_operator_set` (422 unless noted), `setting_operator_only` (403),
`catalog_unavailable` / `inventory_unavailable` (503).
No public routes, no hooks. TS client: `packages/sdk/src/modules/sales.ts` (`@owletly/sdk/modules/sales`).

## 6. Ports and integrations

| Port | Direction | Notes |
|---|---|---|
| `contracts.Orders` | provides | `CreateOrder`, `CreateOrderWith` (voucher, adopted reservation ref, campaign), `QuoteOrder`, `GetOrder`, `GetOrderByNumber`, `ListOrdersByContact`, `Transition`, `AttachTracking`, `UpdateShippingAddress`, `RecordPayment` and `SetPaymentMethod` (additive 2026-12-01, §3.4). Joins the caller's tenant transaction when ctx carries one (`db.WithTx`). |
| `contracts.OrderDelivery` | provides (2026-12-18, for shield; `port.go`) | `MarkDelivered(order, cod_collected_minor?, reason)`: → delivered recording what the courier collected (shield's parcel) as `cod_collected_minor` and in `sales.order.delivered`, instead of the order's own due (a held advance sales had not left out yet, a partial collection). Capped at the total; nil = own due; a delivered order stays as first recorded. Test: `TestMarkDeliveredRecordsTheCourierCollection` (BUG-1010) |
| `contracts.Shipping` | provides (2026-12-18, for checkout; `shipping.go`) | `ShippingPolicy(tenant)`: the delivery model and, outside Bangladesh, the merchant's shipping (flat rate, free-over threshold, pickup + instructions, countries shipped to) that checkout's page offers and validates against (§3.2.2; BUG-0490). Read-only |
| `contracts.UsageCounter` | provides (extension of `Orders`, 2026-12-11) | `CountUsage(orders_per_month)`: orders that left draft (`confirmed_at`) in the month, imported channel orders included — billing's warn-first limit ([billing.md](billing.md) §3.11.8; `usage.go`) |
| `contracts.MarketplaceOrderReducer` | provides | `ReduceImportedOrder` (2026-12-05, for connect; `marketplace_reduce.go`): a channel lowered an imported order that is not dispatched yet — each line drops to the channel's live quantity of its product (cancelled lines leave; never up; line discount and the channel's own tax `CHANNEL` / `CHANNEL_REMITTED` shrink in proportion, other lines are priced again at their rate), the total to the channel's (the rest becomes order discount), the reservation is made again without expiry (the removed quantities are released). Emits `sales.order.amended`; idempotent; 422 `order_not_editable` once dispatched (books credits it then). Test: `TestReduceImportedOrder`. |
| `contracts.CounterPricing` | provides (2026-12-25, for the POS app, B4; `port.go`) | `PricingTerms`: the terms `computePricing` runs with for the workspace — `vat_inclusive`, the regime's rounding, `default_tax_bps`, whether the workspace charges no tax — so a till prices an offline sale as sales will when it is replayed (`EffectiveRateBP` gives a product's rate). Test: `TestCounterPricingTermsAndPricedAt` |
| `contracts.OrderReturns` | provides (2026-12-25, for pos; `returns_port.go`) | `ReturnAtCounter(order, lines by product, reason, restock, refund?)`: a return of a delivered order created, received and refunded in one transaction through `createReturn` / `receiveReturn` / `refundReturn` (their events, audit and online refund job), so stock books the goods back and books credits the invoice as for any return; a product on several lines is taken from them in order. The money paid back is the caller's (pos pays it out of the till through books). Tests: `TestCounterReturnLines`, pos `TestCounterReturnAndSessionClose` |
| `contracts.OrderTrainingSource` | provides (2026-12-25, for ops' training export, beta D5; `training.go`) | `TrainingRecords(tenant, period, cursor)`: the workspace's consented first-party orders (provenance `owletly`, consent `granted`, not erased), oldest first, de-identified: channel, status, currency, payment method, delivery zone, district, the amounts and the lines as sold (name, SKU, quantity, prices); never the customer, phone, e-mail, address lines, notes or ids. Nothing while the workspace is not opted in. Test: `TestOrderTrainingProvenanceAndConsent` |
| `contracts.TrainingPolicy` | consumes (closer, lazy; beta D5) | whether the workspace is opted in as an order is created: a first-party order is then `granted`. Without closer every order is `withheld` or `never` |
| `contracts.Payments` | consumes (payments, lazy) | `AttemptsFor`, `GetAttempt`, `Refund` — the online refund of returns (job `sales.refund_online_payment`) |
| `contracts.Catalog` | consumes (stock, lazy) | `GetProduct`, `QuotePrice`, `SearchProducts` (seed); `VariantCount`/`ParentID` for variants. `UnitCost` (moving-average cost, now part of the contract) — snapshotted on every line at confirmation. |
| `contracts.Inventory` | consumes (stock, lazy) | `Reserve`/`Release`/`Commit`, refs `order:<id>` (`:r<v>` after a line change, `:d<v>` for a dispatch-time re-reserve). Calls run in a SAVEPOINT so a provider error cannot poison the order transaction. |
| `contracts.Contacts` | consumes (crm, optional) | `GetContact` (fill snapshot) / `UpsertByPhone` (link or create). Without crm orders keep the snapshot only. |
| `contracts.Vouchers` | consumes (play, optional, lazy) | `Validate` when priced, `Redeem` on confirm, `Release` on cancel before dispatch. Missing provider or flag off → 422 `vouchers_unavailable`. |
| `contracts.Risk` | presence check only | decides auto-approval in `verification_mode = shield`; shield itself reacts to `sales.order.pending_verification`. |

## 7. Events

Payloads are in the [event catalog](../event-catalog.md) §3.5. Every `sales.order.*` event carries the catalog's common
fields **plus `snapshot`** (a `contracts.OrderSnapshot` with PII removed: no name/phone/email/notes, address reduced to
district/division/country, and city/region for an international address) so consumers never need to call back for amounts or lines; `phone_hmac` + `pepper_version`
are included when `OWLETLY_PII_PEPPER` is set. Extra fields: `status`, `items_total_minor`, `voucher_discount_minor`,
`advance_paid_minor`, `due_minor`, `vat_inclusive`, `payment_method`, `delivery_zone`, `shipping_district`,
`has_pre_order`, `order_version` (= `version`), `seeded`, `forced`, per-line `name`, `unit_cost_minor`,
`order_discount_minor`, `tax_rate_bp`, `pre_order`, `tracked`, `warehouse_id`, `parent_product_id`; `variant_id` = `product_id` when the
product is a variant (catalog variants are products with a parent), else null. Voucher codes are never published.

`sales.return.*` (new, to be added to the catalog): `return_id, number, order_id, order_number, state, origin, reason,
restock, currency, refund_minor, contact_id, lines[{order_line_id, product_id, sku, qty, warehouse_id, refund_minor}],
occurred_at`. stock should restock from `sales.return.received` when `restock = true` (customer RMAs); courier returns
are covered by `sales.order.returned`, so no `sales.return.*` event is published for them.

**Size budget** (catalog §2 rule 8, hard limit 64 KiB): an event is kept under 56 KiB. `snapshot.lines` (a duplicate of
`lines` that no consumer reads) is trimmed first (`snapshot_lines_truncated: true`), then `lines` is halved until the
payload fits (`lines_truncated: true` → fetch with `Orders.GetOrder`); totals and taxes are never trimmed. Ordinary
orders (≈ 1–10 lines, 3–8 KiB) are untouched; before this a 100-line order produced a ~100–200 KiB event.

Consumers are idempotent: inbox + own guards (`order_payments.dedupe_key` = `<method>:<trx>` when a wallet trx id is
known — shield and books report the same bKash payment once, and whichever arrives second upgrades a plain `payment` to
`advance` — else `advance:<id>` / `books:<payment_id>`; refunds (`books.payment.recorded` with `direction = outbound` or
`refund_of`) are keyed `refund:books:<payment_id>` and never merged with the payment they refund; assessments ignore
stale `occurred_at`; unknown orders are ignored; `ops.module.*` keeps the newest `occurred_at` per module; erasure skips
orders already erased or already scheduled).

## 8. Settings, flags and actions

| Key | Kind | Default | Effect |
|---|---|---|---|
| `order_prefix` / `return_prefix` / `number_digits` | setting | `SO` / `RET` / 6 | `SO-2026-000123` |
| `delivery_charge_inside_dhaka_minor` / `_outside_dhaka_minor` | setting | 7000 / 13000 | zone charges (paisa) |
| `inside_dhaka_districts` | setting | `["Dhaka","ঢাকা"]` | districts charged the inside rate |
| `free_delivery_over_minor` | setting | 0 (off) | free delivery when items − discounts ≥ value; outside Bangladesh the merchant's free-shipping threshold (set through `PUT /settings/shipping`) |
| `shipping_flat_rate_minor` / `pickup_enabled` / `pickup_instructions` / `ship_to_countries` | setting (the merchant's, outside Bangladesh) | 0 / false / "" / [] | the merchant's own shipping (§3.2.2): flat rate per order (0 = free), pickup and where / when, the countries shipped to besides the workspace's own; ignored in Bangladesh |
| `vat_inclusive` / `default_tax_bps` | setting | true / 0 | catalog prices include VAT; rate for products without one (0 = VAT-exempt SME). Both follow the country's regime and the declared registration status unless an operator sets them; no tax is computed in UNCONFIGURED countries or for non-charging statuses (§3.2.1) |
| `order_reservation_ttl_minutes` | setting | 2880 | stock hold lifetime from confirm (0 = until dispatch/cancel) |
| `auto_cancel_unverified_hours` / `auto_cancel_statuses` | setting | 72 / `pending_verification`, `voice_confirming` | stale sweep for unverified orders (0 = off); **orders with money paid are never auto-cancelled**; `advance_required` is opt-in (unpaid advance fees go to merchant review, D-046) |
| `auto_cancel_draft_hours` | setting | 168 | abandoned drafts (0 = off) |
| `verification_mode` | setting | `shield` | `shield` / `auto_approve` / `manual` (§3.1) |
| `reprice_on_confirm` | setting | true | re-quote draft prices at confirm |
| `max_lines_per_order` / `max_line_qty` | setting | 100 / 1000 | input limits |
| `allow_manual_discounts` | setting | true | line/order discounts by staff/API |
| `restock_courier_returns` | setting | true | courier returns recorded as restockable |
| `sales.returns` / `sales.vouchers` | flag | on / on | customer RMAs / voucher codes |
| `sales.cancel_stale_orders` `{dry_run?, older_than_hours?}` | action | — | run the sweep now (it also runs hourly per tenant) |
| `sales.recalculate_order` `{order_id}` | action | — | drafts: re-quote; confirmed pre-dispatch: re-apply delivery/VAT settings (unit prices kept); emits `amended` only when something changed |
| `sales.force_transition` `{order_id, to, reason}` | action, dangerous | — | repair stuck orders; stock side effects best effort |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `Health()`: `db` ping; `catalog`/`inventory` ports present (missing → `degraded`: orders cannot be priced or reserved); `contacts`, `vouchers`, `risk` presence. Metrics above; a flat `sales_order_transitions_total{to="ready_for_dispatch"}` with rising `pending_verification` means shield is not verifying. |
| Failure modes | 422 `insufficient_stock` on confirm → stock levels/reservations (stock). Orders piling up in `pending_verification` → shield consumer dead-lettered or killed (ops events/inbox) — auto-cancel will start after `auto_cancel_unverified_hours`; raise it or set `verification_mode = manual` during an incident. `vouchers_unavailable` → play not installed or `sales.vouchers` off. `catalog_unavailable` → stock killed/missing. |
| Kill switch | API 503 `module_killed`; consumers and the sweep job pause (D-059). The `contracts.Orders` port keeps working for other modules (D-064 open question). |
| Replay / repair | Consumers are idempotent: replay dead letters from ops. Stuck order → `sales.force_transition` (audited). Wrong totals after a settings change → `sales.recalculate_order`. |
| Jobs | `sales.stale_sweep`: per tenant, self-rescheduling every full hour while the tenant has drafts/unverified orders; enqueued by every create/confirm (unique key per tenant + hour). Max 5 attempts, 5 min timeout. |
| Pages | none directly; mass auto-cancellation would show as `sales_stale_orders_cancelled_total` spikes (SEV2 if wrong, incidents/README.md §3). |

### Demo data (`owletly seed`, tenant "Dhaka Threads Ltd.")

~63 orders over 90 days, created through the real service and state machine with backdated timestamps (`seeded =
true`): 25 delivered, 6 refused, 1 returned (≈78 % delivery rate), 4 cancelled, 6 dispatched, 5 ready for dispatch,
3 voice confirming, 2 advance required, 5 pending verification, 6 drafts; channel mix mostly messenger, then
instagram/whatsapp, then web/live/manual; some ad-attributed (`campaign_id = dt-winter-collection`), up to 5 delivered orders bKash-prepaid
(full or advance). Order ids are UUIDv5 of the tenant + index (re-runs skip / resume). Products come from
`Catalog.SearchProducts("")` (stock's seed); without a catalog the sales seed logs and skips (re-run later).
History has **no stock effects** and publishes only outcome events (dispatched, delivered, refused, returned,
cancelled, `seeded: true`, `reservation_ref: null`); open orders reserve stock when possible and publish their
current status event. The two most recently delivered demo orders get a customer return each (one `requested`, one received and `refunded`; created once, `sales.returns` on). Customers are **crm's demo contacts** (crm.md §4.1, phone of contact NN = `+880` + operator
cycling 17/18/19/15/16/13 + `115000` + NN), so `Contacts.UpsertByPhone` returns crm's seeded contact (with its imported
history and `risk:high` tags) instead of creating duplicates; without crm the orders keep the same snapshot data.
Refusals are concentrated on crm's four `risk:high` contacts; contact 40 (blocked prank orders) and the chat-only
contacts 22/25/30 are never used.

| crm # | Phone | Name | District | | crm # | Phone | Name | District |
|---|---|---|---|---|---|---|---|---|
| 1 | +8801711500001 | Farhana Akter | Dhaka | | 15 | +8801911500015 | Sumaiya Rahman | Dhaka |
| 2 | +8801811500002 | Rakibul Hasan | Dhaka | | 17 | +8801611500017 | Lamia Haque | Dhaka |
| 3 | +8801911500003 | শারমিন সুলতানা | Chattogram | | 18 | +8801311500018 | Rafiul Karim | Rangpur |
| 4 | +8801511500004 | Tanvir Ahmed | Dhaka | | 19 | +8801711500019 | Afsana Mimi | Barishal |
| 5 | +8801611500005 | Mahmuda Khatun | Rajshahi | | 20 | +8801811500020 | Zahid Hasan | Dhaka |
| 7 | +8801711500007 | Jannatul Ferdous | Dhaka | | 31 | +8801711500031 | Shirin Akter | Dhaka |
| 8 | +8801811500008 | Arif Hossain | Khulna | | 32 | +8801811500032 | Noman Siddique | Chattogram |
| 9 | +8801911500009 | Nadia Islam | Dhaka | | 33 | +8801911500033 | Fahima Yasmin | Dinajpur |
| 11 | +8801611500011 | Ruma Begum | Narayanganj | | 35 | +8801611500035 | Rehana Parvin | Dhaka |
| 12 | +8801311500012 | Imran Kabir | Cumilla | | 6 | +8801311500006 | Sabbir Rahman (risky) | Sylhet |
| 13 | +8801711500013 | Tasnim Chowdhury | Dhaka | | 10 | +8801511500010 | Shakil Mia (risky) | Gazipur |
| 14 | +8801811500014 | মোঃ জসিম উদ্দিন | Bogura | | 16 | +8801511500016 | Kamrul Islam (risky) | Mymensingh |
| | | | | | 34 | +8801511500034 | Saiful Islam (risky) | Narsingdi |

## 10. Security and privacy

Raw phone, name, email, address and notes live only in `sales.orders` (tenant table, forced RLS) and are returned by
the authenticated API and the port. **Erasure** (security.md §6.5): `crm.contact.archived` with reason `erasure` anonymises
the contact's orders — customer name/phone/email, street-level address (district/division/country are kept for zones and
statistics), order and line notes, return notes; amounts, lines, numbers, history and the contact id stay; `pii_erased_at`
is set. Drafts and finished orders are erased at once; orders in flight (confirmed, not yet final) keep what the courier
needs and are erased on their final transition, before that event is built, so it carries no `phone_hmac` (the network
must not learn new outcomes for an erased person). Plain archiving (`reason = archived`) keeps the data. Events and audit records carry no PII (redacted snapshot, `phone_hmac`); voucher
codes (bearer secrets) are API-only. All SQL is parameterised; every route is permissioned; the tenant comes from the
credential. Port callers are trusted modules but still go through validation, pricing and the state machine.

## 11. Testing

`go test -p 2 ./internal/modules/sales/...` (integration tests need `OWLETLY_TEST_DATABASE_URL`).
Branch scoping (public beta B2, 2026-12-24; [identity.md](identity.md) §8): `TestBranchScopedOrdersIsolation` — a
cashier of CTG reads CTG's orders only (list, id, number and the dashboard's counts, `GET /stats`; the MAIN filter is
403 `branch_forbidden`), a branch manager of CTG takes orders for CTG only (a refused order creates no crm contact)
and edits, cancels and returns CTG's only; the check sits in the store's order loaders, so every path is covered.
`POST /quote` refuses what create refuses (review of B7): the branch named, or the default one, must be in the caller's
scope, so a CTG manager's quote without `branch_id` is 403 rather than priced at MAIN with MAIN's branch prices.
Unit: `pricing_test.go` (table tests: zones, inclusive/exclusive VAT, banker's rounding, discount allocation, free
delivery, overrides, invariants), `domain_test.go` (manifest + settings schema/defaults, zones, payment method,
numbering, return state machine, refunds, PII-free event payload), seed plan (every step allowed by
`AllowedTransitions`, delivery mix). Integration (`sales_integration_test.go`, fakes embed the port interfaces):
lifecycle over HTTP with RBAC, optimistic locking, events and snapshots; auto-approve; off-season/pre-order/stock
errors with rollback; zones/VAT/settings; vouchers + cancel releases; refused/returned/customer returns; port
idempotency, price_changed, amended; stale sweep + actions through the ops invoker; consumers (invoice, payments
de-duplication, assessments, advance expiry, reservation expiry) and stats; tenant isolation; seed (idempotent, reuses crm's
demo contacts). `sales_more_test.go`: shield disabled per tenant via `ops.module.*` (out-of-order safe), variants
(`variant_required`, `parent_product_id` in lines and events), gift voucher line survives re-pricing, voucher re-validated
when prices change at confirm, long Bangla text truncation stays valid UTF-8; unit tests for `cleanText` and bodiless
confirm/cancel (chunked empty body). `sales_review_test.go` (review 2026-11-21, each failed before its fix): refunds reduce
`paid_minor` (duplicate and over-refund safe) and a books-first advance still counts as an advance; contact erasure
(immediate, deferred to the final status, idempotent, plain archive ignored, no `phone_hmac` afterwards); auto-cancel
re-checks under the lock (payment / verification racing the sweep and advance expiry, via the `export_test.go` seam);
cumulative return refunds ≤ order total; forced `delivered` settles the reservation; unit cost refreshed at confirm;
**every** `sales.*` table has RLS enabled + forced + a policy and a second tenant sees 0 rows in each. Unit:
`review_internal_test.go` (100/250/500-line events ≤ 56 KiB), manifest `Consumes` ⇔ subscriptions.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| `contracts.Inventory` has no restock/return method | customer-return restock relies on stock consuming `sales.return.received` | stock / platform | report 2026-11-18 |
| Port calls that join a caller's transaction (`db.WithTx`) do not run in a savepoint | a caller that swallows a sales error and commits would keep sales' partial writes; today every caller (checkout, shield) rolls back or only continues after errors raised before any write | sales | review 2026-11-21 |
| No restock for customer returns | `sales.return.received` (`restock = true`) is published but stock does not consume it yet; courier returns are restocked by stock from `sales.order.returned` | stock | report 2026-11-18, review 2026-11-21 |
| `books.credit_note.issued` / `books.invoice.paid` not consumed | the order shows the invoice but not its credit note or settled state | sales | review 2026-11-21 |
| No per-tenant periodic jobs in the platform | the hourly sweep is a self-rescheduling tenant job chain | platform | report 2026-11-18 |
| No pepper versioning in config | `pepper_version` is always 1 | platform | report 2026-11-18 |
| Business modules cannot read other modules' per-tenant enablement | sales mirrors `ops.module.*` events; until ops publishes them, a tenant with shield disabled (but registered) must use `verification_mode = auto_approve` | platform / ops | report 2026-11-19 |
| `sales.quotes` (B2B quote documents) | not built; drafts + `/quote` cover COD commerce | sales | roadmap |
| Variants | lines reference the product id; the catalog's variant products are ordered directly | sales / stock | — |
| Tax: product rates are not validated against the regime (stock owns `tax_rate_bp`); an off-regime rate prices under a `<TAX><rate>` label | A BD product at 10 % stays 10 % | stock / sales | 2026-12-02 |
| Tax: `settings()` asks books for the tax position on every call (two indexed reads) | Small per-request cost | sales | 2026-12-02 |
| Tax: delivery charges are never taxed by sales (books' `delivery_tax_bps`); the treatment of a separately charged delivery fee is not researched | tax-per-market §3.6 | books / advisers | 2026-12-02 |
| International orders (§3.2.2): one flat rate per order (no per-country, weight or carrier rates); amounts in the workspace currency; customers with a non-Bangladeshi phone are not linked to crm contacts; per-country address rules are known for Australia only (checkout), staff orders are checked for a city only | Founders' default to review (BUG-0490) | sales / crm | BUG-0490 |

### 12.1 Changes from the UI review (2026-12-01)

- **Seeded orders are evented when they move live.** The seed's quiet-history, no-reserve and no-reprice rules apply
  only to the seed's own transitions (`transitionOpts.Seeding`); a live transition of a seeded order (shield asking
  for an advance, staff confirming a seeded draft) publishes `sales.order.<status>`, reserves and reprices like any
  order. Before, crm's projection of SO-2026-000054 stayed `pending_verification` after shield moved it to
  `advance_required`.
- **Cancelled bookings.** `sales__parcel_cancelled` (on `shield.parcel.status_changed`, `to_status = cancelled`)
  clears `courier` / `tracking_id` when they belong to the cancelled parcel (audited as
  `sales.order.tracking_cleared`). The order stays `dispatched` under shield's `dispatch_on = booking` (its stock
  left at booking) and the re-booking attaches the new tracking; `dispatch_on = pickup` keeps it
  `ready_for_dispatch` until a courier picks up.
- **D-064**: `CreateOrder(With)`, `Transition`, `AttachTracking` and `UpdateShippingAddress` refuse with
  `module_killed` while sales is killed; reads and `QuoteOrder` keep working.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-18 | First implementation: orders, pricing, state machine, returns, port, events, stale sweep, dashboard, demo seed | — |
| 2026-12-25 | Beta D5 part 1 (D-746, D-1685): `sales.orders.provenance` (`contracts.OrderProvenance`: the platform an order was imported from, `meta` / `whatsapp` for an order taken in a Meta conversation or live session, else `owletly`) and `training_consent` (`never` / `withheld` / `granted`, CHECK: consent only on `owletly` rows), written once by `insertOrder`, migration 0012 (backfill: platform → never, first-party → withheld); `contracts.OrderTrainingSource` for ops' export | §6, [closer.md](closer.md) §15 |
| 2026-11-21 | Independent review: refunds (outbound books payments) reduce `paid_minor` instead of adding to it; advance kind kept when books reports a wallet payment before shield; data-subject erasure (`crm.contact.archived`, migration 0003); stale sweep and advance-expiry re-check under the row lock; cumulative return refunds capped at the order total; event size budget (56 KiB, `snapshot_lines_truncated`); forced jumps past dispatch settle the reservation; unit cost refreshed at confirm without re-quote | — |
| 2026-11-19 | Variants (`variant_required`, `parent_product_id`); shield enablement mirrored from `ops.module.*` (no more `Deps.Platform`); gift-voucher line kept on re-pricing; voucher re-validated on confirm re-quote; UTF-8-safe text caps; bodiless confirm/cancel with chunked encoding; demo customers = crm demo contacts | — |
| 2026-12-01 | UI review: seeded orders evented when they move live, cancelled-parcel tracking cleared, D-064 | §12.1 |
| 2026-12-02 | Country-locked tax: regime defaults for `vat_inclusive` / `default_tax_bps`, no tax for unconfigured countries or non-charging statuses, regime rounding (half up), `order_lines.tax_code` (migration 0005), `GET /meta` tax fields | §3.2.1 |
| 2026-12-01 | Online payments (ADR-0021): `payments.*` consumers, `Orders.RecordPayment` / `SetPaymentMethod`, books echo skipped, return refunds through payments (job + `sales.online_refunds`, migration 0004), `due_minor` 0 for refused / returned / cancelled orders + `refund_due_minor`, `IsPrepaid` reads paid | §3.4 |
| 2026-12-02 | shield's advance fee on payments: `shield.advance_fee.paid` with `rail: "payments"` ignored (recorded once from `payments.payment.captured`) | §3.4, ADR-0021 step 4 |
| 2026-12-05 | Owletly connect run 4: merchant dispatch of channel-fulfilled orders refused (409 `channel_fulfilled`); platform-collected orders owe nothing from the buyer (`due_minor` 0) and show `channel_due_minor`; `source.marketplace.payment_method` and `shipping_tax_minor`; an inclusive channel tax larger than the items (partly in the shipping, small lines) imports tax-exclusive with the shipping net of the tax (the total and the tax are the channel's; the items' share of the tax shows in the items — the documented channel-tax adjustment) instead of failing `invalid_tax`, which now means only a tax larger than the items and the shipping together; `GET /orders?platform=&connection_id=` | [connect.md](connect.md) |
| 2026-12-04 | Owletly connect run 2: `ImportOrderInput.Tax` / `TaxInclusive` (the channel's tax kept as charged, tax lines code `CHANNEL`, the total equals the channel's; when no line has an amount — free or fully discounted items, the channel taxed only the shipping — an exclusive tax sits on the first line at 0 bp and an inclusive one is taken out of the shipping price, so such orders no longer fail with `invalid_tax`); setting `marketplace_cod_verification` (merchant-shipped COD marketplace orders wait for shield; channel-prepaid / channel-fulfilled skip); `source` keeps unknown keys on re-save (rolling deploys, `source_json.go`); port `contracts.OrderRedaction` (`RedactOrders`) for connect's privacy requests | [connect.md](connect.md), ADR-0025 |
| 2026-12-05 | Owletly connect reliability review: on a channel-fulfilled marketplace order the merchant's "Add tracking" (`POST /orders/{id}/tracking`) and "Mark delivered" (`→ delivered`) are refused with 409 `channel_fulfilled` like "Hand to courier": the channel reports its tracking and the delivery through the Orders port (decision: refuse rather than accept as informational — a hand-entered value would contradict what the channel later reports) | [connect.md](connect.md) |
| 2026-12-05 | Owletly connect money review: `ImportOrderInput.TaxRemittedByChannel` (tax the channel collects and remits itself — Amazon marketplace facilitator: every line untaxed, code `CHANNEL_REMITTED`, never the workspace's own rate either; `source.marketplace.channel_remitted_tax_minor` records it); port `contracts.MarketplaceOrderReducer` (channel-cancelled items and partial refunds before dispatch) | [connect.md](connect.md) |
| 2026-12-12 | BUG-0490: a shown price (`expected_unit_price_minor`) without an order currency is in the line's price currency instead of BDT, so AUD products can be ordered from the console (`TestShownPriceIsInTheLineCurrency`); an order without a currency or lines (draft, marketplace import) takes its lines' currency, else the workspace's, instead of BDT (`TestOrdersWithoutACurrencyTakeTheWorkspaceCurrency`) | §3.2 |
| 2026-12-18 | BUG-0490 (founders' default, under D-1097, behind the country pack): outside Bangladesh orders take the international address (a city, not a district; `line2`, `city`, `region`), an optional phone in E.164, and the merchant's own shipping — flat rate per order, free-over threshold, pickup (`delivery_method`, zones `shipping` / `pickup`, migration 0008) — set by the merchant (`GET`/`PUT /settings/shipping`, `sales.settings.manage`); port `contracts.Shipping` for checkout; `GET /meta` model fields. Bangladesh unchanged | §3.2.2 |
| 2026-12-18 | BUG-1009: held advances — `shield.advance_fee.paid` with `unallocated` holds the advance's money (`sales.payment_holds`, `order_payments.hold_ref`, migration 0007) out of `paid_minor` / `due_minor`, shown as `held_minor` / `Totals.Held`; `shield.advance_fee.allocated` releases it; return refunds skip held attempts | §3.4 |
| 2026-12-19 | BUG-1014 (review): `has_pre_order` of an import awaiting its stock survives every edit (`syncPreOrder` after a re-price and in each edit): an address, discount or delivery edit and a channel's reduction of an oversold import cleared it, and a reduction whose re-reservation fails for want of stock now sets it. Test `TestOversoldImportStaysNotReadyWhenAmended` | §3.2 |
| 2026-12-19 | BUG-1025: `GET /stats` takes the workspace's currency and business day (`contracts.Workspace` profile) instead of BDT on Dhaka days; window figures count only orders in that currency, others are listed per currency in `other_currencies` (with their channels, `by_channel`, after review: the console home page lost the other currencies' orders from Orders today and the channel mix); new `timezone` field. Test `TestStatsUseTheWorkspaceCurrencyAndDay` | §5 |
| 2026-12-23 | Public beta, track B1: every order belongs to a branch (`orders.branch_id`, migration 0011; `contracts.Branches` resolves the named branch or the default one, `contracts.DefaultBranchID` without the port); the lines of a non-default-branch order ship from the branch's default warehouse (create and `PUT /lines`); channel imports belong to the default branch; `branch_id` on `OrderEvent`, `OrderSnapshot`, `CreateOrderInput` and `GET /orders`; every fourth demo order whose products the CTG outlet has in stock is taken there; `TestOrdersCarryTheirBranch` | §4, §5 |
| 2026-12-25 | Public beta, track B7 and its review: `pos` and `manual` orders are priced at their branch (`pricingBranch`, `contracts.QuoteAt`); `POST /quote` resolves the branch for every channel and checks it against the caller's scope as create does (403 `branch_forbidden`) | §3.3, §11 |
| 2026-12-25 | Public beta, track B4 (the POS app): `CreateOrderInput.PricedAt` prices a counter sale at the instant it was sold (an offline sale replayed later; never ahead of now; ignored on every other order) and the `contracts.CounterPricing` port | §3.3, §6, [pos.md](pos.md) §12 |
| 2026-12-25 | Review of B4: `PricedAt` is never more than 30 days back (an older instant is priced now; pos bounds it by `max_offline_hours` and lets only a branch manager name an instant before the sale's own) | §3.3, [pos.md](pos.md) §3 |
| 2026-12-25 | Phase 3b follow-ups: `QuoteOrder` prices a counter sale at its `PricedAt` as `CreateOrder` does (it priced every quote now), for pos's back-dated-sale check (BUG-1343) | §3.3, [pos.md](pos.md) §3 |
| 2026-12-25 | Public beta D1 (D-1686): `contracts.MarketplaceRef.NoticeVersion` — `source.marketplace.notice_version`, the Owletly shopper notice version the channel's checkout recorded on the order (the merchant's WooCommerce shop with Owletly's snippet; imported by connect; kept only when it is a version the shopper pages have shown, `contracts.KnownShopperNotice`, else empty); shield reads it to decide whether the order may reach the network | [shield.md](shield.md) §10.2, [connect.md](connect.md) |
| 2026-12-25 | Public beta, track B3 (owlERP POS): counter sales (channel `pos` with `source.pos_sale_id`: no delivery charge, no address or phone needed, approved at confirmation in every verification mode, `AllowNegativeStock` reservations), the `contracts.OrderReturns` port (`ReturnAtCounter`) | §3.3, §6, [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-22 | BUG-1084: the courier's COD collection is counted once — `cod_paid_minor` (migration `0009_cod_paid.sql`, derived with `paid_minor` from the payment rows: books' echo with method `cod_courier`, net of refunds) is the part of `cod_collected_minor` already in `paid_minor`, and a delivered order's due subtracts only the rest; a partial collection (2,570 total, 120 advance, 2,000 collected) keeps its 450 due after books posts the collection. Migration `0010_cod_paid_backfill.sql` (review) derives the column once for every order with a `cod_courier` row (net of refunds, capped at `paid_minor`, RLS bypassed as production migrates as the owner), so orders books echoed before 0009 lose the double count at once; SDK `Order.cod_paid_minor`. Tests `TestBUG1084PartialCODCollectionIsCountedOnce`, `TestBUG1084BackfillDerivesCODPaidForCollectionsEchoedBeforeTheColumn` | §3.4 |
