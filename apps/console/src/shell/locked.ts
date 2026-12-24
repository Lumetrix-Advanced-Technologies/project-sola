import type { MeModule } from '@owletly/sdk'
import type { ConsoleModule } from '../modules/types'

/**
 * Module entitlements in the nav (P2b; billing.md §3.11.4). The server is the authority: `/v1/identity/me` lists every
 * module with its enablement for the workspace, and billing switches governed modules on and off with the plan's
 * modules (flag `billing.enforce_entitlements`; owlEDU's free switch always). A module the workspace does not have is
 * LOCKED: its sidebar entry carries a lock and its pages show what it unlocks and how to add it, instead of failing.
 */

/** Never locked: the owner must always reach billing to add modules or pay. */
const NEVER_LOCKED = new Set(['billing'])

/** Module ids the workspace has switched off (from /me; empty while /me loads, so nothing flickers locked). */
export function lockedModules(modules: readonly Pick<MeModule, 'id' | 'enabled'>[] | undefined): Set<string> {
  const out = new Set<string>()
  for (const m of modules ?? []) if (!m.enabled && !NEVER_LOCKED.has(m.id)) out.add(m.id)
  return out
}

/** The console module a path belongs to, by its first segment ("/apps/connections/1" → connect). */
export function moduleOfPath(pathname: string, modules: readonly ConsoleModule[]): string | null {
  const seg = pathname.replace(/^\/+/, '').split('/')[0] ?? ''
  if (!seg) return null
  for (const m of modules) {
    if (m.routes.some((r) => (r.path ?? '').split('/')[0] === seg)) return m.id
  }
  return null
}

export interface Unlocks {
  /** The catalogue module that switches it on (`/billing/modules?add=<code>`); `base` = always included. */
  code: string
  title: string
  points: string[]
  free?: boolean
}

/** What each module unlocks, in the merchant's words (the catalogue's own description is added when readable). */
export const UNLOCKS: Record<string, Unlocks> = {
  checkout: {
    code: 'checkout',
    title: 'Checkout pages and payment links',
    points: ['Checkout pages and payment links for any order', 'Advance fees into your own bKash, Nagad or card account', 'Shoppers pay you directly; Owletly never holds the money'],
  },
  closer: {
    code: 'closer',
    title: 'One inbox with an AI sales agent',
    points: ['Messenger, Instagram and WhatsApp in one inbox', 'An AI agent that answers, quotes and closes orders', 'Broadcasts to customers who opted in'],
  },
  shield: {
    code: 'shield',
    title: 'Safer cash on delivery',
    points: ['A risk score for every cash-on-delivery order', 'Order verification before you ship', 'Courier booking from one dispatch list'],
  },
  connect: {
    code: 'connect',
    title: 'Every sales channel from one stock',
    points: ['Shopify, WooCommerce, Daraz, Amazon and Meta catalogs', 'One stock count and one order list for every channel', 'Channel money and fees in your books'],
  },
  pulse: {
    code: 'pulse',
    title: 'Profit you can see',
    points: ['Profit per order, product and channel', 'Campaign and funnel reports', 'Daily insights'],
  },
  live: {
    code: 'live',
    title: 'Live selling',
    points: ['Comment-to-order during a live video', 'Live codes and claims', 'Orders straight into your order list'],
  },
  play: {
    code: 'play',
    title: 'Vouchers and games',
    points: ['Vouchers and discount codes', 'Spin-to-win and loyalty games', 'Campaigns that bring customers back'],
  },
  try: {
    code: 'try',
    title: '3D and AR try-on',
    points: ['3D, 360° and AR views of your products', 'Try-on links to share in chat', 'See which products get tried and bought'],
  },
  edu: {
    code: 'edu',
    title: 'owlEDU Academy',
    points: ['Short lessons on running the shop with Owletly', 'Quizzes that check each lesson', 'Owners see their team’s progress'],
    free: true,
  },
  pos: {
    code: 'pos',
    title: 'Point of sale at the counter',
    points: ['Counter sales per branch, on a phone, tablet or Chrome', 'Keeps selling offline and syncs when the shop is back online', 'Cash sessions, receipts with the VAT split and returns'],
  },
}

/** Base modules (books, stock, CRM, sales, payments) are in every plan: when one is off, Owletly's team switched it off. */
export function unlocksOf(moduleId: string): Unlocks {
  return UNLOCKS[moduleId] ?? { code: 'base', title: 'Part of the Owletly base', points: ['Included in every plan'] }
}
