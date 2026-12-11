// Helpers shared by the Owletly nodes, free of n8n runtime imports (so `node --test` runs them directly).
import { createHmac, randomUUID, timingSafeEqual } from 'node:crypto'

/** The operations of the Owletly node: method, path and body builder. */
export interface Operation {
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE'
  path: (p: Record<string, unknown>) => string
  query?: (p: Record<string, unknown>) => Record<string, string | number>
  body?: (p: Record<string, unknown>) => Record<string, unknown>
  idempotent?: boolean
}

export const operations: Record<string, Operation> = {
  'order:create': {
    method: 'POST',
    path: () => '/v1/sales/orders',
    idempotent: true,
    body: (p) => ({
      channel: 'manual',
      customer: { name: p.customerName, phone: p.customerPhone },
      shipping_address: { line1: p.addressLine1, district: p.district },
      lines: [{ sku: p.sku, qty: String(p.qty ?? '1') }],
      payment_method: p.paymentMethod || 'cod',
      submit: true,
    }),
  },
  'order:get': { method: 'GET', path: (p) => '/v1/sales/orders/by-number/' + encodeURIComponent(String(p.number)) },
  'order:getMany': {
    method: 'GET',
    path: () => '/v1/sales/orders',
    query: (p) => ({ limit: Number(p.limit ?? 50), ...(p.status ? { status: String(p.status) } : {}) }),
  },
  'product:search': { method: 'GET', path: () => '/v1/stock/search', query: (p) => ({ q: String(p.query), limit: Number(p.limit ?? 20) }) },
  'stock:adjust': {
    method: 'POST',
    path: () => '/v1/stock/moves',
    idempotent: true,
    body: (p) => ({
      kind: 'adjustment',
      ref: 'n8n',
      note: p.reason,
      lines: [{ product_id: p.productId, warehouse_id: p.warehouseId, qty: String(p.qty) }],
    }),
  },
}

/** An Idempotency-Key: the mapped reference, else a fresh one (a retried execution with a reference never doubles). */
export function idempotencyKey(ref: unknown): string {
  return typeof ref === 'string' && ref.trim() ? 'n8n-' + ref.trim() : 'n8n-' + randomUUID()
}

/**
 * Verifies X-Owletly-Signature (t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>; two v1 values for 24 hours
 * after a rotation) within `tolerance` seconds. kb/architecture/open-platform.md §3.2.
 */
export function verifySignature(secret: string, header: string | undefined, rawBody: string, now: number, tolerance = 300): boolean {
  if (!secret || !header) return false
  let t = 0
  const sigs: string[] = []
  for (const part of header.split(',')) {
    const [k, v] = part.trim().split('=')
    if (k === 't') t = Number(v)
    if (k === 'v1' && v) sigs.push(v)
  }
  if (!t || Math.abs(now - t) > tolerance) return false
  const want = createHmac('sha256', secret).update(`${t}.${rawBody}`).digest('hex')
  return sigs.some((s) => s.length === want.length && timingSafeEqual(Buffer.from(s), Buffer.from(want)))
}

/** The event types the trigger offers (Owletly's webhook catalog, GET /v1/connect/webhook-events). */
export const triggerEvents = [
  { name: 'Order Created', value: 'sales.order.created' },
  { name: 'Order Dispatched', value: 'sales.order.dispatched' },
  { name: 'Order Delivered', value: 'sales.order.delivered' },
  { name: 'Channel Order Imported', value: 'connect.order.imported' },
  { name: 'Stock Running Low', value: 'stock.reorder.triggered' },
]
