import type { ReactNode } from 'react'
import { Field, Input, Select } from '@owletly/ui'
import type { PublicLink } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import type { Lang } from '../lib/lang'
import { ChoiceCard } from './CheckoutParts'
import type { CheckoutCopy } from './copy'
import type { FieldIssue, FieldKey, FormErrors, FormState } from './form'
import { asksIntlAddress, countryName, countryRules, intlIssueText } from './intl'

/**
 * The international part of the checkout form (BUG-0490): how the order reaches the shopper (the shop's flat-rate
 * shipping, or pickup when offered) and the international address. Loaded only on a page outside Bangladesh.
 */

type Setter = <K extends keyof FormState>(k: K, v: FormState[K]) => void

/** The error text of an international field: the copy for its kind, else the server's message. */
function intlIssue(t: CheckoutCopy, key: FieldKey, issue: FieldIssue | undefined): string | undefined {
  return intlIssueText(t, key, issue) ?? (issue ? (issue.message ?? t.problem.generic) : undefined)
}

/** Shipping or pickup. A draft-order link keeps the method the shop chose (a pickup draft says so). */
export function DeliveryChoice({ t, lang, link, value, set, errors }: { t: CheckoutCopy; lang: Lang; link: PublicLink; value: FormState['delivery']; set: Setter; errors: FormErrors }) {
  const sh = link.shipping
  if (!sh) return null
  const shipAmount: ReactNode = sh.ship_minor === 0 ? t.free : <Amount minor={sh.ship_minor} currency={sh.currency} lang={lang} />
  const freeOver = sh.free_over_minor > 0 ? <FreeOver t={t} lang={lang} minor={sh.free_over_minor} currency={sh.currency} /> : null
  if (sh.method === 'pickup')
    return (
      <p className="text-sm text-fg-muted">
        <span className="font-medium text-fg">{t.intl.pickup}.</span> {sh.pickup_instructions || t.intl.pickupText}
      </p>
    )
  if (sh.method || !sh.pickup) return freeOver
  const error = intlIssue(t, 'delivery', errors.delivery)
  return (
    <div className="flex flex-col gap-2">
      <fieldset className="flex flex-col gap-2" aria-describedby={error ? 'delivery-error' : undefined}>
        <legend className="mb-1 text-sm font-medium text-fg">{t.intl.method}</legend>
        <ChoiceCard
          name="delivery"
          checked={value === 'ship'}
          onChange={() => set('delivery', 'ship')}
          title={
            <span className="flex items-baseline justify-between gap-3">
              {t.intl.ship}
              <span className="font-normal tabular-nums text-fg-muted">{shipAmount}</span>
            </span>
          }
          text={t.intl.shipText}
        />
        <ChoiceCard
          name="delivery"
          checked={value === 'pickup'}
          onChange={() => set('delivery', 'pickup')}
          title={
            <span className="flex items-baseline justify-between gap-3">
              {t.intl.pickup}
              <span className="font-normal text-ok">{t.free}</span>
            </span>
          }
          text={sh.pickup_instructions || t.intl.pickupText}
        />
      </fieldset>
      {freeOver}
      {error ? (
        <p id="delivery-error" role="alert" className="text-sm font-medium text-down">
          {error}
        </p>
      ) : null}
    </div>
  )
}

/** Where the amount goes in a sentence of the copy (rendered as <Amount>, in the shopper's numerals). */
const SLOT = '\u0000'

function FreeOver({ t, lang, minor, currency }: { t: CheckoutCopy; lang: Lang; minor: number; currency: string }) {
  const [before, after] = t.intl.freeOver(SLOT).split(SLOT)
  return (
    <p className="text-sm text-fg-muted">
      {before}
      <Amount minor={minor} currency={currency} lang={lang} />
      {after}
    </p>
  )
}

/** Country, street address, second line, city, state / region and postcode, labelled with the country's own rules. */
export function IntlAddressFields({ t, lang, link, state, set, errors }: { t: CheckoutCopy; lang: Lang; link: PublicLink; state: FormState; set: Setter; errors: FormErrors }) {
  if (!asksIntlAddress(state)) return null
  const rules = countryRules(link, state.country)
  const countries = link.address_form?.countries ?? []
  const err = (k: FieldKey) => intlIssue(t, k, errors[k])
  const optional = (label: string, required: boolean) => (required ? label : `${label} ${t.intl.optional}`)
  return (
    <>
      {countries.length > 1 ? (
        <Field label={t.intl.country} required error={err('country')}>
          <Select
            size="lg"
            name="country"
            autoComplete="country"
            value={state.country}
            onChange={(e) => {
              set('country', e.target.value)
              set('region', '')
            }}
          >
            {countries.map((c) => (
              <option key={c.country} value={c.country}>
                {countryName(c.country, lang)}
              </option>
            ))}
          </Select>
        </Field>
      ) : null}
      <Field label={t.intl.line1} required error={err('line1')}>
        <Input size="lg" name="line1" autoComplete="address-line1" placeholder={t.intl.line1Hint} value={state.line1} onChange={(e) => set('line1', e.target.value)} />
      </Field>
      <Field label={t.intl.line2} error={err('line2')}>
        <Input size="lg" name="line2" autoComplete="address-line2" value={state.line2} onChange={(e) => set('line2', e.target.value)} />
      </Field>
      <div className="grid gap-4 min-[440px]:grid-cols-2">
        <Field label={rules.city_label} required error={err('city')}>
          <Input size="lg" name="city" autoComplete="address-level2" value={state.city} onChange={(e) => set('city', e.target.value)} />
        </Field>
        <Field label={optional(rules.region_label, rules.region_required)} required={rules.region_required} error={err('region')}>
          {rules.regions?.length ? (
            <Select size="lg" name="region" autoComplete="address-level1" value={state.region} onChange={(e) => set('region', e.target.value)} placeholder={t.intl.regionPick}>
              {rules.regions.map((r) => (
                <option key={r.code} value={r.code}>
                  {r.name}
                </option>
              ))}
            </Select>
          ) : (
            <Input size="lg" name="region" autoComplete="address-level1" value={state.region} onChange={(e) => set('region', e.target.value)} />
          )}
        </Field>
      </div>
      <Field label={optional(rules.postcode_label, rules.postcode_required)} required={rules.postcode_required} error={err('post_code')}>
        <Input
          size="lg"
          name="post_code"
          autoComplete="postal-code"
          inputMode={rules.postcode_pattern === '^[0-9]{4}$' ? 'numeric' : 'text'}
          maxLength={12}
          placeholder={rules.postcode_example}
          value={state.postcode}
          onChange={(e) => set('postcode', e.target.value)}
          lang="en"
          className="max-w-[12rem]"
        />
      </Field>
    </>
  )
}
