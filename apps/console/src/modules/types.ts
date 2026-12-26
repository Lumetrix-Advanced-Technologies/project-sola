import type { LucideIcon } from 'lucide-react'
import type { RouteObject } from 'react-router'

/** Technical module ids shown in the merchant console (contract §1, D-662). identity/ops live elsewhere. Internal (D-664). */
export type ConsoleModuleId =
  | 'books'
  | 'stock'
  | 'pos'
  | 'closer'
  | 'crm'
  | 'sales'
  | 'checkout'
  | 'shield'
  | 'live'
  | 'pulse'
  | 'try'
  | 'play'
  | 'edu'
  | 'payments'
  | 'billing'
  | 'connect'
  | 'developer'
  | 'pilot'

export interface ConsoleNavItem {
  /** Absolute path, e.g. "/books" or "/books/journals". */
  to: string
  label: string
  icon: LucideIcon
  /** Extra words for the command palette ("ledger", "vat"). */
  keywords?: string[]
  /** Reachable from the command palette but not listed in the sidebar. */
  paletteOnly?: boolean
}

/**
 * What a module contributes to the console. Each module team owns `src/modules/<id>/` and exports one
 * of these as the default export of `routes.tsx`; the shell (sidebar, palette, router) reads it, so
 * adding pages never needs a shell change.
 */
export interface ConsoleModule {
  id: ConsoleModuleId
  /** Sidebar entries, in order. The owletly product group (and colour) comes from the module id (MODULE_PRODUCT). */
  nav: ConsoleNavItem[]
  /**
   * Routes mounted inside the signed-in shell. Use absolute-looking paths without the leading slash
   * ("books", "books/journals/:id") and `lazy` so each module ships in its own chunk.
   */
  routes: RouteObject[]
  /** Order inside the product group (owlKEEPER: inbox, crm, sales, checkout, play). Default 0. */
  order?: number
}

export function defineModule(m: ConsoleModule): ConsoleModule {
  return m
}
