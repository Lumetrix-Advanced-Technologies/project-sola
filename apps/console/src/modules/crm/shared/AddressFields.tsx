import { Field, Input, Money, Select } from '@owletly/ui'
import { fieldError } from './problem'
import { BD_DISTRICTS, DISTRICT_DIVISION, isInsideDhaka } from './format'
import { Bn } from './ui'

export interface AddressValue {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
  label?: string
  /** International address (a workspace outside Bangladesh, BUG-0490): second line, city, state / region. */
  line2?: string
  city?: string
  region?: string
}

export const EMPTY_ADDRESS: AddressValue = { line1: '', area: '', district: '', post_code: '' }

export interface DeliveryRates {
  insideDistricts: readonly string[]
  insideMinor: number
  outsideMinor: number
  currency?: string
}

/**
 * Street address as couriers need it: house/road, area, district (with its division filled in), post code.
 * With `rates`, the district row previews the zone and the delivery charge it will cost.
 * `errorPrefix` maps problem field paths ("shipping_address.district") onto the inputs.
 */
export function AddressFields({
  value,
  onChange,
  error,
  errorPrefix,
  rates,
  required,
  showLabel,
  disabled,
}: {
  value: AddressValue
  onChange: (next: AddressValue) => void
  error?: unknown
  errorPrefix: string
  rates?: DeliveryRates
  required?: boolean
  showLabel?: boolean
  disabled?: boolean
}) {
  const set = (patch: Partial<AddressValue>) => onChange({ ...value, ...patch })
  const district = value.district ?? ''
  const known = (BD_DISTRICTS as readonly string[]).includes(district)
  const inside = rates ? isInsideDhaka(district, rates.insideDistricts) : false

  return (
    <div className="grid gap-x-4 gap-y-3 sm:grid-cols-2">
      {showLabel ? (
        <Field label="Label" help="Home, office, shop…" className="sm:col-span-2">
          <Input value={value.label ?? ''} onChange={(e) => set({ label: e.target.value })} placeholder="Home" disabled={disabled} maxLength={40} />
        </Field>
      ) : null}
      <Field label="House, road" required={required} error={fieldError(error, `${errorPrefix}.line1`)} className="sm:col-span-2">
        <Input
          value={value.line1}
          onChange={(e) => set({ line1: e.target.value })}
          placeholder="House 12, Road 5, Block C"
          autoComplete="address-line1"
          disabled={disabled}
          lang="bn"
        />
      </Field>
      <Field label="Area" help="Thana or neighbourhood" error={fieldError(error, `${errorPrefix}.area`)}>
        <Input value={value.area ?? ''} onChange={(e) => set({ area: e.target.value })} placeholder="Mirpur 10" autoComplete="address-level3" disabled={disabled} />
      </Field>
      <Field
        label="District"
        required={required}
        error={fieldError(error, `${errorPrefix}.district`)}
        help={
          rates && district ? (
            <span>
              {inside ? 'Inside Dhaka' : 'Outside Dhaka'} delivery,{' '}
              <Money fraction="auto" minor={inside ? rates.insideMinor : rates.outsideMinor} currency={rates.currency} className="font-medium text-fg-muted" />
            </span>
          ) : undefined
        }
      >
        <Select
          value={district}
          disabled={disabled}
          onChange={(e) => {
            const d = e.target.value
            set({ district: d, division: DISTRICT_DIVISION[d] ?? value.division ?? '' })
          }}
          placeholder="Choose a district"
        >
          {!known && district ? <option value={district}>{district}</option> : null}
          {BD_DISTRICTS.map((d) => (
            <option key={d} value={d}>
              {d}
            </option>
          ))}
        </Select>
      </Field>
      <Field label="Post code" error={fieldError(error, `${errorPrefix}.post_code`)}>
        <Input
          value={value.post_code ?? ''}
          onChange={(e) => set({ post_code: e.target.value.replace(/[^\d]/g, '').slice(0, 4) })}
          inputMode="numeric"
          placeholder="1216"
          autoComplete="postal-code"
          disabled={disabled}
          className="tabular-nums"
        />
      </Field>
      {value.division ? (
        <p className="self-end pb-2 text-sm text-fg-subtle">
          <Bn>{`${value.division} division`}</Bn>
        </p>
      ) : null}
    </div>
  )
}

/** An address outside Bangladesh (the international address: a city, not a district). */
export function isInternationalAddress(a: AddressValue | null | undefined): boolean {
  const c = a?.country?.trim().toUpperCase()
  return Boolean(a && ((c && c !== 'BD') || a.city?.trim()))
}

/**
 * One-line address for cards and tables ("House 12, Road 5, Mirpur 10, Dhaka 1216"); an international one reads
 * "1 George Street, Level 3, Sydney NSW 2000, AU".
 */
export function addressLine(a: AddressValue | null | undefined): string {
  if (!a) return ''
  if (isInternationalAddress(a)) {
    const place = [a.city, a.region, a.post_code].map((p) => p?.trim()).filter(Boolean).join(' ')
    const country = a.country?.trim().toUpperCase()
    return [a.line1, a.line2, a.area, place || a.district, country && country !== 'BD' ? country : '']
      .map((p) => p?.trim())
      .filter(Boolean)
      .join(', ')
  }
  const tail = [a.district, a.post_code].filter(Boolean).join(' ')
  // Chat-captured addresses often repeat the area inside line 1 ("Sadar Road, Holding 77" + area "Sadar Road").
  const parts: string[] = []
  for (const p of [a.line1, a.area, a.upazila, tail]) {
    const v = p?.trim()
    if (!v) continue
    const lower = v.toLowerCase()
    if (parts.some((x) => x.toLowerCase().includes(lower))) continue
    parts.push(v)
  }
  return parts.join(', ')
}

/** Trim empty optional parts so PATCH/POST bodies stay clean. */
export function cleanAddress(a: AddressValue): AddressValue {
  const out: AddressValue = { line1: a.line1.trim() }
  for (const k of ['line2', 'area', 'upazila', 'district', 'division', 'city', 'region', 'post_code', 'country', 'label'] as const) {
    const v = a[k]?.trim()
    if (v) out[k] = v
  }
  return out
}
