/**
 * The till's sales queue (track B4, D-1680). Every sale is written here first, then sent: online it leaves at once,
 * offline it waits, and on reconnect the queue is replayed strictly in the order the sales were rung up. Each sale
 * carries its `client_id` (the server answers a sale it already has with the first one: 200 `replayed`), the session
 * it was rung up in and its `sold_at`, so a replay after the shift closed lands in its own session or is refused
 * (pos.md §3).
 *
 * The receipt the till prints before the server answers carries a provisional number, `<code>-P<device>-00001`: the
 * register's code, this browser's tag (two devices serving one register never print the same number) and the queue's
 * sequence. The sale sends it (`provisional_number`), the server keeps it with the sale, prints it on the real receipt
 * and finds the sale by it, so the customer's first receipt always leads to the sale in the books.
 *
 * Outcomes of a send:
 *   - recorded (201) or already recorded (200): the sale leaves the queue; its number and server id are kept for
 *     reprints and returns;
 *   - no answer, a timeout, 401 (signed out), 408, 429 or 5xx: the replay stops there and keeps the order (the next
 *     attempt starts with this sale again);
 *   - any other refusal (422 sold_outside_session, insufficient_stock, price_changed, 403 …): the sale is HELD for the
 *     manager with the server's code and message, and the replay goes on with the next one. A held sale is never
 *     dropped silently: the manager sends it again, rings it up again in the open session, or discards it by hand.
 */
import type { OwletlyClient } from '@owletly/sdk'
import { ProblemError } from '@owletly/sdk'
import { pos, type Sale, type SaleInput } from '@owletly/sdk/modules/pos'
import { queueKey, type PosStore } from './db'
import { takeStock } from './catalogue'
import type { LocalReceipt } from './receipt'

export type QueueStatus = 'pending' | 'held'

export interface QueuedSale {
  key: string
  seq: number
  registerId: string
  input: SaleInput
  /** What the till showed and printed (the provisional receipt). */
  receipt: LocalReceipt
  status: QueueStatus
  /** Products sold past the last synced stock (a register that sells past its stock): flagged to the manager. */
  oversold: string[]
  error?: { status: number; code: string; detail: string }
  attempts: number
  createdAt: string
}

/** A sale the till sent (or the manager discarded), kept for reprints, returns and the manager's view. */
export interface RecentSale {
  clientId: string
  status: 'synced' | 'discarded'
  saleId?: string
  number?: string
  late?: boolean
  oversold?: boolean
  receipt: LocalReceipt
  at: string
}

const recentKey = (registerId: string) => `${registerId}:recent`
const seqKey = (registerId: string) => `${registerId}:seq`
const DEVICE_KEY = 'pos:device'
const RECENT = 100
// Crockford's base32 without I, L, O and U: a tag a cashier can read out over the phone
const TAG_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

/** This browser's tag in provisional receipt numbers (four characters, made once and kept with the till's data). */
export async function deviceTag(store: PosStore, random: () => number = Math.random): Promise<string> {
  return store.update<string>('kv', DEVICE_KEY, (cur) => cur ?? Array.from({ length: 4 }, () => TAG_ALPHABET[Math.floor(random() * 32)]).join(''))
}

/** The provisional receipt number of the seq-th sale this device queued for a register. */
export function provisionalNumber(registerCode: string, device: string, seq: number): string {
  return `${registerCode}-P${device}-${String(seq).padStart(5, '0')}`
}

export async function queued(store: PosStore, registerId: string): Promise<QueuedSale[]> {
  return (await store.list<QueuedSale>('queue', `${registerId}:`)).map(([, v]) => v)
}

export async function recentSales(store: PosStore, registerId: string): Promise<RecentSale[]> {
  return (await store.get<RecentSale[]>('kv', recentKey(registerId))) ?? []
}

async function remember(store: PosStore, registerId: string, r: RecentSale) {
  const list = (await recentSales(store, registerId)).filter((x) => x.clientId !== r.clientId)
  await store.put('kv', recentKey(registerId), [r, ...list].slice(0, RECENT))
}

/**
 * Writes a sale to the queue under the register's next sequence number and returns it. The number is taken in one
 * transaction (PosStore.update), so two tabs of the till never take the same one; the receipt is composed with it and
 * its number travels with the sale (`provisional_number`).
 */
export async function enqueue(
  store: PosStore,
  registerId: string,
  input: SaleInput,
  receipt: (seq: number, device: string) => LocalReceipt,
  oversold: string[],
  now: Date = new Date(),
): Promise<QueuedSale> {
  const device = await deviceTag(store)
  const seq = await store.update<number>('kv', seqKey(registerId), (cur) => (cur ?? 0) + 1)
  const rc = receipt(seq, device)
  const q: QueuedSale = { key: queueKey(registerId, seq), seq, registerId, input: { ...input, provisional_number: rc.number }, receipt: rc, status: 'pending',
    oversold, attempts: 0, createdAt: now.toISOString() }
  await store.put('queue', q.key, q)
  return q
}

/** Whether a failed send should be tried again later (keeping the order) rather than held for the manager. */
export function retryable(err: unknown): boolean {
  if (!ProblemError.is(err)) return true
  const s = err.status
  return s === 0 || s === 401 || s === 408 || s === 429 || s >= 500
}

export interface ReplayResult {
  synced: { queued: QueuedSale; sale: Sale }[]
  held: QueuedSale[]
  /** The replay stopped at this sale (offline, signed out, the server down): it goes first next time. */
  stoppedAt?: QueuedSale
  error?: unknown
}

const running = new Map<string, Promise<ReplayResult>>()

/** Sends the register's pending sales in order (one replay per register at a time: a second call joins the first). */
export function replay(client: OwletlyClient, store: PosStore, registerId: string, now: () => Date = () => new Date()): Promise<ReplayResult> {
  const cur = running.get(registerId)
  if (cur) return cur
  const p = (async () => {
    const out: ReplayResult = { synced: [], held: [] }
    for (const q of await queued(store, registerId)) {
      if (q.status !== 'pending') continue
      try {
        const sale = await pos.sell(client, registerId, q.input)
        await store.delete('queue', q.key)
        await takeStock(store, registerId, q.input.lines.map((l) => ({ product_id: l.product_id, qty: String(l.qty) })), now())
        await remember(store, registerId, { clientId: q.input.client_id, status: 'synced', saleId: sale.id, number: sale.number, late: sale.late,
          oversold: sale.oversold, receipt: q.receipt, at: now().toISOString() })
        out.synced.push({ queued: q, sale })
      } catch (err) {
        if (retryable(err)) {
          await store.put('queue', q.key, { ...q, attempts: q.attempts + 1 })
          out.stoppedAt = q
          out.error = err
          break
        }
        const p = err as ProblemError
        const held: QueuedSale = { ...q, status: 'held', attempts: q.attempts + 1, error: { status: p.status, code: p.code, detail: p.detail ?? p.title } }
        await store.put('queue', q.key, held)
        out.held.push(held)
      }
    }
    return out
  })().finally(() => running.delete(registerId))
  running.set(registerId, p)
  return p
}

/** The manager sends a held sale again as it was (after receiving the stock, say). */
export async function retryHeld(store: PosStore, key: string) {
  const q = await store.get<QueuedSale>('queue', key)
  if (q) await store.put('queue', key, { ...q, status: 'pending', error: undefined })
}

/**
 * The manager rings a held sale up again in the session open now (a sale refused as sold outside its session: rung up
 * after the shift was closed from another device). Its time becomes now and its note says when it was really sold.
 *
 * `atPaidPrice`: priced at the instant it was really sold (`priced_at`), so a price that changed since does not refuse
 * it again after the customer already has a receipt at the old price. The server takes that from a branch manager only
 * (`pos.register.manage`) and within `max_offline_hours`; a cashier's re-ring is priced now.
 */
export async function reringHeld(store: PosStore, key: string, sessionId: string, now: Date = new Date(), opts: { atPaidPrice?: boolean } = {}) {
  const q = await store.get<QueuedSale>('queue', key)
  if (!q) return
  // the receipt keeps when it was really sold (a second re-ring must not take the first re-ring's time)
  const was = q.receipt.soldAt || q.input.sold_at || q.createdAt
  const note = `Offline sale of ${was}, recorded again by the manager`
  const { priced_at: _old, ...input } = q.input
  await store.put('queue', key, {
    ...q,
    status: 'pending',
    error: undefined,
    input: {
      ...input,
      session_id: sessionId,
      sold_at: now.toISOString(),
      ...(opts.atPaidPrice && Date.parse(was) < now.getTime() ? { priced_at: was } : {}),
      notes: q.input.notes?.includes(note) ? q.input.notes : q.input.notes ? `${q.input.notes} · ${note}` : note,
    },
  })
}

/** The manager gives a held sale up (it is not recorded: the goods and the money are accounted for by hand). */
export async function discardHeld(store: PosStore, key: string, now: Date = new Date()) {
  const q = await store.get<QueuedSale>('queue', key)
  if (!q) return
  await store.delete('queue', key)
  await remember(store, q.registerId, { clientId: q.input.client_id, status: 'discarded', receipt: q.receipt, at: now.toISOString() })
}
