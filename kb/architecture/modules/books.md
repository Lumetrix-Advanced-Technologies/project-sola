# books — owlERP · Books module

> Status: Living · Owner: Books team · Created 2026-11-18 · Last reviewed 2026-12-25 (statement matching and the counter's statement reference, §3.10)
> Manifest: `services/core/internal/modules/books/module.go` · Version: 0.2.0 · Tier: core

## 1. Purpose

owlERP Books is the accounting core. It keeps an **immutable, double-entry ledger**: chart of accounts, journals, journal
entries, taxes (Bangladesh VAT, Mushak-9.1 style), fiscal periods with locking, and FX rates. On top of the ledger it
runs **documents**: customer invoices and credit notes, vendor bills and refunds, payments with allocations, and bank
or wallet statements with reconciliation. It turns COD social-commerce events (dispatch, delivery, refusal, return,
advance fees, courier payouts, goods received) into correct postings without anyone typing a journal entry. It
provides the reports a Bangladeshi SME needs: trial balance, P&L, balance sheet, general ledger, aged receivables and
payables, VAT summary and a dashboard summary.

Out of scope: order pricing (sales owns order totals; books never re-prices an order), stock valuation (stock owns
moving-average cost; books posts what stock sends), payroll, fixed-asset depreciation schedules (depreciation is a
manual or seeded entry), e-filing of Mushak returns, and consolidation across companies.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `books` / `erp` / `owlERP · Books` |
| Colour | `#0E8C7E` |
| DependsOn | `identity`: companies and users. books provisions its own company record from `identity.company.created`. Every other module is reached through events or lazily through ports. |
| Permissions | `books.read` (all roles, read-only) · `books.reports.read` (all roles) · `books.journal.post` · `books.invoice.manage` · `books.payment.manage` · `books.settings.manage` · `books.period.lock`. The accountant role holds `books.*`. Owner and admin hold everything. |
| Settings | See §8. The full schema is in `settings.go`. A test checks that the defaults validate against the schema. |
| Flags | `books.multi_currency` (default off): documents and entries in foreign currencies. `books.bank_reconciliation` (default on): statement import and reconciliation. |
| Actions | `books.lock_period` (dangerous) · `books.reopen_period` (dangerous) · `books.verify_ledger_integrity` · `books.rebuild_report_cache` · `books.provision_chart_of_accounts`. All are tenant-scoped (§8). |
| Publishes | `books.invoice.issued`, `books.invoice.paid`, `books.credit_note.issued`, `books.payment.recorded`, `books.journal_entry.posted`, `books.journal_entry.reversed`, `books.posting.rejected`, `books.period.closed`, `books.period.reopened`, `books.fx_rate.updated` (→ [event catalog](../event-catalog.md) §3.6) |
| Consumes | See §7. Consumers are `books__invoice_on_dispatch`, `books__cod_collected`, `books__credit_on_refusal`, `books__advance_on_cancel`, `books__credit_on_return`, `books__cogs_on_stock_move`, `books__goods_received`, `books__advance_received`, `books__advance_refunded`, `books__advance_allocated` (`shield.advance_fee.allocated`, BUG-1009), `books__return_fee`, `books__settle_parcel`, `books__seed_chart_of_accounts` and `books__online_payments` (`payments.payment.captured` / `.refunded`, `payments.dispute.opened` / `.closed`, `payments.settlement.recorded`; ADR-0021 §9, see §7). |
| Integrations | None. Courier and wallet money arrives through shield and sales events. |
| Metrics | `books_entries_posted_total{source}`, `books_postings_rejected_total{reason}`, `books_invoices_issued_total{kind}`, `books_ledger_anomalies{tenant}` |

## 3. Domain model

**Company.** Each tenant has one default company (`books.companies`). It has a base currency (BDT), a fiscal year
start month (7 = July, so Bangladesh FY 2026-27 runs from 2026-07-01 to 2027-06-30 and is labelled `2026`), and a hard
`lock_date`. The company is created idempotently on the first use of any books feature (setting
`auto_provision_chart`), by `identity.company.created`, or by the action `books.provision_chart_of_accounts`. Creating
it also loads the **BD country pack** (`coa.go`, ADR-0019):

- 59 accounts: cash, bank, bKash and Nagad wallets, Courier COD receivable per courier (Steadfast 1131, Pathao 1132,
  RedX 1133), courier payouts in transit 1135, inventory, VAT input and output, customer advances 2310, GRNI 2120,
  courier payable, Meta advertising 6210, delivery expense 6110, COD charge 6115, RTO losses 6120, gateway fees 6310,
  retained earnings 3300 and opening-balance equity 3900.
- Taxes: VAT 15 %, 5 % (reduced), 0 % (zero-rated), and exempt, for both sales and purchase.
- Journals: SAL, PUR, BNK, CSH, WAL, COD and MISC.
- The monthly fiscal periods of the current fiscal year.

The account codes that automation posts to are settings (`accounts.*`, `cod_receivable_account_code`,
`courier_receivable_accounts`, `payment_method_accounts`), so a merchant can remap them without a code change.

**Journal entry** (`journal_entries` + `journal_lines`). Amounts are integer minor units (ADR-0007). Every line
carries the base-currency `debit_minor`/`credit_minor` and the signed `amount_currency_minor` in the entry
currency. Numbers are gapless per journal and fiscal year (`SAL/2026/000123`) through `books.sequences`. Every
posting carries `source_module` + `source_ref`, which is the idempotency key: posting the same source twice returns
the first entry.

**Invariants.** They are enforced in the database, and Go checks the same rules first so callers get clean problem
codes:

| Invariant | Where | Test |
|---|---|---|
| Σ debit = Σ credit (base) per entry, ≥ 2 lines, Σ lines = `total_minor`; single-currency entries also balance in the transaction currency | deferred constraint triggers `journal_lines_balanced` / `journal_entries_balanced` (BK001) checked at COMMIT | `TestBalanceTriggerRejectsUnbalancedEntryAtCommit` |
| Posted entries and lines are immutable; the only change is posted → reversed, done by `books.mark_entry_reversed()` after the mirror entry exists | `journal_entries_guard`, `journal_lines_immutable` (BK002) | `TestPostedEntriesAreImmutable` |
| The one exception is the deliberate purge of a **whole workspace** (`owletly dev prune-e2e`, `owletly alpha graduate --confirm`): its entries, lines and issued invoices may be deleted only by the role that owns the books tables (the migration owner), inside a transaction that set `owletly.purge_tenant` to that workspace (`books.workspace_purge()`, migration 0042, 2026-12-08). The runtime role owns nothing (BUG-0015), so for it nothing changes, setting or not; UPDATE and TRUNCATE stay refused for everyone | `books.workspace_purge`, the four guards (BK002, BK005) | `TestPruneDeletesThePostedLedger`, `TestTesterWorkspacesAndGraduation` |
| Nothing posts on or before the company `lock_date` or inside a locked fiscal period | `journal_entries_before_insert` (BK003), `resolveDate` | `TestPeriodLock` |
| Lines reference live accounts of the entry's company | `journal_lines_before_insert` (BK004) | `TestLedgerPort` |
| Posted invoices are frozen (number, amounts, partner, entry) and never return to draft | `invoices_guard` (BK005) | `TestInvoiceExclusiveVATPostingAndPayments`, `TestReviewInvoiceCannotReturnToDraft` |
| A lock and a concurrent posting serialise (the insert trigger reads the lock date `FOR SHARE`) | `journal_entries_before_insert` (0004) | `TestReviewLockPeriodSerialisesWithConcurrentPosting` |
| Credit notes never credit more than their invoice | `postInvoiceTx` (`over_credit`) | `TestReviewCreditNoteCannotExceedItsInvoice` |
| An entry is reversed at most once; a reversal cannot be reversed | `journal_entries_one_reversal_uq`, `reverseTx` | `TestManualEntryAndReversalOverHTTP` |
| Assets = liabilities + equity (including current-year and unclosed prior-year earnings) on every date | `buildBS` | `TestReportsIdentityAndContent`, every integration test (`assertBooksSound`) |

**Rounding** (D-035) is half away from zero. With tax-exclusive pricing, line tax = round(net × rate). With
tax-inclusive pricing, net = round(gross × 10000 / (10000 + rate)) and tax = gross − net, so net + tax always equals the
gross amount exactly. The setting `tax_rounding = global` computes tax once per tax code on the summed base, then spreads
it back onto the lines by largest remainder. Foreign amounts convert with an 8-decimal rate. Any rounding residue lands
on the largest line of the short side, so base amounts always balance.

**Invoice state machine** (`invoices.state`):

```mermaid
stateDiagram-v2
  [*] --> draft
  draft --> posted: post (number + entry)
  draft --> cancelled: cancel
  posted --> partial: payment / credit allocated
  partial --> paid: fully settled
  posted --> paid: fully settled
  posted --> cancelled: cancel (no settlements, entry reversed)
  paid --> credited: settled entirely by credit notes
  partial --> posted: allocation reversed
```

A credit note (`out_refund`/`in_refund`) credits whatever has not been credited yet. Its open part settles the origin
invoice. The rest (money the customer already paid) stays due on the credit note until a refund payment is registered
against it.

**Payments.** An inbound payment that targets an invoice credits the invoice's receivable. One without an invoice,
including order prepayments, advance fees, on-account receipts and money for an order whose invoice is not open
(not issued yet, already paid or credited), credits **customer advances 2310** (D-051). It is moved to AR
(Dr 2310 / Cr 1120) when it is allocated; the transfer is dated on the later of the payment, the invoice and the
payment's last un-apply (the date its reversal entries were posted: money un-applied on a day is free from that day
only, so no day's books show a payment applied twice).
**Held advances (2026-12-18, BUG-1009).** A late, duplicate or mismatching advance shield holds to refund
(`shield.advance_fee.paid` with `unallocated: true`, either rail) is the shopper's money: its payment is flagged
`held_for_refund` and stays a customer advance (2310) — never applied to the order's invoice (at capture, at
invoicing, by the re-application after a refund), un-applied if a capture had settled the open invoice before the hold
arrived, never forfeited by the advance policy, and its refund pays no credit note. The hold may arrive before the
money is booked: `books.payment_holds` remembers it (`attempt:<id>` or `advance:<id>`), and both sides run under the
order's lock. `shield.advance_fee.allocated` (the merchant reinstated the order) releases it for good and the payment
settles the open invoice (`holds.go`, migration 0043, `holds_integration_test.go`).
Inbound wallet and bank payments are unique on `(method, ref)` (for example the bKash trx id): the same reference
with the same amount replays the first payment, another amount is `409 duplicate_reference`. COD collections use
the reference `<courier>:<tracking_id>` (tracking ids are unique per courier only).
A refund of an inbound payment (`POST /payments/{id}/refund`, payments refunds, lost chargebacks, connect's
`RefundRecordedPayment`, wallet advance refunds) takes the unapplied part first, then un-applies allocations newest
first, each one whole; what they un-applied beyond the refund is applied to the same invoices again, oldest first,
dated no earlier than the un-apply it replaces: on the refund's date, or on the old allocation's own date for a
refund without a date, and never before the un-apply of an earlier refund (a back-dated or undated second refund
reverses the first one's re-application on its own date at the earliest) (BUG-0449, 2026-12-12/13: the rest of a
partly refunded payment used to sit in 2310 while the invoice showed its whole total due again; then a second refund
dated its re-application before that reversal, the books of the days between showing the payment applied twice).
Historical aged receivables / payables never count a payment's allocation before the end of one the payment had
un-applied before it was made (a payment on the invoice's own receivable has no transfer entry to date it by).
An allocation ends on the business date of its un-apply, `payment_allocations.reversed_on` (migration 0044): its
reversal entry's date when it had a transfer entry, else the date of the entry that opened the document again in
the ledger (the refund's, today for a refund without a date; the cancelled payment's reversal) or of the order
outcome that un-applied it, or the payment's / credit note's own date for an undated one (it never settled anything);
`reversed_at` stays the wall clock and dates only allocations un-applied before 2026-12-18 without a reversal entry
(BUG-1017: a payment on the invoice partly refunded on 11-18 with the date 11-10 showed the invoice settled until 11-18).

**Foreign currency.** A document keeps the rate it was posted at; a payment the rate of its own date. Allocating
them books the **realised exchange difference** (Dr/Cr the document's AR/AP line against `accounts.fx_gain` 4930 or
`accounts.fx_loss` 6950, entry `allocation:<id>:fx`), with cumulative base shares so a fully settled document and a
fully applied advance leave no base-currency residue. Unallocating reverses it. Credit notes are always in their
invoice's currency and rate. Statements of a foreign-currency bank account match and post on the ledger lines'
transaction-currency amounts.

**Posting rules for COD commerce** (overview §6.3; the defaults are shown, and every account is a setting):

| Event / action | Entry |
|---|---|
| `sales.order.dispatched` (D-050 default `revenue_recognition = on_dispatch`) | Invoice: Dr AR 1120 total / Cr Sales 4100 net / Cr Delivery income 4150 / Cr VAT output 2210. Advances already paid for the order are applied (Dr 2310 / Cr 1120). COGS: Dr 5100 / Cr Inventory 1140 at the order lines' `unit_cost_minor`. |
| `sales.order.delivered` | (invoice first if `on_delivery` or not yet invoiced) COD collection: Dr Courier COD receivable 1131/1132/1133 (per courier) / Cr AR, for `cod_collected_minor` (or the amount due) |
| `sales.order.refused` / `.returned` | COD collection cancelled, then the credit note (`books.credit_note.issued`) reverses revenue, VAT and AR. COGS is reversed (goods come back). Return fee: Dr RTO losses 6120 / Cr courier receivable (netted from the next payout) or courier payable 2130 (`return_fee_credit`). The advance policy (`advance_on_refusal`) then keeps the advance as a liability until it is refunded, or forfeits it to 4900. |
| `sales.order.cancelled` | Same unwind; advance policy `advance_on_cancel`. A cancelled, refused or returned order is never invoiced later, because `order_marks` makes the handling commutative. Every unwind (credit note, COGS reversal, COD cancellation, un-applied advances, forfeits) is dated on the refusal/return/cancel day, never on the dispatch day or the processing day. |
| `sales.return.refunded` (customer RMA of a delivered order) | Credit note for `refund_minor` against the order invoice (`books.credit_note.issued`): onto the returned lines (by product, else SKU) in proportion to their refunds, any rest over what is left on the other lines; each part keeps its line's VAT ratio and a fully credited line takes exactly its remaining VAT. The invoice is usually paid (COD), so the credit note stays due as a customer credit until the refund payment is registered against it. The returned goods are valued by stock (`stock.move.completed` kind `return`, ref `order:<id>:rma:<return>`). |
| `shield.advance_fee.paid` / `.refunded` | Dr bKash 1150 / Nagad 1151 / Cr Customer advances 2310; the refund mirrors it. **Only for the deprecated wallet-kind advances** (`rail` `wallet`, or no `rail`: events before 2026-12-02). An advance fee shield collects through payments (`rail: "payments"`, with `payment_attempt_id`) is ignored here: it is posted once from `payments.payment.captured` / `.refunded` (see "Advance fees: exactly once" below). A `.refunded` with `recorded_outside: true` (a refund the merchant made from its own wallet account and recorded in shield, BUG-1021) is ignored on either rail: no money moved through Owletly and the merchant records the refund in Books (`TestAdvanceRefundRecordedOutsideIsNotBooked`). |
| `shield.parcel.returned` | Return fee, sharing its idempotency key with the refusal payload. |
| `shield.parcel.settled` | Dr Payouts in transit 1135 (net) + Dr Delivery expense 6110 + Dr COD charge 6115 / Cr courier receivable (COD collected). A return fee that was already expensed only clears the netted amount. |
| `stock.purchase_order.received` | Default `grni_draft_bill`: Dr Inventory / Cr GRNI 2120 plus a **draft** vendor bill for the accountant. `post_bill`: posted bill, Dr Inventory / Cr AP 2110. |
| `stock.move.completed` | `outgoing` → COGS (it shares its key with the order COGS, so whichever arrives first wins under `cogs_source = auto`). `return` → Dr 1140 / Cr 5100: a courier return (ref `order:<id>`) shares its key with books' own refusal reversal; a customer RMA (ref `order:<id>:rma:<return>`) is one partial return among several and keys per move. `write_off` and loss `adjustment` → Dr 6130 / Cr 1140. Gain → reverse. `receipt` and `transfer` post nothing. |
| `identity.company.created` | Provisions the company and country pack (or renames the existing company). |

### 3.9 Country-locked tax (2026-12-02)

Founders' request of 2026-12-02: *tax per market, country-locked*. Research input: `kb/legal/tax-per-market.md` and
`kb/legal/tax-regimes.proposed.json` (not adviser-reviewed: **nothing here is tax advice**). Engine:
`internal/platform/taxpack` (pure; registry, computation, operator overrides), shared with `billing`.

- **One selector.** The company's regime is chosen by the workspace country only (`books.companies.country`,
  aligned with `platform.tenants.country`; migration 0005 corrects companies that disagreed): `BD_VAT` (Bangladesh),
  `AU_GST` (Australia), `UNCONFIGURED` everywhere else. Never by currency, rail or a merchant setting.
- **Codes carry a country.** `books.taxes.country` is the ISO country of the code's regime and always equals the
  company's. A code of another country (or of no regime) cannot be created (`POST /taxes` → 422
  `tax_country_locked`; `tax_regime_unconfigured` where no regime exists; `tax_rate_locked` for a rate other than the
  regime's) nor used on invoices, bills, manual entries or `Ledger.Post` (422 `tax_country_locked`). The database
  enforces it too: trigger `taxes_country_guard` (code country = company country), triggers
  `invoice_lines_tax_country` / `journal_lines_tax_country` (a line can only reference a tax of its company's
  country) — SQLSTATE `BK006` → 422 `tax_country_locked` — and CHECK `taxes_regime_code_country` (BD codes only in
  BD, AU codes only in AU).
- **Seeding.** Provisioning seeds the regime's codes (`taxpack.Regime.SeedRates`): BD `VAT15 VAT7_5 VAT5 VAT0 VATEX
  VAT15P VAT7_5P VAT5P VATEXP` (VAT7_5 / VAT7_5P new, C-BD-1); AU `GST10 GST_FREE GST_EXPORT INPUT_TAXED GST10P
  GST10_CAP GST_FREE_P`, with accounts 2210 / 1170 named "GST collected" / "GST paid"; **no codes** for an
  UNCONFIGURED country (logged), whose accounts 2210 / 1170 are named "Tax collected (output)" / "Tax paid (input)"
  (never the BD "(Mushak)" names; BUG-0498). `books.provision_chart_of_accounts` adds missing regime codes to existing
  companies. Provisioning and every tax read (`GET /taxes`, `GET /tax-regime`) also rename system accounts 2210 / 1170
  that still carry another regime's template name to the company's regime's name (audited `books.account.updated`); a
  name the merchant chose is kept.
- **Registration.** The books company holds `legal_name`, `tax_id` (BIN / ABN, validated loosely), `tax_status`
  (`below_enlistment | enlisted_turnover_tax | registered_vat | registered_startup_exempt` for BD,
  `not_registered | registered_gst` for AU, `""` = undeclared) and `address`, edited with `PATCH /company`
  (`books.settings.manage`; a status of another regime → 400). A declared status picks the default code of lines
  that name none (BD registered → VAT15, AU registered → GST10, non-charging statuses → untaxed); undeclared keeps
  `default_sales_tax_bps` / `default_purchase_tax_bps` among the company country's codes (BD behaviour unchanged).
  A declared status that charges no tax refuses taxable sales codes (422 `tax_not_registered`, C-AU-4).
  UNCONFIGURED: no default tax at all.
- **Rounding.** Half away from zero (D-035) everywhere. `tax_rounding` defaults to the regime's level when no
  operator set it: per line in BD, `global` (the ATO total invoice rule) in AU.
- **Order lines** resolve rates to the regime's codes (`GST10`, `VATEX` / `GST_FREE` for 0 %); a rate outside the
  regime gets a custom code named after the regime's tax (`GST15`, `VAT10`, `TAX5`), never another country's code —
  only for orders priced before the lock: sales refuses off-regime rates since the adversarial review of 2026-12-02.
  An untaxed line of a merchant whose declared status charges no tax (AU `not_registered`, BD `below_enlistment` /
  `enlisted_turnover_tax`) carries **no code** (never `GST_FREE` / `VATEX`, C-AU-4); a BD registered startup keeps
  `VATEX`. The **delivery line** extracts `delivery_tax_bps` only when it is a sales rate of the company's regime and
  the declared status charges tax; otherwise delivery income is untaxed (logged) — an UNCONFIGURED country or a
  15 % setting in Australia never produces a tax liability or a self-made code (review 2026-12-02).
- **Documents.** Invoices snapshot `tax_regime` / `tax_country` (frozen once posted, C-LOCK-3) and carry
  `buyer_tax_id` (credit notes inherit it). Customer documents expose a computed `tax_document` block: title
  ("Tax Invoice" + "কর চালানপত্র" and form **Mushak-6.3** for a BD VAT-registered issuer, credit notes
  **Mushak-6.7**; "Tax invoice" for an AU GST-registered issuer; plain "Invoice" otherwise and for UNCONFIGURED,
  with the footer *"No tax has been calculated on this document…"*), issuer name / legal name / address /
  BIN-or-ABN, buyer name and tax id with `details_required` (BD above Tk 25,000, AU A$1,000 or more), totals per rate
  code, the regime's required fields, what is `missing`, warnings and provenance.
- **Operator rates.** Rates are data: built-in regimes plus the books **global** setting `tax_rate_overrides`
  (`{"BD": {"VAT15": {"rate_bps": 1600, "effective_from": "2027-07-01", "source_url": "…", "verified_at": "…",
  "confidence": "high", "verified_by_adviser": false}}}`). Its JSON Schema is generated from the registry, so a code
  can only be edited under its own country, 0 % codes stay 0, taxable codes stay above 0 and a changed rate must
  cite `source_url` or `source_ref` (ops write → 400). A taxable code's rate change must also carry its
  `effective_from` (today for an immediate correction; since 2026-12-13, BUG-0555): that rule is the settings check
  `taxpack.rate_dated` (`"x-check"` on each taxable code, registered by books), which runs only on a code the write
  sets or changes, so an undated override stored before the rule blocks no other books settings write, global or per
  workspace; writing that code again needs the date (BUG-1022, 2026-12-19, `TestLegacyUndatedOverrideDoesNotBlockOtherBooksSettings`).
  Tenant-layer values are ignored. Before `effective_from` the built-in rate applies. Existing company codes keep
  their stored rate until `books.tax_rate_switch` moves them on the date (hourly; `books.tax_rate_changes
  {"run": true}` at once). `GET /tax-regime` compares them with the rate in force **today** (the regime is
  materialised with `Regime.At(today)`): before the date a code is not drift but carries `scheduled_rate_bps` /
  `scheduled_from`, with a warning that it moves automatically on that date; from the date until the switch runs it
  is `drift`, with a warning that it moves automatically (BUG-1023, `TestNoDriftBeforeAScheduledRateChange`). An
  undated change stored before 2026-12-13 still reads (it is not validated away) but is never switched: the run logs
  it and the action lists it under `undated` for an operator to date (`TestRateChangeWithoutADateIsRefused`).
- **Port.** `contracts.TaxRegimes` (`internal/contracts/tax.go`): `Workspace(ctx, tenant)` → `WorkspaceTax`
  (regime with overrides, status, BIN/ABN, default codes and rates, inclusive default, document title, warnings);
  `Registry(ctx, tenant|uuid.Nil)` → the effective `*taxpack.Registry` (billing). Callers without the port use
  `taxpack.Builtin()`.

### 3.10 Statement matching (bank reconciliation; the counter's statement reference, 2026-12-25)

A bank or wallet statement is imported on one reconcilable asset account (`POST /bank-statements`: lines or JSON lines,
`external_id` skipping lines already imported for the account) and each of its lines is reconciled with **exactly one
ledger line** on that account — an existing posting (a payment, a courier payout) or a counterpart entry created from
the line (a bank fee, an unknown deposit, a transfer: `counterpart_account_code`). Unreconciling reverses what the line
created. `bank.go`.

**Suggestions and auto-match.** The candidates of a line are the unreconciled posted lines on the account within
`bank_match_window_days` (5) whose amount is within `bank_match_tolerance_minor` (0) and of the same sign; `ScoreMatch`
(`domain.go`, pure) scores each: amount 50 (+5 exact), date proximity up to 10, the partner's name 5, and a reference
hit — the entry's ref found in the line's ref or description (+30), or the line's ref found in the entry's ref, memo or
number (+25). `auto_match` (on import or `POST /bank-statements/{id}/auto-match`) reconciles every unmatched line whose
best candidate scores at least `bank_auto_match_min_score` (80) and strictly better than the runner-up; anything else
waits for a person (`GET /bank-statement-lines/{id}/suggestions`).

**The statement reference (public beta B5).** A payment can carry the reference the merchant's own statement shows for
the money: `payments.statement_ref` (migration 0046; `PaymentInput.statement_ref` over HTTP, `contracts.PaymentInput.StatementRef`
through the port). owlERP POS records every counter wallet or card payment with the bKash TrxID or the terminal's approval
code the cashier typed ([pos.md §3.1](pos.md); counter payments are record-only, D-587, D-1679). A candidate whose
payment's statement reference is **a whole word** of the line's ref or description scores +35 (reason
`statement_ref`; the line is split at spaces and `: ; , / | # = ( ) [ ]`, each word is cut again at `- . _` unless they
stand between two digits, and a run of those parts is compared with letters and digits only, in any case, so
`TrxID:9KJ2M4X7Q1`, `TrxID-9KJ2M4X7Q1`, `TrxID.9KJ2M4X7Q1` and `APPR-77` hit while `TRX9KJ2M4X7Q1`, a code inside a longer
number, an amount `4821.00`, a date `2026-12-25` or a phone number `01711-482913` do not; a reference shorter than four
characters never counts). An amount-and-date match alone scores 65, under the
auto-match threshold, so two counter receipts of the same amount on the same day are matched only by the TrxID each
names (`TestScoreMatchStatementRef`, `TestStatementRefMatchesCounterReceipts`). Importing the merchant's bKash
statement on 1150 or the acquirer's settlement report on the card terminal's clearing account (1154) with `auto_match`
therefore settles those receivables receipt by receipt; their payout and fee lines are reconciled with the bank (1110)
and the fees (6310) as counterparts.

**Which payments a statement confirmed** (`contracts.PaymentStatements.StatementMatches`, `port_statements.go`): for
payment ids, the statement line each one's money-account ledger line is reconciled with (statement, line, date,
amount, when). A payment refunded or cancelled since keeps its match (the money did arrive); unreconciling the line
drops it. pos reads it for the POS day (which counter receipts await the merchant's statement).

## 4. Data

Every table lives in schema `books`, starts with `tenant_id`, and is enrolled with `platform.enable_tenant_rls`.
Cross-module ids (`contact_id`, `supplier_id`, `order_id`, `product_id`) are plain uuids with no foreign key across
schemas (D-048).

| Table | Purpose | Notes |
|---|---|---|
| `companies` | Books company: base currency, fiscal-year start, hard `lock_date` | One default per tenant (`companies_default_uq`) |
| `accounts` | Chart of accounts (code, name, name_bn, type, subtype, parent, reconcilable, currency, is_system, archived_at) | `(tenant, company, code)` unique; archive, never delete; system accounts cannot be archived |
| `journals` | SAL, PUR, BNK, CSH, WAL, COD, MISC (+ default account) | `(tenant, company, code)` unique |
| `sequences` | Gapless counters per series and fiscal year | Row-locked by `nextNumber` |
| `taxes` | VAT codes: rate_bps, scope, inclusive, account, mushak_code | `(tenant, company, code)` unique |
| `fiscal_periods` | Monthly periods, `locked_at/by` | Created per fiscal year on demand |
| `fx_rates` | (from, to, date) → rate numeric(18,8) | Upserted |
| `journal_entries` | Entry header: number, date, ref, memo, source, state, reversal links, currency, fx_rate, total | `(tenant, source_module, source_ref)` unique = idempotency |
| `journal_lines` | Lines (denormalised company/date for reports) | Immutable |
| `account_balances` | Daily debit/credit per account (report cache, maintained in the posting transaction) | Derived; `books.rebuild_report_cache` recomputes it |
| `posting_rejections` | Failed posting requests (ops visibility) | Mirrors `books.posting.rejected` |
| `invoices`, `invoice_lines` | Invoices, credit notes, bills, bill refunds | Number unique per company; `(source_module, source_ref)` unique |
| `payments`, `payment_allocations` | Payments (number = entry number) and allocations to invoices (payment or credit note → document) | `(tenant, method, ref)` unique for posted inbound payments |
| `bank_statements`, `bank_statement_lines` | Imported statements and lines (unmatched / reconciled / ignored) | `external_id` unique per account; a ledger line reconciles at most one statement line; matching §3.10 |
| `order_marks` | Last order status books has seen (dispatched / delivered / refused / returned / cancelled) | Makes order handlers commutative |

Migrations:
- `0001_schema.sql` creates the schema.
- `0002_ledger.sql` creates the companies, chart, journals, sequences, taxes, periods, FX, entries, lines, balance
  cache and rejections, plus the ledger triggers.
- `0003_documents.sql` creates the invoices, payments, allocations, statements and order marks, plus the
  invoice-freeze trigger.
- `0004_review_hardening.sql` makes the period-lock check serialise with `books.lock_period` (`FOR SHARE` on the
  company row) and forbids a posted document from returning to draft.
- `0045_branch.sql` (2026-12-23, public beta track B1) adds the branch dimension: `journal_entries.branch_id` (filled by
  the posting command — the order's branch on every posting an order event drives, the operation's on a stock move
  (its warehouse's branch, not the order's: a line of a CTG order shipped from MAIN's warehouse posts its COGS under MAIN
  while the revenue posts under CTG, so a branch P&L can carry revenue without its cost of sales; stock.md §3), the
  order's — read from its invoice — on a courier return fee `shield.parcel.returned` reports before the sales event (the
  parcel event names no branch; the two share one key, so whichever arrives first posts it, in the same branch), the
  origin's on a reversal or credit note, the workspace's default branch, `contracts.DefaultBranchID`, on everything
  else), `journal_lines.branch_id` (the one branch column a trigger fills: the before-insert trigger copies it from the
  entry like `company_id` and `entry_date`, so reports filter lines by branch without the header) and
  `invoices.branch_id`; history is backfilled to `platform.default_branch_id(tenant_id)`, the id stock creates the
  default branch under, so books — which migrates before stock — reads no other schema (D-048).
- `0046_payment_statement_ref.sql` (2026-12-25, public beta track B5) adds `payments.statement_ref` (≤ 100 characters,
  '' by default): the reference the merchant's own statement shows for the money, which the statement matcher scores
  (§3.10). No backfill, no index.

Volume: about 3–6 entries per COD order (invoice, COGS, COD collection, settlement, and sometimes a credit note and
return fee). 10k orders a month is roughly 50k entries and 150k lines a month, well within one table per tenant. Report
queries read `account_balances` (one row per account and day) instead of the lines. Partition `journal_lines` by year
once a tenant passes about 10⁸ lines.

Migration `0005_tax_country_lock.sql` (§3.9): `taxes.country` (backfilled: a built-in regime code keeps its regime's
country, any other code its workspace's; BD VAT codes seeded into non-Bangladeshi workspaces before the lock are
archived and locked), `companies.legal_name / tax_id / tax_status / address`, `invoices.tax_regime / tax_country /
buyer_tax_id`, the `BK006` triggers, CHECK `taxes_regime_code_country`, and `invoice_guard` extended to freeze the
new invoice columns. The code lists in the migration are checked against taxpack by `TestMigrationCodeListsMatchTaxpack`.

## 5. API

Everything lives under `/v1/books`. POSTs accept `Idempotency-Key`. A manual entry with a key is idempotent at the
ledger level too (`source_ref = manual:<key>`, or `manual:sha256:<hex>` for keys longer than 180 characters). Lists return `{data, next_cursor}`. Entries, invoices and payments
are cursor-paginated, newest first.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /company` | books.read | Company, fiscal year, lock dates, counts |
| `GET /accounts` (`type`, `q`, `archived`) · `GET /accounts/{id}` | books.read | Chart with current balances |
| `POST /accounts` · `PATCH /accounts/{id}` · `POST /accounts/{id}/archive` · `/restore` | books.settings.manage | Manage the chart (archive, never delete) |
| `GET /journals` | books.read | Journals |
| `GET /entries` (`journal`, `source_module`, `source_type`, `source_id`, `account_id`, `state`, `from`, `to`, `q`) · `GET /entries/{id}` | books.read | Entries with lines |
| `POST /entries` | books.journal.post | Manual balanced entry |
| `POST /entries/{id}/reverse` (`date`, `reason`) | books.journal.post | Mirror entry; the original becomes `reversed` |
| `GET /posting-rejections` | books.read | Rejected automated postings |
| `GET /invoices` (`kind`, `state`, `open`, `contact_id`, `order_id`, `from`, `to`, `q`) · `GET /invoices/{id}` | books.read | Documents with lines and allocations |
| `POST /invoices` · `PATCH /invoices/{id}` (draft) · `POST /invoices/{id}/post` · `/cancel` · `/credit-note` | books.invoice.manage | Document lifecycle |
| `POST /invoices/{id}/payments` | books.payment.manage | Register a payment (outbound by default for bills and credit notes) |
| `GET /payments` · `GET /payments/{id}` | books.read | Payments |
| `POST /payments` · `/payments/{id}/allocate` · `/refund` · `/cancel` | books.payment.manage | Payments, advances, refunds |
| `GET /taxes` · `POST /taxes` · `PATCH /taxes/{id}` | read / settings.manage | Taxes |
| `GET /fiscal-periods` (`fiscal_year`) · `POST /fiscal-periods/lock` · `/reopen` | read / period.lock | Periods |
| `GET /fx-rates` · `POST /fx-rates` | read / settings.manage | Exchange rates |
| `GET /bank-statements` · `GET /bank-statements/{id}` · `GET /bank-statement-lines/{id}/suggestions` | books.read | Statements and match suggestions |
| `POST /bank-statements` (lines or `jsonl`, `auto_match`) · `/bank-statements/{id}/auto-match` · `/bank-statement-lines/{id}/reconcile` · `/unreconcile` · `/ignore` | books.payment.manage | Import and reconcile |
| `GET /reports/summary` · `trial-balance` · `profit-and-loss` · `balance-sheet` · `general-ledger` · `aged-receivables` · `aged-payables` · `vat-summary` · `integrity` | books.reports.read | Reports in the base currency (`company_id`, `from`, `to`, `as_of`). `profit-and-loss?branch_id=` (B1) narrows the statement to the lines reported under one branch (read from `journal_lines`, the daily balance cache has no branch dimension; the response echoes `branch_id`) |

There are no public routes or hooks.

Error codes (`problem+json` `code`):
- 422: `unbalanced_entry`, `period_locked`, `account_missing`, `currency_mismatch`, `multi_currency_disabled`,
  `fx_rate_missing`, `over_allocation`, `over_credit`, `empty_invoice`, `order_totals_mismatch`, `statement_unbalanced`,
  `statement_empty`, `lock_in_future`, `amount_mismatch`, `books_not_provisioned`.
- 409: `entry_immutable`, `already_reversed`, `cannot_reverse_reversal`, `entry_owned_by_document` (also entries
  created by a bank-statement line: unreconcile instead), `duplicate_reference`,
  `entry_owned_by_books`, `entry_reconciled`, `invalid_invoice_state`, `invoice_frozen`, `invoice_has_settlements`,
  `already_credited`, `already_locked`, `already_reconciled`, `ledger_line_taken`, `statement_exists`,
  `payment_not_allocatable`.
- 403: `bank_reconciliation_disabled`.

Tax (2026-12-02): `PATCH /company` (tax registration), `GET /tax-regime` (the workspace's regime, registration,
defaults, warnings, code states and drift), `POST /taxes` takes only the regime's codes (rate / scope / names default
to the regime's), invoices accept `buyer_tax_id` and return `tax_regime`, `tax_country`, `buyer_tax_id` and
`tax_document`. New problem codes: 422 `tax_country_locked`, `tax_regime_unconfigured`, `tax_rate_locked`,
`tax_scope_mismatch`, `tax_not_registered`.

The typed client is `packages/sdk/src/modules/books.ts` (`books`, `booksKeys`).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Ledger` | provides | `Post` (idempotent on source; `source_ref` ≤ 200 characters; automated, so a locked date moves to the first open day unless `late_posting_policy = reject`; `books` namespace reserved), `AccountByCode` (404 when unknown), `ReverseEntry` (only entries the caller's module posted; idempotent), `EntryBySource`, `BalanceOf`. Joins the caller's transaction when ctx carries one. |
| `contracts.Invoicing` | provides | `InvoiceFromOrder` (idempotent per order; applies prepayments; `ErrOrderClosed` for refused, returned or cancelled orders), `RecordPayment` (idempotent per method + reference; no invoice means a customer advance), `InvoiceForOrder` |
| `contracts.PaymentRefunds` | provides | `RefundRecordedPayment` (2026-12-04, for connect): a channel paid back money it had collected for an order (an order cancelled or refunded on the channel before its payout). The recorded payment (found by method + reference) is refunded from the same money account — an outbound payment `refund_of` it, source module `connect`, Dr counterpart / Cr the connection's clearing account — idempotent per refund reference; sales sees `books.payment.recorded` (outbound) and drops the order's paid amount. 404 for an unknown payment. Test: `TestRefundRecordedPayment`. A partial refund (2026-12-05) re-applies what is left of the payment to the order's invoice (the refund itself re-applies what it un-applied, BUG-0449; this applies anything else still unapplied). |
| `contracts.PaymentStatements` | provides | `StatementMatches` (2026-12-25, for pos B5; `port_statements.go`): for up to 5000 payment ids, the statement line each payment's money-account ledger line is reconciled with; payments not matched are absent (§3.10). Read-only. Test: `TestStatementRefMatchesCounterReceipts` |
| `contracts.MethodAccounts` | provides (2026-12-25, for pos; an optional extension the Invoicing port implements, type-asserted; `port_method_accounts.go`) | `MethodAccountCode`: the money account a payment method's receipts post to, as `RecordPayment` resolves it (`payment_method_accounts`, then the default: cash 1101). pos refuses to post against its till while its `till_account_code` is not the cash method's (BUG-1320). Read-only. Test: pos `TestTillAccountIsBooksCashAccount` |
| `contracts.OrderCredits` | provides | `CreditOrder` (2026-12-05, for connect; `port_credits.go`): a channel lowered an invoiced order (a partial refund, items cancelled after dispatch) — the order's posted invoice is credited by the amount, spread over what is not credited yet (`creditLines`, like a refunded return without lines), the credit note (source `connect`, idempotent per reference) settling the invoice. 409 `order_not_invoiced` while there is no posted invoice (connect retries); an order closed without a sale or fully credited → empty result. Test: `TestCreditOrderAfterAPartialChannelRefund`. |
| `contracts.Contacts` | consumes (lazy, optional) | Partner display name on order invoices only. Without crm, the order number is used. |
| `contracts.TaxRegimes` | provides | Country-locked tax (§3.9): `Workspace` (regime + declared registration of a tenant; read-only), `Registry` (built-in regimes + operator overrides, for billing). |
| `contracts.Workspace` | consumes (lazy) | The workspace country (selects the regime) and currency at provisioning. |

## 7. Events

Published (payloads in the [event catalog](../event-catalog.md) §3.6; additive extras listed in §12). In
`books.journal_entry.posted` the line amounts are base currency, so `currency` is the base currency; the entry's
own currency and rate are `transaction_currency` and `fx_rate`:
`books.journal_entry.posted` on every entry, `books.journal_entry.reversed`, `books.invoice.issued` (customer
invoices), `books.invoice.paid` (customer invoice fully paid), `books.credit_note.issued`, `books.payment.recorded`,
`books.posting.rejected`, `books.period.closed` / `books.period.reopened`, `books.fx_rate.updated`.
Each is published with `Bus.PublishTx` in the business transaction.

Consumed: see §3 posting rules (`sales.return.refunded` is consumed by `books__credit_on_return`; sales.md §7
documents the payload, the catalog does not list `sales.return.*` yet). Idempotency keys:
- `order:<id>:invoice` (source_module `sales`)
- `order:<id>:cogs` / `:cogs_return` / `:cod` / `:credit_note` / `:return_fee`
- `return:<id>:credit_note` (customer return refunds)
- `move:<id>:return` (customer RMA stock returns), `allocation:<id>:fx` (exchange differences)
- `advance:<id>` (source_module `shield`) and `:refund` — deprecated wallet-kind advance fees only (2026-12-02)
- `parcel:<id>:settled`
- online payments (source_module `payments`, 2026-12-01): `attempt:<id>:captured` (an advance-fee capture ends in
  `:advance`), `refund:<id>` (and `refund:<id>:cn` when the refund paid the order's open credit note),
  `dispute:<id>:opened` / `:won` / `:lost`, `settlement:<id>`
- `po:<id>:receipt:<receipt>`
- `move:<id>`
- `company:<id>`

**Online payments (ADR-0021 §9, `payments_events.go`).** books posts what payments reports, never the reverse:

| Event | Posting |
|---|---|
| `payments.payment.captured` | a books payment (method `bkash` for bKash, `card` for Stripe; source `payments`): Dr the provider's clearing account (`payment_provider_accounts`: bkash → 1150 bKash merchant wallet, stripe → **1156 Card processor clearing (Stripe)**) / Cr customer advances 2310 (D-051) — or the order's open invoice when it already has one; applied to the invoice at dispatch like any advance. A foreign-currency capture keeps its presentment currency at the provider's settlement rate (`settlement.exchange_rate`, D-106) |
| `payments.payment.refunded` | first against the order's open credit note (a return credited the invoice): Dr AR / Cr clearing; the rest out of the capture (`refundTx`: Dr customer advances / Cr clearing, un-applying it from the invoice when needed and re-applying what remains) |
| `payments.dispute.opened` | Dr **1157 Payments held in disputes** / Cr clearing |
| `payments.dispute.closed` | won / closed: Dr clearing / Cr 1157; lost: the capture is paid back from 1157 (like a refund). A closing delivered before its opening (a redelivery reorders them): lost pays back from clearing, won books the hold and its release together (BUG-0480 property test, 2026-12-12); the late opening is then a no-op |
| `payments.settlement.recorded` | Dr bank 1110 (net) + Dr payment gateway fees 6310 (`accounts.gateway_fees`) / Cr clearing (gross); a provider rounding difference goes to rounding |

Fees are booked at payout only (bKash has no payout API: its fees stay with the bank reconciliation). An online order
prepayment is never forfeited by `advance_on_refusal` / `advance_on_cancel = retain` (that policy is for advance fees;
an advance-fee capture is). The books payments carry `source_module: "payments"` in `books.payment.recorded`, so sales
ignores the echo. Accounts 1156 / 1157 are added to a chart provisioned before they existed on first use. A capture
whose provider currency is foreign needs `books.multi_currency` and a rate (the provider's or `fx_rates`); FX
differences between capture and payout are not computed yet (§12). Tests: `payments_integration_test.go` (trial
balance and balance sheet sound after captures, refunds, credit notes, disputes won and lost, payouts) and
`payments_property_integration_test.go` (`TestPaymentsLedgerPropertyRandomSequences`, ADR-0021 Confirmation: random
sequences with duplicate and out-of-order deliveries checked against a model after every delivery; 12 fixed seeds,
`OWLETLY_PROP_SEED=<n>` or `<from>-<to>` to replay or explore).

**Advance fees: exactly once (decision 2026-12-02, ADR-0021 step 4).** Since shield collects its advance fee through
the payments integration, the same money is announced twice: `payments.payment.captured` (purpose `advance_fee`) by
payments and `shield.advance_fee.paid` by shield (which drives the order). books keys off the **payments** events —
the money event of the module that verified the money, carrying the provider fee, the settlement and any dispute on
the same attempt — and posts the capture as `attempt:<id>:captured:advance` (so the advance policy below applies) and
its refunds as `refund:<id>`. `shield.advance_fee.paid` / `.refunded` with `rail: "payments"` (or a
`payment_attempt_id`) are skipped (`advancePaid.viaPayments`); the shield path posts only the deprecated wallet-kind
advances still in flight. Each advance therefore has one posting path, and every later delivery of either event is a
no-op (posting keys). Proven end to end in `shield/advance_books_integration_test.go` (both events redelivered twice
under new event ids; it fails when the shield event is posted too).

Ordering: handlers are commutative. A refusal before the dispatch blocks the late invoice (`order_marks`). An advance
refund before its payment is retried, and so is a return refund before the order's invoice. COGS from stock moves
and from order lines share one key. Concurrency: every handler (and port call) that touches an order takes a
transaction-scoped advisory lock on the order first, so a dispatch and a refusal processed at the same moment by
different consumers serialise instead of each missing the other's uncommitted work.

Failures: deterministic validation failures are recorded in `posting_rejections`, published as
`books.posting.rejected`, and dead-lettered at once with `events.Permanent`. They include unbalanced entries, locked
periods, missing accounts, currency problems and totals that do not reconcile. Replay them from ops after fixing the
cause. Other errors are retried with backoff.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect |
|---|---|---|---|
| `base_currency` | setting | `BDT` | Base currency of new companies when an operator sets it (tenant or global layer); otherwise a new company takes the **workspace's currency and country** (country pack, `contracts.Workspace`) — an AU workspace keeps AUD books (E2E 2026-12-02: its card captures were dead-lettered `multi_currency_disabled` in a BDT company) |
| `fiscal_year_start_month` | setting | `7` | BD fiscal year Jul–Jun |
| `default_sales_tax_bps` / `default_purchase_tax_bps` | setting | `1500` | Rate for lines without a tax code while the company's registration status is undeclared (a declared status uses the regime's default code, §3.9); only codes of the company's country |
| `tax_rate_overrides` | setting (global layer only) | `{}` | Operator overrides of statutory rates per country, country-locked by schema (§3.9). Not tax advice: cite the source, verify with an adviser |
| `tax_rounding` | setting | `per_line` | Defaults to the regime's level when no operator set it (AU: `global`, the ATO total invoice rule) |
| `delivery_tax_bps` | setting | `0` | VAT extracted from order delivery charges; country-locked (§3.9: only a sales rate of the company's regime, only where the status charges tax, else untaxed) |
| `vat_inclusive_prices` | setting | `false` | Default for manual sales documents (orders carry their own flag) |
| `revenue_recognition` | setting | `on_dispatch` (D-050) | Or `on_delivery` |
| `auto_invoice_on_delivery` | setting | `true` | Invoice at delivery when the dispatch was missed |
| `lock_date` | setting | `""` | Soft lock: manual postings on or before it fail |
| `late_posting_policy` | setting | `next_open_date` | Automated postings into a locked period move to the first open day (memo notes the move), or `reject` |
| `invoice_prefix`, `credit_note_prefix`, `bill_prefix`, `bill_refund_prefix`, `sequence_padding` | setting | `INV`, `RINV`, `BILL`, `RBILL`, `6` | Number series |
| `invoice_due_days` / `bill_due_days` | setting | `7` / `30` | Default due dates |
| `cod_receivable_account_code`, `courier_receivable_accounts`, `payment_method_accounts`, `courier_settlement_account_code`, `accounts.*` | setting | BD pack codes | Account mapping for automation (`accounts.fx_gain` 4930 / `accounts.fx_loss` 6950 take realised exchange differences; `accounts.gateway_fees` 6310 and `accounts.disputes_held` 1157 take online payment fees and chargeback holds) |
| `payment_provider_accounts` | setting | `{bkash: 1150, stripe: 1156}` | Clearing account per online payment provider (captures, refunds, payouts; ADR-0021) |
| `cogs_source` | setting | `auto` | `auto`, `stock_move` or `order` |
| `purchase_receipt_mode` | setting | `grni_draft_bill` | Or `post_bill` |
| `advance_on_refusal` / `advance_on_cancel` | setting | `refund` | Or `retain` (forfeit to 4900) |
| `return_fee_credit` | setting | `courier_receivable` | Or `courier_payable` |
| `cod_receivable_timing` | setting | `on_delivery` | Or `on_invoice` (move COD to the courier receivable at dispatch) |
| `bank_match_window_days`, `bank_match_tolerance_minor`, `bank_auto_match_min_score` | setting | `5`, `0`, `80` | Bank matching |
| `report_cache_ttl_seconds` | setting | `60` | Report memoisation (invalidated by every posting, again after its commit) |
| `auto_provision_chart` | setting | `true` | Provision the company and pack on first use |
| `integrity_check_hour` | setting | `2` | Asia/Dhaka hour of the nightly integrity job |
| `books.multi_currency` | flag | off | Foreign-currency documents and entries (rate from `fx_rates` on the issue date, or explicit) |
| `books.bank_reconciliation` | flag | on | Statement import and reconciliation (403 when off) |
| `books.lock_period {through_date}` | action, **dangerous** | — | Hard-locks every period ending on or before the date and sets the company `lock_date`. Cannot be in the future. |
| `books.reopen_period {from_date, reason}` | action, **dangerous** | — | Unlocks periods from a date and moves the lock date back (audited) |
| `books.verify_ledger_integrity {from?, to?}` | action | — | Recomputes Σ debit = Σ credit per entry and overall, checks reversal links, the balance cache and invoice settlement totals. Reports anomalies and never writes. |
| `books.rebuild_report_cache` | action | — | Recomputes `account_balances` from the lines and bumps the report epoch |
| `books.provision_chart_of_accounts {company_name?}` | action | — | Adds missing pack accounts, taxes and journals (never changes existing rows) |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()` reports `ledger_port`, `invoicing_port`, DB ping and the last nightly integrity result (`integrity_checked_tenants`, `integrity_anomalies`). Any anomaly sets it to **degraded**. Watch `books_postings_rejected_total` and `books_ledger_anomalies`. |
| What are the usual failure modes? | (1) `books.posting.rejected` with `period_closed`: an automated posting into a locked period while `late_posting_policy = reject`. Reopen, or switch the policy, then replay. (2) `account_missing`: an account in `accounts.*` was archived or renamed. Fix the mapping or restore the account, then replay. (3) `invalid` / `order_totals_mismatch`: the order payload totals do not reconcile (sales bug). Fix it upstream and replay. (4) `fx_rate_missing`: add a rate under `/fx-rates`. |
| What does the kill switch do here? | It stops the `/v1/books` routes and books consumers and jobs. Outbox events keep accumulating and are processed after resume, because every handler is idempotent (D-059). |
| How do I replay or repair? | Replay dead-lettered events from ops. Keys make replays safe. `books.verify_ledger_integrity` finds drift. `books.rebuild_report_cache` repairs the balance cache. Corrections are always new entries or reversals, never edits. |
| Which jobs run? | `books.integrity_daily` runs per tenant at `integrity_check_hour` (Asia/Dhaka), with 3 attempts and a 10-minute timeout, and reschedules itself. |
| What can wake someone up? | Integrity anomalies (SEV2, ledger correctness). Spikes of `books.posting.rejected` (SEV3). |

## 10. Security and privacy

Every table is under forced RLS, and all access goes through `InTenantTx` / `InTenantReadTx`. SQL is parameterised
everywhere. Partner names on invoices and lines are business PII. Phones and addresses are never stored, since contacts
are referenced by id. Every route requires a declared permission. Dangerous actions are marked as such in the
manifest. Manual entries, reversals, period locks and reopens, invoice and payment changes, and reconciliations are
audited. Posted data cannot be altered even with SQL access as `owletly_app`, because the triggers block UPDATE, DELETE
and TRUNCATE.

## 11. Testing

`go test -p 2 ./internal/modules/books/...` (integration tests need `OWLETLY_TEST_DATABASE_URL`).

Branch scoping (public beta B2, 2026-12-24; [identity.md](identity.md) §8): `TestBranchScopedLedgerIsolation` — a
branch manager of CTG lists and reads CTG's entries only, gets CTG's profit and loss unasked (MAIN's is 403
`branch_forbidden`; scoped to two branches, the report asks which one), and none of the company-wide statements
(trial balance, balance sheet, general ledger, summary, aged, VAT), which have no branch form; a scoped writer
posts a manual entry and reverses one within their branches only (MAIN's, named or by default, is refused before
anything is written).

- Unit tests (`domain_test.go`):
  - the manifest, its settings schema and defaults, and the action schemas;
  - tax exclusive and inclusive splitting, half-away rounding, per-line and global rounding;
  - largest-remainder allocation, the fiscal calendar and numbering, FX rates;
  - entry validation, base-currency balancing, ageing buckets, bank match scoring (the statement reference too,
    `TestScoreMatchStatementRef`), settlement splits;
  - JSONL parsing, order payload to invoice lines, the contract `Validate`.
- Integration tests (`testkit`):
  - balance trigger at commit, immutability, period lock (hard and soft, automated moves, reject policy, reopen);
  - manual entries and reversal over HTTP with RBAC and pagination;
  - the Ledger port (idempotency, joining the caller's transaction), actions, health and the integrity job;
  - tenant isolation;
  - invoice VAT exclusive and inclusive and global rounding, payments, cancel, credit note and refund, vendor bills
    with input VAT, customer advances, the Invoicing port;
  - event handlers through `DrainOutbox`: dispatch, delivery, settlement, refusal and return with RTO and advance
    policies, out-of-order events, on-delivery recognition, goods received in both modes, stock moves, company
    provisioning, rejection of bad events;
  - reports (TB, P&L, BS identity across fiscal years, GL, ageing, VAT, summary), report cache invalidation;
  - bank import, match and reconcile; multi-currency; counter receipts matched by their statement reference and
    `PaymentStatements` (`statement_ref_integration_test.go`, B5);
  - the seeder, run twice to show it is idempotent;
  - online payments (`payments_integration_test.go`): bKash capture → advance → invoice → refund; Stripe clearing on a
    pre-existing chart, refund paying a return's credit note, chargeback held then lost, payout with fees, chargeback
    won; online prepayment exempt from the retain policy (books sound after each).
- Adversarial review (`review_integration_test.go`, 2026-11-21): every test failed against the code as delivered and
  passes with its fix — RLS on every books table, lock vs concurrent posting, dispatch vs refusal race, customer RMA
  stock returns and return refunds, refusal unwinds dated on the refusal day, crediting the rest after a partial
  credit, over-crediting, `journal_entry.posted` currency, historical ageing, posted → draft, account parent cycles,
  reused payment references, realised FX, foreign-currency bank statements, statement-owned entries, advance
  transfer dates, report cache staleness after commit, COD collections of two couriers sharing a tracking id, long
  Idempotency-Keys on manual entries, overlong Ledger-port source refs.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| Year-end closing entry (P&L → retained earnings) is not automated. The balance sheet shows "unclosed prior earnings" instead. | Cosmetic until the first FY close (2027-06-30) | Books | — |
| Online payments: no realised FX difference between a foreign-currency capture (booked at the provider's rate) and its payout (`payments.settlement.recorded` has no per-line attempts, so the payout cannot be matched to the captures' base amounts); a residue stays on the clearing account | Only for captures in a currency other than the payout's | books + payments (settlement lines in the event) | ADR-0021 report |
| A payments refund processed before the return's credit note exists (events out of order) un-applies the payment instead of paying the credit note: invoice and credit note both stay open (net AR correct) | Two open documents to match by hand | books | ADR-0021 report |
| Dispute fees (Stripe charges a fee per chargeback) are not in `payments.dispute.*` | Expensed at payout only if the provider nets them there | payments | ADR-0021 report |
| Realised FX on refunds and forfeits of foreign-currency advances is not computed (a refund at another rate leaves a residue on 2310) | Multi-currency is flag-gated and off by default; allocations do book it | Books | — |
| `sales.return.refunded` (consumer `books__credit_on_return`) and the additive `transaction_currency` / `fx_rate` of `books.journal_entry.posted` are not in the catalog yet | Catalog lags the code | Architecture (catalog) | Review 2026-11-21 |
| A refund credit note is not paid out automatically (sales publishes no payment method/reference for refunds) | The credit note stays due until the refund payment is registered | Books / sales | Review 2026-11-21 |
| Locking a date locks every earlier period, including empty prior-year periods that it creates | Intended (hard-lock semantics) | Books | — |
| `books.posting.rejected` adds reason `invalid` (catalog lists four reasons). `books.journal_entry.posted` adds `entry_number, journal, source_type, source_id, total_minor, reversal_of, totals_by_type, lines_truncated`. `books.invoice.paid` adds `number, order_id, currency`. | Additive | Architecture (catalog) | Report 2026-11-19 |
| Supplier advances (outbound payments without a bill) sit on AP (debit balance), not on 1160 | Shown correctly in aged payables only once a bill is allocated | Books | — |
| `ScoreMatch` threshold tuning for wallet statements (bKash exports have no partner names) | Fewer auto-matches on wallets | Books | — |

| Tax: stored company codes move to a new rate on its `effective_from` (`books.tax_rate_switch`, 2026-12-07; every rate change dated since 2026-12-13, BUG-0555), but removing an applied override, or setting the built-in rate back, is not switched: stored codes keep the applied rate (`drift`) (C-LOCK-3) | Reverting an applied rate change needs engineering | Books / ops | tax-per-market §6 |
| Tax: changing a workspace's country after taxed documents exist is not guarded (C-LOCK-5); the company keeps the old country until migrated, and lines then reject the old codes (BK006) | Ops-only today; needs an audited migration action | Books / identity | tax-per-market §6 |
| Tax: the issuer BIN / ABN and address are entered on the books company although identity also stores `bin_vat_reg_no`; contracts.Workspace does not expose it | Duplicate entry for merchants | identity (contract change request) | 2026-12-02 |
| Tax: threshold monitor (Tk 30 / 50 lakh, A$75,000), Mushak-9.1 / BAS export, Mushak-6.3 fiscal-year serial (numbers are per series and fiscal year already; the 1 July start is the company's `fiscal_year_start_month`), turnover-tax invoice (Mushak-6.9) and non-creditable GST (`INPUT_TAXED_P`) are not built | Research constraints C-BD-8, returns | Books | tax-per-market §6 |
| Tax: the UNCONFIGURED ops alert is a log line; ops shows no list of workspaces in unconfigured countries yet | Ops visibility | ops | tax-per-market §5.1 |

### 12.1 Changes from the UI review (2026-12-01)

- **Payment memos** default to merchant words: "bKash payment received for INV/2026/000011", "Cash payment made",
  "bKash refund paid for …" (was "inbound bkash payment").
- **Demo seed realism** (fresh seeds): monthly costs sized to a small shop (3 staff, ৳18,000 rent, Meta ads
  ৳14,000 rising by ৳4,000 a month), a ৳15,000 bKash sweep, and the seeded fabric purchases booked to inventory 1140
  instead of falling back to 6900 Miscellaneous expense; cash, bank and wallets stay non-negative (seed test).
- **D-064**: `Ledger.Post`, `ReverseEntry`, `Invoicing.InvoiceFromOrder` and `RecordPayment` refuse with
  `module_killed` while books is killed; the books consumers pause until the release.

### 12.x Card gateway clearing for SSLCommerz (2026-12-03, dormant contingency)

D-585 / D-586: captures of the Bangladesh card contingency (`provider: sslcommerz`) post Dr **1155 "Card & gateway
clearing (SSLCommerz)"** / Cr customer advances 2310 (or the open invoice), like any provider (setting
`payment_provider_accounts.sslcommerz = 1155`; 1155 is ensured with the other payments accounts). Because SSLCommerz
pays out net with no payout report, its own per-payment fee (amount − `store_amount`, from its Order Validation API,
carried as `PaymentEvent.fee`) is posted **at capture** in the same handler: Dr 6310 gateway fees / Cr 1155, source
ref `attempt:<id>:captured:fee` (exactly once). The new setting `capture_fee_providers` (default `["sslcommerz"]`)
lists the providers treated this way; others keep booking fees from payouts (bKash / Nagad: bank reconciliation). A
provider whose payouts carry their fees (`stripe`) is refused by the setting's schema and ignored at capture (review
2026-12-03): its fee would otherwise be expensed twice, once at capture and again at the payout
(`payments_capture_fee_review_test.go`).
1155 then holds what SSLCommerz owes the merchant and is reconciled against the net bank deposit. Test:
`payments_sslcommerz_integration_test.go`.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-23 | Public beta, track B1 — the branch dimension on the ledger: `journal_entries.branch_id`, `journal_lines.branch_id` (trigger-copied from the entry) and `invoices.branch_id` (migration 0045, history backfilled to the default branch); `PostInput.BranchID` / `JournalEntryInput.BranchID` / `ManualEntryInput.branch_id`; order postings (invoice, COGS, credit note, return fee) under the order's branch, stock-move postings under the operation's, reversals and credit notes under their origin's, everything else under the default branch (`contracts.DefaultBranchID`); `GET /reports/profit-and-loss?branch_id=` from the lines; console branch filter on the P&L; `TestEntriesCarryTheirBranch` | §4, §5 |
| 2026-12-24 | B1 review fix: a courier return fee driven by `shield.parcel.returned` posts under the order's branch, read from its invoice (it landed in the default branch, and the sales event sharing the key then found it there); the default branch only when books never invoiced the order. The warehouse-decides-the-COGS-branch rule is written down (migration note 0045). `TestEntriesCarryTheirBranch` | §4, §5 |
| 2026-11-18 | Ledger core, country pack, documents, payments, bank reconciliation, event consumers, reports, ports | ADR-0008, ADR-0019 |
| 2026-11-21 | Independent adversarial review: migration 0004 (lock vs posting serialisation, posted documents never return to draft); `sales.return.refunded` → credit note; per-RMA stock returns; per-order advisory lock; refusal unwinds on the refusal day; credit-the-rest by line; `over_credit`; credit notes in their invoice's currency/rate; `duplicate_reference`; realised FX (4930/6950, settings `accounts.fx_gain/fx_loss`); allocation transfers dated on the later document; historical ageing; parent-cycle check; foreign-currency statement matching; statement entries owned by their line; base currency in `journal_entry.posted`; report cache bumped after commit; payments expose `fx_rate`; COD references qualified by courier; long manual Idempotency-Keys hashed; Ledger port validates `source_ref` length | — |
| 2026-11-19 | Demo seeder (opening balances, monthly costs, wholesale invoices, VAT-inclusive fair sale, vendor bills, FX, bank statement, July lock). Fixes: unapplied inbound payments now post to customer advances (D-051); credit notes count refunds paid against them; foreign drafts fix their FX rate at creation; statement lines cannot be future-dated; port account lookups return 404. Tests, SDK client. | — |
| 2026-12-01 | UI review: human payment memos, solvent demo seed, D-064 | §12.1 |
| 2026-12-02 | Country-locked tax (§3.9): taxpack regimes, `taxes.country` + BK006 triggers + CHECK, regime seeding (VAT7_5 / VAT7_5P; AU GST codes; none for unconfigured), company tax registration (`PATCH /company`), `GET /tax-regime`, invoice `tax_document` / snapshot / `buyer_tax_id`, port `contracts.TaxRegimes`, global setting `tax_rate_overrides`, migration 0005 | founders 2026-12-02 |
| 2026-12-01 | Online payments (ADR-0021 §9): `payments.*` postings (clearing per provider, refunds against credit notes, chargeback hold, payouts with gateway fees), accounts 1156 / 1157, settings `payment_provider_accounts`, `accounts.gateway_fees` / `disputes_held`, `source_module` in `books.payment.recorded`, online prepayments exempt from the advance-retain policy | §7 |
| 2026-12-02 | Advance fees exactly once: an advance fee collected through payments is posted from `payments.payment.captured` / `.refunded` only; `shield.advance_fee.paid` / `.refunded` with `rail: "payments"` are skipped (the shield path remains for deprecated wallet-kind advances) | ADR-0021 step 4, §7 |
| 2026-12-03 | Card contingency (dormant): `payment_provider_accounts.sslcommerz = 1155`, setting `capture_fee_providers` (default sslcommerz) posts the gateway's own fee at capture (Dr 6310 / Cr 1155), 1155 ensured, label "Card (SSLCommerz)" | §12.x, D-585 / D-586 |
| 2026-12-05 | Owletly connect money review: port `contracts.OrderCredits` (`CreditOrder`); `RefundRecordedPayment` re-applies the rest of a partly refunded payment to the order's invoice | [connect.md](connect.md) |
| 2026-12-07 | Automatic tax-rate updates with advance notice (founders' P2-11, D-1096, alpha-plan P2t): job `books.tax_rate_switch` (hourly) turns each dated override of `tax_rate_overrides` (rate_bps + effective_from) into a row of `books.tax_rate_changes` (migration 0041; platform rows, forced RLS with a platform-only policy), tells the owners of every workspace of the country `tax_rate_change_notice_days` (30) ahead, and on the date moves the books tax code and (stock's new port `contracts.ProductTaxRates`) the products at the old rate, unless the old rate is shared by another sales code; action `books.tax_rate_changes {run?}`; a withdrawn override cancels the change. `TestScheduledTaxRateChange`; tax runbook §4 | P2-11, D-1096 |
| 2026-12-12 | BUG-0449: every refund of an inbound payment re-applies what it un-applied beyond the refund to the same invoices (oldest first, dated on the refund), not only the payments and connect paths. `TestPartialManualRefundKeepsTheRestApplied` | §3 Payments |
| 2026-12-13 | BUG-0449 review: every allocation of a payment (refund re-applications, the payments / connect safety nets, by hand) is dated no earlier than the payment's last un-apply as posted (`paymentFreedOn`); historical ageing starts a payment's allocation no earlier than the end of one it un-applied before. `TestRefundsNeverApplyAPaymentTwiceInHistory` | §3 Payments |
| 2026-12-18 | BUG-1017: `payment_allocations.reversed_on` (migration 0044) stores the business date of an un-apply; the historical aged report ends an allocation on it (a back-dated refund of a payment on the invoice's own receivable; an allocation without entries takes the date of the refund's or the cancellation's own entry, today for an undated refund). BUG-1021: `shield.advance_fee.refunded` with `recorded_outside` is not booked. `TestAgedUsesTheRefundBusinessDate`, `TestAdvanceRefundRecordedOutsideIsNotBooked` | §3 Payments |
| 2026-12-18 | BUG-1009: held advances — an `unallocated` `shield.advance_fee.paid` (either rail) keeps the payment a customer advance (`held_for_refund`, `books.payment_holds`, migration 0043): never applied to the order's invoice nor forfeited, un-applied if it was; `shield.advance_fee.allocated` releases it; `books.payment.recorded` carries `source_ref` | §7 |
| 2026-12-25 | Public beta, track B5 — statement matching (§3.10): `payments.statement_ref` (migration 0046; `contracts.PaymentInput.StatementRef`, the bKash TrxID or card approval code owlERP POS records at the counter); `ScoreMatch` scores a statement line naming it as a whole word (+35, reason `statement_ref`), so the merchant's bKash statement and the acquirer's settlement report settle 1150 and 1154 receipt by receipt; port `contracts.PaymentStatements` (`StatementMatches`) for the POS day | [pos.md §3.1](pos.md) |
| 2026-12-25 | Phase 3b follow-ups: `contracts.MethodAccounts` (`MethodAccountCode`, implemented by the Invoicing port) so pos checks its till account against the cash method's money account before it posts against the till (BUG-1320) | [pos.md §8](pos.md) |
