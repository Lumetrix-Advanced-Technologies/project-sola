import { useId, useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { sales, salesKeys, type ShippingSettings, type ShippingSettingsUpdate } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Field, Input, Money, Switch, TagInput, Textarea, minorExponent, parseMoneyInput } from '@owletly/ui'
import { ProblemNotice } from '../../closer/components/ProblemNotice'

/**
 * The shop's own shipping, outside Bangladesh (founders' default of 2026-12-18, BUG-0490): checkout charges a flat rate
 * per order, free over a threshold, offers pickup, and ships to the countries listed (the workspace's own always). In
 * Bangladesh the inside / outside Dhaka charges are the Owletly team's, so nothing is shown there. When the settings
 * cannot be read (e.g. 503 workspace_unavailable while the workspace's model is unknown) the merchant is told so
 * instead of the form silently disappearing; a role without sales access (403) or a workspace without sales (404) sees
 * nothing.
 */
export function ShippingSetting({ canChange }: { canChange: boolean }) {
  const q = useOwletlyQuery(salesKeys.shipping(), (c, { signal }) => sales.getShipping(c, { signal }), { staleTime: 60_000 })
  if (!q.data) {
    if (!q.isError || (q.error instanceof ProblemError && (q.error.status === 403 || q.error.status === 404))) return null
    return <ProblemNotice compact error={q.error} title="Could not load your shipping settings" onRetry={() => void q.refetch()} />
  }
  if (!q.data.editable) return null
  return <ShippingForm key={JSON.stringify(q.data)} saved={q.data} canChange={canChange} />
}

/** Minor units as the amount a merchant types ("9.95"); '' for zero when zero means "off". */
export function amountText(minor: number, currency: string, blankZero = false): string {
  if (blankZero && minor === 0) return ''
  const exp = minorExponent(currency)
  return exp === 0 ? String(minor) : (minor / 10 ** exp).toFixed(exp)
}

/** What the form sends: amounts in minor units, ISO country codes; null + the field when an amount cannot be read. */
export function shippingUpdate(d: Draft, currency: string): { update: ShippingSettingsUpdate } | { field: 'flat' | 'freeOver' } {
  const flat = d.flat.trim() ? parseMoneyInput(d.flat, currency) : 0n
  if (flat === null || flat < 0n) return { field: 'flat' }
  const freeOver = d.freeOver.trim() ? parseMoneyInput(d.freeOver, currency) : 0n
  if (freeOver === null || freeOver < 0n) return { field: 'freeOver' }
  return {
    update: {
      shipping_flat_rate_minor: Number(flat),
      free_delivery_over_minor: Number(freeOver),
      pickup_enabled: d.pickup,
      pickup_instructions: d.instructions.trim(),
      ship_to_countries: d.countries.map((c) => c.trim().toUpperCase()).filter(Boolean),
    },
  }
}

export interface Draft {
  flat: string
  freeOver: string
  pickup: boolean
  instructions: string
  countries: string[]
}

function ShippingForm({ saved, canChange }: { saved: ShippingSettings; canChange: boolean }) {
  const qc = useQueryClient()
  const id = useId()
  const cur = saved.currency
  const [d, setD] = useState<Draft>(() => ({
    flat: amountText(saved.shipping_flat_rate_minor, cur),
    freeOver: amountText(saved.free_delivery_over_minor, cur, true),
    pickup: saved.pickup_enabled,
    instructions: saved.pickup_instructions,
    countries: saved.ship_to_countries.filter((c) => c !== saved.country),
  }))
  const [bad, setBad] = useState<'flat' | 'freeOver' | null>(null)
  const save = useOwletlyMutation((c, input: ShippingSettingsUpdate) => sales.updateShipping(c, input), {
    onSuccess: (res) => qc.setQueryData(salesKeys.shipping(), res),
  })
  const set = (patch: Partial<Draft>) => setD((x) => ({ ...x, ...patch }))
  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    const r = shippingUpdate(d, cur)
    if ('field' in r) {
      setBad(r.field)
      return
    }
    setBad(null)
    save.mutate(r.update)
  }
  const disabled = !canChange || save.isPending
  return (
    <form onSubmit={onSubmit} className="flex flex-col gap-3 rounded-lg border border-line bg-surface p-3" aria-labelledby={`${id}-title`} noValidate>
      <div>
        <h3 id={`${id}-title`} className="text-sm font-medium text-fg">
          Shipping on your checkout pages
        </h3>
        <p className="mt-0.5 text-xs text-fg-subtle">
          Customers give an address in {saved.ship_to_countries.length > 1 ? 'one of the countries you ship to' : 'your country'}; the phone is optional. Now:{' '}
          {saved.shipping_flat_rate_minor === 0 ? 'free shipping' : <Money minor={saved.shipping_flat_rate_minor} currency={cur} fraction="auto" />}
          {saved.shipping_flat_rate_minor > 0 && saved.free_delivery_over_minor > 0 ? (
            <>
              , free over <Money minor={saved.free_delivery_over_minor} currency={cur} fraction="auto" />
            </>
          ) : null}
          {saved.pickup_enabled ? ', pickup offered' : ''}.
        </p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={`Flat rate per order (${cur})`} help="0 = free shipping." error={bad === 'flat' ? 'Enter an amount, like 9.95.' : undefined}>
          <Input inputMode="decimal" value={d.flat} onChange={(e) => set({ flat: e.target.value })} disabled={disabled} />
        </Field>
        <Field label={`Free shipping over (${cur})`} help="Leave empty for no threshold." error={bad === 'freeOver' ? 'Enter an amount, like 100.' : undefined}>
          <Input inputMode="decimal" value={d.freeOver} onChange={(e) => set({ freeOver: e.target.value })} disabled={disabled} />
        </Field>
      </div>
      <div className="flex items-start gap-3">
        <Switch id={`${id}-pickup`} checked={d.pickup} onCheckedChange={(v) => set({ pickup: v })} disabled={disabled} className="mt-0.5" />
        <label htmlFor={`${id}-pickup`} className="text-sm text-fg">
          Customers may pick up their order (free)
        </label>
      </div>
      {d.pickup ? (
        <Field label="Where and when to pick up" help="Shown at checkout. Up to 300 characters.">
          <Textarea rows={2} maxLength={300} value={d.instructions} onChange={(e) => set({ instructions: e.target.value })} disabled={disabled} />
        </Field>
      ) : null}
      <Field label="Also ship to" help={`Country codes, like NZ, US. ${saved.country} is always included.`}>
        <TagInput value={d.countries} onChange={(v) => set({ countries: v.map((c) => String(c).trim().toUpperCase()).filter(Boolean) })} disabled={disabled} placeholder="NZ" />
      </Field>
      {save.error ? <ProblemNotice compact error={save.error} title="Could not save shipping" /> : null}
      <div className="flex items-center gap-3">
        <Button type="submit" size="sm" loading={save.isPending} disabled={!canChange}>
          Save shipping
        </Button>
        {canChange ? null : <span className="text-xs text-fg-subtle">Only the owner, admins and sales staff can change this.</span>}
      </div>
    </form>
  )
}
