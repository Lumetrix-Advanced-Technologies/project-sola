/**
 * Selling past the last synced stock (D-1680: never silently accepted). The till knows what the register's warehouse
 * had at the last sync (less what synced sales took since) and what its queue still has to send; a cart that asks a
 * stock-enforced product for more than that is
 *   - refused on a register that does not sell past its stock (the server would refuse it too: 422
 *     insufficient_stock), and
 *   - on a register that does (`allow_negative`), sold only once the cashier confirms it, and queued flagged so the
 *     manager sees it (the till's manager view; the server flags it `oversold` too when it replays).
 */
import type { CatalogueItem } from '@owletly/sdk/modules/pos'
import { formatQty, parseQty, parseSignedQty } from './pricing'
import type { QueuedSale } from './queue'

export interface Shortfall {
  productId: string
  name: string
  wanted: string
  /** What the till believes is left: the last synced availability less the queued sales. */
  available: string
}

/** Stock is enforced for stockable products only (consumables are recorded, never enforced; services hold none). */
export function enforced(item: Pick<CatalogueItem, 'type' | 'tracked'>): boolean {
  return item.tracked && item.type === 'stockable'
}

/** What the queue's unsent sales still take of each product. */
export function pendingTake(queue: readonly QueuedSale[]): Map<string, bigint> {
  const out = new Map<string, bigint>()
  for (const q of queue) {
    if (q.status !== 'pending') continue
    for (const l of q.input.lines) out.set(l.product_id, (out.get(l.product_id) ?? 0n) + (parseQty(l.qty) ?? 0n))
  }
  return out
}

/** The products a cart takes more of than the till believes are left. */
export function shortfalls(
  cart: readonly { productId: string; qty: string | number }[],
  items: ReadonlyMap<string, CatalogueItem>,
  queue: readonly QueuedSale[],
): Shortfall[] {
  const want = new Map<string, bigint>()
  for (const l of cart) want.set(l.productId, (want.get(l.productId) ?? 0n) + (parseQty(l.qty) ?? 0n))
  const taken = pendingTake(queue)
  const out: Shortfall[] = []
  for (const [id, w] of want) {
    const it = items.get(id)
    if (!it || !enforced(it)) continue
    const left = (parseSignedQty(it.available) ?? 0n) - (taken.get(id) ?? 0n)
    if (w > left) out.push({ productId: id, name: it.name, wanted: formatQty(w), available: formatQty(left < 0n ? 0n : left) })
  }
  return out
}
