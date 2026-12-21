import type { PublicMerchant } from '@owletly/sdk/modules/checkout'
import type { Merchant } from '../components/Shell'

/**
 * The seller as the page shows it (D-587): the shop's name, initials and colour from the link, and whether the shop
 * lets the small "Powered by owletly" line show (`show_powered_by`, default on: a payload without it shows it).
 */
export function merchantOf(m: PublicMerchant): Merchant {
  return { name: m.name || '', initials: m.initials, color: m.logo_color, poweredBy: m.show_powered_by !== false }
}
