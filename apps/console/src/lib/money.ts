/**
 * Money typed by a person, in the currency of the record or the workspace (BUG-1024: stock and sales inputs carried a
 * fixed ৳ and parsed every amount as taka, so an Australian workspace's AUD products were edited "in taka" and a
 * zero-decimal currency such as JPY was read with two decimals). Amounts are typed in major units ("1,450", "12.50")
 * and sent as integer minor units of that currency, never floats (contract §5).
 */
import { currencySymbol, minorExponent, parseMoneyInput } from '@owletly/ui'

/** The mark beside a money input or in a label: ৳, A$, $, ¥, or the ISO code when no symbol is known ("MYR"). */
export function currencyMark(currency: string): string {
  return currencySymbol(currency).trim()
}

/**
 * A typed major-unit amount ("1,450", "1450.50", "৳ 70", "A$12.50", Bengali digits) → integer minor units of `currency`
 * (two decimals for taka and dollars, none for yen), or null when it is empty, negative or not an amount.
 */
export function parseAmount(input: string, currency: string): number | null {
  const s = input.split(currencyMark(currency)).join('').trim()
  if (!s) return null
  const v = parseMoneyInput(s, currency)
  return v === null || v < 0n ? null : Number(v)
}

/** Integer minor units → editable major-unit text ("1450", "1450.50"; "1450" in JPY), '' for none. */
export function amountText(minor: number | null | undefined, currency: string): string {
  if (minor === null || minor === undefined || !Number.isFinite(minor)) return ''
  const exp = minorExponent(currency)
  const abs = Math.abs(Math.round(minor))
  const base = 10 ** exp
  const whole = Math.trunc(abs / base)
  const frac = abs % base
  const text = frac ? `${whole}.${String(frac).padStart(exp, '0')}` : String(whole)
  return minor < 0 ? `-${text}` : text
}

/** How to type an amount, for a field's error: "like 1450 or 1,450.50" ("like 1450 or 1,450" in a currency without decimals). */
export function amountExample(currency: string, whole = 1450): string {
  const exp = minorExponent(currency)
  const grouped = whole.toLocaleString('en-US')
  const other = exp > 0 ? `${grouped}.${'5'.padEnd(exp, '0')}` : grouped
  return other === String(whole) ? `like ${whole}` : `like ${whole} or ${other}`
}
