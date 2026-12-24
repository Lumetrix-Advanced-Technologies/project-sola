import {
  ArrowDownToLine,
  ArrowLeftRight,
  ArrowUpFromLine,
  CircleCheck,
  CircleDashed,
  CircleX,
  ClipboardCheck,
  Clock,
  FilePen,
  Lock,
  PackageCheck,
  Send,
  Trash2,
  Truck,
  Undo2,
  Unlock,
  type LucideIcon,
} from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type {
  LocationKind,
  MoveState,
  OffSeasonBehavior,
  OperationKind,
  PriceEventKind,
  PriceEventScope,
  ProductType,
  PurchaseOrderState,
  ReservationState,
  Tracking,
  TransferState,
} from '@owletly/sdk/modules/stock'

export interface StateMeta {
  label: string
  tone: Tone
  icon: LucideIcon
}

/** Sentences for stock's problem codes (kb/architecture/modules/stock.md §5). */
export const STOCK_PROBLEM: Record<string, string> = {
  insufficient_stock: 'Not enough stock available for this.',
  variant_required: 'Pick a size or colour: only variants hold stock, not the product template.',
  reservation_not_active: 'This hold is no longer active.',
  reservation_expired: 'This hold has already expired.',
  reservation_ref_taken: 'Another hold already uses this reference.',
  reserved_ref: 'References starting with "order:" or "live:" belong to Sales and owlLIVE. Use another prefix.',
  sku_taken: 'Another product already uses this SKU.',
  code_taken: 'Another product already uses one of these live codes.',
  barcode_taken: 'Another product already uses this barcode.',
  price_event_overlap: 'Another price event with the same target and priority overlaps these dates. Change the dates or the priority.',
  version_conflict: 'Someone changed this record while you were editing. Reload it, then apply your change again.',
  product_has_stock: 'The type or tracking cannot change while the product (or a variant) holds stock or holds.',
  product_archived: 'This product is archived. Restore it first.',
  variant_of_variant: 'A variant cannot have its own variants.',
  too_many_variants: 'This product already has the maximum number of variants.',
  warehouse_has_stock: 'This warehouse still holds stock. Move it out before archiving.',
  warehouse_archived: 'This warehouse is archived.',
  no_warehouse: 'No warehouse to use. Create one first.',
  nothing_to_move: 'Nothing to move: every line is zero.',
  nothing_to_receive: 'Everything on this purchase order has been received.',
  po_not_draft: 'Only draft purchase orders can be edited.',
  po_not_receivable: 'Only sent purchase orders can be received.',
  po_received: 'This purchase order is already received.',
  po_empty: 'Add at least one line first.',
  vendor_required: 'Pick the supplier (a contact in owlKEEPER) before sending.',
  not_replenishable: 'Services and templates cannot be reordered. Pick a stockable variant.',
  currency_mismatch: 'One operation can only use one currency.',
  serial_in_stock: 'That serial number is already in stock.',
  feature_disabled: 'This feature is turned off for the workspace.',
  transfer_state: 'This transfer has already moved on (sent, received or cancelled). Reload it to see where it is.',
  branch_forbidden: 'That branch is outside your branches.',
  module_killed: 'Stock is paused by the operations team. Nothing is lost; it resumes shortly.',
}

export const PRODUCT_TYPE: Record<ProductType, { label: string; hint: string }> = {
  stockable: { label: 'Stockable', hint: 'Stock is counted and enforced' },
  consumable: { label: 'Consumable', hint: 'Moves are recorded, never blocked' },
  service: { label: 'Service', hint: 'No stock (gift wrap, alterations)' },
}

export const TRACKING: Record<Tracking, string> = { none: 'Not tracked', lot: 'By lot', serial: 'By serial number' }

export const OFF_SEASON: Record<OffSeasonBehavior, { label: string; hint: string }> = {
  off_season_price: { label: 'Sell at the off-season price', hint: 'Keeps selling, at the off-season price when one is set.' },
  pre_order: { label: 'Take pre-orders', hint: 'Shoppers can book it now; it ships when the season starts.' },
  hide: { label: 'Hide until the season', hint: 'Not sellable off season. Product or category events can still bring it back early.' },
}

export const EVENT_KIND: Record<PriceEventKind, { label: string; series: string }> = {
  festival: { label: 'Festival', series: 'var(--stock-festival)' },
  flash: { label: 'Flash sale', series: 'var(--stock-flash)' },
  season: { label: 'Season', series: 'var(--stock-season)' },
}

export const EVENT_SCOPE: Record<PriceEventScope, string> = { product: 'One product', category: 'A category', all: 'Whole store' }

export const LOCATION_KIND: Record<LocationKind, string> = {
  internal: 'Stock',
  transit: 'In transit',
  customer: 'Customers',
  supplier: 'Suppliers',
  loss: 'Scrap / loss',
  virtual: 'Adjustments',
}

export const OPERATION_KIND: Record<OperationKind, StateMeta> = {
  receipt: { label: 'Receipt', tone: 'ok', icon: ArrowDownToLine },
  outgoing: { label: 'Delivery', tone: 'info', icon: ArrowUpFromLine },
  return: { label: 'Return', tone: 'degraded', icon: Undo2 },
  adjustment: { label: 'Adjustment', tone: 'neutral', icon: ClipboardCheck },
  transfer: { label: 'Transfer', tone: 'product', icon: ArrowLeftRight },
  write_off: { label: 'Write-off', tone: 'down', icon: Trash2 },
}

export const MOVE_STATE: Record<MoveState, StateMeta> = {
  draft: { label: 'Draft', tone: 'neutral', icon: FilePen },
  reserved: { label: 'Reserved', tone: 'info', icon: Lock },
  done: { label: 'Done', tone: 'ok', icon: CircleCheck },
  cancelled: { label: 'Cancelled', tone: 'neutral', icon: CircleX },
}

export const RESERVATION_STATE: Record<ReservationState, StateMeta> = {
  active: { label: 'Holding', tone: 'info', icon: Lock },
  committed: { label: 'Shipped', tone: 'ok', icon: PackageCheck },
  released: { label: 'Released', tone: 'neutral', icon: Unlock },
  expired: { label: 'Expired', tone: 'degraded', icon: Clock },
}

export const PO_STATE: Record<PurchaseOrderState, StateMeta> = {
  draft: { label: 'Draft', tone: 'neutral', icon: FilePen },
  sent: { label: 'Sent', tone: 'info', icon: Send },
  received: { label: 'Received', tone: 'ok', icon: CircleCheck },
  cancelled: { label: 'Cancelled', tone: 'neutral', icon: CircleDashed },
}

export const TRANSFER_STATE: Record<TransferState, StateMeta> = {
  requested: { label: 'Requested', tone: 'neutral', icon: FilePen },
  dispatched: { label: 'In transit', tone: 'info', icon: Truck },
  received: { label: 'Received', tone: 'ok', icon: CircleCheck },
  cancelled: { label: 'Cancelled', tone: 'neutral', icon: CircleDashed },
}

export const PO_ORIGIN: Record<string, string> = { manual: 'Manual', reorder: 'Reorder rule', import: 'Import', seed: 'Demo data' }

/** Where a hold came from, from its ref prefix ("order:…", "live:…", anything else = manual). */
export function holdSource(ref: string): { label: string; detail: string } {
  if (ref.startsWith('order:')) {
    const rest = ref.slice(6)
    return { label: 'Order', detail: rest.includes(':') ? rest : rest.slice(0, 8) }
  }
  if (ref.startsWith('live:')) return { label: 'Live session', detail: ref.slice(5) }
  if (ref.startsWith('cart:')) return { label: 'Checkout cart', detail: ref.slice(5) }
  return { label: 'Manual hold', detail: ref }
}

/** Human ref for operations: "order:<uuid>" → "Order 01a21fb2", "SEED-OPENING-MAIN" stays. */
export function shortRef(ref: string): string {
  if (!ref) return ''
  const m = /^order:([0-9a-f-]{8})[0-9a-f-]*(?::rma:([0-9a-f-]{8}))?/i.exec(ref)
  if (m) return m[2] ? `Order ${m[1]} return ${m[2]}` : `Order ${m[1]}`
  if (ref.startsWith('live:')) return `Live ${ref.slice(5, 22)}`
  return ref
}

/**
 * The product form's tax field, named by the workspace's country-locked regime (books §3.9): Bangladesh VAT with the
 * NBR's Mushak 6.3 form, Australian GST, a plain "Tax" elsewhere or until /me has answered (BUG-1067: every workspace
 * used to read "VAT … for invoices and Mushak 6.3").
 */
export function taxField(country: string | undefined): { label: string; help: string } {
  switch ((country ?? '').toUpperCase()) {
    case 'BD':
      return { label: 'VAT', help: 'Percent, for invoices and Mushak 6.3.' }
    case 'AU':
      return { label: 'GST', help: 'Percent, for tax invoices.' }
    default:
      return { label: 'Tax', help: 'Percent, for invoices.' }
  }
}
