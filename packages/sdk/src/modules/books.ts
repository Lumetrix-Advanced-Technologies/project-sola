/**
 * books — double-entry ledger, chart of accounts, journals, VAT (Mushak), invoices / credit notes / vendor
 * bills, payments, bank reconciliation, FX rates and financial reports (/v1/books/…, owletly books).
 * Server: services/core/internal/modules/books; docs: kb/architecture/modules/books.md.
 *
 * Permissions: reads need `books.read` (every role incl. viewer); reports `books.reports.read` (every role).
 * Writes: `books.journal.post` (manual entries, reversals), `books.invoice.manage` (invoices, credit notes,
 * bills), `books.payment.manage` (payments, allocations, refunds, bank statements), `books.settings.manage`
 * (chart of accounts, taxes, FX rates), `books.period.lock` (lock / reopen periods). The accountant role holds
 * `books.*`; admin and owner hold everything.
 *
 * Wire conventions: money is `<name>_minor` (integer paisa, base currency unless a `currency` says otherwise);
 * business dates are "YYYY-MM-DD" (Asia/Dhaka calendar days); FX rates are decimal STRINGS ("122.45");
 * quantities are decimal strings in responses and accept numbers or strings in requests. Lists are
 * `{data, next_cursor}`; entries, invoices and payments are cursor-paginated (newest first).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── shared ───────────────────────────────────────────────────────────────────────────────────

/** Business date "YYYY-MM-DD" (Asia/Dhaka calendar day). */
export type DateString = string
/** Decimal quantity as returned by the API ("12", "0.5"). */
export type Qty = string
/** Quantity input: a number or a decimal string (at most 4 fractional digits). */
export type QtyInput = number | string
/** Exchange rate as a decimal string with ≤ 8 decimals ("122.45"): 1 unit of the foreign currency in base units. */
export type RateString = string

export type AccountType = 'asset' | 'liability' | 'equity' | 'income' | 'expense'
export type JournalType = 'sale' | 'purchase' | 'bank' | 'cash' | 'wallet' | 'cod' | 'general'
export type EntryState = 'posted' | 'reversed'
export type InvoiceKind = 'out_invoice' | 'out_refund' | 'in_invoice' | 'in_refund'
export type InvoiceState = 'draft' | 'posted' | 'partial' | 'paid' | 'credited' | 'cancelled'
export type InvoiceLineKind = 'product' | 'service' | 'delivery' | 'other'
export type PaymentMethod = 'cash' | 'bank' | 'bkash' | 'nagad' | 'cod_courier' | 'card'
export type PaymentDirection = 'inbound' | 'outbound'
export type PaymentState = 'posted' | 'cancelled'
export type TaxScope = 'sales' | 'purchase'
export type StatementLineState = 'unmatched' | 'reconciled' | 'ignored'
export type AgeBucket = 'current' | '1_30' | '31_60' | '61_90' | '90_plus'
export type RejectionReason = 'unbalanced' | 'period_closed' | 'account_missing' | 'currency_mismatch' | 'invalid'

// ── company & chart of accounts ──────────────────────────────────────────────────────────────

export interface Company {
  id: ID
  name: string
  country: string
  base_currency: Currency
  /** 7 = July (Bangladesh fiscal year Jul–Jun). */
  fiscal_year_start_month: number
  /** Hard lock: nothing can be posted on or before this date (null = unlocked). */
  lock_date: DateString | null
  is_default: boolean
  created_at: Timestamp
  /** Tax registration (country-locked to `country`'s regime): legal name and address for tax documents. */
  legal_name: string
  /** BIN (Bangladesh) / ABN (Australia) / tax id; "" = not given. */
  tax_id: string
  /** Declared status of the country's regime ("" = undeclared), see TaxRegistrationStatus. */
  tax_status: TaxRegistrationStatus | ''
  address: string
}

/** Merchant registration statuses (taxpack): BD VAT and AU GST. Statuses of another country are refused. */
export type TaxRegistrationStatus =
  | 'below_enlistment'
  | 'enlisted_turnover_tax'
  | 'registered_vat'
  | 'registered_startup_exempt'
  | 'not_registered'
  | 'registered_gst'

/** PATCH /company: the books company's tax registration (books.settings.manage). */
export interface CompanyTaxPatch {
  legal_name?: string
  tax_id?: string
  tax_status?: TaxRegistrationStatus | ''
  address?: string
}

export interface CompanyView extends Company {
  /** Start year of the current fiscal year (FY 2026-27 → 2026). */
  fiscal_year: number
  fiscal_year_label: string
  fiscal_year_start: DateString
  fiscal_year_end: DateString
  /** Soft lock from the `lock_date` setting (null = none). */
  soft_lock_date: DateString | null
  accounts: number
  entries: number
}

export interface Account {
  id: ID
  company_id: ID
  code: string
  name: string
  name_bn: string
  type: AccountType
  /** cash, bank, wallet, receivable, courier_receivable, payable, tax_output, tax_input, inventory, cogs, revenue, … */
  subtype: string
  parent_id: ID | null
  reconcilable: boolean
  /** Only this currency may be posted (null = any). */
  currency: Currency | null
  description: string
  /** System accounts are referenced by automation and cannot be archived. */
  is_system: boolean
  archived_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

/** Account with its current balance (natural sign: assets/expenses debit − credit, others credit − debit). */
export interface AccountView extends Account {
  balance_minor: number
}

export interface AccountInput {
  code: string
  name: string
  name_bn?: string
  type: AccountType
  subtype?: string
  parent_id?: ID | null
  reconcilable?: boolean
  currency?: Currency | null
  description?: string
}

export interface AccountPatch {
  name?: string
  name_bn?: string
  subtype?: string
  parent_id?: ID | null
  reconcilable?: boolean
  description?: string
}

export type AccountListParams = {
  type?: AccountType
  q?: string
  archived?: boolean
}

export interface Journal {
  id: ID
  /** SAL, PUR, BNK, CSH, WAL, COD, MISC */
  code: string
  name: string
  type: JournalType
  default_account_id: ID | null
  archived_at: Timestamp | null
}

// ── journal entries ──────────────────────────────────────────────────────────────────────────

export interface EntryLine {
  id: ID
  entry_id: ID
  line_no: number
  account_id: ID
  account_code: string
  account_name: string
  account_type: AccountType
  contact_id: ID | null
  partner_name: string
  /** Base currency. */
  debit_minor: number
  credit_minor: number
  currency: Currency
  /** Signed amount in `currency` (+ debit, − credit). */
  amount_currency_minor: number
  tax_id: ID | null
  tax_role: 'base' | 'tax' | null
  description: string
}

export interface JournalEntry {
  id: ID
  company_id: ID
  journal_id: ID
  journal_code: string
  /** e.g. "SAL/2026/000123" — gapless per journal and fiscal year. */
  number: string
  date: DateString
  ref: string
  memo: string
  source_module: string
  /** manual, invoice, credit_note, bill, payment, allocation, cogs, reversal, opening_balance, bank_statement, … */
  source_type: string
  source_id: ID | null
  source_ref: string | null
  state: EntryState
  reversal_of: ID | null
  reversed_by: ID | null
  reversed_at: Timestamp | null
  currency: Currency
  fx_rate: RateString
  /** Σ debit in the base currency. */
  total_minor: number
  created_by: string
  posted_at: Timestamp
  /** The branch (stock) the entry is reported under: the source's, else the workspace's default branch. */
  branch_id: ID
  lines?: EntryLine[]
}

export interface ManualEntryLine {
  account_code?: string
  account_id?: ID
  debit_minor?: number
  credit_minor?: number
  contact_id?: ID | null
  partner_name?: string
  tax_code?: string
  description?: string
}

/** A manual entry must balance (Σ debit = Σ credit) and may not be dated in a locked period. */
export interface ManualEntryInput {
  /** Default MISC. */
  journal_code?: string
  /** Default today. */
  date?: DateString
  ref?: string
  memo?: string
  /** Default the base currency (foreign currencies need the books.multi_currency flag). */
  currency?: Currency
  fx_rate?: RateString
  company_id?: ID
  /** The branch to report the entry under (default: the workspace's default branch). */
  branch_id?: ID
  lines: ManualEntryLine[]
}

export interface ReverseInput {
  /** Default: the original date (or the first open day when that is locked). */
  date?: DateString
  reason?: string
}

export type EntryListParams = {
  limit?: number
  cursor?: string | null
  journal?: string
  source_module?: string
  source_type?: string
  source_id?: ID
  account_id?: ID
  state?: EntryState
  from?: DateString
  to?: DateString
  q?: string
}

export interface PostingRejection {
  id: ID
  source_module: string
  source_ref: string
  reason: RejectionReason
  detail: string
  created_at: Timestamp
}

// ── taxes, periods, FX ───────────────────────────────────────────────────────────────────────

export interface Tax {
  id: ID
  /** The country regime's code: BD VAT15, VAT7_5, VAT5, VAT0, VATEX, VAT15P …; AU GST10, GST_FREE, GST_EXPORT … */
  code: string
  name: string
  name_bn: string
  /** 1500 = 15 %. */
  rate_bps: number
  scope: TaxScope
  inclusive: boolean
  account_id: ID | null
  /** Return label(s) the base is reported under (Mushak-9.1 note, BAS labels; illustrative). */
  mushak_code: string
  /** ISO country of the code's regime — always the company's (tax is country-locked). */
  country: string
  archived_at: Timestamp | null
}

/**
 * Adds one of the company country's regime codes. Rate, scope, names, account and return label default to the
 * regime's; a given rate/scope must equal the regime's. Errors: 422 tax_country_locked (another country's code or
 * no regime code), 422 tax_regime_unconfigured (no regime for the country), 422 tax_rate_locked, 409 tax_code_taken.
 */
export interface TaxInput {
  code: string
  name?: string
  name_bn?: string
  rate_bps?: number
  scope?: TaxScope
  inclusive?: boolean
  account_code?: string
  mushak_code?: string
}

/** Provenance of researched tax data — nothing is settled until verified_by_adviser. */
export interface TaxProvenance {
  source_url?: string
  source_ref?: string
  verified_at?: DateString
  confidence: 'high' | 'medium' | 'low'
  verified_by_adviser: boolean
  note?: string
}

export interface TaxRegimeRate extends TaxProvenance {
  code: string
  name: string
  name_local?: string
  rate_bps: number
  scope: TaxScope
  treatment: 'taxable' | 'zero_rated' | 'exempt' | 'gst_free' | 'non_creditable' | 'reverse_charge'
  account_code?: string
  return_labels?: string[]
  seed: boolean
  effective_from?: DateString
  previous_rate_bps?: number
  overridden: boolean
  applies_to?: string[]
}

/** A country's tax regime (internal/platform/taxpack): BD_VAT, AU_GST or UNCONFIGURED (no tax computed). */
export interface TaxRegime extends TaxProvenance {
  code: 'BD_VAT' | 'AU_GST' | 'UNCONFIGURED' | string
  country: string
  status: 'proposed' | 'active' | 'unconfigured'
  version: string
  tax_name: string
  tax_name_local?: string
  /** The tax authority (e.g. "National Board of Revenue (NBR)", "Australian Taxation Office"). */
  authority?: string
  /** The law the regime implements (e.g. "VAT and Supplementary Duty Act 2012"). */
  law?: string
  currency?: Currency
  /** First month of the tax year (1-12; BD and AU: 7, July). */
  fiscal_year_start_month?: number
  /** Books' tax accounts renamed for this regime (account code → name, e.g. "2210" → "GST collected"). */
  tax_account_names?: Record<string, string>
  registration: { id_label: string; id_label_local?: string; id_format?: string; statuses: { code: string; meaning: string; charges_tax: boolean; tax_invoice: boolean; default_sales_code: string; default_purchase_code: string }[] }
  prices_inclusive: boolean
  /** Where the inclusive-prices default comes from. */
  prices_inclusive_provenance?: TaxProvenance
  rounding: { mode: 'half_up' | 'half_even'; level: 'per_line' | 'per_document' }
  rates: TaxRegimeRate[]
  invoice: { tax_invoice_title: string; tax_invoice_title_local?: string; plain_title: string; form?: string; credit_note_form?: string; buyer_details_threshold_minor?: number; required_fields?: string[]; footer?: string }
  warnings?: string[]
  notes?: string[]
}

/** GET /tax-regime: the workspace's country-locked tax position and the state of its tax codes. */
export interface WorkspaceTaxView {
  tenant_id: ID
  country: string
  regime: TaxRegime
  configured: boolean
  registration_status: TaxRegistrationStatus | ''
  registration_id: string
  charges_tax: boolean
  default_sales_code: string
  default_sales_rate_bps: number
  default_purchase_code: string
  default_purchase_rate_bps: number
  prices_inclusive: boolean
  /** "Tax Invoice" (BD Mushak-6.3), "Tax invoice" (AU), "Invoice". */
  document_title: string
  tax_invoice: boolean
  warnings: string[]
  /** `regime_rate_bps` is the rate in force today; `scheduled_rate_bps` / `scheduled_from` an operator's change dated later,
   *  which Owletly applies to the stored code on that date (BUG-1023). */
  codes: (Tax & { in_regime: boolean; locked: boolean; regime_rate_bps: number | null; confidence?: string; scheduled_rate_bps?: number; scheduled_from?: string })[]
  /** Codes whose stored rate differs from the regime's rate in force today (an operator changed it; a change dated later
   *  is not drift). */
  drift: (Tax & { in_regime: boolean; locked: boolean; regime_rate_bps: number | null })[]
}

/** The regime's document view of a customer invoice / credit note (Invoice.tax_document). Not tax advice. */
export interface TaxDocument {
  regime: string
  country: string
  regime_version: string
  tax_name: string
  title: string
  title_local?: string
  /** "Mushak-6.3" (BD tax invoice), "Mushak-6.7" (BD credit note). */
  form?: string
  tax_invoice: boolean
  issuer: { name: string; legal_name: string; address: string; registration_label: string; registration_id: string; registration_status: string }
  buyer: { name: string; tax_id: string; details_required: boolean }
  prices_inclusive: boolean
  rates: { code: string; rate_bps: number; net_minor: number; tax_minor: number; label: string; treatment?: string }[]
  required_fields: string[]
  /** What the document still lacks to satisfy the regime ("issuer BIN", "buyer ABN" …). */
  missing: string[]
  footer?: string
  warnings: string[]
  provenance: TaxProvenance
}

export interface TaxPatch {
  name?: string
  name_bn?: string
  inclusive?: boolean
  account_code?: string
  mushak_code?: string
  archived?: boolean
}

export interface FiscalPeriod {
  id: ID
  fiscal_year: number
  /** "2026-11" */
  name: string
  starts_on: DateString
  ends_on: DateString
  locked: boolean
  locked_at: Timestamp | null
  locked_by: string
}

export interface LockResult {
  company_id: ID
  through_date: DateString
  locked_periods: FiscalPeriod[]
}

export interface FxRate {
  id: ID
  date: DateString
  from_currency: Currency
  to_currency: Currency
  rate: RateString
  source: string
  created_at: Timestamp
}

export interface FxRateInput {
  /** Default today. */
  date?: DateString
  from_currency: Currency
  /** Usually the base currency (BDT). */
  to_currency: Currency
  rate: RateString | number
  source?: string
}

// ── invoices, credit notes, vendor bills ─────────────────────────────────────────────────────

export interface InvoiceLine {
  id: ID
  line_no: number
  kind: InvoiceLineKind
  product_id: ID | null
  sku: string
  description: string
  qty: Qty
  unit_price_minor: number
  discount_minor: number
  tax_id: ID | null
  tax_code: string
  tax_rate_bps: number
  account_id: ID
  account_code: string
  net_minor: number
  tax_minor: number
  total_minor: number
  unit_cost_minor: number | null
}

export interface Allocation {
  id: ID
  invoice_id: ID
  payment_id: ID | null
  credit_note_id: ID | null
  amount_minor: number
  entry_id: ID | null
  allocated_at: Timestamp
  reversed_at: Timestamp | null
  invoice_number?: string
  payment_number?: string
  credit_note_number?: string
}

export interface Invoice {
  id: ID
  company_id: ID
  kind: InvoiceKind
  /** null while draft; "INV/2026/000045", "RINV/…", "BILL/…", "RBILL/…" once posted. */
  number: string | null
  state: InvoiceState
  contact_id: ID | null
  supplier_id: ID | null
  partner_name: string
  order_id: ID | null
  order_number: string
  /** Credit notes: the invoice they credit. */
  origin_invoice_id: ID | null
  /** The branch the invoice and its entry belong to: the order's, a credit note's origin invoice's, else the default branch. */
  branch_id: ID
  issue_date: DateString
  due_date: DateString
  currency: Currency
  fx_rate: RateString
  tax_inclusive: boolean
  subtotal_minor: number
  discount_minor: number
  tax_minor: number
  total_minor: number
  amount_paid_minor: number
  amount_due_minor: number
  ref: string
  notes: string
  source_module: string
  source_ref: string | null
  entry_id: ID | null
  entry_number?: string
  receivable_account_id: ID | null
  posted_at: Timestamp | null
  cancelled_at: Timestamp | null
  cancel_reason: string
  created_by: string
  created_at: Timestamp
  updated_at: Timestamp
  version: number
  lines?: InvoiceLine[]
  allocations?: Allocation[]
  /** Regime the document was issued under (frozen once posted). */
  tax_regime: string
  tax_country: string
  /** Customer BIN / ABN (B2B tax invoices). */
  buyer_tax_id: string
  /** Set on single-document reads of customer invoices and credit notes. */
  tax_document?: TaxDocument
}

export interface InvoiceLineInput {
  /** Default product. Delivery lines post to delivery income (sales) / delivery expense (bills). */
  kind?: InvoiceLineKind
  product_id?: ID | null
  sku?: string
  description?: string
  /** Default 1. */
  qty?: QtyInput
  /** Gross (VAT-inclusive) when the invoice is tax_inclusive, net otherwise. */
  unit_price_minor: number
  /** Total line discount (same basis as the price). */
  discount_minor?: number
  /**
   * Tax code of the company country's regime ("VAT15", "GST10"); another country's code → 422 tax_country_locked.
   * Omit for the default (the declared status's code, else default_sales_tax_bps / default_purchase_tax_bps); "" = untaxed.
   */
  tax_code?: string | null
  tax_id?: ID | null
  /** Revenue / expense account override. */
  account_code?: string
  account_id?: ID | null
  unit_cost_minor?: number | null
}

export interface InvoiceInput {
  /** Default out_invoice. */
  kind?: InvoiceKind
  company_id?: ID | null
  /** crm contact (customer documents). */
  contact_id?: ID | null
  /** Supplier contact (bills). */
  supplier_id?: ID | null
  partner_name?: string
  order_id?: ID | null
  order_number?: string
  origin_invoice_id?: ID | null
  /** Default today. */
  issue_date?: DateString
  /** Default issue date + invoice_due_days / bill_due_days. */
  due_date?: DateString
  currency?: Currency
  /** Foreign currency: default the books.fx_rates rate on the issue date. */
  fx_rate?: RateString
  /** Default: setting vat_inclusive_prices (sales) / false (bills). */
  tax_inclusive?: boolean
  ref?: string
  notes?: string
  lines: InvoiceLineInput[]
  /** Post immediately (number + journal entry). */
  post?: boolean
  /** Customer BIN / ABN (Mushak-6.3 above Tk 25,000; AU A$1,000 or more). Credit notes inherit it. */
  buyer_tax_id?: string
}

export type InvoiceListParams = {
  limit?: number
  cursor?: string | null
  kind?: InvoiceKind
  state?: InvoiceState
  /** Only documents with an amount due. */
  open?: boolean
  contact_id?: ID
  order_id?: ID
  from?: DateString
  to?: DateString
  q?: string
}

// ── payments ─────────────────────────────────────────────────────────────────────────────────

export interface Payment {
  id: ID
  company_id: ID
  /** The payment's journal entry number, e.g. "WAL/2026/000012". */
  number: string
  direction: PaymentDirection
  method: PaymentMethod
  journal_id: ID
  /** Money account (cash, bank, wallet, courier receivable). */
  account_id: ID
  /** AR / AP / customer advances. */
  counterpart_account_id: ID
  amount_minor: number
  currency: Currency
  /** Rate the payment was posted at (1 currency = fx_rate base); "1" for base-currency payments. */
  fx_rate: RateString
  date: DateString
  contact_id: ID | null
  partner_name: string
  order_id: ID | null
  /**
   * Wallet trx id, bank reference, courier settlement id. Inbound references are unique per method: the same
   * reference with the same amount replays the first payment; another amount is 409 `duplicate_reference`.
   */
  ref: string
  memo: string
  /** What the merchant's own statement shows for the money (a counter payment's bKash TrxID or card approval code, B5). */
  statement_ref?: string
  state: PaymentState
  entry_id: ID
  amount_allocated_minor: number
  amount_refunded_minor: number
  amount_forfeited_minor: number
  /** Not yet settling an invoice (a customer advance / on-account credit). */
  amount_unapplied_minor: number
  source_module: string
  source_ref: string | null
  refund_of: ID | null
  created_at: Timestamp
  allocations?: Allocation[]
}

export interface PaymentInput {
  /** Default inbound (registering on a bill or credit note defaults to outbound). */
  direction?: PaymentDirection
  method: PaymentMethod
  amount_minor: number
  currency?: Currency
  fx_rate?: RateString
  /** Default today. */
  date?: DateString
  contact_id?: ID | null
  partner_name?: string
  order_id?: ID | null
  invoice_id?: ID | null
  /** Idempotent per (method, ref) for inbound payments. */
  ref?: string
  memo?: string
  /** Money account override (default per method: cash 1101, bank 1110, bkash 1150, nagad 1151, card 1155). */
  account_code?: string
  /** AR / AP / advances override. */
  counterpart_account_code?: string
}

export type PaymentListParams = {
  limit?: number
  cursor?: string | null
  method?: PaymentMethod
  direction?: PaymentDirection
  contact_id?: ID
  order_id?: ID
  from?: DateString
  to?: DateString
  q?: string
}

export interface RefundInput {
  /** Omit or 0 = everything refundable. */
  amount_minor?: number
  ref?: string
  reason?: string
  date?: DateString
}

// ── bank statements & reconciliation ─────────────────────────────────────────────────────────

export interface StatementLine {
  id: ID
  statement_id: ID
  line_no: number
  date: DateString
  /** Signed: + money in, − money out. */
  amount_minor: number
  ref: string
  description: string
  partner_name: string
  external_id: string
  state: StatementLineState
  journal_line_id: ID | null
  counterpart_entry_id: ID | null
  reconciled_at: Timestamp | null
  reconciled_by: string
}

export interface BankStatement {
  id: ID
  journal_id: ID
  account_id: ID
  account_code: string
  name: string
  statement_date: DateString
  currency: Currency
  starting_balance_minor: number
  ending_balance_minor: number
  line_count: number
  reconciled_count: number
  source: string
  imported_by: string
  created_at: Timestamp
  lines?: StatementLine[]
}

export interface StatementLineInput {
  date: DateString
  amount_minor: number
  ref?: string
  description?: string
  partner_name?: string
  /** Bank's transaction id: lines already imported for the account are skipped. */
  external_id?: string
}

export interface StatementImportInput {
  /** A reconcilable asset account (bank 1110, bKash 1150, …). */
  account_code: string
  name?: string
  statement_date?: DateString
  starting_balance_minor?: number
  /** When given, starting balance + Σ lines must equal it (422 statement_unbalanced). */
  ending_balance_minor?: number
  lines?: StatementLineInput[]
  /** JSON Lines, one StatementLineInput per line ("#" comments allowed). */
  jsonl?: string
  /** Run auto-matching right after the import. */
  auto_match?: boolean
}

export interface MatchRun {
  considered: number
  matched: number
  ambiguous: number
  no_match: number
}

export interface ImportResult {
  statement: BankStatement
  imported: number
  skipped_duplicates: number
  auto_match?: MatchRun
}

export interface MatchCandidate {
  journal_line_id: ID
  entry_id: ID
  entry_number: string
  date: DateString
  amount_minor: number
  ref: string
  memo: string
  partner_name: string
  payment_id?: ID
  /** The payment's statement reference (a counter payment's TrxID or approval code, B5); a line naming it scores +35. */
  statement_ref?: string
  /** 0–100; ≥ bank_auto_match_min_score is auto-matched. */
  score: number
  /** amount, reference, statement_ref, partner, same_day */
  reasons: string[]
}

/** Exactly one of journal_line_id (match an existing ledger line) or counterpart_account_code (create the entry). */
export interface ReconcileInput {
  journal_line_id?: ID
  counterpart_account_code?: string
  contact_id?: ID | null
  description?: string
}

// ── reports ──────────────────────────────────────────────────────────────────────────────────

export type RangeParams = {
  company_id?: ID
  /** Default: start of the fiscal year of `to`. */
  from?: DateString
  /** Default: today. */
  to?: DateString
}

export interface TrialBalanceRow {
  account_id: ID
  code: string
  name: string
  name_bn: string
  type: AccountType
  subtype: string
  opening_debit_minor: number
  opening_credit_minor: number
  debit_minor: number
  credit_minor: number
  closing_debit_minor: number
  closing_credit_minor: number
  balance_minor: number
}

export interface TrialBalance {
  company_id: ID
  currency: Currency
  from: DateString
  to: DateString
  rows: TrialBalanceRow[]
  totals: TrialBalanceRow
  balanced: boolean
}

export interface ReportLine {
  account_id: ID
  code: string
  name: string
  name_bn: string
  subtype: string
  amount_minor: number
}

export interface ReportSection {
  key: string
  title: string
  lines: ReportLine[]
  total_minor: number
}

export interface ProfitAndLoss {
  company_id: ID
  /** Set when the report was narrowed to one branch (`branch_id` query). */
  branch_id?: ID | null
  currency: Currency
  from: DateString
  to: DateString
  sections: ReportSection[]
  income_minor: number
  expense_minor: number
  gross_profit_minor: number
  operating_profit_minor: number
  net_profit_minor: number
  gross_margin_bps: number
  kpis: Record<string, number>
}

export interface BalanceSheet {
  company_id: ID
  currency: Currency
  as_of: DateString
  assets: ReportSection
  liabilities: ReportSection
  equity: ReportSection
  current_year_earnings_minor: number
  unclosed_prior_earnings_minor: number
  total_assets_minor: number
  total_liabilities_minor: number
  total_equity_minor: number
  total_liabilities_and_equity_minor: number
  /** assets = liabilities + equity */
  balanced: boolean
}

export interface GeneralLedgerLine {
  entry_id: ID
  entry_number: string
  line_id: ID
  date: DateString
  journal: string
  ref: string
  memo: string
  description: string
  partner_name: string
  contact_id: ID | null
  debit_minor: number
  credit_minor: number
  /** Running balance, natural sign. */
  balance_minor: number
  state: EntryState
  source_type: string
}

export interface GeneralLedger {
  account: Account
  currency: Currency
  from: DateString
  to: DateString
  opening_balance_minor: number
  debit_minor: number
  credit_minor: number
  closing_balance_minor: number
  lines: GeneralLedgerLine[]
  truncated: boolean
}

export type GeneralLedgerParams = RangeParams & {
  account_id?: ID
  account_code?: string
  limit?: number
}

export interface AgedItem {
  invoice_id: ID
  number: string
  kind: InvoiceKind
  contact_id: ID | null
  partner_name: string
  order_number: string
  issue_date: DateString
  due_date: DateString
  days_overdue: number
  bucket: AgeBucket
  amount_due_minor: number
}

export interface AgedPartner {
  contact_id: ID | null
  partner_name: string
  buckets: Record<AgeBucket, number>
  total_minor: number
}

/**
 * Open documents as of `as_of` (default today): issued by then, less the settlements effective by then — so a
 * past date also lists documents that were paid or credited later.
 */
export interface AgedReport {
  kind: 'receivable' | 'payable'
  currency: Currency
  as_of: DateString
  buckets: AgeBucket[]
  totals: Record<AgeBucket, number>
  total_minor: number
  partners: AgedPartner[]
  items: AgedItem[]
}

export interface VatRow {
  tax_id: ID
  code: string
  name: string
  rate_bps: number
  mushak_code: string
  base_minor: number
  tax_minor: number
}

/** Mushak-9.1 style VAT summary. */
export interface VatSummary {
  company_id: ID
  currency: Currency
  from: DateString
  to: DateString
  output: VatRow[]
  input: VatRow[]
  sales_base_minor: number
  purchase_base_minor: number
  output_vat_minor: number
  input_vat_minor: number
  /** > 0 payable, < 0 carried forward. */
  net_vat_payable_minor: number
  ledger_output_vat_minor: number
  ledger_input_vat_minor: number
  reconciled_to_ledger: boolean
}

/** Dashboard tiles. */
export interface BooksSummary {
  currency: Currency
  as_of: DateString
  cash_minor: number
  bank_minor: number
  wallets_minor: number
  courier_receivable_minor: number
  receivable_minor: number
  payable_minor: number
  customer_advances_minor: number
  vat_payable_minor: number
  month_revenue_minor: number
  month_net_profit_minor: number
  overdue_receivables_minor: number
  open_invoices: number
  balances_by_subtype: Record<string, number>
}

export interface IntegrityAnomaly {
  kind: string
  entry_id?: ID
  number?: string
  detail: string
}

export interface IntegrityReport {
  checked_at: Timestamp
  entries: number
  lines: number
  debit_minor: number
  credit_minor: number
  trial_balanced: boolean
  anomalies: IntegrityAnomaly[]
  ok: boolean
}

// ── endpoints ────────────────────────────────────────────────────────────────────────────────

const B = '/v1/books'

export const books = {
  // company
  getCompany: (c: OwletlyClient, opts?: Opts) => c.get<CompanyView>(`${B}/company`, opts),
  /** Tax registration of the books company (status validated against the country's regime). */
  updateCompanyTax: (c: OwletlyClient, input: CompanyTaxPatch, opts?: Opts) => c.patch<CompanyView>(`${B}/company`, input, opts),
  /** The workspace's country-locked tax regime, registration, warnings and code states. */
  getTaxRegime: (c: OwletlyClient, opts?: Opts) => c.get<WorkspaceTaxView>(`${B}/tax-regime`, opts),

  // chart of accounts (archive, never delete)
  listAccounts: (c: OwletlyClient, params?: AccountListParams, opts?: Opts) =>
    c.get<List<AccountView>>(`${B}/accounts`, { ...opts, query: params }),
  getAccount: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<AccountView>(`${B}/accounts/${enc(id)}`, opts),
  createAccount: (c: OwletlyClient, input: AccountInput, opts?: Opts) =>
    c.post<Account>(`${B}/accounts`, input, { idempotencyKey: true, ...opts }),
  updateAccount: (c: OwletlyClient, id: ID, input: AccountPatch, opts?: Opts) => c.patch<Account>(`${B}/accounts/${enc(id)}`, input, opts),
  archiveAccount: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Account>(`${B}/accounts/${enc(id)}/archive`, undefined, opts),
  restoreAccount: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Account>(`${B}/accounts/${enc(id)}/restore`, undefined, opts),

  // journals & entries
  listJournals: (c: OwletlyClient, opts?: Opts) => c.get<List<Journal>>(`${B}/journals`, opts),
  listEntries: (c: OwletlyClient, params?: EntryListParams, opts?: Opts) => c.page<JournalEntry>(`${B}/entries`, params, opts),
  getEntry: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<JournalEntry>(`${B}/entries/${enc(id)}`, opts),
  /** The Idempotency-Key makes the posting idempotent (same key → same entry). */
  postEntry: (c: OwletlyClient, input: ManualEntryInput, opts?: Opts) =>
    c.post<JournalEntry>(`${B}/entries`, input, { idempotencyKey: true, ...opts }),
  /** Posts the mirror entry and flips the original to reversed (409 already_reversed / entry_owned_by_document / entry_reconciled). */
  reverseEntry: (c: OwletlyClient, id: ID, input?: ReverseInput, opts?: Opts) =>
    c.post<JournalEntry>(`${B}/entries/${enc(id)}/reverse`, input ?? {}, opts),
  listPostingRejections: (c: OwletlyClient, params?: { limit?: number }, opts?: Opts) =>
    c.get<List<PostingRejection>>(`${B}/posting-rejections`, { ...opts, query: params }),

  // invoices, credit notes, vendor bills
  listInvoices: (c: OwletlyClient, params?: InvoiceListParams, opts?: Opts) => c.page<Invoice>(`${B}/invoices`, params, opts),
  getInvoice: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Invoice>(`${B}/invoices/${enc(id)}`, opts),
  createInvoice: (c: OwletlyClient, input: InvoiceInput, opts?: Opts) =>
    c.post<Invoice>(`${B}/invoices`, input, { idempotencyKey: true, ...opts }),
  /** Drafts only (409 invoice_frozen once posted). */
  updateInvoice: (c: OwletlyClient, id: ID, input: InvoiceInput, opts?: Opts) => c.patch<Invoice>(`${B}/invoices/${enc(id)}`, input, opts),
  postInvoice: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Invoice>(`${B}/invoices/${enc(id)}/post`, undefined, opts),
  /** Drafts and unsettled posted invoices (the entry is reversed); otherwise issue a credit note. */
  cancelInvoice: (c: OwletlyClient, id: ID, reason: string, opts?: Opts) =>
    c.post<Invoice>(`${B}/invoices/${enc(id)}/cancel`, { reason }, opts),
  /** Credits what is not yet credited; the open part settles the invoice, the rest is owed back (refund via registerPayment). */
  creditNote: (c: OwletlyClient, id: ID, reason: string, opts?: Opts) =>
    c.post<Invoice>(`${B}/invoices/${enc(id)}/credit-note`, { reason }, { idempotencyKey: true, ...opts }),
  registerPayment: (c: OwletlyClient, invoiceId: ID, input: Omit<PaymentInput, 'invoice_id'>, opts?: Opts) =>
    c.post<Payment>(`${B}/invoices/${enc(invoiceId)}/payments`, input, { idempotencyKey: true, ...opts }),

  // payments
  listPayments: (c: OwletlyClient, params?: PaymentListParams, opts?: Opts) => c.page<Payment>(`${B}/payments`, params, opts),
  getPayment: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Payment>(`${B}/payments/${enc(id)}`, opts),
  /** Without invoice_id / an invoiced order_id an inbound payment is a customer advance (liability) until allocated. */
  recordPayment: (c: OwletlyClient, input: PaymentInput, opts?: Opts) =>
    c.post<Payment>(`${B}/payments`, input, { idempotencyKey: true, ...opts }),
  /** amount_minor omitted or 0 = as much as possible. */
  allocatePayment: (c: OwletlyClient, id: ID, input: { invoice_id: ID; amount_minor?: number }, opts?: Opts) =>
    c.post<Payment>(`${B}/payments/${enc(id)}/allocate`, input, opts),
  refundPayment: (c: OwletlyClient, id: ID, input?: RefundInput, opts?: Opts) =>
    c.post<Payment>(`${B}/payments/${enc(id)}/refund`, input ?? {}, { idempotencyKey: true, ...opts }),
  cancelPayment: (c: OwletlyClient, id: ID, reason: string, opts?: Opts) =>
    c.post<Payment>(`${B}/payments/${enc(id)}/cancel`, { reason }, opts),

  // taxes
  listTaxes: (c: OwletlyClient, params?: { archived?: boolean }, opts?: Opts) => c.get<List<Tax>>(`${B}/taxes`, { ...opts, query: params }),
  createTax: (c: OwletlyClient, input: TaxInput, opts?: Opts) => c.post<Tax>(`${B}/taxes`, input, { idempotencyKey: true, ...opts }),
  updateTax: (c: OwletlyClient, id: ID, input: TaxPatch, opts?: Opts) => c.patch<Tax>(`${B}/taxes/${enc(id)}`, input, opts),

  // fiscal periods
  listPeriods: (c: OwletlyClient, params?: { fiscal_year?: number }, opts?: Opts) =>
    c.get<List<FiscalPeriod>>(`${B}/fiscal-periods`, { ...opts, query: params }),
  /** Hard-locks every period ending on/before through_date (books.period.lock; 409 already_locked, 422 lock_in_future). */
  lockPeriods: (c: OwletlyClient, throughDate: DateString, opts?: Opts) =>
    c.post<LockResult>(`${B}/fiscal-periods/lock`, { through_date: throughDate }, opts),
  reopenPeriods: (c: OwletlyClient, fromDate: DateString, reason: string, opts?: Opts) =>
    c.post<LockResult>(`${B}/fiscal-periods/reopen`, { from_date: fromDate, reason }, opts),

  // exchange rates
  listFxRates: (c: OwletlyClient, params?: { currency?: Currency; limit?: number }, opts?: Opts) =>
    c.get<List<FxRate>>(`${B}/fx-rates`, { ...opts, query: params }),
  /** Upserts the rate of (from, to, date). */
  setFxRate: (c: OwletlyClient, input: FxRateInput, opts?: Opts) => c.post<FxRate>(`${B}/fx-rates`, input, opts),

  // bank statements (flag books.bank_reconciliation)
  listStatements: (c: OwletlyClient, params?: { account_code?: string; limit?: number }, opts?: Opts) =>
    c.get<List<BankStatement>>(`${B}/bank-statements`, { ...opts, query: params }),
  getStatement: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<BankStatement>(`${B}/bank-statements/${enc(id)}`, opts),
  importStatement: (c: OwletlyClient, input: StatementImportInput, opts?: Opts) =>
    c.post<ImportResult>(`${B}/bank-statements`, input, { idempotencyKey: true, ...opts }),
  autoMatch: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<MatchRun>(`${B}/bank-statements/${enc(id)}/auto-match`, undefined, opts),
  suggestions: (c: OwletlyClient, lineId: ID, opts?: Opts) =>
    c.get<List<MatchCandidate>>(`${B}/bank-statement-lines/${enc(lineId)}/suggestions`, opts),
  reconcile: (c: OwletlyClient, lineId: ID, input: ReconcileInput, opts?: Opts) =>
    c.post<StatementLine>(`${B}/bank-statement-lines/${enc(lineId)}/reconcile`, input, opts),
  /** Reverses any entry the reconciliation created. */
  unreconcile: (c: OwletlyClient, lineId: ID, reason?: string, opts?: Opts) =>
    c.post<StatementLine>(`${B}/bank-statement-lines/${enc(lineId)}/unreconcile`, { reason: reason ?? '' }, opts),
  ignoreLine: (c: OwletlyClient, lineId: ID, opts?: Opts) =>
    c.post<StatementLine>(`${B}/bank-statement-lines/${enc(lineId)}/ignore`, undefined, opts),

  // reports (base currency)
  summary: (c: OwletlyClient, opts?: Opts) => c.get<BooksSummary>(`${B}/reports/summary`, opts),
  trialBalance: (c: OwletlyClient, params?: RangeParams & { include_zero?: boolean }, opts?: Opts) =>
    c.get<TrialBalance>(`${B}/reports/trial-balance`, { ...opts, query: params }),
  /** `branch_id` narrows the statement to the lines reported under one branch. */
  profitAndLoss: (c: OwletlyClient, params?: RangeParams & { branch_id?: ID }, opts?: Opts) =>
    c.get<ProfitAndLoss>(`${B}/reports/profit-and-loss`, { ...opts, query: params }),
  balanceSheet: (c: OwletlyClient, params?: { company_id?: ID; as_of?: DateString }, opts?: Opts) =>
    c.get<BalanceSheet>(`${B}/reports/balance-sheet`, { ...opts, query: params }),
  generalLedger: (c: OwletlyClient, params: GeneralLedgerParams, opts?: Opts) =>
    c.get<GeneralLedger>(`${B}/reports/general-ledger`, { ...opts, query: params }),
  agedReceivables: (c: OwletlyClient, params?: { as_of?: DateString }, opts?: Opts) =>
    c.get<AgedReport>(`${B}/reports/aged-receivables`, { ...opts, query: params }),
  agedPayables: (c: OwletlyClient, params?: { as_of?: DateString }, opts?: Opts) =>
    c.get<AgedReport>(`${B}/reports/aged-payables`, { ...opts, query: params }),
  vatSummary: (c: OwletlyClient, params?: RangeParams, opts?: Opts) =>
    c.get<VatSummary>(`${B}/reports/vat-summary`, { ...opts, query: params }),
  integrity: (c: OwletlyClient, params?: RangeParams, opts?: Opts) =>
    c.get<IntegrityReport>(`${B}/reports/integrity`, { ...opts, query: params }),
}

export type BooksApi = typeof books

/** Query keys, so invalidation stays consistent across apps (invalidate ['books'] after any write). */
export const booksKeys = {
  all: ['books'] as const,
  company: () => ['books', 'company'] as const,
  accounts: (params?: AccountListParams) => ['books', 'accounts', params ?? {}] as const,
  account: (id: ID) => ['books', 'account', id] as const,
  journals: () => ['books', 'journals'] as const,
  entries: (params?: EntryListParams) => ['books', 'entries', params ?? {}] as const,
  entry: (id: ID) => ['books', 'entry', id] as const,
  invoices: (params?: InvoiceListParams) => ['books', 'invoices', params ?? {}] as const,
  invoice: (id: ID) => ['books', 'invoice', id] as const,
  payments: (params?: PaymentListParams) => ['books', 'payments', params ?? {}] as const,
  payment: (id: ID) => ['books', 'payment', id] as const,
  taxes: () => ['books', 'taxes'] as const,
  periods: (fiscalYear?: number) => ['books', 'periods', fiscalYear ?? null] as const,
  fxRates: (currency?: Currency) => ['books', 'fx-rates', currency ?? null] as const,
  statements: (accountCode?: string) => ['books', 'statements', accountCode ?? null] as const,
  statement: (id: ID) => ['books', 'statement', id] as const,
  reports: (name: string, params?: Record<string, unknown>) => ['books', 'reports', name, params ?? {}] as const,
}

