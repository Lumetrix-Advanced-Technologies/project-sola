import type {
  DeliveryMethod,
  District,
  PaymentChoice,
  PaymentOption,
  PublicLink,
  PublicOrderTotals,
  QuoteRequest,
  RequestLine,
  SubmitRequest,
} from '@owletly/sdk/modules/checkout'
import { consentVersions, needsConsent } from './consent'
import { intlDelivery, intlInitial, intlQuoteRequest, intlSubmitAddress, isInternational, validateIntl } from './intl'
import { NETWORK_NOTICE_VERSION } from '../lib/networkNotice'

/**
 * The checkout form as plain data: what the customer has typed and chosen, how it is checked before it goes to
 * the server, and how the server's answers map back onto fields. No React here, so it is unit tested directly.
 * The server re-checks everything (rules, prices, stock); the client checks only to answer instantly.
 */

export interface LineState {
  /** The product id of the line on the link. */
  key: string
  qty: number
  removed: boolean
  /** Chosen variant product id for a template line (`variant_required`). */
  variantId: string
}

/** `saved`: keep the address the shop has on file (send no line1 / district). */
export type AddressMode = 'saved' | 'new'

export interface FormState {
  lines: LineState[]
  name: string
  phone: string
  addressMode: AddressMode
  /** District id ("cox-s-bazar"). */
  district: string
  area: string
  line1: string
  note: string
  /** cod, a legacy wallet, or an online choice (`online:bkash`; the order is then paid on the provider's page). */
  payment: PaymentChoice
  /** The applied voucher code ('' = none). */
  voucher: string
  /**
   * The international address (outside Bangladesh, `address_form.model: 'international'`; BUG-0490): line1 above is
   * the street address; country is an ISO code of `address_form.countries`; region a state code (AU) or free text.
   */
  country: string
  line2: string
  city: string
  region: string
  postcode: string
  /** Outside Bangladesh: shipped, or collected from the shop (`shipping.pickup`). */
  delivery: DeliveryMethod
  /**
   * The shopper ticked the box agreeing to the shop's published terms, refund and privacy policies (BUG-0600). It
   * starts unticked and is asked for only before paying online (`consentAsked`).
   */
  consent: boolean
}

export type FieldKey =
  | 'name'
  | 'phone'
  | 'line1'
  | 'district'
  | 'area'
  | 'payment'
  | 'voucher'
  | 'lines'
  | 'country'
  | 'line2'
  | 'city'
  | 'region'
  | 'post_code'
  | 'delivery'
  | 'accept_terms'
  | `variant:${string}`

export interface FieldIssue {
  /** Stable kind used to pick bilingual copy ('required', 'invalid', a server code…). */
  kind: string
  /** The server's message, the fallback when there is no copy for the kind. */
  message?: string
}

export type FormErrors = Partial<Record<FieldKey, FieldIssue>>

/** Order in which errors are announced and focused. */
export const FIELD_ORDER: FieldKey[] = ['lines', 'delivery', 'name', 'phone', 'district', 'area', 'country', 'line1', 'line2', 'city', 'region', 'post_code', 'payment', 'accept_terms', 'voucher']

// ── parsing ─────────────────────────────────────────────────────────────────────────────────

/** Quantities travel as decimal strings ("2"); the page edits whole units. */
export function toQty(v: string | number | undefined): number {
  const n = typeof v === 'number' ? v : Number.parseFloat(v ?? '')
  return Number.isFinite(n) && n > 0 ? n : 1
}

export function clampQty(qty: number, max: number): number {
  const hi = Number.isFinite(max) && max >= 1 ? Math.floor(max) : 1
  return Math.max(1, Math.min(hi, Math.round(qty)))
}

const BN_DIGIT = /[০-৯]/g

/** Normalise a Bangladeshi mobile number to 01XXXXXXXXX, or null if it is not one (accepts +880, spaces, dashes, Bengali digits). */
export function normalizeBdMobile(raw: string): string | null {
  const ascii = raw.replace(BN_DIGIT, (c) => String(c.charCodeAt(0) - 0x09e6)).replace(/[\s().-]/g, '')
  const m = /^(?:\+?880|0)?(1[3-9]\d{8})$/.exec(ascii)
  return m ? `0${m[1]}` : null
}

/** A district id from an id or a name in English or Bengali ('' when unknown). */
export function districtIdFor(nameOrId: string | undefined, districts: District[] | undefined): string {
  const v = (nameOrId ?? '').trim().toLowerCase()
  if (!v || !districts) return ''
  const d = districts.find((x) => x.id === v || x.name.toLowerCase() === v || x.name_bn === nameOrId?.trim())
  return d?.id ?? ''
}

// ── state ───────────────────────────────────────────────────────────────────────────────────

export function initialState(link: PublicLink): FormState {
  const pre = link.prefill
  const district = districtIdFor(pre?.address?.district, link.districts)
  return {
    lines: (link.lines ?? []).map((l) => ({ key: l.product_id, qty: toQty(l.qty), removed: false, variantId: '' })),
    name: pre?.name ?? '',
    phone: '',
    addressMode: pre?.has_address ? 'saved' : 'new',
    district,
    area: pre?.has_address ? (pre.address?.area ?? '') : '',
    line1: '',
    note: '',
    // never a default the shopper cannot see (Nagad is Owletly's own subscription rail only)
    payment: shopperOptions(link.payment?.options).some((o) => o.method === link.payment?.default) ? (link.payment?.default ?? 'cod') : (shopperOptions(link.payment?.options)[0]?.method ?? 'cod'),
    voucher: '',
    ...intlInitial(link),
    consent: false, // never pre-ticked (SSLCommerz: "an unchecked checkbox before placing the order")
  }
}

/** The consent box is shown (and required) now: the shopper is about to pay online and the shop published policies. */
export function consentAsked(s: Pick<FormState, 'payment'>, link: Pick<PublicLink, 'site' | 'payment'>): boolean {
  return Boolean(link.payment) && needsConsent(link.site, isOnlineChoice(s.payment))
}

/** Lines can be edited (quantity, removal) only when the link allows it. */
export function canEditLines(link: PublicLink): boolean {
  return Boolean(link.rules?.allow_qty_edit) && (link.lines ?? []).some((l) => l.editable)
}

/** The district the delivery is priced for: the saved one, or the one picked. */
export function effectiveDistrict(s: FormState, link: PublicLink): string {
  if (s.addressMode === 'saved') return districtIdFor(link.prefill?.address?.district, link.districts) || (link.prefill?.address?.district ?? '')
  return s.district
}

// ── requests ────────────────────────────────────────────────────────────────────────────────

/**
 * Lines to send, or undefined to order the cart exactly as the link offers it. Lines are sent when the customer
 * may change them (or must pick a variant); each carries the price they were shown, so a changed price answers
 * 422 `price_changed` instead of surprising them.
 */
export function requestLines(s: FormState, link: PublicLink): RequestLine[] | undefined {
  const lines = link.lines ?? []
  const needsVariant = lines.some((l) => l.variant_required)
  if (!canEditLines(link) && !needsVariant) return undefined
  const out: RequestLine[] = []
  for (const ls of s.lines) {
    if (ls.removed) continue
    const l = lines.find((x) => x.product_id === ls.key)
    if (!l) continue
    const chosen = l.variant_required ? ls.variantId : ''
    out.push({
      product_id: chosen || l.product_id,
      qty: canEditLines(link) && l.editable ? String(ls.qty) : l.qty,
      ...(chosen ? {} : { expected_unit_price_minor: l.unit_price_minor }),
    })
  }
  return out
}

export function quoteRequest(s: FormState, link: PublicLink): QuoteRequest {
  const district = effectiveDistrict(s, link)
  const req: QuoteRequest = {
    lines: requestLines(s, link),
    address: district ? { district } : undefined,
    payment_method: link.payment ? s.payment : undefined,
    voucher_code: s.voucher || undefined,
  }
  return isInternational(link) ? intlQuoteRequest(s, req) : req
}

export function submitRequest(s: FormState, link: PublicLink): SubmitRequest {
  const intl = isInternational(link)
  const area = s.area.trim()
  let address: SubmitRequest['address']
  if (intl) address = intlSubmitAddress(s)
  else if (s.addressMode === 'new') address = { line1: s.line1.trim(), area: area || undefined, district: s.district }
  else if (area && area !== (link.prefill?.address?.area ?? '')) address = { area }
  const phone = s.phone.trim()
  return {
    name: s.name.trim() || undefined,
    // outside Bangladesh the number goes as typed: the server reads it in the address's country (BUG-0490)
    phone: phone ? (intl ? phone : (normalizeBdMobile(phone) ?? phone)) : undefined,
    ...(intl ? { delivery_method: s.delivery } : {}),
    address,
    lines: requestLines(s, link),
    payment_method: link.payment ? s.payment : undefined,
    voucher_code: s.voucher || undefined,
    note: s.note.trim() || undefined,
    // only the box the shopper saw: one ticked before switching to cash on delivery is not sent (BUG-0600), with the
    // policy versions this page shows (refused with 409 policies_changed when the shop has changed one since)
    ...(s.consent && consentAsked(s, link) ? { accept_terms: true, accepted_policies: consentVersions(link.site) } : {}),
    // the fraud-check notice every page shows at its foot (D-1686): recorded with the order, it lets shield share it
    network_notice_version: NETWORK_NOTICE_VERSION,
  }
}

// ── validation ──────────────────────────────────────────────────────────────────────────────

export function validate(s: FormState, link: PublicLink): FormErrors {
  const e: FormErrors = {}
  const rules = link.rules
  const pre = link.prefill
  if (s.name.trim().length < (rules?.min_name_length || 2)) e.name = { kind: 'required' }
  const phone = s.phone.trim()
  const intl = isInternational(link)
  if (intl) validateIntl(s, link, e) // optional phone, international address (BUG-0490)
  else if (phone) {
    if (!normalizeBdMobile(phone)) e.phone = { kind: 'invalid' }
  } else if (!pre?.has_phone) e.phone = { kind: 'required' }
  const needArea = Boolean(rules?.require_address_area)
  if (intl) {
    // the international fields were checked above
  } else if (s.addressMode === 'new') {
    if (s.line1.trim().length < (rules?.min_address_length || 5)) e.line1 = { kind: 'required' }
    if (!s.district) e.district = { kind: 'required' }
    if (needArea && !s.area.trim()) e.area = { kind: 'required' }
  } else if (needArea && !s.area.trim() && !pre?.address?.area) e.area = { kind: 'required' }
  for (const ls of s.lines) {
    const l = link.lines?.find((x) => x.product_id === ls.key)
    if (!ls.removed && l?.variant_required && !ls.variantId) e[`variant:${ls.key}`] = { kind: 'required' }
  }
  if (s.lines.length && s.lines.every((l) => l.removed)) e.lines = { kind: 'required' }
  if (consentAsked(s, link) && !s.consent) e.accept_terms = { kind: 'required' }
  return e
}

// ── server answers ──────────────────────────────────────────────────────────────────────────

/** Voucher problems the quote / submit can answer with (422). */
export function isVoucherProblem(code: string): boolean {
  return code.startsWith('voucher_') || code === 'vouchers_disabled' || code === 'vouchers_unavailable'
}

/** Items total and count the page shows while the server quote is on its way. */
export function localItems(s: FormState, link: PublicLink): { itemsMinor: number; itemCount: number } {
  let itemsMinor = 0
  let itemCount = 0
  for (const ls of s.lines) {
    if (ls.removed) continue
    const l = link.lines?.find((x) => x.product_id === ls.key)
    if (!l) continue
    itemsMinor += Math.round(l.unit_price_minor * ls.qty)
    itemCount += ls.qty
  }
  return { itemsMinor, itemCount }
}

/**
 * Delivery for a district from the zone prices on the page (Dhaka district = inside Dhaka); outside Bangladesh the
 * shop's shipping for the chosen method (the flat rate, or nothing for pickup; BUG-0490).
 */
export function localDelivery(link: PublicLink, districtId: string, delivery: DeliveryMethod = 'ship'): number | null {
  if (isInternational(link)) return intlDelivery(link, delivery)
  if (!districtId || !link.delivery) return null
  return districtId === 'dhaka' ? link.delivery.inside_dhaka_minor : link.delivery.outside_dhaka_minor
}

/** The tax the server's totals carry, as the summary shows it (the page never computes tax). */
export interface TaxShown {
  /** The workspace country's tax name ("VAT" in Bangladesh, "GST" in Australia); '' when the server names none. */
  label: string
  minor: number
  /** true: the prices already include it (a note under the total); false: it is added (a line of its own). */
  included: boolean
}

/**
 * BUG-0549: the tax line follows `totals.tax_label`, never a fixed "VAT". Nothing when no tax is computed (a country
 * without a regime, a seller who charges none) or the totals predate the label; prices that include an unnamed tax
 * say nothing either. An added tax always gets its line, or the total would not add up.
 */
export function taxShown(totals: Partial<Pick<PublicOrderTotals, 'tax_minor' | 'tax_included' | 'tax_label'>> | undefined): TaxShown | null {
  const minor = totals?.tax_minor ?? 0
  if (minor <= 0) return null
  const label = (totals?.tax_label ?? '').trim()
  const included = totals?.tax_included !== false
  if (included && !label) return null
  return { label, minor, included }
}

/**
 * What the summary's last row shows (BUG-1054). Only a server quote knows the tax, so an amount the page adds up itself
 * (items − discount + delivery) leaves out a tax added on top of the prices and would jump once the quote lands.
 * 'quoted': the server's total. 'pending': the first quote is on its way, so the total reads as a dash, never a local
 * amount. 'partial': no quote will come (the link's quote_error, or the quote failed): the page's own amount, labelled
 * as before any added tax, never as the total.
 */
export type TotalShown = 'quoted' | 'pending' | 'partial'

export function preQuoteTotal(hasQuote: boolean, quoteFailed: boolean): TotalShown {
  if (hasQuote) return 'quoted'
  return quoteFailed ? 'partial' : 'pending'
}

/** Group a voucher code for display the way play shows it ("K7M2-9QXT"). */
export function groupCode(code: string): string {
  return code
    .replace(/[^A-Za-z0-9]/g, '')
    .toUpperCase()
    .replace(/(.{4})(?=.)/g, '$1-')
}

/** True for a choice that is paid now on the provider's page (`online:bkash`, `online:stripe`): a pay-first order. */
export function isOnlineChoice(choice: PaymentChoice | string | undefined): boolean {
  return typeof choice === 'string' && choice.startsWith('online:')
}

/**
 * The line under a payment choice. An online choice whose provider page carries a gateway's brand rather than the
 * shop's comes with the server's note saying who is paid (SSLCommerz, the Bangladesh card contingency: "You pay the shop
 * directly…", founders 2026-12-03); the note replaces the method's generic line. Otherwise the method's own line.
 */
/**
 * The payment choices a shopper sees: the server's, without Nagad (founders, 2026-12-07: Nagad pays Owletly's own
 * subscriptions only), even if an old server or a stale store setting still offers it.
 */
export function shopperOptions<T extends Pick<PaymentOption, 'method' | 'provider' | 'channel'>>(options: readonly T[] | undefined): T[] {
  return (options ?? []).filter((o) => o.method !== 'nagad' && o.provider !== 'nagad' && o.channel !== 'nagad')
}

export function choiceLine(
  option: Pick<PaymentOption, 'kind' | 'channel' | 'note' | 'note_bn'>,
  lang: 'en' | 'bn',
  text: { cod: string; advance: string; online: Record<string, string> },
): string {
  if (option.kind === 'cod') return text.cod
  if (option.kind !== 'online') return text.advance
  const note = lang === 'bn' && option.note_bn?.trim() ? option.note_bn : option.note?.trim() ? option.note : option.note_bn
  return note?.trim() ? note : (text.online[option.channel ?? ''] ?? text.online.other ?? '')
}
