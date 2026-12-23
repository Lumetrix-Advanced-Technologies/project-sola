/** Cursor-paginated list (contract §10): `?limit=` (default 50, max 200) & `?cursor=` → {data, next_cursor}. */
export interface Page<T> {
  data: T[]
  next_cursor: string | null
}

/** Non-paginated collection envelope. */
export interface List<T> {
  data: T[]
}

/** UUIDv7 string. */
export type ID = string
/** RFC 3339 timestamp string. */
export type Timestamp = string
/** ISO 4217 code; BDT by default. */
export type Currency = string

/**
 * Money on the wire is `<name>_minor` (integer paisa) + `currency` (contract §5). Helpers below keep
 * conversions explicit; formatting lives in @owletly/ui (formatMoney / <Money>).
 */
export interface MoneyValue {
  minor: number
  currency: Currency
}

/** Major-unit number → integer minor units (৳12.34 → 1234). Rounds half away from zero. */
export function toMinor(major: number, exponent = 2): number {
  const f = 10 ** exponent
  return Math.sign(major) * Math.round(Math.abs(major) * f)
}

/** Integer minor units → major-unit number for charts/maths only (never for storage). */
export function fromMinor(minor: number, exponent = 2): number {
  return minor / 10 ** exponent
}

/** Brand products and technical module ids (contract §1). */
export type ModuleId =
  | 'identity'
  | 'ops'
  | 'books'
  | 'stock'
  | 'crm'
  | 'sales'
  | 'closer'
  | 'checkout'
  | 'shield'
  | 'live'
  | 'pulse'
  | 'try'
  | 'play'
  | 'connect'

/** Order lifecycle (contract §7, binding). */
export type OrderStatus =
  | 'draft'
  | 'pending_verification'
  | 'voice_confirming'
  | 'advance_required'
  | 'ready_for_dispatch'
  | 'dispatched'
  | 'delivered'
  | 'refused'
  | 'returned'
  | 'cancelled'

/**
 * RBAC roles (contract §10). `branch_manager` and `cashier` (public beta, B2) are the branch roles: a membership
 * narrowed to branches (`Member.branch_ids`) reaches only those branches on every branch-aware surface; owners and
 * admins are never narrowed.
 */
export type Role = 'owner' | 'admin' | 'branch_manager' | 'accountant' | 'sales' | 'warehouse' | 'marketer' | 'cashier' | 'viewer'
