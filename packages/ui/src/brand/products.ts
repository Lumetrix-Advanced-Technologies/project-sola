import {
  BookOpenCheck,
  Gauge,
  GraduationCap,
  Glasses,
  MessagesSquare,
  Radio,
  Sparkles,
  type LucideIcon,
} from 'lucide-react'

/**
 * The owletly family (D-661, D-662). `platform` is the owletly parent (identity, payments, billing) and `ops` the
 * owletly ops control plane; the five products are owlERP, owlKEEPER, owlLIVE, owlEDU and owlXR.
 */
export type FamilyProductId = 'erp' | 'keeper' | 'live' | 'edu' | 'xr'
/** The canonical ids: the owletly parent, the five products, owletly ops. `ProductInfo.id` is always one of these. */
export type BrandProductId = 'platform' | FamilyProductId | 'ops'

/**
 * pre-rebrand product ids. Kept as aliases so existing code keeps compiling while the apps move to the family ids:
 * each resolves to the family product that now owns that module (books, stock, shield, pulse → owlERP; closer and
 * play → owlKEEPER; try → owlXR). Prefer the family ids in new code.
 */
export type LegacyProductId = 'books' | 'stock' | 'shield' | 'pulse' | 'closer' | 'play' | 'try'

/** Every id the brand API accepts (canonical or legacy alias). */
export type ProductId = BrandProductId | LegacyProductId

export interface ProductInfo {
  id: BrandProductId
  /** Display name in running text (founders B-01, 2026-12-07): "Owletly", "owlERP", "Owletly ops"; the logo stays the wordmark. */
  name: string
  /** The coloured part after "owl" ("ERP"), "" for the parent, "ops" for owletly ops. */
  word: string
  /** Master colour: owl face and wordmark suffix. Fails 4.5:1 as small text for some products — use `text`. */
  color: string
  /** Text-safe on every light surface (≥ 4.6:1). */
  text: string
  /** Owl face / suffix / text on dark surfaces (≥ 4.6:1). */
  onDark: string
  tagline: string
  taglineBn: string
  icon: LucideIcon
  /** Technical module ids in this product (contract §1, D-662). */
  modules: readonly string[]
}

const family: Record<BrandProductId, ProductInfo> = {
  platform: {
    id: 'platform',
    name: 'Owletly',
    word: '',
    color: '#239588',
    text: '#19756B',
    onDark: '#4BB5A7',
    tagline: 'Business dashboard for shop owners',
    taglineBn: 'দোকান মালিকদের ব্যবসার ড্যাশবোর্ড',
    icon: Sparkles,
    modules: ['identity', 'payments', 'billing'],
  },
  erp: {
    id: 'erp',
    name: 'owlERP',
    word: 'ERP',
    color: '#228041',
    text: '#1F783D',
    onDark: '#5EB774',
    tagline: 'Business, stock and accounts',
    taglineBn: 'ব্যবসা, স্টক ও হিসাব',
    icon: BookOpenCheck,
    modules: ['books', 'stock', 'shield', 'pulse'],
  },
  keeper: {
    id: 'keeper',
    name: 'owlKEEPER',
    word: 'KEEPER',
    color: '#239588',
    text: '#19756B',
    onDark: '#4BB5A7',
    tagline: 'AI sales agent',
    taglineBn: 'এআই সেলস এজেন্ট',
    icon: MessagesSquare,
    modules: ['crm', 'sales', 'closer', 'checkout', 'play'],
  },
  live: {
    id: 'live',
    name: 'owlLIVE',
    word: 'LIVE',
    color: '#2450D3',
    text: '#2450D3',
    onDark: '#79A2FF',
    tagline: 'Live selling',
    taglineBn: 'লাইভ সেলিং',
    icon: Radio,
    modules: ['live'],
  },
  edu: {
    id: 'edu',
    name: 'owlEDU',
    word: 'EDU',
    color: '#1D85C4',
    text: '#166EA4',
    onDark: '#4DACED',
    tagline: 'Learning',
    taglineBn: 'শেখা',
    icon: GraduationCap,
    modules: ['edu'],
  },
  xr: {
    id: 'xr',
    name: 'owlXR',
    word: 'XR',
    color: '#7A3EDB',
    text: '#7A3EDB',
    onDark: '#B193FE',
    tagline: 'AR try-on and 3D',
    taglineBn: 'এআর ট্রাই-অন ও থ্রিডি',
    icon: Glasses,
    modules: ['try'],
  },
  ops: {
    id: 'ops',
    name: 'Owletly ops',
    word: 'ops',
    color: '#239588',
    text: '#19756B',
    onDark: '#4BB5A7',
    tagline: 'Operations control plane',
    taglineBn: 'অপারেশনস কন্ট্রোল প্লেন',
    icon: Gauge,
    modules: ['ops'],
  },
}

/** Legacy id → family product (D-662). */
export const LEGACY_PRODUCT: Record<LegacyProductId, FamilyProductId> = {
  books: 'erp',
  stock: 'erp',
  shield: 'erp',
  pulse: 'erp',
  closer: 'keeper',
  play: 'keeper',
  try: 'xr',
}

/**
 * Every product by id. Legacy ids point at the same object as their family product, so
 * `PRODUCTS.closer === PRODUCTS.keeper` and `PRODUCTS.books.name === 'owlERP'`.
 */
export const PRODUCTS: Readonly<Record<ProductId, ProductInfo>> = {
  ...family,
  ...(Object.fromEntries(Object.entries(LEGACY_PRODUCT).map(([legacy, id]) => [legacy, family[id]])) as Record<LegacyProductId, ProductInfo>),
}

/** The five products in family order (brand/source/owletly-family.png). Typed wide so `ProductId` lookups work. */
export const PRODUCT_ORDER: ProductId[] = ['erp', 'keeper', 'live', 'edu', 'xr']

/**
 * Technical module id → brand product (contract §1, D-662). Module ids are internal and unchanged (D-664).
 */
export const MODULE_PRODUCT: Record<string, BrandProductId> = {
  identity: 'platform',
  payments: 'platform',
  billing: 'platform',
  ops: 'ops',
  books: 'erp',
  stock: 'erp',
  shield: 'erp',
  pulse: 'erp',
  pos: 'erp', // owlERP POS (public beta B3/B4)
  crm: 'keeper',
  sales: 'keeper',
  closer: 'keeper',
  checkout: 'keeper',
  play: 'keeper',
  pilot: 'keeper', // the owlKEEPER autopilot (public beta track C)
  live: 'live',
  edu: 'edu',
  try: 'xr',
}

export function productOf(moduleId: string): ProductInfo {
  return family[MODULE_PRODUCT[moduleId] ?? 'platform']
}

/** True for family ids and for the legacy aliases (both are valid `PRODUCTS` keys and `<Wordmark product>`). */
export function isProductId(v: string): v is ProductId {
  return Object.prototype.hasOwnProperty.call(PRODUCTS, v)
}

/** Resolve any accepted id (family or legacy) to its family id. */
export function resolveProduct(id: ProductId): BrandProductId {
  return PRODUCTS[id].id
}

export function isFamilyProduct(id: string): id is FamilyProductId {
  return id === 'erp' || id === 'keeper' || id === 'live' || id === 'edu' || id === 'xr'
}

/**
 * CSS colour of a product's owl face / wordmark suffix, theme aware: the master on light surfaces, the on-dark
 * variant on ink (`--color-p-<id>-mark` in tokens.css). The parent and ops use the owl teal.
 */
export function markColor(id: ProductId): string {
  const p = PRODUCTS[id]
  if (p.id === 'platform' || p.id === 'ops') return 'var(--color-owl, #239588)'
  return `var(--color-p-${p.id}-mark, ${p.color})`
}
