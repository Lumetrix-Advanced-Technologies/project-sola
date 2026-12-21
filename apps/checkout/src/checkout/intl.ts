import type { CountryRules, DeliveryMethod, PublicLink, PublicStatus, QuoteRequest, SubmitAddress } from '@owletly/sdk/modules/checkout'
import type { CheckoutCopy } from './copy'
import type { FieldIssue, FieldKey, FormErrors, FormState } from './form'

/**
 * International checkout (BUG-0490, founders' default of 2026-12-18): outside Bangladesh the page asks for an
 * international address — country, two address lines, city, state / region, postcode — checked against the rules the
 * server sends per country the shop ships to (`address_form.countries`; Australia: its states and a 4-digit postcode),
 * with an optional phone, and prices the shop's own shipping (`shipping`: a flat rate per order, or pickup) instead of
 * Bangladesh's districts and Dhaka zones. Plain data, no React; the server checks everything again.
 */

/** The page asks for an international address (the workspace is outside Bangladesh). */
export function isInternational(link: Pick<PublicLink, 'address_form'>): boolean {
  return link.address_form?.model === 'international'
}

/** The international fields of the form state, as the page opens. A draft-order link keeps its method. */
export function intlInitial(link: Pick<PublicLink, 'address_form' | 'shipping'>): Pick<FormState, 'country' | 'line2' | 'city' | 'region' | 'postcode' | 'delivery'> {
  return { country: link.address_form?.country ?? '', line2: '', city: '', region: '', postcode: '', delivery: link.shipping?.method ?? 'ship' }
}

/** The rules of a country the shop ships to (the server's), or generic ones for a country it does not list. */
export function countryRules(link: Pick<PublicLink, 'address_form'>, country: string): CountryRules {
  const found = link.address_form?.countries?.find((c) => c.country === country)
  return (
    found ?? {
      country,
      known: false,
      city_label: 'City',
      region_label: 'State / province / region',
      region_required: false,
      postcode_label: 'Postcode / ZIP',
      postcode_required: false,
    }
  )
}

/** Whether the page asks for (and sends) an address: not for pickup, not when the saved one is kept. */
export function asksIntlAddress(s: Pick<FormState, 'delivery' | 'addressMode'>): boolean {
  return s.delivery !== 'pickup' && s.addressMode === 'new'
}

/** The quote body: the delivery method decides the charge (the flat rate, or nothing for pickup); no address is read. */
export function intlQuoteRequest(s: FormState, base: QuoteRequest): QuoteRequest {
  return { ...base, address: undefined, delivery_method: s.delivery }
}

/** The address block of the submit (undefined = none: pickup, or keep the saved address). */
export function intlSubmitAddress(s: FormState): Partial<SubmitAddress> | undefined {
  if (!asksIntlAddress(s)) return undefined
  const opt = (v: string) => v.trim() || undefined
  return { country: s.country, line1: s.line1.trim(), line2: opt(s.line2), city: s.city.trim(), region: opt(s.region), post_code: opt(s.postcode.toUpperCase()) }
}

/** A phone as typed, international or national; the server reads it (E.164) in the address's country. */
const PHONE = /^\+?[\d\s().-]{6,24}$/

/** Checks the international fields; the server has the last word (it knows every country's rules it sends). */
export function validateIntl(s: FormState, link: Pick<PublicLink, 'address_form' | 'rules'>, e: FormErrors): void {
  const phone = s.phone.trim()
  if (phone && (!PHONE.test(phone) || phone.replace(/\D/g, '').length < 6)) e.phone = { kind: 'invalid_intl' }
  if (!asksIntlAddress(s)) return
  const shipTo = link.address_form?.countries?.map((c) => c.country) ?? []
  if (!s.country) e.country = { kind: 'required' }
  else if (shipTo.length && !shipTo.includes(s.country)) e.country = { kind: 'not_shipped' }
  if (s.line1.trim().length < 3) e.line1 = { kind: 'required_intl' }
  if (!s.city.trim()) e.city = { kind: 'required' }
  const r = countryRules(link, s.country)
  const region = s.region.trim()
  if (!region && r.region_required) e.region = { kind: 'required' }
  else if (region && r.regions?.length && !r.regions.some((x) => x.code.toLowerCase() === region.toLowerCase() || x.name.toLowerCase() === region.toLowerCase()))
    e.region = { kind: 'unknown_region' }
  const pc = s.postcode.trim()
  if (!pc && r.postcode_required) e.post_code = { kind: 'required' }
  else if (pc && r.postcode_pattern && !safeTest(r.postcode_pattern, pc.toUpperCase())) e.post_code = { kind: 'invalid_postcode' }
}

function safeTest(pattern: string, v: string): boolean {
  try {
    return new RegExp(pattern).test(v)
  } catch {
    return true // a pattern this browser cannot read: the server checks it
  }
}

/** The shipping charge shown before the server quote lands (the flat rate, or nothing for pickup); null = unknown. */
export function intlDelivery(link: Pick<PublicLink, 'shipping'>, delivery: DeliveryMethod): number | null {
  if (delivery === 'pickup') return 0
  return link.shipping ? link.shipping.ship_minor : null
}

/** A country's name in the shopper's language ("Australia"), else its code. */
export function countryName(code: string, lang: string): string {
  try {
    return new Intl.DisplayNames([lang === 'bn' ? 'bn' : 'en'], { type: 'region' }).of(code) ?? code
  } catch {
    return code
  }
}

/**
 * The error text of a field on an international page: its international copy for the kind, else the server's message;
 * undefined for a field without international copy (name, payment…: the page's usual text applies).
 */
export function intlIssueText(t: CheckoutCopy, key: FieldKey, issue: FieldIssue | undefined): string | undefined {
  const copy = t.intl.err[key]
  if (!issue || !copy) return undefined
  return copy[issue.kind] ?? issue.message ?? copy.required
}

/**
 * The delivery row of the order status: "Pickup", or "Delivery to <city>" for an international order and "Delivery to
 * <district>" for a Bangladeshi one (English only: the place is stored in English).
 */
export function statusDeliveryLabel(
  s: Pick<PublicStatus, 'delivery_method' | 'delivery_city' | 'delivery_district'> | undefined,
  t: Pick<CheckoutCopy, 'deliveryTo' | 'deliveryLine' | 'intl'>,
  lang: string,
): string {
  if (s?.delivery_method === 'pickup') return t.intl.pickupLine
  const place = s?.delivery_city || s?.delivery_district
  return place && lang === 'en' ? t.deliveryTo(place) : t.deliveryLine
}
