import type { CatalogueItem, PricingTerms, Register, Session } from '@owletly/sdk/modules/pos'
import type { Branch } from '@owletly/sdk/modules/stock'
import type { CatalogueMeta } from '../lib/catalogue'
import type { PosStore } from '../lib/db'
import { ME_KEY, type MeSnapshot } from '../till'

/** POS app fixtures (track B4): a register of Dhaka Mirpur with an open session and a two-product catalogue. */
export const REG = 'r1'
export const PRICING: PricingTerms = { vat_inclusive: true, rounding: 'half_up', default_tax_bps: 0, tax_forbidden: false }

export function item(id: string, over: Partial<CatalogueItem> = {}): CatalogueItem {
  return {
    product_id: id,
    parent_id: null,
    sku: id.toUpperCase(),
    barcode: '',
    codes: [],
    name: `Product ${id}`,
    name_bn: '',
    attributes: {},
    unit: 'pcs',
    type: 'stockable',
    tracked: true,
    sellable: true,
    price_minor: 10_000,
    list_price_minor: 10_000,
    rule: 'base',
    event_name: '',
    valid_until: null,
    tax_rate_bp: 1500,
    available: '5',
    updated_at: '2026-12-25T04:00:00Z',
    ...over,
  }
}

export const REGISTER: Register = {
  id: REG,
  branch_id: 'b-main',
  warehouse_id: 'w-main',
  code: 'MIR-1',
  name: 'Counter 1',
  receipt_header: 'Thank you for shopping',
  receipt_footer: 'Exchange within 7 days',
  allow_negative: false,
  payment_methods: ['cash', 'merchant_bkash_qr', 'merchant_card_terminal'],
  bkash_merchant_number: '01712345678',
  bkash_qr_payload: '00020101021126360014bd.com.bkash',
  receipt_width_mm: 80,
  receipt_owletly_footer: false,
  version: 1,
  created_at: '2026-12-25T00:00:00Z',
  updated_at: '2026-12-25T00:00:00Z',
  archived_at: null,
  open_session_id: 's1',
}

export const SESSION: Session = {
  id: 's1',
  register_id: REG,
  branch_id: 'b-main',
  status: 'open',
  currency: 'BDT',
  opening_float_minor: 200_000,
  opened_by: 'u1',
  opened_by_name: 'Rahim',
  opened_at: '2026-12-25T03:00:00Z',
  closed_by: null,
  closed_by_name: '',
  closed_at: null,
  expected_cash_minor: null,
  counted_cash_minor: null,
  variance_minor: null,
  close_note: '',
  variance_entry_id: null,
  created_at: '2026-12-25T03:00:00Z',
  updated_at: '2026-12-25T03:00:00Z',
}

export const BRANCH = {
  id: 'b-main',
  code: 'MAIN',
  name: 'Dhaka Mirpur',
  address: { line1: 'House 14, Road 2', area: 'Mirpur 10', district: 'Dhaka', post_code: '1216', country: 'BD' },
  trade_licence: 'TRAD/DNCC/045812/2026',
  bin: '004512789-0101',
  phone: '+8801711000001',
} as unknown as Branch

export const ME: MeSnapshot = { userName: 'Rahim', tenantName: 'Dhaka Threads Ltd.', permissions: ['pos.*', 'stock.read'], posEnabled: true }

export const PANJABI = item('pnj', { name: 'Eid Panjabi', sku: 'PNJ-40', barcode: '8941000000017', price_minor: 245_000, available: '3' })
export const CAP = item('cap', { name: 'Tupi cap', sku: 'CAP-1', price_minor: 15_000, available: '10', tax_rate_bp: 0 })

/** Fills a till's store as a synced till holds it. */
export async function seedTill(store: PosStore, over: { register?: Partial<Register>; items?: CatalogueItem[]; branch?: Branch | null } = {}) {
  await store.put('kv', `${REG}:register`, { ...REGISTER, ...over.register })
  await store.put('kv', `${REG}:session`, SESSION)
  if (over.branch !== null) await store.put('kv', `${REG}:branch`, over.branch ?? BRANCH)
  await store.put('kv', ME_KEY, ME)
  const meta: CatalogueMeta = { registerId: REG, asOf: '2026-12-25T04:00:00Z', syncedAt: '2026-12-25T04:00:00Z', fullAt: new Date().toISOString(), currency: 'BDT',
    warehouseId: 'w-main', pricing: PRICING, minValidUntil: null }
  await store.put('kv', `${REG}:catalogue-meta`, meta)
  await store.putMany('catalogue', (over.items ?? [PANJABI, CAP]).map((i) => [`${REG}:${i.product_id}`, i] as [string, CatalogueItem]))
}
