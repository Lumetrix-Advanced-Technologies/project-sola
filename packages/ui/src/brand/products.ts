import {
  Activity,
  BookOpen,
  Gauge,
  Gift,
  Glasses,
  MessagesSquare,
  Package,
  Radio,
  ShieldCheck,
  Sun,
  type LucideIcon,
} from 'lucide-react'

/** Brand products (contract §1). `platform` = the parent "sola" mark. */
export type ProductId = 'platform' | 'books' | 'stock' | 'closer' | 'shield' | 'live' | 'pulse' | 'try' | 'play' | 'ops'

export interface ProductInfo {
  id: ProductId
  /** Display name, lowercase like the wordmark: "sola books" */
  name: string
  /** The product word after "sola" ("books"), empty for platform */
  word: string
  color: string
  tagline: string
  icon: LucideIcon
}

export const PRODUCTS: Record<ProductId, ProductInfo> = {
  platform: { id: 'platform', name: 'sola', word: '', color: '#F26B0F', tagline: 'Business operating system', icon: Sun },
  books: { id: 'books', name: 'sola books', word: 'books', color: '#0E8C7E', tagline: 'ERP and accounts', icon: BookOpen },
  stock: { id: 'stock', name: 'sola stock', word: 'stock', color: '#4D7C0F', tagline: 'Inventory and purchasing', icon: Package },
  closer: { id: 'closer', name: 'sola closer', word: 'closer', color: '#F26B0F', tagline: 'AI sales agent', icon: MessagesSquare },
  shield: { id: 'shield', name: 'sola shield', word: 'shield', color: '#2563EB', tagline: 'COD fraud protection', icon: ShieldCheck },
  live: { id: 'live', name: 'sola live', word: 'live', color: '#D9363E', tagline: 'Live selling', icon: Radio },
  pulse: { id: 'pulse', name: 'sola pulse', word: 'pulse', color: '#BE185D', tagline: 'Ads and profit', icon: Activity },
  try: { id: 'try', name: 'sola try', word: 'try', color: '#6E56CF', tagline: 'AR try-on', icon: Glasses },
  play: { id: 'play', name: 'sola play', word: 'play', color: '#CA8A04', tagline: 'In-chat games', icon: Gift },
  ops: { id: 'ops', name: 'sola ops', word: 'ops', color: '#F26B0F', tagline: 'Operations control plane', icon: Gauge },
}

/** Product order used in navigation and pickers. */
export const PRODUCT_ORDER: ProductId[] = ['books', 'stock', 'closer', 'shield', 'live', 'pulse', 'try', 'play']

/**
 * Technical module id → brand product (contract §1).
 * identity/ops → platform/ops; crm/sales/closer/checkout → closer.
 */
export const MODULE_PRODUCT: Record<string, ProductId> = {
  identity: 'platform',
  ops: 'ops',
  books: 'books',
  stock: 'stock',
  crm: 'closer',
  sales: 'closer',
  closer: 'closer',
  checkout: 'closer',
  shield: 'shield',
  live: 'live',
  pulse: 'pulse',
  try: 'try',
  play: 'play',
}

export function productOf(moduleId: string): ProductInfo {
  return PRODUCTS[MODULE_PRODUCT[moduleId] ?? 'platform']
}

export function isProductId(v: string): v is ProductId {
  return v in PRODUCTS
}
