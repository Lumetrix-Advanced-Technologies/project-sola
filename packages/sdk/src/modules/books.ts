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
import type { Currency, ID, List } from '../types'
import type { Account, AccountInput, AccountPatch, AccountType, AgedReport, BalanceSheet, BankStatement, BooksSummary, Company, CompanyTaxPatch, FiscalPeriod, FxRate, FxRateInput, GeneralLedger, ImportResult, IntegrityReport, Invoice, InvoiceInput, InvoiceKind, InvoiceState, Journal, JournalEntry, LockResult, ManualEntryInput, MatchCandidate, MatchRun, Payment, PaymentDirection, PaymentInput, PostingRejection, ProfitAndLoss, ReconcileInput, ReverseInput, StatementImportInput, StatementLine, Tax, TaxInput, TaxPatch, TaxProvenance, TrialBalance, VatSummary, WorkspaceTaxView } from '../generated/books.generated'
export type * from '../generated/books.generated'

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
export type EntryState = 'posted' | 'reversed'
export type InvoiceLineKind = 'product' | 'service' | 'delivery' | 'other'
export type PaymentMethod = 'cash' | 'bank' | 'bkash' | 'nagad' | 'cod_courier' | 'card'
export type PaymentState = 'posted' | 'cancelled'
export type TaxScope = 'sales' | 'purchase'
export type StatementLineState = 'unmatched' | 'reconciled' | 'ignored'
export type RejectionReason = 'unbalanced' | 'period_closed' | 'account_missing' | 'currency_mismatch' | 'invalid'

/** Merchant registration statuses (taxpack): BD VAT and AU GST. Statuses of another country are refused. */
export type TaxRegistrationStatus =
  | 'below_enlistment'
  | 'enlisted_turnover_tax'
  | 'registered_vat'
  | 'registered_startup_exempt'
  | 'not_registered'
  | 'registered_gst'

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

/** Account with its current balance (natural sign: assets/expenses debit − credit, others credit − debit). */
export interface AccountView extends Account {
  balance_minor: number
}

export type AccountListParams = {
  type?: AccountType
  q?: string
  archived?: boolean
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

// ── reports ──────────────────────────────────────────────────────────────────────────────────

export type RangeParams = {
  company_id?: ID
  /** Default: start of the fiscal year of `to`. */
  from?: DateString
  /** Default: today. */
  to?: DateString
}

export type GeneralLedgerParams = RangeParams & {
  account_id?: ID
  account_code?: string
  limit?: number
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

