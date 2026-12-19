import { Field, Input, Select } from '@owletly/ui'
import type { CountryRules } from '@owletly/sdk/modules/checkout'
import type { SalesMeta } from '@owletly/sdk/modules/sales'
import type { AddressValue } from '../../crm/shared/AddressFields'
import { fieldError } from '../../crm/shared/problem'

/**
 * The international address of a workspace outside Bangladesh (founders' default of 2026-12-18, BUG-0490): country,
 * street address, second line, city, state / region and postcode, labelled with the rules sales sends per country the
 * shop ships to (`meta.settings.address_countries`; Australia: its states and a 4-digit postcode). Sales checks a
 * confirmed order needs a city; the rest is what checkout asks shoppers for.
 */

type MetaSettings = SalesMeta['settings']

/** The workspace takes international addresses (a city, not a district; an optional phone) and its own shipping. */
export function isInternational(s: MetaSettings | undefined): boolean {
  return s?.address_model === 'international'
}

/** A phone as typed, international ("+61 412 345 678") or national; sales reads it in the address's country. */
export function looksLikeIntlPhone(p: string): boolean {
  const v = p.trim()
  return /^\+?[\d\s().-]{6,24}$/.test(v) && v.replace(/\D/g, '').length >= 6
}

/** The rules of a country shipped to, or generic ones. */
export function rulesFor(s: MetaSettings | undefined, country: string): CountryRules {
  return (
    s?.address_countries?.find((c) => c.country === country) ?? {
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

/** The workspace's own country (the default of an address that names none). */
export function homeCountry(s: MetaSettings | undefined): string {
  return s?.ship_to_countries?.[0] ?? s?.address_countries?.[0]?.country ?? ''
}

/** Country names in English ("Australia"); the code when the browser cannot name it. */
function countryName(code: string): string {
  try {
    return new Intl.DisplayNames(['en'], { type: 'region' }).of(code) ?? code
  } catch {
    return code
  }
}

export function IntlAddressFields({
  value,
  onChange,
  settings,
  error,
  errorPrefix,
  required,
  disabled,
}: {
  value: AddressValue
  onChange: (next: AddressValue) => void
  settings: MetaSettings | undefined
  error?: unknown
  errorPrefix: string
  required?: boolean
  disabled?: boolean
}) {
  const set = (patch: Partial<AddressValue>) => onChange({ ...value, ...patch })
  const home = homeCountry(settings)
  const country = value.country?.trim().toUpperCase() || home
  const rules = rulesFor(settings, country)
  const countries = settings?.address_countries ?? []
  const listed = countries.some((c) => c.country === country)
  const region = value.region ?? ''
  const knownRegion = !rules.regions?.length || rules.regions.some((r) => r.code === region)
  const optional = (label: string, req: boolean) => (req ? label : `${label} (optional)`)
  return (
    <div className="grid gap-x-4 gap-y-3 sm:grid-cols-2">
      {countries.length > 1 || (!listed && country) ? (
        <Field label="Country" error={fieldError(error, `${errorPrefix}.country`)} className="sm:col-span-2">
          <Select
            value={country}
            disabled={disabled}
            onChange={(e) => set({ country: e.target.value, region: '' })}
            options={[...(!listed && country ? [{ value: country, label: countryName(country) }] : []), ...countries.map((c) => ({ value: c.country, label: countryName(c.country) }))]}
          />
        </Field>
      ) : null}
      <Field label="Street address" required={required} error={fieldError(error, `${errorPrefix}.line1`)} className="sm:col-span-2">
        <Input value={value.line1} onChange={(e) => set({ line1: e.target.value })} placeholder="1 George Street" autoComplete="address-line1" disabled={disabled} />
      </Field>
      <Field label="Apartment, suite, unit (optional)" error={fieldError(error, `${errorPrefix}.line2`)} className="sm:col-span-2">
        <Input value={value.line2 ?? ''} onChange={(e) => set({ line2: e.target.value })} placeholder="Level 3" autoComplete="address-line2" disabled={disabled} />
      </Field>
      <Field label={rules.city_label} required={required} error={fieldError(error, `${errorPrefix}.city`)}>
        <Input value={value.city ?? ''} onChange={(e) => set({ city: e.target.value })} autoComplete="address-level2" disabled={disabled} />
      </Field>
      <Field label={optional(rules.region_label, rules.region_required)} required={required && rules.region_required} error={fieldError(error, `${errorPrefix}.region`)}>
        {rules.regions?.length ? (
          <Select
            value={region}
            disabled={disabled}
            onChange={(e) => set({ region: e.target.value })}
            placeholder="Choose one"
            options={[...(!knownRegion && region ? [{ value: region, label: region }] : []), ...rules.regions.map((r) => ({ value: r.code, label: r.name }))]}
          />
        ) : (
          <Input value={region} onChange={(e) => set({ region: e.target.value })} autoComplete="address-level1" disabled={disabled} />
        )}
      </Field>
      <Field label={optional(rules.postcode_label, rules.postcode_required)} required={required && rules.postcode_required} error={fieldError(error, `${errorPrefix}.post_code`)}>
        <Input
          value={value.post_code ?? ''}
          onChange={(e) => set({ post_code: e.target.value.toUpperCase().slice(0, 12) })}
          inputMode={rules.postcode_pattern === '^[0-9]{4}$' ? 'numeric' : 'text'}
          placeholder={rules.postcode_example}
          autoComplete="postal-code"
          disabled={disabled}
          className="tabular-nums"
        />
      </Field>
    </div>
  )
}
