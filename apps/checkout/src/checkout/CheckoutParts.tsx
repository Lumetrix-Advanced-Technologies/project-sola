import { lazy, Suspense, useId, type ReactNode } from 'react'
import { Minus, Plus } from 'lucide-react'
import { Spinner, cn } from '@owletly/ui'
import { type PaymentOption, type PublicLine, type PublicLink } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import { Thumb } from '../components/Thumb'
import { fmtFor, type Lang } from '../lib/lang'
import { useCheckoutCopy, type CheckoutCopy } from './copy'
import {
  choiceLine,
  groupCode,
  isOnlineChoice,
  type TaxShown,
  type TotalShown,
} from './form'

const RemovedLine = lazy(() => import('./LineExtras').then((m) => ({ default: m.RemovedLine })))
const VariantPick = lazy(() => import('./LineExtras').then((m) => ({ default: m.VariantPick })))

// ───────────────────────────── pieces ─────────────────────────────

export function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="pb-9">
      <div className="mb-3 flex items-baseline justify-between gap-3">
        <h2 id={id} className="font-display text-md font-medium text-fg">
          {title}
        </h2>
        {aside}
      </div>
      {children}
    </section>
  )
}

/** The quote names districts in English (what orders store); show the shopper's spelling. */
export function districtLabel(name: string | undefined, link: PublicLink, f: ReturnType<typeof fmtFor>): string {
  if (!name) return ''
  const d = link.districts?.find((x) => x.name === name || x.id === name)
  return d ? f.pick(d.name, d.name_bn) : name
}

/** "M, red" — leaving out what the product name already says ("Three-Piece (L)" needs no "L"). */
function attributesText(line: PublicLine, name: string): string {
  const values = line.variant ? [line.variant] : Object.values(line.attributes ?? {}).filter(Boolean)
  return values.filter((v) => !new RegExp(`\\b${v.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\b`, 'i').test(name)).join(', ')
}

export function LineRow({
  line,
  qty,
  removed,
  variantId,
  lang,
  canEdit,
  canRemove,
  variantError,
  quotedUnit,
  onQty,
  onRemoved,
  onVariant,
}: {
  line: PublicLine
  qty: number
  removed: boolean
  variantId: string
  lang: Lang
  canEdit: boolean
  canRemove: boolean
  variantError?: string
  /** The live quote's unit price for this line (or its chosen variant). */
  quotedUnit?: number
  onQty: (q: number) => void
  onRemoved: (r: boolean) => void
  onVariant: (v: string) => void
}) {
  const t = useCheckoutCopy(lang)
  const f = fmtFor(lang)
  const name = f.pick(line.name, line.name_bn)
  const max = Math.max(1, Math.floor(Number(line.max_qty) || 1))
  const unit = quotedUnit ?? line.unit_price_minor
  const onSale = line.list_price_minor > unit
  const priceNote = line.price_rule && line.price_rule !== 'base' ? (line.event_name ?? line.price_detail) : ''
  const attrs = attributesText(line, name)

  if (removed) {
    return (
      <Suspense fallback={<li className="h-[72px]" />}>
        <RemovedLine name={name} label={t.removedLine} action={t.addBack} onRestore={() => onRemoved(false)} />
      </Suspense>
    )
  }

  return (
    <li className="flex gap-3.5 py-4">
      <Thumb src={line.image_url} name={line.name} className="size-[72px]" />
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex items-start justify-between gap-3">
          <p className="min-w-0 font-medium leading-snug text-fg">{name}</p>
          <p className="shrink-0 font-medium tabular-nums text-fg">
            <Amount minor={Math.round(unit * qty)} currency={line.currency} lang={lang} />
          </p>
        </div>
        {attrs || (canEdit && canRemove) ? (
          <div className="flex min-h-6 items-center justify-between gap-3">
            <p className="min-w-0 truncate text-sm text-fg-subtle">{attrs}</p>
            {canEdit && canRemove ? (
              <button type="button" onClick={() => onRemoved(true)} className="-mr-2 shrink-0 rounded-md px-2 py-1 text-sm text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
                {t.removeLine}
                <span className="sr-only">: {name}</span>
              </button>
            ) : null}
          </div>
        ) : null}
        {line.pre_order || (!line.available && !line.variant_required) || priceNote ? (
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs">
            {!line.available && !line.variant_required ? <span className="rounded-full bg-down/10 px-2 py-0.5 font-medium text-down">{t.unavailable}</span> : null}
            {line.pre_order ? <span className="rounded-full bg-info/10 px-2 py-0.5 font-medium text-info">{t.preOrder}</span> : null}
            {priceNote ? <span className="rounded-full bg-accent-soft px-2 py-0.5 font-medium text-fg">{priceNote}</span> : null}
          </div>
        ) : null}
        {line.variant_required && line.variants?.length ? (
          <Suspense fallback={<div className="mt-2.5 h-12" />}>
            <VariantPick line={line} value={variantId} error={variantError} placeholder={t.chooseVariant} unavailable={t.unavailable} onChange={onVariant} />
          </Suspense>
        ) : null}
        <div className="mt-auto flex items-center justify-between gap-3 pt-2.5">
          <p className="min-w-0 whitespace-nowrap text-xs tabular-nums text-fg-subtle">
            {onSale ? (
              <>
                <span className="sr-only">{t.was} </span>
                <Amount minor={line.list_price_minor} currency={line.currency} lang={lang} strike className="mr-1.5 text-fg-faint" />
              </>
            ) : null}
            <Amount minor={unit} currency={line.currency} lang={lang} /> {t.each}
          </p>
          {canEdit ? (
            <div className="flex shrink-0 items-center rounded-full border border-line-strong bg-surface" role="group" aria-label={name}>
                <StepButton label={t.remove1} disabled={qty <= 1} onClick={() => onQty(qty - 1)}>
                  <Minus />
                </StepButton>
                <output aria-live="polite" aria-label={t.qtyOf(name, f.num(qty))} className="w-8 text-center text-sm font-medium tabular-nums text-fg">
                  {f.num(qty)}
                </output>
                <StepButton label={t.add1} disabled={qty >= max} onClick={() => onQty(qty + 1)}>
                  <Plus />
                </StepButton>
            </div>
          ) : (
            <span className="text-sm tabular-nums text-fg-muted">× {f.num(qty)}</span>
          )}
        </div>
      </div>
    </li>
  )
}

function StepButton({ label, disabled, onClick, children }: { label: string; disabled: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-label={label}
      disabled={disabled}
      onClick={onClick}
      className="flex size-11 items-center justify-center rounded-full text-fg transition-colors hover:bg-surface-2 disabled:text-fg-faint disabled:hover:bg-transparent [&_svg]:size-4"
    >
      {children}
    </button>
  )
}

/** A radio card (exported for the international delivery choice, IntlAddress.tsx). */
export function ChoiceCard({ name, checked, onChange, title, text }: { name: string; checked: boolean; onChange: () => void; title: ReactNode; text?: ReactNode }) {
  return (
    <label
      className={cn(
        // owl-press: the card dips a hair on press; border and ring ease in 160 ms
        'owl-press flex min-h-14 cursor-pointer items-start gap-3.5 rounded-xl border bg-surface px-4 py-3.5 active:scale-[0.99] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus has-[:focus-visible]:ring-offset-2 has-[:focus-visible]:ring-offset-bg',
        checked ? 'border-fg shadow-[0_0_0_1px_var(--color-fg)]' : 'border-line hover:border-line-strong',
      )}
    >
      <input type="radio" name={name} checked={checked} onChange={onChange} className="sr-only" />
      <span aria-hidden="true" className={cn('mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full border-2', checked ? 'border-fg' : 'border-line-strong')}>
        {/* the dot pops in on the pop spring (360 ms, transform only) */}
        <span className={cn('size-2.5 rounded-full bg-fg transition-[opacity,scale] duration-[360ms] ease-spring-pop', checked ? 'scale-100 opacity-100' : 'scale-50 opacity-0')} />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block font-medium text-fg">{title}</span>
        {text ? <span className="mt-0.5 block text-sm text-fg-muted">{text}</span> : null}
      </span>
    </label>
  )
}

export function PayChoice({ option, lang, t, checked, onChange }: { option: PaymentOption; lang: Lang; t: CheckoutCopy; checked: boolean; onChange: () => void }) {
  const f = fmtFor(lang)
  const test = option.kind === 'online' && option.mode && option.mode !== 'live'
  return (
    <ChoiceCard
      name="payment"
      checked={checked}
      onChange={onChange}
      title={
        <>
          {f.pick(option.label, option.label_bn)}
          {test ? (
            <span title={t.testModeHint} className="ml-2 rounded-sm border border-dashed border-degraded/60 px-1.5 py-px align-[1px] text-2xs font-medium text-fg-muted">
              {t.testMode}
              <span className="sr-only">: {t.testModeHint}</span>
            </span>
          ) : null}
        </>
      }
      text={choiceLine(option, lang, { cod: t.codText, advance: t.advanceText, online: t.onlineText })}
    />
  )
}

export function Summary({
  t,
  lang,
  currency,
  totals,
  shown,
  tax,
  settling,
  districtName,
  voucher,
  payment,
  deliveryLabel,
}: {
  t: CheckoutCopy
  lang: Lang
  currency: string
  totals: { items_minor: number; item_count: number; discount_minor: number; delivery_minor: number; total_minor: number; deliveryKnown: boolean }
  shown: TotalShown
  tax: TaxShown | null
  settling: boolean
  districtName: string
  voucher: string
  payment: string
  /** Outside Bangladesh: "Shipping" or "Pickup" instead of "Delivery to <district>" (BUG-0490). */
  deliveryLabel?: string
}) {
  const f = fmtFor(lang)
  return (
    <dl className="flex flex-col gap-2.5 text-sm" aria-busy={settling || undefined}>
      <Row label={t.itemsLine(f.num(totals.item_count))} value={<Amount minor={totals.items_minor} currency={currency} lang={lang} />} />
      <Row
        label={deliveryLabel ?? (districtName && totals.deliveryKnown ? t.deliveryTo(districtName) : t.deliveryLine)}
        value={
          !totals.deliveryKnown ? (
            <span className="text-fg-subtle">{t.deliveryPending}</span>
          ) : totals.delivery_minor === 0 ? (
            <span className="font-medium text-ok">{t.free}</span>
          ) : (
            <Amount minor={totals.delivery_minor} currency={currency} lang={lang} />
          )
        }
      />
      {totals.discount_minor > 0 ? (
        <Row
          label={voucher ? `${t.discount} (${groupCode(voucher)})` : t.discount}
          value={
            <span className="text-ok">
              −<Amount minor={totals.discount_minor} currency={currency} lang={lang} />
            </span>
          }
        />
      ) : null}
      {tax && !tax.included ? <Row label={t.taxLine(tax.label)} value={<Amount minor={tax.minor} currency={currency} lang={lang} />} /> : null}
      <div className="mt-1 flex items-baseline justify-between gap-4 border-t border-line pt-3.5">
        <dt className="flex items-center gap-2 font-medium text-fg">
          {shown === 'partial' ? t.totalBeforeTax : t.total}
          {settling ? <Spinner className="size-3.5 text-fg-subtle" label={t.updating} /> : null}
        </dt>
        <dd className={cn('font-display text-xl font-semibold tabular-nums text-fg transition-opacity', settling && 'opacity-60')}>
          <TotalAmount shown={shown} minor={totals.total_minor} currency={currency} lang={lang} />
        </dd>
      </div>
      {payment === 'cod' ? (
        <p className="text-right text-xs text-fg-subtle">{t.payOnDelivery}</p>
      ) : isOnlineChoice(payment) ? (
        <p className="text-right text-xs text-fg-subtle">{t.payNowNote}</p>
      ) : null}
      {tax?.included ? <p className="text-right text-xs text-fg-subtle">{t.taxIncluded(tax.label)}</p> : null}
    </dl>
  )
}

/** The total, or a dash while the first quote is on its way (said as `pendingLabel` where no spinner says it). */
export function TotalAmount({ shown, minor, currency, lang, pendingLabel }: { shown: TotalShown; minor: number; currency: string; lang: Lang; pendingLabel?: string }) {
  if (shown === 'pending')
    return (
      <>
        <span aria-hidden="true">—</span>
        {pendingLabel ? <span className="sr-only">{pendingLabel}</span> : null}
      </>
    )
  return <Amount minor={minor} currency={currency} lang={lang} />
}

function Row({ label, value }: { label: ReactNode; value: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <dt className="text-fg-muted">{label}</dt>
      <dd className="tabular-nums text-fg">{value}</dd>
    </div>
  )
}
