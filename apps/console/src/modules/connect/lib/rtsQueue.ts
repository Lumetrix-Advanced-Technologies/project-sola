import { useSyncExternalStore } from 'react'
import type { OrderLink } from '@owletly/sdk/modules/connect'

/**
 * Ready-to-ship requests the channel did not answer (`readyToShip` → 202 `{queued, order}`): connect retries them in a
 * job about a minute later and keeps the request on the order link (`rts_requested_at`, `rts_error`; `rtsState`), the
 * same on every device. The console also remembers which orders this tab queued (plus sessionStorage, so a reload keeps
 * it) only to bridge the moment between the 202 and the next read of the link; the link's own state always wins, and
 * after QUEUE_TTL_MS the marker lapses (the job is deduplicated per order on the server).
 */
export const QUEUE_TTL_MS = 15 * 60_000
/** How often a queued order's link is re-read. */
export const QUEUE_POLL_MS = 10_000

const KEY = 'owletly.connect.rts-queued'
type Store = Record<string, number>

let memory: Store | null = null
const listeners = new Set<() => void>()
const timers = new Map<string, ReturnType<typeof setTimeout>>()

/** Drop markers older than the TTL (now) and expire the others on time, so the queue never needs a clock in render. */
function fresh(s: Store, now = Date.now()): Store {
  const out: Store = {}
  for (const [id, at] of Object.entries(s)) {
    if (now - at >= QUEUE_TTL_MS) continue
    out[id] = at
    if (!timers.has(id) && typeof window !== 'undefined')
      timers.set(
        id,
        setTimeout(() => {
          timers.delete(id)
          clearRtsQueued(id)
        }, QUEUE_TTL_MS - (now - at)),
      )
  }
  return out
}

function load(): Store {
  if (memory) return memory
  let s: Store = {}
  try {
    const raw = window.sessionStorage.getItem(KEY)
    const parsed: unknown = raw ? JSON.parse(raw) : {}
    if (parsed && typeof parsed === 'object') for (const [k, v] of Object.entries(parsed)) if (typeof v === 'number') s[k] = v
  } catch {
    s = {}
  }
  memory = fresh(s)
  return memory
}

function save(next: Store) {
  memory = next
  try {
    window.sessionStorage.setItem(KEY, JSON.stringify(next))
  } catch {
    // private mode or blocked storage: this tab still remembers
  }
  for (const l of listeners) l()
}

/** Remember that the channel queued this order's ready-to-ship. */
export function markRtsQueued(orderId: string, now = Date.now()) {
  save(fresh({ ...load(), [orderId]: now }, now))
}

/** Forget it (the channel answered, or the marker lapsed). */
export function clearRtsQueued(orderId: string) {
  const t = timers.get(orderId)
  if (t) clearTimeout(t)
  timers.delete(orderId)
  const s = load()
  if (!(orderId in s)) return
  const rest = { ...s }
  delete rest[orderId]
  save(rest)
}

/** When the order was queued, while the marker is fresh; null otherwise. */
export function rtsQueuedAt(orderId: string, now = Date.now()): number | null {
  const at = load()[orderId]
  return at !== undefined && now - at < QUEUE_TTL_MS ? at : null
}

/** The channel answered: it set the order ready to ship (or allocated its tracking). */
export const rtsDone = (l: Pick<OrderLink, 'rts_at' | 'channel_tracking'> | undefined) => Boolean(l?.rts_at || l?.channel_tracking)

/**
 * The order link's ready-to-ship fields (SDK `OrderLink`). The server keeps a queued request itself: `rts_requested_at`
 * is set while the request waits for the channel (connect's job asks again; `rts_pending`), and `rts_error` then says
 * why it waits ("waiting for Daraz: …"); a request the channel refused, or that the job gave up on, has no
 * `rts_requested_at` any more and `rts_error` says why ("not ready to ship: …", "gave up after retries: …").
 */
export type RtsFields = Pick<OrderLink, 'rts_at' | 'channel_tracking' | 'rts_requested_at' | 'rts_error'>

export type RtsState =
  | { kind: 'done' }
  /**
   * Asked, the channel has not confirmed yet: `since` is the server's request time, else this tab's marker; `reason`
   * is the channel's last answer while it waits (server only).
   */
  | { kind: 'waiting'; since: number; server: boolean; reason?: string }
  /** The channel refused the request, or owletly gave up asking: the owner may ask again. */
  | { kind: 'failed'; error: string; gaveUp: boolean }
  | { kind: 'none' }

/** "waiting for Daraz: channel_unavailable: …" → "channel_unavailable: …" (the waiting state already names the channel). */
const waitingReason = (raw: string) => raw.replace(/^waiting for [^:]{1,60}:\s*/i, '').trim()

/**
 * Where an order's ready-to-ship stands: done (the channel allocated it) → waiting (the server's queued request, whose
 * `rts_error` is only the reason it waits) → failed (refused or given up) → this tab's marker (between a 202 and the
 * next read) → none. Before 2026-12-05 a queued request read as refused, because the server writes its waiting reason
 * to `rts_error` too.
 */
export function rtsState(l: RtsFields | undefined, queuedAt: number | null | undefined): RtsState {
  if (rtsDone(l)) return { kind: 'done' }
  const error = l?.rts_error?.trim() ?? ''
  const at = l?.rts_requested_at ? Date.parse(l.rts_requested_at) : NaN
  if (Number.isFinite(at)) {
    const reason = waitingReason(error)
    return reason ? { kind: 'waiting', since: at, server: true, reason } : { kind: 'waiting', since: at, server: true }
  }
  if (error) {
    const gaveUp = /^gave up after retries:/i.test(error)
    return { kind: 'failed', error: error.replace(/^(not ready to ship|gave up after retries):\s*/i, '').trim() || error, gaveUp }
  }
  if (queuedAt != null) return { kind: 'waiting', since: queuedAt, server: false }
  return { kind: 'none' }
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

/** Every queued order id with its time (markers expire on their own); re-renders when one is added or cleared. */
export function useRtsQueue(): Store {
  return useSyncExternalStore(subscribe, load, load)
}

/** Tests only: drop the in-memory copy. */
export function resetRtsQueueForTests() {
  for (const t of timers.values()) clearTimeout(t)
  timers.clear()
  memory = null
  try {
    window.sessionStorage.removeItem(KEY)
  } catch {
    // ignore
  }
}
