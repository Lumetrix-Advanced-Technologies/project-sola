import type { Capability, Connection, Platform, PlatformView } from '@owletly/sdk/modules/connect'
import type { MetaConnectStatus } from '@owletly/sdk/modules/connectMeta'

/**
 * How each platform is presented in Apps & channels. The API (`GET /v1/connect/platforms`) is the source of truth for
 * what a platform can do and whether it can be connected; this file only adds the words and the monogram tile.
 * Monograms are plain letters on a colour (never a platform's logo), so nothing here imitates a brand.
 */

/** Everything the gallery shows: the eight commerce platforms and the two Meta chat channels. */
export type ChannelKey = Platform | 'facebook' | 'instagram' | 'whatsapp'

export interface PlatformInfo {
  key: ChannelKey
  /** Short name for cards ("Google Merchant"); the API's `name` is used where it exists. */
  short: string
  /** Two letters on the tile. */
  monogram: string
  /** Tile colours (decorative: the name is always written next to it). */
  bg: string
  fg: string
  /** One line: what the owner gets from connecting it. */
  pitch: string
  /** Gallery section. */
  group: 'stores' | 'marketplaces' | 'catalogs' | 'chat' | 'sourcing'
}

export const PLATFORM_INFO: Record<ChannelKey, PlatformInfo> = {
  shopify: {
    key: 'shopify',
    short: 'Shopify',
    monogram: 'Sh',
    bg: '#2F6B2A',
    fg: '#FFFFFF',
    pitch: 'Your Shopify store’s orders land in Owletly, and Owletly keeps its stock right.',
    group: 'stores',
  },
  woocommerce: {
    key: 'woocommerce',
    short: 'WooCommerce',
    monogram: 'Wo',
    bg: '#6B3FA0',
    fg: '#FFFFFF',
    pitch: 'Your WordPress shop’s orders and stock, run from Owletly.',
    group: 'stores',
  },
  daraz: {
    key: 'daraz',
    short: 'Daraz',
    monogram: 'Da',
    bg: '#C2410C',
    fg: '#FFFFFF',
    pitch: 'Sell on Daraz from one stock pool; Owletly records Daraz’s payouts.',
    group: 'marketplaces',
  },
  amazon: {
    key: 'amazon',
    short: 'Amazon',
    monogram: 'Am',
    bg: '#232F3E',
    fg: '#FFB547',
    pitch: 'List existing Amazon products as offers; FBA stock stays Amazon’s.',
    group: 'marketplaces',
  },
  whop: {
    key: 'whop',
    short: 'Whop',
    monogram: 'Wh',
    bg: '#B9381A',
    fg: '#FFFFFF',
    pitch: 'Digital products and memberships sold on Whop, booked in Owletly.',
    group: 'marketplaces',
  },
  google_merchant: {
    key: 'google_merchant',
    short: 'Google Merchant',
    monogram: 'Go',
    bg: '#1A56C4',
    fg: '#FFFFFF',
    pitch: 'Show your products on Google; buyers land on your own Owletly checkout.',
    group: 'catalogs',
  },
  meta_catalog: {
    key: 'meta_catalog',
    short: 'Meta catalog',
    monogram: 'Mc',
    bg: '#0B57D0',
    fg: '#FFFFFF',
    pitch: 'Your products in Facebook and Instagram Shops, linked to your Owletly checkout.',
    group: 'catalogs',
  },
  aliexpress: {
    key: 'aliexpress',
    short: 'AliExpress',
    monogram: 'Ae',
    bg: '#B91C1C',
    fg: '#FFFFFF',
    pitch: 'Find supplier products and place dropship orders you approve one by one.',
    group: 'sourcing',
  },
  facebook: {
    key: 'facebook',
    short: 'Facebook & Instagram',
    monogram: 'Fb',
    bg: '#0B57D0',
    fg: '#FFFFFF',
    pitch: 'Messenger, Instagram DMs and comments in your owlKEEPER inbox, answered by your AI agent.',
    group: 'chat',
  },
  instagram: {
    key: 'instagram',
    short: 'Instagram',
    monogram: 'Ig',
    bg: '#A3266E',
    fg: '#FFFFFF',
    pitch: 'Instagram DMs and comments in your owlKEEPER inbox, through the Facebook page it is linked to.',
    group: 'chat',
  },
  whatsapp: {
    key: 'whatsapp',
    short: 'WhatsApp',
    monogram: 'Wa',
    bg: '#0F7A3D',
    fg: '#FFFFFF',
    pitch: 'Your WhatsApp Business number in the owlKEEPER inbox, with broadcasts.',
    group: 'chat',
  },
}

/** Gallery order inside each section. */
export const PLATFORM_ORDER: Platform[] = ['shopify', 'woocommerce', 'daraz', 'amazon', 'whop', 'google_merchant', 'meta_catalog', 'aliexpress']

export const GROUPS: { id: PlatformInfo['group']; title: string; blurb: string }[] = [
  { id: 'stores', title: 'Your own online store', blurb: 'Orders come in, stock goes out, tracking goes back.' },
  { id: 'marketplaces', title: 'Marketplaces', blurb: 'The marketplace collects the money; Owletly records it and its payouts.' },
  { id: 'catalogs', title: 'Product catalogs and ads', blurb: 'Your products where buyers search and scroll, linked to your own checkout.' },
  { id: 'chat', title: 'Chat channels', blurb: 'Customer chats in your owlKEEPER inbox. One click, no tokens to copy.' },
  { id: 'sourcing', title: 'Sourcing', blurb: 'Products from suppliers, shipped straight to your buyer.' },
]

export function infoOf(key: string): PlatformInfo {
  return (
    PLATFORM_INFO[key as ChannelKey] ?? {
      key: key as ChannelKey,
      short: key,
      monogram: key.slice(0, 2).replace(/^./, (c) => c.toUpperCase()),
      bg: '#415F62',
      fg: '#FFFFFF',
      pitch: '',
      group: 'stores',
    }
  )
}

/** What a capability means for the owner, in plain words. */
export const CAPABILITY_WORDS: Record<Capability, string> = {
  'orders.read': 'Imports orders',
  'inventory.write': 'Keeps stock in sync',
  'inventory.read': 'Reads channel stock',
  'catalog.write': 'Publishes your products',
  'catalog.read': 'Links your listings',
  'fulfillment.write': 'Sends tracking back',
  'payouts.read': 'Records payouts',
  'customers.read': 'Adds buyers to your CRM',
  messages: 'Customer chats',
  sourcing: 'Supplier products and dropship orders',
}

/** Most useful first; a card shows the first few. */
const CAPABILITY_ORDER: Capability[] = [
  'orders.read',
  'inventory.write',
  'catalog.write',
  'catalog.read',
  'payouts.read',
  'fulfillment.write',
  'customers.read',
  'inventory.read',
  'messages',
  'sourcing',
]

export function capabilityWords(caps: readonly Capability[]): string[] {
  const set = new Set(caps)
  // "Links your listings" adds nothing next to "Publishes your products"; "Reads channel stock" nothing next to sync
  if (set.has('catalog.write')) set.delete('catalog.read')
  if (set.has('inventory.write')) set.delete('inventory.read')
  return CAPABILITY_ORDER.filter((c) => set.has(c)).map((c) => CAPABILITY_WORDS[c])
}

/** Money words: who collects the buyer's money on this channel (owletly never does, D-587). */
export function moneyLine(p: Pick<PlatformView, 'collects_payment' | 'fees_at_payment' | 'kind' | 'landing_link'>): string | null {
  if (p.kind === 'sourcing') return 'You pay the supplier in your own AliExpress account; Owletly never moves money.'
  if (p.landing_link) return 'Buyers pay on your own Owletly checkout, straight to your account.'
  if (p.collects_payment) {
    return p.fees_at_payment
      ? 'The channel collects the money and keeps its fee; Owletly records both and the payouts.'
      : 'The channel collects the money; Owletly records it and books each payout to your bank.'
  }
  return 'You collect the money (your gateway or cash on delivery); Owletly records it.'
}

/**
 * Sales tax a channel collects and pays itself as the marketplace facilitator (Amazon US, UK, EU): imported outside the
 * order's amounts (sales `source.marketplace.channel_remitted_tax_minor`, order link `channel_remitted_tax_minor`) and
 * never booked as the shop's tax. `orders`: the Orders tab, which shows each order's amount under its total. null for
 * channels whose tax stays the merchant's.
 */
export function remittedTaxNote(platform: string, where: 'orders' | 'money' = 'money'): string | null {
  if (platform !== 'amazon') return null
  if (where === 'orders')
    return 'Sales tax Amazon charges as marketplace facilitator is shown under each order’s total: Amazon collects and pays it, so it is not in these totals or your tax.'
  return 'Amazon collects and pays the sales tax it charges as marketplace facilitator: it is not in these totals or your tax, and each order’s page shows it.'
}

/** The platform's own gate in the owner's words: internal gate ids ("F-1") are dropped. */
export function gateText(gate: string | undefined): string {
  const g = (gate ?? '').replace(/\s*\(F-\d+\)/g, '').replace(/\s+/g, ' ').trim()
  return g || 'the platform’s app review'
}

/**
 * The platform's go-live gate in one honest line. In simulator mode nothing real is touched; in live mode a gate the
 * team has not cleared yet keeps the platform unavailable.
 */
export function gateLine(p: Pick<PlatformView, 'mode' | 'live_gate' | 'live_available' | 'reason' | 'enabled'>): string {
  if (p.reason === 'disabled_by_operations' || !p.enabled) return 'Switched off by the Owletly team for now. Connections you already have keep their data.'
  const gate = gateText(p.live_gate)
  const none = /^none\b/i.test(gate)
  const extra = none ? gate.replace(/^none\s*/i, '').replace(/^\((.*)\)$/, '$1') : ''
  if (p.mode === 'simulator') {
    return none
      ? `Test mode: a simulated account, nothing real is touched. Live needs no approval${extra ? `; ${extra}` : ''}.`
      : `Test mode: a simulated account, nothing real is touched. Live needs: ${gate}.`
  }
  if (!p.live_available || p.reason === 'live_gate_pending') return `Not available yet. Waiting for: ${gate}.`
  return 'Live: you sign in on the platform itself and approve what Owletly may do.'
}

/** Display name of a connection: the owner's name for it, else the account name, else the platform. */
export function connectionName(c: Pick<Connection, 'display_name' | 'external_account_name' | 'platform_name'>): string {
  return c.display_name || c.external_account_name || c.platform_name
}

/** What the owner types before the consent page, per platform. */
export function shopPrompt(p: Platform): { label: string; placeholder: string; help: string } | null {
  if (p === 'shopify') {
    return {
      label: 'Shopify store',
      placeholder: 'your-store.myshopify.com',
      help: 'Your store name (your-store), its myshopify.com address, or the link of your Shopify admin (admin.shopify.com/store/your-store). Your own domain will not work here.',
    }
  }
  if (p === 'woocommerce') {
    return {
      label: 'Shop address',
      placeholder: 'https://shop.example.com',
      help: 'The address of your WordPress shop, starting with https://.',
    }
  }
  return null
}

/** Client-side check before the API's own (which stays authoritative). Returns an error sentence or null. */
export function validateShop(p: Platform, raw: string): string | null {
  const v = raw.trim()
  if (!v) return p === 'shopify' ? 'Enter your store name or its myshopify.com address.' : 'Enter your shop’s address.'
  if (p === 'woocommerce') {
    if (!/^https:\/\//i.test(v)) return 'The address must start with https:// (WooCommerce hands keys only to secure sites).'
    try {
      const u = new URL(v)
      if (!u.hostname.includes('.')) return 'That does not look like a web address.'
    } catch {
      return 'That does not look like a web address.'
    }
  }
  if (p === 'shopify' && !shopifyShop(v))
    return 'Not a Shopify store: use your store name, its myshopify.com address or your Shopify admin link.'
  return null
}

/**
 * The Shopify store an owner typed, as the API keeps it (`<name>.myshopify.com`), or null: the store name
 * ("my-store"), its address with or without https:// or a path ("my-store.myshopify.com/admin"), or the admin link
 * ("admin.shopify.com/store/my-store/products"). The same rule as the API's (connect `shopifyShop`, BUG-0698), which
 * stays authoritative.
 */
export function shopifyShop(raw: string): string | null {
  const s = raw.trim().toLowerCase().replace(/^https:\/\//, '').replace(/^http:\/\//, '')
  const slash = s.indexOf('/')
  let host = (slash < 0 ? s : s.slice(0, slash)).split('?')[0] ?? ''
  const path = slash < 0 ? '' : s.slice(slash + 1)
  if (host === 'admin.shopify.com' || host === 'www.admin.shopify.com') {
    const parts = path.replace(/^\/+|\/+$/g, '').split('/')
    if (parts.length < 2 || parts[0] !== 'store') return null
    host = parts[1] ?? ''
  }
  host = (host.split('?')[0] ?? '').replace(/\.$/, '')
  if (!host.includes('.')) host += '.myshopify.com'
  return /^[a-z0-9][a-z0-9-]{1,60}\.myshopify\.com$/.test(host) ? host : null
}

/** Meta chat channels' one honest line. */
export function metaGateLine(s: Pick<MetaConnectStatus, 'mode' | 'enabled' | 'app_ready'> | undefined): string {
  if (!s) return 'Checking whether Meta connect is available…'
  if (!s.enabled) return 'Switched off by the Owletly team for now. Pages you already connected keep their conversations.'
  if (s.mode === 'simulator') return 'Test mode: a simulated Meta business, nothing real is touched. Live needs: Meta App Review, Business Verification and Tech Provider status.'
  if (!s.app_ready) return 'Not available yet. Waiting for: Meta App Review, Business Verification and Tech Provider status.'
  return 'Live: you sign in with Facebook in Meta’s own window and choose what Owletly may use.'
}
