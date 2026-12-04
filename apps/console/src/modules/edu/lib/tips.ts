import type { EduProduct } from '@owletly/sdk/modules/edu'

export interface TipPlace {
  product: EduProduct
  /** Screen id the academy tags lessons with (kb/architecture/modules/edu.md §3). */
  context: string
}

/**
 * The console screens that show one contextual "Learn" tip: the landing page of each product area and a few key
 * lists. Detail pages, editors and the academy itself never do (a tip there would interrupt the task at hand).
 * Exact paths only, so `/sales/orders/123` shows nothing while `/sales/orders` does.
 */
export const TIP_PLACES: Readonly<Record<string, TipPlace>> = {
  // owlERP
  '/books': { product: 'erp', context: 'books' },
  '/books/invoices': { product: 'erp', context: 'invoices' },
  '/books/taxes': { product: 'erp', context: 'vat' },
  '/books/payments': { product: 'erp', context: 'payments' },
  '/stock/products': { product: 'erp', context: 'products' },
  '/stock/inventory': { product: 'erp', context: 'stock' },
  '/stock/purchase-orders': { product: 'erp', context: 'purchases' },
  '/stock/price-events': { product: 'erp', context: 'pricing' },
  '/shield': { product: 'erp', context: 'shield' },
  '/shield/dispatch': { product: 'erp', context: 'dispatch' },
  '/pulse': { product: 'erp', context: 'pulse' },
  '/pulse/campaigns': { product: 'erp', context: 'ads' },
  // owlKEEPER
  // (not on the inbox itself: it is a full-height workspace and a bar above it would push the composer down)
  '/closer/try': { product: 'keeper', context: 'inbox' },
  '/closer/broadcasts': { product: 'keeper', context: 'channels' },
  '/crm': { product: 'keeper', context: 'crm' },
  '/sales': { product: 'keeper', context: 'orders' },
  '/sales/orders': { product: 'keeper', context: 'orders' },
  '/checkout': { product: 'keeper', context: 'checkout' },
  '/play': { product: 'keeper', context: 'play' },
  // owlLIVE, owlXR
  '/live': { product: 'live', context: 'live' },
  '/try': { product: 'xr', context: 'try' },
  // owletly parent
  '/payments': { product: 'payments', context: 'payments' },
  '/settings': { product: 'owletly', context: 'settings' },
}

/** The tip place for a pathname (trailing slash ignored), or null when this screen shows no tip. */
export function tipPlaceFor(pathname: string): TipPlace | null {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  return TIP_PLACES[path] ?? null
}
