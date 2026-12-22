import {
  HOLDER_ACCOUNTS,
  RAIL_ACCOUNTS,
  isRevenueHolder,
  type ConvertedRow,
  type FXRateUsed,
  type MRRRow,
  type RevenueFigures,
  type RevenueHolder,
  type RevenueReport,
  type RevenueRow,
  type SettlementAccount,
} from '@owletly/sdk/modules/ops'

/**
 * owletly's own subscription revenue (GET /ops/v1/billing/revenue) as the Revenue page shows it. Pure helpers: the
 * page wires them to ops.billingRevenue. Money stays in integer minor units of each currency; nothing here adds
 * amounts of different currencies (the server's reporting total is the only converted figure).
 *
 * Two levels (founders, 2026-12-02; ADR-0028, 2026-12-22): the HOLDER — Lumetrix, Owletly's sole owner, seller of
 * record and invoice issuer in every market — and the SETTLEMENT ACCOUNTS it holds (bKash and Nagad on the Bangladesh
 * rail, Stripe on the international one). Accounts add up to the holder's row per currency; tax is per rail regime
 * and MRR is holder-level. The former second holder of bKash and Nagad is gone from the model: a server since ADR-0028
 * answers a `?holder` other than `lumetrix` with 400, and billing migration 0076 relabelled every stored row.
 */

// ── holders and settlement accounts ─────────────────────────────────────────────────────────

export interface AccountInfo {
  account: SettlementAccount
  /** "bKash" */
  label: string
  holder: RevenueHolder
  /** Chart / dot colour: a fixed categorical slot per account (the account, never its rank, picks it). */
  color: string
}

/**
 * Account colours: chart-1 / chart-4 / chart-2, validated as a categorical set (light and dark surfaces; bKash and
 * Nagad are the pair that share a stacked column).
 */
export const ACCOUNTS: Record<SettlementAccount, AccountInfo> = {
  bkash: { account: 'bkash', label: 'bKash', holder: 'lumetrix', color: 'var(--color-chart-1)' },
  nagad: { account: 'nagad', label: 'Nagad', holder: 'lumetrix', color: 'var(--color-chart-4)' },
  stripe: { account: 'stripe', label: 'Stripe', holder: 'lumetrix', color: 'var(--color-chart-2)' },
}

export const ACCOUNT_ORDER: SettlementAccount[] = ['bkash', 'nagad', 'stripe']

export interface HolderInfo {
  holder: RevenueHolder
  /** Fallback when the report has no row for the holder yet. */
  entity: string
  country: string
  countryName: string
  accounts: SettlementAccount[]
}

/** ADR-0028 (D-1675): Lumetrix, an Australian company, holds the bKash, Nagad and Stripe settlement accounts. */
export const HOLDERS: Record<RevenueHolder, HolderInfo> = {
  lumetrix: { holder: 'lumetrix', entity: 'Lumetrix', country: 'AU', countryName: 'Australia', accounts: HOLDER_ACCOUNTS.lumetrix },
}

export const HOLDER_ORDER: RevenueHolder[] = ['lumetrix']

/**
 * The rail a currency is collected on (ADR-0028, ADR-0022): bKash and Nagad settle BDT only, so a BDT row is the
 * Bangladesh rail's; every other currency is Stripe's (the international rail collects AUD, USD and whatever else
 * Stripe settles). Mirrors the server's `RAIL_ACCOUNTS` split: the accounts a currency group lists come from here, so
 * a Nagad column exists before its first payment and a BDT group never shows Stripe.
 */
export function isBangladeshRailCurrency(currency: string | undefined): boolean {
  return (currency ?? '').toUpperCase() === 'BDT'
}

/** The settlement accounts that collect a currency, in fixed order (BDT: bKash and Nagad; else Stripe). */
export function railAccountsOf(currency: string | undefined): SettlementAccount[] {
  return isBangladeshRailCurrency(currency) ? RAIL_ACCOUNTS.bkash : RAIL_ACCOUNTS.stripe
}

export function isAccount(a: string | undefined): a is SettlementAccount {
  return a === 'bkash' || a === 'nagad' || a === 'stripe'
}

export function accountInfo(a: string | undefined): AccountInfo {
  return isAccount(a) ? ACCOUNTS[a] : { account: (a ?? '') as SettlementAccount, label: a || 'Unknown', holder: 'lumetrix', color: 'var(--color-fg-faint)' }
}

/**
 * The holder of a row as a holder entity. Servers before 2026-12-02 put the ACCOUNT id in `holder` (bkash | stripe):
 * it maps to the account's holder, Lumetrix. An unknown id is kept as it is (shown, never hidden).
 */
export function holderOf(h: string | undefined): RevenueHolder | string {
  if (!h) return ''
  if (isRevenueHolder(h)) return h
  if (isAccount(h)) return ACCOUNTS[h].holder
  return h
}

export function holderInfo(h: string | undefined): HolderInfo {
  const id = holderOf(h)
  return isRevenueHolder(id) ? HOLDERS[id] : { holder: id as RevenueHolder, entity: id || 'Unknown', country: '', countryName: '', accounts: [] }
}

/** "Lumetrix · Owletly team" → "Lumetrix" (the team suffix is the public trading line, B-01). */
export function entityShort(entity: string | undefined, fallback = ''): string {
  const e = (entity ?? '').trim()
  if (!e) return fallback
  return e.split(' · ')[0]?.trim() || e
}

/** "Lumetrix": the holder entity's short name (from the report when given, else the built-in name). */
export function holderTitle(h: string | undefined, entity?: string): string {
  return entityShort(entity, holderInfo(h).entity)
}

/** "bKash · Lumetrix": a settlement account and the legal entity that holds it. */
export function accountTitle(a: string | undefined, entity?: string): string {
  const info = accountInfo(a)
  const ent = entityShort(entity, isAccount(a) ? HOLDERS[info.holder].entity : '')
  return ent ? `${info.label} · ${ent}` : info.label
}

/** A report row in the ADR-0028 vocabulary: `holder` the one entity, `account` set on detail and account rows. */
export function normaliseRow<T extends Pick<RevenueRow, 'holder' | 'account'>>(r: T): T {
  if (!r.holder || isRevenueHolder(r.holder)) return r
  if (isAccount(r.holder)) return { ...r, holder: ACCOUNTS[r.holder].holder, account: r.account ?? r.holder }
  return r
}

// ── figures ──────────────────────────────────────────────────────────────────────────────────

export const FIGURE_KEYS = [
  'invoiced_minor',
  'invoiced_net_minor',
  'invoiced_tax_minor',
  'collected_minor',
  'vat_withheld_minor',
  'tax_collected_minor',
  'refunded_minor',
  'refunded_tax_minor',
  'outstanding_minor',
  'net_revenue_minor',
  'invoices',
  'paid_invoices',
  'refunds',
] as const satisfies readonly (keyof RevenueFigures)[]

export function zeroFigures(): RevenueFigures {
  return Object.fromEntries(FIGURE_KEYS.map((k) => [k, 0])) as unknown as RevenueFigures
}

export function addFigures(a: RevenueFigures, b: RevenueFigures): RevenueFigures {
  const out = zeroFigures()
  for (const k of FIGURE_KEYS) out[k] = (a[k] ?? 0) + (b[k] ?? 0)
  return out
}

export function isEmptyFigures(f: RevenueFigures): boolean {
  return FIGURE_KEYS.every((k) => !f[k])
}

/** One settlement account of a holder in one currency. */
export interface AccountFigures {
  account: SettlementAccount
  title: string
  label: string
  figures: RevenueFigures
}

/** One month of a holder in one currency: the holder's figures and each account's share. */
export interface MonthFigures {
  month: string
  figures: RevenueFigures
  accounts: Partial<Record<SettlementAccount, RevenueFigures>>
}

/** The holder in one currency: totals, the accounts that collect that currency, plans, months and recurring revenue. */
export interface HolderCurrencyGroup {
  holder: RevenueHolder
  entity: string
  country: string
  currency: string
  figures: RevenueFigures
  /**
   * The currency's rail accounts in fixed order (BDT: bKash and Nagad; AUD / USD: Stripe), zero-filled when one has no
   * row yet (an account exists before its first payment, and the server never zero-fills `by_account`), plus any other
   * account the report puts in this currency (a Stripe row in BDT would be a defect to look at, never hidden).
   */
  accounts: AccountFigures[]
  plans: Array<{ plan: string; figures: RevenueFigures }>
  months: MonthFigures[]
  mrr: MRRRow | null
}

/** A holder card: one for Lumetrix, with one group per currency it billed in. */
export interface HolderCard {
  holder: RevenueHolder
  title: string
  entity: string
  country: string
  /** Its settlement accounts in fixed order ("bKash · Lumetrix", "Nagad · Lumetrix", "Stripe · Lumetrix"). */
  accounts: Array<{ account: SettlementAccount; title: string; label: string }>
  groups: HolderCurrencyGroup[]
  /** The holder and its accounts in the reporting currency (management view), when the server sent them. */
  converted: ConvertedRow | null
  convertedAccounts: ConvertedRow[]
}

type CardReport = Pick<RevenueReport, 'by_holder' | 'rows' | 'mrr' | 'from' | 'to'> & Partial<Pick<RevenueReport, 'by_account' | 'total'>>

/**
 * Groups the report per holder (Lumetrix) and currency, each with the settlement accounts that collect in it. The
 * holder and its accounts show without activity too (they exist before their first invoice). Months cover the whole
 * period (zero-filled) so a chart never skips a month silently. Reads pre-2026-12-02 reports (holder = account id) too.
 */
export function holderCards(report: CardReport): HolderCard[] {
  const months = monthsBetween(report.from, report.to)
  const byHolder = report.by_holder.map(normaliseRow)
  const rows = report.rows.map(normaliseRow)
  const mrr = report.mrr.map((m) => ({ ...m, holder: holderOf(m.holder) as MRRRow['holder'] }))
  // account totals: the server's by_account, else derived from the detail rows (older servers)
  const byAccount = report.by_account?.length ? report.by_account.map(normaliseRow) : accountTotals(rows)
  const holders = new Set<string>(HOLDER_ORDER)
  for (const r of byHolder) if (r.holder) holders.add(r.holder)
  for (const m of mrr) if (m.holder) holders.add(m.holder)
  const cards: HolderCard[] = []
  for (const h of holders) {
    const info = holderInfo(h)
    const holderRows = byHolder.filter((r) => r.holder === h)
    const mrrRows = mrr.filter((m) => m.holder === h)
    const accountRows = byAccount.filter((r) => r.holder === h)
    const accountIds = sortAccounts([...info.accounts, ...accountRows.map((r) => r.account).filter(isAccount)])
    const currencies = new Set<string>([...holderRows.map((r) => r.currency), ...mrrRows.map((m) => m.currency), ...accountRows.map((r) => r.currency)])
    const entity = holderRows[0]?.holder_entity || mrrRows[0]?.holder_entity || accountRows[0]?.holder_entity || ''
    const groups: HolderCurrencyGroup[] = [...currencies].sort().map((cur) => {
      const total = holderRows.find((r) => r.currency === cur)
      const detail = rows.filter((r) => r.holder === h && r.currency === cur)
      const inCurrency = accountRows.filter((r) => r.currency === cur).map((r) => r.account).filter(isAccount)
      const accounts = sortAccounts([...railAccountsOf(cur), ...inCurrency]).map((a) => {
        const row = accountRows.find((r) => r.account === a && r.currency === cur)
        return { account: a, title: accountTitle(a, entity), label: row?.account_label || `${accountInfo(a).label} account`, figures: row ? pickFigures(row) : zeroFigures() }
      })
      return {
        holder: h as RevenueHolder,
        entity: total?.holder_entity || entity,
        country: total?.holder_country || info.country,
        currency: cur,
        figures: total ? pickFigures(total) : accounts.reduce((s, a) => addFigures(s, a.figures), zeroFigures()),
        accounts,
        plans: sumBy(detail, (r) => r.plan || 'unknown').map(([plan, figures]) => ({ plan, figures })),
        months: monthFigures(detail, months),
        mrr: mrrRows.find((m) => m.currency === cur) ?? null,
      }
    })
    const converted = report.total?.by_holder?.find((r) => holderOf(r.holder) === h) ?? null
    const convertedAccounts = (report.total?.by_account ?? []).filter((r) => holderOf(r.holder) === h)
    cards.push({
      holder: h as RevenueHolder,
      title: holderTitle(h, entity),
      entity: entity || info.entity,
      country: holderRows[0]?.holder_country || accountRows[0]?.holder_country || info.country,
      accounts: accountIds.map((a) => ({ account: a, title: accountTitle(a, entity), label: accountInfo(a).label })),
      groups,
      converted,
      convertedAccounts,
    })
  }
  return cards
}

/** Distinct accounts in the fixed display order (bKash, Nagad, Stripe). */
function sortAccounts(ids: SettlementAccount[]): SettlementAccount[] {
  return [...new Set(ids)].sort((a, b) => ACCOUNT_ORDER.indexOf(a) - ACCOUNT_ORDER.indexOf(b))
}

/** Account × currency totals summed from detail rows (servers before by_account). */
function accountTotals(rows: RevenueRow[]): RevenueRow[] {
  const m = new Map<string, RevenueRow>()
  for (const r of rows) {
    if (!r.account) continue
    const k = `${r.account}|${r.currency}`
    const prev = m.get(k)
    m.set(k, { ...(prev ?? { ...r, plan: undefined, month: undefined }), ...addFigures(prev ?? zeroFigures(), pickFigures(r)) })
  }
  return [...m.values()]
}

function monthFigures(detail: RevenueRow[], months: string[]): MonthFigures[] {
  const byMonth = new Map<string, MonthFigures>()
  for (const r of detail) {
    const k = r.month || ''
    const x = byMonth.get(k) ?? { month: k, figures: zeroFigures(), accounts: {} }
    x.figures = addFigures(x.figures, pickFigures(r))
    if (isAccount(r.account)) x.accounts[r.account] = addFigures(x.accounts[r.account] ?? zeroFigures(), pickFigures(r))
    byMonth.set(k, x)
  }
  // A row dated outside the requested months is kept, never dropped. Date periods follow each rail's days, so the
  // invoiced, collected, refunded and voided figures fall inside them; a row outside comes from an outstanding balance,
  // shown under its invoice's month of issue (often earlier, BUG-0992), or from an RFC 3339 instant period near a
  // rail's month edge (BUG-0548).
  const all = [...new Set([...months, ...[...byMonth.keys()].filter(Boolean)])].sort()
  return all.map((month) => byMonth.get(month) ?? { month, figures: zeroFigures(), accounts: {} })
}

/** Share of each part in a whole (0..1), safe for a zero or negative whole. */
export function share(part: number, whole: number): number {
  if (whole <= 0 || part <= 0) return 0
  return Math.min(1, part / whole)
}

export function pickFigures(r: RevenueFigures): RevenueFigures {
  const out = zeroFigures()
  for (const k of FIGURE_KEYS) out[k] = r[k] ?? 0
  return out
}

function sumBy(rows: RevenueRow[], key: (r: RevenueRow) => string): Array<[string, RevenueFigures]> {
  const m = new Map<string, RevenueFigures>()
  for (const r of rows) {
    const k = key(r)
    m.set(k, addFigures(m.get(k) ?? zeroFigures(), pickFigures(r)))
  }
  return [...m.entries()].sort((a, b) => b[1].net_revenue_minor - a[1].net_revenue_minor || a[0].localeCompare(b[0]))
}

/** "2026-01-01T00:00:00Z" .. "2026-04-01T00:00:00Z" (exclusive) → ["2026-01", "2026-02", "2026-03"]. At most 60. */
export function monthsBetween(from: string, to: string): string[] {
  const a = parseYMD(from)
  const b = parseYMD(to)
  if (!a || !b) return []
  // `to` is exclusive: the last month is the one containing the day before it.
  const end = new Date(Date.UTC(b.y, b.m - 1, b.d) - 86_400_000)
  const out: string[] = []
  let y = a.y
  let m = a.m
  while ((y < end.getUTCFullYear() || (y === end.getUTCFullYear() && m <= end.getUTCMonth() + 1)) && out.length < 60) {
    out.push(`${y}-${String(m).padStart(2, '0')}`)
    m += 1
    if (m > 12) {
      m = 1
      y += 1
    }
  }
  return out
}

function parseYMD(s: string): { y: number; m: number; d: number } | null {
  const x = /^(\d{4})-(\d{2})-(\d{2})/.exec(s)
  if (!x) return null
  return { y: Number(x[1]), m: Number(x[2]), d: Number(x[3]) }
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

/** "2026-03" → "Mar 2026" (or "Mar" when short). */
export function monthLabel(ym: string, short = false): string {
  const x = /^(\d{4})-(\d{2})$/.exec(ym)
  if (!x) return ym || '—'
  const name = MONTHS[Number(x[2]) - 1] ?? x[2] ?? ym
  return short ? name : `${name} ${x[1]}`
}

// ── periods ──────────────────────────────────────────────────────────────────────────────────

export type PeriodPreset = 'this_month' | 'last_month' | 'this_quarter' | 'ytd' | 'last_12' | 'custom'

export const PERIOD_OPTIONS: Array<{ value: PeriodPreset; label: string }> = [
  { value: 'this_month', label: 'This month' },
  { value: 'last_month', label: 'Last month' },
  { value: 'this_quarter', label: 'This quarter' },
  { value: 'ytd', label: 'Year to date' },
  { value: 'last_12', label: 'Last 12 months' },
  { value: 'custom', label: 'Custom' },
]

export interface Period {
  /** YYYY-MM-DD, inclusive: a calendar day in each rail's filing time zone (the server counts its months there, BUG-0548). */
  from: string
  /** YYYY-MM-DD, exclusive. */
  to: string
}

const ymd = (y: number, m: number, d = 1) => new Date(Date.UTC(y, m - 1, d)).toISOString().slice(0, 10)

/**
 * Calendar periods (the month of `now` in UTC); `to` is the first day after the period. Each rail's figures cover
 * these days in its own filing time zone.
 */
export function presetPeriod(preset: Exclude<PeriodPreset, 'custom'>, now: Date = new Date()): Period {
  const y = now.getUTCFullYear()
  const m = now.getUTCMonth() + 1
  switch (preset) {
    case 'this_month':
      return { from: ymd(y, m), to: ymd(y, m + 1) }
    case 'last_month':
      return { from: ymd(y, m - 1), to: ymd(y, m) }
    case 'this_quarter': {
      const q = Math.floor((m - 1) / 3) * 3 + 1
      return { from: ymd(y, q), to: ymd(y, q + 3) }
    }
    case 'ytd':
      return { from: ymd(y, 1), to: ymd(y, m + 1) }
    case 'last_12':
      return { from: ymd(y, m - 11), to: ymd(y, m + 1) }
  }
}

/** Custom period from two inclusive dates typed by the operator ("to" is shown inclusive, sent exclusive). */
export function customPeriod(fromInclusive: string, toInclusive: string): Period | null {
  const a = parseYMD(fromInclusive)
  const b = parseYMD(toInclusive)
  if (!a || !b) return null
  const to = ymd(b.y, b.m, b.d + 1)
  if (fromInclusive.slice(0, 10) >= to) return null
  return { from: fromInclusive.slice(0, 10), to }
}

/** The last day included in the period (for display): "2026-12-01" exclusive → "2026-11-30". */
export function inclusiveEnd(toExclusive: string): string {
  const b = parseYMD(toExclusive)
  if (!b) return toExclusive
  return ymd(b.y, b.m, b.d - 1)
}

// ── reporting currency and FX ────────────────────────────────────────────────────────────────

export const REPORTING_CURRENCIES = ['USD', 'AUD', 'BDT'] as const

/** "1 BDT = 0.00817 USD" (the rate as the operator entered it; inverted pairs say so). */
export function fxRateLine(r: Pick<FXRateUsed, 'from' | 'to' | 'rate' | 'inverted'>): string {
  return `1 ${r.from} = ${trimRate(r.rate)} ${r.to}${r.inverted ? ' (from the reverse pair)' : ''}`
}

/** "0.00817000" → "0.00817"; "110" stays "110". */
export function trimRate(rate: string): string {
  if (!rate.includes('.')) return rate
  const t = rate.replace(/0+$/, '').replace(/\.$/, '')
  return t || '0'
}

/** The oldest rate used: the total is only as fresh as this. */
export function oldestRate(rates: readonly FXRateUsed[]): FXRateUsed | null {
  let out: FXRateUsed | null = null
  for (const r of rates) if (!out || r.as_of < out.as_of) out = r
  return out
}

export interface FXRateInput {
  from_currency: string
  to_currency: string
  rate: string
  as_of: string
  source: string
  note?: string
}

/** Client-side mirror of billing.set_fx_rate's input schema, so mistakes show on the field before the call. */
export function validateFXRate(i: FXRateInput): Partial<Record<keyof FXRateInput, string>> {
  const e: Partial<Record<keyof FXRateInput, string>> = {}
  const cur = /^[A-Z]{3}$/
  if (!cur.test(i.from_currency)) e.from_currency = 'Three capital letters (ISO 4217), e.g. BDT.'
  if (!cur.test(i.to_currency)) e.to_currency = 'Three capital letters (ISO 4217), e.g. USD.'
  if (!e.from_currency && !e.to_currency && i.from_currency === i.to_currency) e.to_currency = 'Pick a different currency.'
  const rate = i.rate.trim()
  if (!/^[0-9]+(\.[0-9]{1,8})?$/.test(rate)) e.rate = 'A decimal with at most 8 places, e.g. 0.00817.'
  else if (Number(rate) <= 0) e.rate = 'The rate must be above zero.'
  if (!/^\d{4}-\d{2}-\d{2}$/.test(i.as_of)) e.as_of = 'Pick the date the rate applies to.'
  const src = i.source.trim()
  if (src.length < 2) e.source = 'Say where the rate comes from (Bangladesh Bank, RBA, the bank statement).'
  else if (src.length > 200) e.source = 'At most 200 characters.'
  if ((i.note ?? '').length > 500) e.note = 'At most 500 characters.'
  return e
}

/** A row of the platform FX table (billing.list_fx_rates). */
export interface FXTableRow {
  from_currency: string
  to_currency: string
  rate: string
  as_of: string
  source: string
  note?: string
  created_by?: string
  created_at?: string
  updated_at?: string
}

/** Reads the action result `{data: FXRate[]}` defensively (it is `unknown` on the wire). */
export function fxRowsFromResult(result: unknown): FXTableRow[] {
  const data = (result as { data?: unknown } | null)?.data
  if (!Array.isArray(data)) return []
  return data.filter((r): r is FXTableRow => Boolean(r) && typeof r === 'object' && typeof (r as FXTableRow).from_currency === 'string' && typeof (r as FXTableRow).rate === 'string')
}

/** Pairs the total needs and lacks: every missing currency → the reporting currency. */
export function missingPairs(missing: readonly string[], reporting: string): Array<{ from: string; to: string }> {
  return missing.filter((c) => c && c !== reporting).map((c) => ({ from: c, to: reporting }))
}

// ── CSV ──────────────────────────────────────────────────────────────────────────────────────

/** owletly-revenue-20260101-20261231.csv (inclusive dates, as the operator chose them). */
export function csvFilename(kind: 'revenue' | 'tax-summary', period: Period): string {
  return `owletly-${kind}-${period.from.replace(/-/g, '')}-${inclusiveEnd(period.to).replace(/-/g, '')}.csv`
}

/** Saves text as a file in the browser (no server round trip; the API already guarded the cells). */
export function downloadText(text: string, filename: string, type = 'text/csv;charset=utf-8'): void {
  const blob = new Blob([text], { type })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

/** Plans in the catalog are codes; ops sees them as written with a readable fallback. */
export function planLabel(code: string): string {
  if (!code || code === 'unknown') return 'Unknown plan'
  return code.replace(/_/g, ' ')
}
