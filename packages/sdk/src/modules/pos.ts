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
import type { ID, List, Timestamp } from '../types'
import type { CashMovement, Catalogue, MovementInput, PosDay, Receipt, Register, RegisterInput, Return, ReturnInput, Sale, SaleInput, Session, SessionReport, SessionStatus } from '../generated/pos.generated'
export type * from '../generated/pos.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const P = '/v1/pos'

export type PosMethod = 'cash' | 'merchant_bkash_qr' | 'merchant_card_terminal' | 'merchant_nagad'

export type RegisterPatch = Partial<Omit<RegisterInput, 'branch_id' | 'code'>> & { archived?: boolean }

export interface Address {
  line1?: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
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
