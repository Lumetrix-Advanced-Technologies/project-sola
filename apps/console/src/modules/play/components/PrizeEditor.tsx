import { useState } from 'react'
import { ArrowDown, ArrowUp, ChevronDown, Lock, Plus, Trash2 } from 'lucide-react'
import type { PrizeType } from '@owletly/sdk/modules/play'
import { stock } from '@owletly/sdk/modules/stock'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Field, IconButton, Input, Select, Switch, Tooltip, cn, formatMoney, parseMoneyInput } from '@owletly/ui'
import { ProductSearch } from '../../live/components/ProductSearch'
import { blankPrize, type PrizeDraft } from '../lib/draft'
import { PRIZE_TYPE } from '../lib/labels'
import { pct } from '../lib/format'

const TYPES: PrizeType[] = ['percent_off', 'amount_off', 'free_delivery', 'gift_product', 'nothing']

function GiftName({ id }: { id: string }) {
  const q = useOwletlyQuery(['play', 'gift', id], (c, { signal }) => stock.getProduct(c, id, { signal }), { enabled: Boolean(id), staleTime: 5 * 60_000 })
  if (!id) return null
  return <span className="truncate text-sm text-fg">{q.data?.name ?? (q.isError ? 'Product not found in Stock' : 'Loading product…')}</span>
}

/** Typed major units → "৳1,000" (the typed text when it is not a number yet). */
function fmt(typed: string, currency: string): string {
  const v = parseMoneyInput(typed, currency)
  return v === null ? typed : formatMoney(v, { currency, fraction: 'auto' })
}

/** One-line summary of a prize's terms for the collapsed row. */
function termsSummary(p: PrizeDraft, defaultValidity: number, currency: string): string {
  if (p.type === 'nothing') return p.maxAwards ? `Comes up at most ${p.maxAwards} times` : 'No voucher, no terms'
  const parts: string[] = []
  parts.push(p.minOrder ? `orders from ${fmt(p.minOrder, currency)}` : 'any order')
  parts.push(`valid ${p.validityDays || defaultValidity} days`)
  parts.push(p.maxAwards ? `${p.maxAwards} available` : 'no stock limit')
  if (p.type === 'percent_off' && p.maxDiscount) parts.push(`capped at ${fmt(p.maxDiscount, currency)}`)
  const s = parts.join(', ')
  return s.charAt(0).toUpperCase() + s.slice(1)
}

function PrizeRow({
  p,
  index,
  count,
  chance,
  expectedCost,
  errors,
  readOnly,
  defaultValidity,
  currency,
  onChange,
  onRemove,
  onMove,
}: {
  p: PrizeDraft
  index: number
  count: number
  chance: number
  expectedCost: number
  errors: Record<string, string>
  readOnly: boolean
  defaultValidity: number
  currency: string
  onChange: (patch: Partial<PrizeDraft>) => void
  onRemove: () => void
  onMove: (dir: -1 | 1) => void
}) {
  const k = `prizes[${index}].`
  const err = (f: string) => errors[k + f]
  const termsHaveError = ['min_order_minor', 'validity_days', 'max_discount_minor', 'cost_minor', 'max_awards', 'gift_product_id', 'label_bn'].some((f) => err(f))
  const [open, setOpen] = useState(false)
  const showTerms = open || termsHaveError
  const frozen = p.awarded > 0
  const termsLocked = readOnly || frozen
  const none = p.type === 'nothing'
  const name = p.label || `Prize ${index + 1}`
  return (
    <li className={cn('flex flex-col gap-2 px-4 py-3', !p.active && 'bg-surface-2/60')}>
      <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-2 gap-y-2 md:grid-cols-[auto_minmax(0,1.4fr)_150px_120px_112px_auto]">
        <label className="relative mt-1.5 inline-flex size-6 shrink-0 cursor-pointer overflow-hidden rounded-full ring-1 ring-fg/20 focus-within:ring-2 focus-within:ring-[var(--play-ink)]" title="Segment colour">
          <span className="sr-only">Colour of {name}</span>
          <span aria-hidden="true" className="absolute inset-0" style={{ background: p.color }} />
          <input type="color" value={p.color.slice(0, 7)} onChange={(e) => onChange({ color: e.target.value })} disabled={readOnly} className="absolute inset-0 size-full cursor-pointer opacity-0" />
        </label>
        <Field error={err('label')} className="min-w-0">
          <Input aria-label={`Label of prize ${index + 1}`} value={p.label} onChange={(e) => onChange({ label: e.target.value })} placeholder="10% off" disabled={readOnly} maxLength={60} />
        </Field>
        <div className="flex items-center justify-end gap-0.5 md:order-last">
          <IconButton aria-label={`Move ${name} up`} size="sm" disabled={readOnly || index === 0} onClick={() => onMove(-1)}>
            <ArrowUp />
          </IconButton>
          <IconButton aria-label={`Move ${name} down`} size="sm" disabled={readOnly || index === count - 1} onClick={() => onMove(1)}>
            <ArrowDown />
          </IconButton>
          <Tooltip content={frozen ? 'Already won, so it stays as a record. Switch it off instead.' : `Remove ${name}`}>
            <span>
              <IconButton aria-label={`Remove ${name}`} size="sm" disabled={readOnly || frozen} onClick={onRemove}>
                <Trash2 />
              </IconButton>
            </span>
          </Tooltip>
        </div>
        <Field error={err('type')} className="col-span-3 min-w-0 md:col-span-1">
          <Select
            aria-label={`Type of ${name}`}
            value={p.type}
            onChange={(e) => {
              const type = e.target.value as PrizeType
              onChange({ type, percent: type === 'percent_off' && !p.percent ? '10' : p.percent })
            }}
            disabled={termsLocked}
            options={TYPES.map((t) => ({ value: t, label: PRIZE_TYPE[t].label }))}
          />
        </Field>
        <Field error={err('value')} className="col-span-3 min-w-0 md:col-span-1">
          {p.type === 'percent_off' ? (
            <Input aria-label={`Percent off for ${name}`} value={p.percent} onChange={(e) => onChange({ percent: e.target.value })} trailing="%" inputMode="decimal" disabled={termsLocked} className="tabular-nums" />
          ) : p.type === 'amount_off' || p.type === 'gift_product' ? (
            <Input
              aria-label={p.type === 'gift_product' ? `Cost of the gift for ${name}` : `Amount off for ${name}`}
              value={p.amount}
              onChange={(e) => onChange({ amount: e.target.value })}
              leading="৳"
              placeholder={p.type === 'gift_product' ? 'Cost' : '100'}
              inputMode="decimal"
              disabled={termsLocked}
              className="tabular-nums"
            />
          ) : (
            <p className="flex h-8.5 items-center text-xs text-fg-subtle">{p.type === 'free_delivery' ? 'Delivery charge waived' : 'No voucher'}</p>
          )}
        </Field>
        <Field error={err('weight')} className="col-span-3 min-w-0 md:col-span-1">
          <Input
            aria-label={`Weight of ${name}`}
            value={p.weight}
            onChange={(e) => onChange({ weight: e.target.value })}
            inputMode="numeric"
            disabled={readOnly}
            trailing={<span className="tabular-nums">{p.active ? pct(chance) : 'off'}</span>}
            className="tabular-nums"
            title="Relative weight. The chance is this weight divided by the sum of all weights that can come up."
          />
        </Field>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 pl-8 text-xs text-fg-muted">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          aria-expanded={showTerms}
          className="inline-flex items-center gap-1 rounded-sm text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--play-ink)]"
        >
          <ChevronDown className={cn('size-3.5 transition-transform', showTerms && 'rotate-180')} aria-hidden="true" />
          {termsSummary(p, defaultValidity, currency)}
        </button>
        {expectedCost > 0 ? (
          <span>
            Costs about {formatMoney(expectedCost, { currency, fraction: 'auto' })} each{p.cost ? ' (set by hand)' : ''}
          </span>
        ) : null}
        {frozen ? (
          <span className="inline-flex items-center gap-1 text-fg-subtle">
            <Lock className="size-3" aria-hidden="true" />
            Won {p.awarded} {p.awarded === 1 ? 'time' : 'times'}: type and terms are fixed
          </span>
        ) : null}
        <label className="ml-auto inline-flex items-center gap-2">
          <span>{p.active ? 'On' : 'Off'}</span>
          <Switch checked={p.active} onCheckedChange={(v) => onChange({ active: v })} disabled={readOnly} size="sm" tone="product" aria-label={`${name} can come up`} />
        </label>
      </div>
      {showTerms ? (
        <div className="ml-8 grid gap-3 rounded-md border border-line bg-surface-2/50 p-3 sm:grid-cols-2 lg:grid-cols-3">
          <Field label="Bangla label" error={err('label_bn')}>
            <Input value={p.label_bn} onChange={(e) => onChange({ label_bn: e.target.value })} lang="bn" className="text-[14px]" placeholder="১০% ছাড়" disabled={readOnly} maxLength={60} />
          </Field>
          <Field label="How many to give" help="Empty means no limit." error={err('max_awards')}>
            <Input value={p.maxAwards} onChange={(e) => onChange({ maxAwards: e.target.value })} inputMode="numeric" placeholder="No limit" disabled={readOnly} className="tabular-nums" />
          </Field>
          {!none ? (
            <>
              <Field label="Minimum order" error={err('min_order_minor')}>
                <Input value={p.minOrder} onChange={(e) => onChange({ minOrder: e.target.value })} leading="৳" inputMode="decimal" placeholder="Any order" disabled={termsLocked} className="tabular-nums" />
              </Field>
              <Field label="Valid for" error={err('validity_days')}>
                <Input
                  value={p.validityDays}
                  onChange={(e) => onChange({ validityDays: e.target.value })}
                  trailing="days"
                  inputMode="numeric"
                  placeholder={String(defaultValidity)}
                  disabled={termsLocked}
                  className="tabular-nums"
                />
              </Field>
              {p.type === 'percent_off' ? (
                <Field label="Largest discount" help="Empty means no cap." error={err('max_discount_minor')}>
                  <Input value={p.maxDiscount} onChange={(e) => onChange({ maxDiscount: e.target.value })} leading="৳" inputMode="decimal" placeholder="No cap" disabled={termsLocked} className="tabular-nums" />
                </Field>
              ) : null}
              <Field label="Cost for the budget" help="Empty works it out from the prize." error={err('cost_minor')}>
                <Input value={p.cost} onChange={(e) => onChange({ cost: e.target.value })} leading="৳" inputMode="decimal" placeholder="Automatic" disabled={termsLocked} className="tabular-nums" />
              </Field>
              {p.type === 'gift_product' ? (
                <Field label="Gift product" required error={err('gift_product_id')} className="sm:col-span-2 lg:col-span-3">
                  <div className="flex flex-col gap-1.5">
                    {p.giftProductId ? (
                      <span className="flex items-center gap-2">
                        {p.giftName ? <span className="truncate text-sm text-fg">{p.giftName}</span> : <GiftName id={p.giftProductId} />}
                        {!termsLocked ? (
                          <Button size="sm" variant="ghost" onClick={() => onChange({ giftProductId: '', giftName: '' })}>
                            Change
                          </Button>
                        ) : null}
                      </span>
                    ) : (
                      <ProductSearch
                        onPick={(prod) => onChange({ giftProductId: prod.id, giftName: prod.name, amount: p.amount || String(Math.round(prod.cost_minor / 100) || '') })}
                        disabled={termsLocked}
                        placeholder="Search the product to give away"
                      />
                    )}
                  </div>
                </Field>
              ) : null}
            </>
          ) : null}
        </div>
      ) : null}
    </li>
  )
}

export function PrizeEditor({
  prizes,
  chances,
  costs,
  errors,
  readOnly,
  defaultValidity,
  currency,
  onChange,
}: {
  prizes: PrizeDraft[]
  chances: Map<string, number>
  costs: Map<string, number>
  errors: Record<string, string>
  readOnly: boolean
  defaultValidity: number
  currency: string
  onChange: (next: PrizeDraft[]) => void
}) {
  const update = (key: string, patch: Partial<PrizeDraft>) => onChange(prizes.map((p) => (p.key === key ? { ...p, ...patch } : p)))
  return (
    <div className="flex flex-col">
      {prizes.length ? (
        <div className="hidden grid-cols-[24px_minmax(0,1.4fr)_150px_120px_112px_84px] gap-x-2 border-y border-line bg-surface-2/60 px-4 py-2 text-xs font-medium text-fg-subtle md:grid">
          <span />
          <span>Label</span>
          <span>Type</span>
          <span>Value</span>
          <span>Weight and chance</span>
          <span className="sr-only">Order</span>
        </div>
      ) : null}
      <ul className="divide-y divide-line" aria-label="Prizes">
        {prizes.map((p, i) => (
          <PrizeRow
            key={p.key}
            p={p}
            index={i}
            count={prizes.length}
            chance={chances.get(p.key) ?? 0}
            expectedCost={costs.get(p.key) ?? 0}
            errors={errors}
            readOnly={readOnly}
            defaultValidity={defaultValidity}
            currency={currency}
            onChange={(patch) => update(p.key, patch)}
            onRemove={() => onChange(prizes.filter((x) => x.key !== p.key))}
            onMove={(dir) => {
              const next = [...prizes]
              const j = i + dir
              if (j < 0 || j >= next.length) return
              ;[next[i], next[j]] = [next[j]!, next[i]!]
              onChange(next)
            }}
          />
        ))}
      </ul>
      {!readOnly ? (
        <div className="flex flex-wrap gap-2 border-t border-line px-4 py-3">
          <Button size="sm" variant="secondary" icon={<Plus />} onClick={() => onChange([...prizes, blankPrize(prizes.length)])} disabled={prizes.length >= 24}>
            Add prize
          </Button>
          {!prizes.some((p) => p.type === 'nothing') ? (
            <Button
              size="sm"
              variant="ghost"
              icon={<Plus />}
              onClick={() => onChange([...prizes, { ...blankPrize(prizes.length, 'nothing'), label: 'Try again', label_bn: 'আবার চেষ্টা করুন', weight: '25' }])}
              disabled={prizes.length >= 24}
            >
              Add “Try again”
            </Button>
          ) : null}
          <span className="ml-auto self-center text-xs text-fg-subtle">{prizes.length} of 24</span>
        </div>
      ) : null}
    </div>
  )
}
