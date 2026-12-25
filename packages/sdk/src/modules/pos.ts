/**
 * pos — owlERP POS: registers per branch, cash sessions from the opening float to the counted cash, counter sales
 * idempotent on the till's `client_id`, record-only counter payments, counter returns, cash paid in and out, the session
 * report, the printable receipt, the till's offline catalogue and the POS day (/v1/pos/…). Server: services/core/internal/modules/pos;
 * docs: kb/architecture/modules/pos.md.
 *
 * Permissions: `pos.read` (registers, sessions, sales, receipts, reports, the catalogue), `pos.sell` (sell, customer
 * lookup), `pos.return`, `pos.register.manage`, `pos.session.manage` (open, cash in and out, close). The cashier role
 * holds every key but `pos.register.manage`; both cashier and branch manager work within their branches only.
 *
 * Counter payments are recorded, never initiated, held or settled by Owletly (D-587, D-1679): the cashier takes them on
 * the merchant's own bKash QR or number, or the merchant's own card terminal, and records the reference.
 *
 * Wire conventions: money is `<name>_minor` (integer paisa); quantities are decimal strings in responses.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const P = '/v1/pos'

export type PosMethod = 'cash' | 'merchant_bkash_qr' | 'merchant_card_terminal' | 'merchant_nagad'
export type SessionStatus = 'open' | 'closed'

export interface Register {
  id: ID
  branch_id: ID
  warehouse_id: ID
  code: string
  name: string
  receipt_header: string
  receipt_footer: string
  /** Sell past the stock on hand: the sale is recorded oversold and flagged to the manager (D-1680). */
  allow_negative: boolean
  payment_methods: PosMethod[]
  /** The merchant's own bKash merchant number (01XXXXXXXXX) and the text of their own bKash QR; '' = not set. */
  bkash_merchant_number: string
  bkash_qr_payload: string
  receipt_width_mm: 58 | 80
  /** "Owletly" at the foot of the receipt (off by default, D-1081). */
  receipt_owletly_footer: boolean
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  archived_at: Timestamp | null
  open_session_id: ID | null
}

export interface RegisterInput {
  branch_id: ID
  code: string
  name: string
  receipt_header?: string
  receipt_footer?: string
  allow_negative?: boolean
  payment_methods?: PosMethod[]
  bkash_merchant_number?: string
  bkash_qr_payload?: string
  receipt_width_mm?: 58 | 80
  receipt_owletly_footer?: boolean
}

export type RegisterPatch = Partial<Omit<RegisterInput, 'branch_id' | 'code'>> & { archived?: boolean }

export interface Session {
  id: ID
  register_id: ID
  branch_id: ID
  status: SessionStatus
  currency: Currency
  opening_float_minor: number
  opened_by: ID | null
  opened_by_name: string
  opened_at: Timestamp
  closed_by: ID | null
  closed_by_name: string
  closed_at: Timestamp | null
  expected_cash_minor: number | null
  counted_cash_minor: number | null
  variance_minor: number | null
  close_note: string
  variance_entry_id: ID | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface SaleLine {
  id: ID
  position: number
  product_id: ID
  sku: string
  name: string
  qty: string
  unit_price_minor: number
  discount_minor: number
  /** Excluding VAT, after every discount. */
  line_total_minor: number
  tax_rate_bp: number
  tax_minor: number
}

export interface Payment {
  id: ID
  sale_id: ID
  return_id?: ID
  refund_of?: ID
  session_id: ID
  register_id: ID
  position: number
  kind: 'payment' | 'refund'
  method: PosMethod
  currency: Currency
  amount_minor: number
  tendered_minor: number
  reference: string
  books_method: string
  books_ref: string
  books_payment_id: ID | null
  created_at: Timestamp
}

export interface Sale {
  id: ID
  register_id: ID
  session_id: ID
  branch_id: ID
  warehouse_id: ID
  client_id: string
  number: string
  order_id: ID
  order_number: string
  contact_id: ID | null
  currency: Currency
  subtotal_minor: number
  discount_minor: number
  tax_minor: number
  total_minor: number
  paid_minor: number
  tendered_minor: number
  change_minor: number
  refunded_minor: number
  oversold: boolean
  oversold_product_ids: ID[]
  cashier_id: ID | null
  cashier_name: string
  notes: string
  sold_at: Timestamp
  created_at: Timestamp
  /** Replayed after its session was counted and closed: recorded in that session, whose cash was restated. */
  late: boolean
  late_entry_id: ID | null
  /** The provisional receipt number the till printed offline ('' = none). */
  provisional_number: string
  /**
   * The till printed another seller block than the branch had when the sale was recorded (an offline sale synced after
   * the branch's BIN, name or address changed, or a stale copy of the branch): the sale keeps the printed one, so its
   * receipt is the customer's, and the manager reviews it (B9).
   */
  seller_differs: boolean
  lines: SaleLine[]
  payments: Payment[]
  /** The answer to a sale sent again with the same client_id (HTTP 200). */
  replayed?: boolean
}

export interface TenderInput {
  method: PosMethod
  amount_minor: number
  /** bKash TrxID or the terminal's approval code: required for every method but cash. */
  reference?: string
}

export interface SaleLineInput {
  product_id: ID
  qty: number | string
  /** The price the till showed: it must be the catalogue's at sold_at (422 price_changed). */
  unit_price_minor?: number
  /** The line's discount (total, not per unit). */
  discount_minor?: number
}

export interface SaleInput {
  /** The till's id of the sale: the same id again answers the first sale (200, replayed). */
  client_id: string
  /** The session the till rang it up in; an offline sale replayed later keeps its own (422 sold_outside_session). */
  session_id?: ID
  sold_at?: Timestamp
  contact_id?: ID
  customer?: { name?: string; phone?: string; email?: string }
  lines: SaleLineInput[]
  discount_minor?: number
  payments: TenderInput[]
  notes?: string
  /** The number of the receipt the till printed before the server answered (offline); kept with the sale. */
  provisional_number?: string
  /**
   * Price the sale at this earlier instant (not after sold_at, within max_offline_hours): the branch manager ringing a
   * held offline sale up again at the price the customer paid. `pos.register.manage` only (403 priced_at_forbidden).
   */
  priced_at?: Timestamp
  /**
   * The seller block the till printed on the customer's receipt (the workspace's name and its copy of the branch). The
   * sale keeps it, so a reprint is the invoice the customer holds; one that is not the branch now flags the sale
   * `seller_differs`. Omitted = the branch as the server reads it.
   */
  seller?: ReceiptSeller
}

export interface TaxLine {
  code: string
  rate_bp: number
  base: { minor: number; currency: Currency }
  amount: { minor: number; currency: Currency }
}

export interface Address {
  line1?: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
}

export interface ReceiptSeller {
  name: string
  branch: string
  address: Address
  bin: string
  trade_licence: string
  phone: string
}

export interface Receipt {
  number: string
  /** The provisional receipt the till printed offline, which this one replaces ('' = none). */
  provisional_number: string
  order_number: string
  sold_at: Timestamp
  header: string
  footer: string
  seller: ReceiptSeller
  register: string
  cashier: string
  customer: string
  currency: Currency
  lines: SaleLine[]
  subtotal_minor: number
  discount_minor: number
  tax_minor: number
  total_minor: number
  taxes: TaxLine[]
  payments: Payment[]
  tendered_minor: number
  change_minor: number
  /** A VAT invoice (Mushak-6.3): the branch has a BIN. */
  mushak_6_3: boolean
}

export interface RefundAmount {
  method: PosMethod
  amount_minor: number
}

export interface ReturnInput {
  client_id: string
  register_id?: ID
  lines?: { product_id: ID; qty: number | string }[]
  reason?: string
  restock?: boolean
  refunds?: RefundAmount[]
  refund_method?: PosMethod
  refund_minor?: number
}

export interface Return {
  id: ID
  sale_id: ID
  register_id: ID
  session_id: ID
  branch_id: ID
  client_id: string
  sales_return_id: ID
  return_number: string
  currency: Currency
  refund_minor: number
  refund_method: PosMethod | 'split'
  refunds: RefundAmount[]
  restock: boolean
  reason: string
  lines: { product_id: ID; qty: string }[]
  cashier_id: ID | null
  cashier_name: string
  created_at: Timestamp
  replayed?: boolean
}

export interface CashMovement {
  id: ID
  session_id: ID
  register_id: ID
  branch_id: ID
  kind: 'in' | 'out'
  currency: Currency
  amount_minor: number
  reason: string
  account_code: string
  entry_id: ID | null
  created_by: ID | null
  created_by_name: string
  created_at: Timestamp
}

export interface MovementInput {
  kind: 'in' | 'out'
  amount_minor: number
  reason: string
  account_code?: string
}

export interface MethodTotal {
  method: PosMethod
  payments_minor: number
  refunds_minor: number
  net_minor: number
  /** The payments the method took (refunds are refund_count; BUG-1345: count included them). */
  count: number
  /** The refunds paid back by the method. */
  refund_count: number
}

export interface CashSummary {
  opening_float_minor: number
  cash_sales_minor: number
  cash_refunds_minor: number
  paid_in_minor: number
  paid_out_minor: number
  expected_minor: number
}

export interface SessionReport {
  session: Session
  sales_count: number
  sales_total_minor: number
  tax_total_minor: number
  discount_minor: number
  oversold_sales: number
  late_sales: number
  returns_count: number
  refunds_minor: number
  by_method: MethodTotal[]
  cash: CashSummary
  counted_cash_minor: number | null
  variance_minor: number | null
  cash_movements: CashMovement[]
}

/** What one counter method took and paid back in a POS day (contracts.POSDayMethod, B5). */
export interface PosDayMethod {
  method: PosMethod
  /** Payments taken (refunds not counted). */
  count: number
  payments_minor: number
  refunds_minor: number
  net_minor: number
  /** Non-cash: the payments a line of the merchant's own statement was matched to (books), and those still awaiting one. */
  confirmed_minor: number
  confirmed_count: number
  awaiting_minor: number
  awaiting_count: number
}

/** A POS day's figures for one branch (`branch_id` set) or all of them (the total). */
export interface PosDayFigures {
  branch_id: ID | null
  branch_name: string
  sessions: number
  open_sessions: number
  sales_count: number
  sales_minor: number
  returns_count: number
  refunds_minor: number
  /** sales − refunds */
  net_minor: number
  /** Cash the sales left in the tills (after change) less cash paid back; the float and cash in/out are not sales. */
  till_cash_minor: number
  /** Wallet and card receipts as the cashiers recorded them, less what they paid back. */
  recorded_receipts_minor: number
  /** net − till cash − recorded receipts; `reconciled` when 0. */
  difference_minor: number
  reconciled: boolean
  confirmed_minor: number
  confirmed_count: number
  awaiting_minor: number
  awaiting_count: number
  expected_cash_minor: number
  counted_cash_minor: number
  /** counted − expected over the closed sessions (negative = short). */
  variance_minor: number
  oversold_sales: number
  late_sales: number
  methods: PosDayMethod[]
}

/**
 * GET /v1/pos/day (and ops' GET /ops/v1/tenants/{id}/pos/day): the sessions opened on a date of the workspace's time
 * zone, per branch, and whether the day reconciles: till cash + recorded wallet and card receipts = sales − refunds.
 * Record-only (D-587, D-1679): the statement import in books is what confirms a receipt.
 */
export interface PosDay {
  date: string
  timezone: string
  currency: Currency
  /** books answers which receipts a statement confirmed; false = every non-cash receipt shows as awaiting. */
  statements_available: boolean
  total: PosDayFigures
  branches: PosDayFigures[]
}

/** How sales prices lines for the workspace (contracts.PricingTerms): the app computes offline totals with them. */
export interface PricingTerms {
  vat_inclusive: boolean
  /** 'half_up' | 'half_even'; '' = banker's rounding. */
  rounding: string
  default_tax_bps: number
  tax_forbidden: boolean
}

export interface CatalogueItem {
  product_id: ID
  parent_id: ID | null
  sku: string
  barcode: string
  codes: string[]
  name: string
  name_bn: string
  attributes: Record<string, string>
  unit: string
  /** stockable (availability enforced), consumable, service. */
  type: 'stockable' | 'consumable' | 'service' | string
  tracked: boolean
  sellable: boolean
  price_minor: number
  list_price_minor: number
  rule: string
  event_name: string
  /** The price changes then: sync again after it. */
  valid_until: Timestamp | null
  /** The VAT rate sales applies. */
  tax_rate_bp: number
  /** At the register's warehouse, as last synced (decimal string). */
  available: string
  updated_at: Timestamp
}

export interface Catalogue {
  register_id: ID
  branch_id: ID
  warehouse_id: ID
  currency: Currency
  /** The updated_since of the next sync, once every page of this one is in. */
  as_of: Timestamp
  /** The pages hold the whole sellable catalogue (replace what you hold); false = a delta. */
  full: boolean
  pricing: PricingTerms
  /** How old a till's sale may be when it is sent (pos setting): older, it is refused (422 sold_too_long_ago). */
  max_offline_hours: number
  data: CatalogueItem[]
  stock: { product_id: ID; available: string }[]
  next_cursor: string | null
}

export const pos = {
  // ── registers ──
  listRegisters: (c: OwletlyClient, params?: { branch_id?: ID; archived?: boolean }, opts?: Opts) =>
    c.get<List<Register>>(`${P}/registers`, { ...opts, query: params }),
  getRegister: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Register>(`${P}/registers/${enc(id)}`, opts),
  createRegister: (c: OwletlyClient, input: RegisterInput, opts?: Opts) => c.post<Register>(`${P}/registers`, input, { idempotencyKey: true, ...opts }),
  updateRegister: (c: OwletlyClient, id: ID, input: RegisterPatch, opts?: Opts) => c.patch<Register>(`${P}/registers/${enc(id)}`, input, opts),
  /** One page of the register's catalogue; `updated_since` = the `as_of` of the last complete sync. */
  catalogue: (c: OwletlyClient, id: ID, params?: { updated_since?: Timestamp; cursor?: string; limit?: number }, opts?: Opts) =>
    c.get<Catalogue>(`${P}/registers/${enc(id)}/catalogue`, { ...opts, query: params }),

  // ── sessions ──
  openSession: (c: OwletlyClient, registerId: ID, input: { opening_float_minor: number }, opts?: Opts) =>
    c.post<Session>(`${P}/registers/${enc(registerId)}/sessions`, input, { idempotencyKey: true, ...opts }),
  listSessions: (c: OwletlyClient, params?: { branch_id?: ID; register_id?: ID; status?: SessionStatus; limit?: number }, opts?: Opts) =>
    c.get<List<Session>>(`${P}/sessions`, { ...opts, query: params }),
  getSession: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Session>(`${P}/sessions/${enc(id)}`, opts),
  closeSession: (c: OwletlyClient, id: ID, input: { counted_cash_minor: number; note?: string }, opts?: Opts) =>
    c.post<Session>(`${P}/sessions/${enc(id)}/close`, input, { idempotencyKey: true, ...opts }),
  report: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<SessionReport>(`${P}/sessions/${enc(id)}/report`, opts),
  listMovements: (c: OwletlyClient, sessionId: ID, opts?: Opts) => c.get<List<CashMovement>>(`${P}/sessions/${enc(sessionId)}/cash-movements`, opts),
  addMovement: (c: OwletlyClient, sessionId: ID, input: MovementInput, opts?: Opts) =>
    c.post<CashMovement>(`${P}/sessions/${enc(sessionId)}/cash-movements`, input, { idempotencyKey: true, ...opts }),

  // ── sales ──
  /** Idempotent by `client_id` (201 new, 200 replayed): safe to send again after a timeout or from the offline queue. */
  sell: (c: OwletlyClient, registerId: ID, input: SaleInput, opts?: Opts) => c.post<Sale>(`${P}/registers/${enc(registerId)}/sales`, input, opts),
  listSales: (
    c: OwletlyClient,
    /** `number`: the sale a receipt names (its number, the till's provisional number or the order number; exact). */
    params?: { branch_id?: ID; register_id?: ID; session_id?: ID; oversold?: boolean; late?: boolean; seller_differs?: boolean; number?: string; limit?: number },
    opts?: Opts,
  ) => c.get<List<Sale>>(`${P}/sales`, { ...opts, query: params }),
  getSale: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Sale>(`${P}/sales/${enc(id)}`, opts),
  receipt: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Receipt>(`${P}/sales/${enc(id)}/receipt`, opts),
  listReturns: (c: OwletlyClient, saleId: ID, opts?: Opts) => c.get<List<Return>>(`${P}/sales/${enc(saleId)}/returns`, opts),
  /** Idempotent by `client_id`. */
  takeBack: (c: OwletlyClient, saleId: ID, input: ReturnInput, opts?: Opts) => c.post<Return>(`${P}/sales/${enc(saleId)}/returns`, input, opts),
  /** The POS day (B5): `date` YYYY-MM-DD, default today in the workspace's time zone; the caller's branches, or one. */
  day: (c: OwletlyClient, params?: { date?: string; branch_id?: ID }, opts?: Opts) => c.get<PosDay>(`${P}/day`, { ...opts, query: params }),
  /** The crm contact of a phone (in the body, never a URL); 404 when none. */
  findCustomer: (c: OwletlyClient, phone: string, opts?: Opts) =>
    c.post<{ contact_id: ID; name: string; phone: string }>(`${P}/customers/lookup`, { phone }, opts),
}

export type PosApi = typeof pos

/** Query keys, so invalidation stays consistent across apps. */
export const posKeys = {
  all: ['pos'] as const,
  registers: (branchId?: ID) => ['pos', 'registers', branchId ?? 'all'] as const,
  register: (id: ID) => ['pos', 'register', id] as const,
  sessions: (params?: { register_id?: ID; status?: SessionStatus }) => ['pos', 'sessions', params ?? {}] as const,
  session: (id: ID) => ['pos', 'session', id] as const,
  report: (id: ID) => ['pos', 'report', id] as const,
  sales: (params?: Record<string, unknown>) => ['pos', 'sales', params ?? {}] as const,
  sale: (id: ID) => ['pos', 'sale', id] as const,
  receipt: (id: ID) => ['pos', 'receipt', id] as const,
  returns: (saleId: ID) => ['pos', 'returns', saleId] as const,
  day: (params?: { date?: string; branch_id?: ID }) => ['pos', 'day', params ?? {}] as const,
}

/** Human labels of the counter methods. */
export const POS_METHOD_LABEL: Record<PosMethod, string> = {
  cash: 'Cash',
  merchant_bkash_qr: 'bKash (your QR)',
  merchant_card_terminal: 'Card (your terminal)',
  merchant_nagad: 'Nagad (your number)',
}
