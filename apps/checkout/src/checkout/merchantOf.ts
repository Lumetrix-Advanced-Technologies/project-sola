import type { PublicLink, PublicMerchant } from '@owletly/sdk/modules/checkout'
import type { Merchant } from '../components/Shell'
import { accessibleFill } from '../lib/contrast'

/**
 * The seller as the page shows it (D-587): the shop's name, initials and colour from the link, and whether the shop
 * lets the small "Powered by owletly" line show (`show_powered_by`, default on: a payload without it shows it).
 */
export function merchantOf(m: PublicMerchant): Merchant {
  return { name: m.name || '', initials: m.initials, color: m.logo_color, poweredBy: m.show_powered_by !== false }
}

/**
 * The seller of a checkout link's page with the shop's own content for its footer (BUG-0600): its details and
 * published policies, read with this link's token (a used link still reads them).
 */
export function merchantOfLink(link: Pick<PublicLink, 'merchant' | 'site'>, token: string): Merchant {
  const m = merchantOf(link.merchant)
  return link.site ? { ...m, site: { ...link.site, token } } : m
}

/** The seller fields a try-on viewer's or a game's own theme may set for its page. */
export interface MerchantTheme {
  brand_name?: string
  logo_url?: string
  primary?: string
}

/**
 * The seller of a try-on or game page (BUG-0625): the shop as its checkout pages show it (`merchant` in the payload),
 * with the page theme's own shop name, https logo and colour on top. "Powered by owletly" follows the shop's
 * `show_powered_by`, so it shows on every plan unless a paid plan turned it off, and also when the payload does not
 * carry the merchant (an older server). null when nothing names the seller (an empty header corner).
 */
export function themedMerchant(m: PublicMerchant | undefined, theme: MerchantTheme): Merchant | null {
  const shop: Merchant = m ? merchantOf(m) : { name: '', poweredBy: true }
  const brand = theme.brand_name?.trim()
  const name = brand || shop.name
  if (!name) return null
  return {
    name,
    // the shop's initials belong to the shop's name; a theme name gets its own (Shell derives them)
    initials: brand ? undefined : shop.initials,
    // a theme colour is the page's (the avatar takes it only when a label reaches AA on it); else the shop's colour
    color: theme.primary ? (accessibleFill(theme.primary) ? theme.primary : undefined) : shop.color || undefined,
    logoUrl: theme.logo_url?.startsWith('https://') ? theme.logo_url : undefined,
    poweredBy: shop.poweredBy,
  }
}
