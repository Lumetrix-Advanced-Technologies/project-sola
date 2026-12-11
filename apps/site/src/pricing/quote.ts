/**
 * Money on the pricing page. Since pricing v2 (ADR-0027, 2026-12-11) the page shows each product's tiers, the actions
 * and the packs as the catalogue prices them; the v1 module configurator (a pre-computed total per selection) is
 * retired with the module prices. The console's plan picker quotes a selection live (POST /v1/billing/quote with tiers).
 */

const SYMBOL: Record<string, string> = { BDT: 'Tk ', USD: 'US$', AUD: 'A$' }

/** "Tk 6,280", "US$118", "A$29.50", "US$0.04": the market's own grouping for taka (1,49,000), cents only when there are some. */
export function formatPrice(minor: number, currency: string): string {
  const whole = Math.trunc(minor / 100)
  const cents = Math.abs(minor % 100)
  const digits = String(Math.abs(whole))
  const grouped = currency === 'BDT' ? groupIndian(digits) : digits.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  const sym = SYMBOL[currency] ?? `${currency} `
  return `${minor < 0 ? '-' : ''}${sym}${grouped}${cents ? `.${String(cents).padStart(2, '0')}` : ''}`
}

function groupIndian(d: string): string {
  if (d.length <= 3) return d
  const head = d.slice(0, -3).replace(/\B(?=(\d{2})+(?!\d))/g, ',')
  return `${head},${d.slice(-3)}`
}

/**
 * A price below the currency's smallest unit or between two of them, in minor units with a fraction (1.8 → "US$0.018"):
 * up to three decimals of the major unit, trailing zeros dropped but never fewer than two ("US$0.13" stays two).
 */
export function formatFraction(minor: number, currency: string): string {
  const major = Math.round((minor / 100) * 1000) / 1000
  const [whole, dec = ''] = major.toFixed(3).split('.')
  const trimmed = dec.replace(/0+$/, '').padEnd(2, '0')
  const sym = SYMBOL[currency] ?? `${currency} `
  return `${minor < 0 ? '-' : ''}${sym}${whole!.replace('-', '')}.${trimmed}`
}
