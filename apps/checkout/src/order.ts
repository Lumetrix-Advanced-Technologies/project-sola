import type { CheckoutLine, CheckoutOrder } from './fixture'

export type Payment = 'cod' | 'advance'

export interface Totals {
  itemsMinor: number
  itemCount: number
  /** null until a district is chosen. */
  deliveryMinor: number | null
  discountMinor: number
  totalMinor: number
}

/** Inside Dhaka = Dhaka district (city corporations + metro); every other district ships at the outside rate. */
export function isInsideDhaka(districtId: string): boolean {
  return districtId === 'dhaka'
}

export function computeTotals(order: Pick<CheckoutOrder, 'delivery' | 'advanceDiscountMinor'>, lines: CheckoutLine[], districtId: string, payment: Payment): Totals {
  const itemsMinor = lines.reduce((sum, l) => sum + l.unitMinor * l.qty, 0)
  const itemCount = lines.reduce((n, l) => n + l.qty, 0)
  const deliveryMinor = districtId ? (isInsideDhaka(districtId) ? order.delivery.insideDhakaMinor : order.delivery.outsideDhakaMinor) : null
  const discountMinor = payment === 'advance' ? Math.min(order.advanceDiscountMinor, itemsMinor) : 0
  return { itemsMinor, itemCount, deliveryMinor, discountMinor, totalMinor: itemsMinor + (deliveryMinor ?? 0) - discountMinor }
}

const BN_DIGIT = /[০-৯]/g

/** Normalise a Bangladeshi mobile number to 01XXXXXXXXX, or null if it is not one (accepts +880, spaces, Bengali digits). */
export function normalizeBdMobile(raw: string): string | null {
  const ascii = raw.replace(BN_DIGIT, (c) => String(c.charCodeAt(0) - 0x09e6)).replace(/[\s()-]/g, '')
  const m = /^(?:\+?880|0)?(1[3-9]\d{8})$/.exec(ascii)
  return m ? `0${m[1]}` : null
}

export function clampQty(qty: number, max: number): number {
  return Math.max(1, Math.min(max, Math.round(qty)))
}

export interface FormValues {
  name: string
  phone: string
  district: string
  area: string
  address: string
  note: string
}

export type FormErrors = Partial<Record<'name' | 'phone' | 'district' | 'address', true>>

export function validate(v: FormValues): FormErrors {
  const e: FormErrors = {}
  if (v.name.trim().length < 2) e.name = true
  if (!normalizeBdMobile(v.phone)) e.phone = true
  if (!v.district) e.district = true
  if (v.address.trim().length < 5) e.address = true
  return e
}
