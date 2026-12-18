import { parseMoneyInput } from '@owletly/ui'
import type { OffSeasonBehavior, Product, ProductInput, ProductPatch, ProductType, Tracking, VariantInput } from '@owletly/sdk/modules/stock'
import { normalizeMonths } from './season'

/** Form state of the product editor. Money is typed in taka (major units) and sent as paisa. */
export interface ProductDraft {
  sku: string
  name: string
  name_bn: string
  description: string
  category_id: string
  type: ProductType
  uom: string
  list_price: string
  /** Create only: receipts maintain the moving average afterwards. */
  cost: string
  tax_percent: string
  barcode: string
  tracking: Tracking
  images: string[]
  codes: string[]
  is_seasonal: boolean
  active_months: number[]
  off_season_behavior: OffSeasonBehavior
  off_season_price: string
  attributes: Array<[string, string]>
  /** New products only: size and colour lists that become variants. */
  sizes: string[]
  colours: string[]
}

function majorText(minor: number | null | undefined): string {
  if (minor === null || minor === undefined) return ''
  const whole = Math.trunc(minor / 100)
  const frac = Math.abs(minor % 100)
  return frac ? `${whole}.${String(frac).padStart(2, '0')}` : String(whole)
}

export function emptyDraft(): ProductDraft {
  return {
    sku: '',
    name: '',
    name_bn: '',
    description: '',
    category_id: '',
    type: 'stockable',
    uom: 'pcs',
    list_price: '',
    cost: '',
    tax_percent: '0',
    barcode: '',
    tracking: 'none',
    images: [],
    codes: [],
    is_seasonal: false,
    active_months: [],
    off_season_behavior: 'off_season_price',
    off_season_price: '',
    attributes: [],
    sizes: [],
    colours: [],
  }
}

export function draftFromProduct(p: Product): ProductDraft {
  return {
    sku: p.sku,
    name: p.name,
    name_bn: p.name_bn ?? '',
    description: p.description ?? '',
    category_id: p.category_id ?? '',
    type: p.type,
    uom: p.uom || 'pcs',
    list_price: majorText(p.list_price_minor),
    cost: majorText(p.cost_minor),
    tax_percent: String((p.tax_rate_bp ?? 0) / 100),
    barcode: p.barcode ?? '',
    tracking: p.tracking,
    images: [...(p.images ?? [])],
    codes: [...(p.codes ?? [])],
    is_seasonal: p.is_seasonal,
    active_months: normalizeMonths(p.active_months),
    off_season_behavior: p.off_season_behavior,
    off_season_price: majorText(p.off_season_price_minor),
    attributes: Object.entries(p.attributes ?? {}),
    sizes: [],
    colours: [],
  }
}

/** Live/chat codes: upper case, Bangla digits as ASCII ("a১২" → "A12"), no "#", unique. */
export function normalizeCode(raw: string): string {
  return raw
    .trim()
    .replace(/^#/, '')
    .replace(/[০-৯]/g, (d) => String('০১২৩৪৫৬৭৮৯'.indexOf(d)))
    .replace(/\s+/g, '')
    .toUpperCase()
}

export interface DraftErrors {
  [field: string]: string
}

function moneyMinor(s: string): number | null {
  if (!s.trim()) return null
  const v = parseMoneyInput(s, 'BDT')
  return v === null || v < 0n ? Number.NaN : Number(v)
}

function percentBp(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number(s.replace(/[%\s]/g, ''))
  if (!Number.isFinite(n) || n < 0 || n > 100) return null
  return Math.round(n * 100)
}

/** Client-side checks before the server's (which stay authoritative and are shown next to the fields). */
export function validateDraft(d: ProductDraft): DraftErrors {
  const e: DraftErrors = {}
  if (!d.name.trim()) e.name = 'Give the product a name.'
  if (!d.sku.trim()) e.sku = 'Every product needs a SKU (for example DT-HOOD-001).'
  const lp = moneyMinor(d.list_price)
  if (Number.isNaN(lp)) e.list_price_minor = 'Enter an amount in taka, like 1450 or 1,450.50.'
  const cost = moneyMinor(d.cost)
  if (Number.isNaN(cost)) e.cost_minor = 'Enter an amount in taka.'
  if (percentBp(d.tax_percent) === null) e.tax_rate_bp = 'Enter a percentage between 0 and 100.'
  const off = moneyMinor(d.off_season_price)
  if (Number.isNaN(off)) e.off_season_price_minor = 'Enter an amount in taka, or leave it empty to keep the list price.'
  if (d.is_seasonal && d.active_months.length === 0) e.active_months = 'Pick at least one month, or turn seasonal pricing off.'
  return e
}

function cleanAttributes(attrs: Array<[string, string]>): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, v] of attrs) if (k.trim() && v.trim()) out[k.trim().toLowerCase()] = v.trim()
  return out
}

/** Size × colour combinations for a new product's variants. */
export function variantMatrix(sizes: string[], colours: string[]): VariantInput[] {
  const s = sizes.map((x) => x.trim()).filter(Boolean)
  const c = colours.map((x) => x.trim()).filter(Boolean)
  if (!s.length && !c.length) return []
  if (!c.length) return s.map((size) => ({ attributes: { size } }))
  if (!s.length) return c.map((color) => ({ attributes: { color } }))
  return s.flatMap((size) => c.map((color) => ({ attributes: { size, color } })))
}

export function draftToInput(d: ProductDraft): ProductInput {
  const input: ProductInput = {
    sku: d.sku.trim(),
    name: d.name.trim(),
    name_bn: d.name_bn.trim() || undefined,
    description: d.description.trim() || undefined,
    category_id: d.category_id || undefined,
    type: d.type,
    uom: d.uom.trim() || 'pcs',
    list_price_minor: moneyMinor(d.list_price) ?? 0,
    cost_minor: moneyMinor(d.cost) ?? undefined,
    // no currency: the server prices a new product in the workspace's currency (BUG-0490)
    tax_rate_bp: percentBp(d.tax_percent) ?? 0,
    barcode: d.barcode.trim() || undefined,
    tracking: d.tracking,
    images: d.images.length ? d.images : undefined,
    codes: d.codes.length ? d.codes.map(normalizeCode) : undefined,
    is_seasonal: d.is_seasonal,
    active_months: d.is_seasonal ? normalizeMonths(d.active_months) : undefined,
    off_season_behavior: d.is_seasonal ? d.off_season_behavior : undefined,
    off_season_price_minor: d.is_seasonal ? (moneyMinor(d.off_season_price) ?? undefined) : undefined,
  }
  const attrs = cleanAttributes(d.attributes)
  if (Object.keys(attrs).length) input.attributes = attrs
  const variants = variantMatrix(d.sizes, d.colours)
  if (variants.length) input.variants = variants
  return input
}

function sameList<T>(a: readonly T[], b: readonly T[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i])
}

/** Only the fields that changed, plus the version for optimistic locking. */
export function draftToPatch(d: ProductDraft, base: Product, applyToVariants = true): ProductPatch {
  const before = draftFromProduct(base)
  const patch: ProductPatch = { version: base.version }
  if (d.sku.trim() !== before.sku) patch.sku = d.sku.trim()
  if (d.name.trim() !== before.name) patch.name = d.name.trim()
  if (d.name_bn.trim() !== before.name_bn) patch.name_bn = d.name_bn.trim()
  if (d.description.trim() !== before.description) patch.description = d.description.trim()
  if (d.category_id !== before.category_id) {
    if (d.category_id) patch.category_id = d.category_id
    else patch.clear_category = true
  }
  if (d.type !== before.type) patch.type = d.type
  if (d.uom.trim() !== before.uom) patch.uom = d.uom.trim()
  const lp = moneyMinor(d.list_price) ?? 0
  if (lp !== base.list_price_minor) patch.list_price_minor = lp
  const tax = percentBp(d.tax_percent) ?? 0
  if (tax !== (base.tax_rate_bp ?? 0)) patch.tax_rate_bp = tax
  if (d.barcode.trim() !== before.barcode) patch.barcode = d.barcode.trim()
  if (d.tracking !== before.tracking) patch.tracking = d.tracking
  if (!sameList(d.images, before.images)) patch.images = d.images
  const codes = d.codes.map(normalizeCode)
  if (!sameList(codes, before.codes)) patch.codes = codes
  if (d.is_seasonal !== before.is_seasonal) patch.is_seasonal = d.is_seasonal
  const months = normalizeMonths(d.active_months)
  if (!sameList(months, before.active_months)) patch.active_months = months
  if (d.off_season_behavior !== before.off_season_behavior) patch.off_season_behavior = d.off_season_behavior
  const off = moneyMinor(d.off_season_price)
  if (off !== base.off_season_price_minor) {
    if (off === null) patch.clear_off_season_price = true
    else patch.off_season_price_minor = off
  }
  const attrs = cleanAttributes(d.attributes)
  const beforeAttrs = cleanAttributes(before.attributes)
  if (JSON.stringify(attrs) !== JSON.stringify(beforeAttrs)) patch.attributes = attrs
  if (base.variant_count > 0) patch.apply_to_variants = applyToVariants
  return patch
}

/** True when the patch carries anything beyond version / apply_to_variants. */
export function patchHasChanges(p: ProductPatch): boolean {
  return Object.keys(p).some((k) => k !== 'version' && k !== 'apply_to_variants')
}

/** Changes that propagate to variants (the editor asks whether to apply them). */
export function propagatingChange(p: ProductPatch): boolean {
  return ['is_seasonal', 'active_months', 'off_season_behavior', 'off_season_price_minor', 'clear_off_season_price', 'category_id', 'clear_category', 'type', 'list_price_minor'].some(
    (k) => k in p,
  )
}
