import type { ProblemError } from '@owletly/sdk'
import type { CheckoutCopy } from './copy'
import { isVoucherProblem, type FieldKey, type FormErrors } from './form'

/**
 * What a refused submit means for the form. Loaded only when a submit fails: the happy path never needs it.
 *  - `fields`: 400 validation_failed with per-field errors → mark the fields;
 *  - `voucher`: the code was refused → drop it and say why;
 *  - `consent`: 409 policies_changed, the shop changed a policy since the page loaded → untick the box, say so on it
 *    and load the page again (it then names the current versions, BUG-0600);
 *  - `banner`: anything else → one sentence above the button (price changed, stock, network, rate limit…).
 */
export type SubmitFailure =
  | { kind: 'fields'; errors: FormErrors }
  | { kind: 'voucher'; code: string; text: string }
  | { kind: 'consent'; errors: FormErrors }
  | { kind: 'banner'; text: string; refreshPage: boolean }

export function explainSubmitError(e: ProblemError, t: CheckoutCopy): SubmitFailure {
  if (e.is('validation_failed') && e.errors.length) return { kind: 'fields', errors: serverErrors(e) }
  if (e.is('policies_changed')) return { kind: 'consent', errors: { accept_terms: { kind: 'changed', message: e.detail } } }
  if (isVoucherProblem(e.code)) return { kind: 'voucher', code: e.code, text: t.voucherErr[e.code] ?? t.voucherErr.generic ?? '' }
  if (e.is('price_changed')) return { kind: 'banner', text: t.problem.price_changed ?? '', refreshPage: true }
  if (e.isNetwork) return { kind: 'banner', text: t.problem.network ?? '', refreshPage: false }
  if (e.status === 429) return { kind: 'banner', text: t.problem.rate_limited ?? '', refreshPage: false }
  const known = t.problem[e.code]
  return { kind: 'banner', text: known ?? (e.detail ? `${t.problem.generic} (${e.detail})` : (t.problem.generic ?? '')), refreshPage: false }
}

// ── server field errors ─────────────────────────────────────────────────────────────────────

/** Map a server field path ("address.line1", "lines[0].qty", "lines.0.qty") onto a form field. */
export function serverFieldKey(field: string): FieldKey | null {
  const f = field.replace(/\[(\d+)\]/g, '.$1')
  if (f === 'name') return 'name'
  if (f === 'phone') return 'phone'
  if (f === 'address.line1' || f === 'address') return 'line1'
  if (f === 'address.district') return 'district'
  if (f === 'address.area') return 'area'
  // the international address (outside Bangladesh, BUG-0490)
  if (f === 'address.country') return 'country'
  if (f === 'address.line2') return 'line2'
  if (f === 'address.city') return 'city'
  if (f === 'address.region') return 'region'
  if (f === 'address.post_code') return 'post_code'
  if (f === 'delivery_method') return 'delivery'
  if (f === 'payment_method') return 'payment'
  if (f === 'voucher_code') return 'voucher'
  if (f === 'accept_terms') return 'accept_terms' // the consent box before paying online (BUG-0600)
  if (f === 'lines' || f.startsWith('lines.')) return 'lines'
  return null
}

const KIND_OF_CODE: Record<string, string> = { invalid_phone: 'invalid', unknown_district: 'required', not_available: 'required' }

/** Field errors of a 400 `validation_failed`, keyed by form field. Unmapped fields land on `lines`. */
export function serverErrors(e: Pick<ProblemError, 'errors'>): FormErrors {
  const out: FormErrors = {}
  for (const fe of e.errors) {
    const key = serverFieldKey(fe.field) ?? 'lines'
    if (!out[key]) out[key] = { kind: KIND_OF_CODE[fe.code] ?? fe.code, message: fe.message }
  }
  return out
}
