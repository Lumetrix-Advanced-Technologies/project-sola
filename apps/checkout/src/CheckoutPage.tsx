import { useId, useMemo, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from 'react'
import { Check, Minus, Plus, TriangleAlert } from 'lucide-react'
import { Button, Field, Input, Select, Textarea, Wordmark, cn, formatDateTime, formatMoney, toBengaliDigits } from '@sola/ui'
import { DISTRICTS, DIVISIONS, districtById } from './districts'
import type { CheckoutLine, CheckoutOrder } from './fixture'
import { COPY, type Lang } from './i18n'
import { clampQty, computeTotals, isInsideDhaka, normalizeBdMobile, validate, type FormErrors, type FormValues, type Payment } from './order'

interface Props {
  order: CheckoutOrder
  lang: Lang
  onLang: (l: Lang) => void
}

export function CheckoutPage({ order, lang, onLang }: Props) {
  const t = COPY[lang]
  const money = (minor: number) => formatMoney(minor, { fraction: 'auto', numerals: lang === 'bn' ? 'beng' : 'latn' })
  const num = (n: number | string) => (lang === 'bn' ? toBengaliDigits(String(n)) : String(n))

  const [lines, setLines] = useState<CheckoutLine[]>(order.lines)
  const [payment, setPayment] = useState<Payment>('cod')
  const [values, setValues] = useState<FormValues>({ name: order.customer.name, phone: order.customer.phone, district: '', area: '', address: '', note: '' })
  const [errors, setErrors] = useState<FormErrors>({})
  const [attempted, setAttempted] = useState(false)
  const [placed, setPlaced] = useState<{ number: string; phone: string } | null>(null)
  const formRef = useRef<HTMLFormElement>(null)

  const totals = useMemo(() => computeTotals(order, lines, values.district, payment), [order, lines, values.district, payment])

  const set = <K extends keyof FormValues>(k: K, v: FormValues[K]) => {
    const next = { ...values, [k]: v }
    setValues(next)
    if (attempted) setErrors(validate(next))
  }

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    const errs = validate(values)
    setAttempted(true)
    setErrors(errs)
    const first = (['name', 'phone', 'district', 'address'] as const).find((k) => errs[k])
    if (first) {
      // Errors render on the next commit, so find the control by name rather than by aria-invalid.
      const el = formRef.current?.elements.namedItem(first)
      if (el instanceof HTMLElement) {
        el.focus({ preventScroll: true })
        el.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }
      return
    }
    // TODO(checkout): POST /public/v1/checkout/{token}/confirm with an Idempotency-Key once the module lands.
    setPlaced({ number: `DT-${String(Date.now()).slice(-6)}`, phone: normalizeBdMobile(values.phone) ?? values.phone })
    window.scrollTo({ top: 0 })
  }

  if (placed) {
    return (
      <Frame order={order} lang={lang} onLang={onLang}>
        <section className="flex flex-col items-center py-14 text-center" aria-live="polite">
          <span className="flex size-16 items-center justify-center rounded-full bg-accent text-ink">
            <Check className="size-8" strokeWidth={2.25} aria-hidden="true" />
          </span>
          <h1 className="mt-6 font-display text-2xl font-semibold text-fg">{t.placedTitle}</h1>
          <p className="mt-2 max-w-[32ch] text-fg-muted">{t.placedText(num(placed.phone))}</p>
          <dl className="mt-8 w-full rounded-xl border border-line bg-surface px-5 py-4 text-left">
            <div className="flex justify-between gap-4 text-sm">
              <dt className="text-fg-subtle">{t.orderNo}</dt>
              <dd className="font-medium tabular-nums text-fg">{num(placed.number)}</dd>
            </div>
            <div className="mt-2 flex justify-between gap-4 text-sm">
              <dt className="text-fg-subtle">{t.total}</dt>
              <dd className="font-medium tabular-nums text-fg">{money(totals.totalMinor)}</dd>
            </div>
          </dl>
          {payment === 'advance' ? <p className="mt-4 text-sm text-fg-muted">{t.payNext}</p> : null}
        </section>
      </Frame>
    )
  }

  const errorCount = Object.keys(errors).length
  const district = districtById(values.district)

  return (
    <Frame order={order} lang={lang} onLang={onLang}>
      <form ref={formRef} onSubmit={onSubmit} noValidate className="pb-32">
        <header className="pb-6 pt-2">
          <h1 className="font-display text-[26px] font-semibold leading-tight tracking-[-0.015em] text-fg">{t.title}</h1>
          <p className="mt-2 text-fg-muted">{t.subtitle}</p>
        </header>

        <Section title={t.items}>
          <ul className="divide-y divide-line rounded-xl border border-line bg-surface">
            {lines.map((l) => (
              <LineItem
                key={l.id}
                line={l}
                lang={lang}
                money={money}
                num={num}
                onQty={(q) => setLines((ls) => ls.map((x) => (x.id === l.id ? { ...x, qty: clampQty(q, x.maxQty) } : x)))}
              />
            ))}
          </ul>
        </Section>

        <Section title={t.delivery}>
          <div className="flex flex-col gap-4">
            <Field label={t.name} required error={errors.name ? t.errName : undefined}>
              <Input size="lg" name="name" autoComplete="name" value={values.name} onChange={(e) => set('name', e.target.value)} />
            </Field>
            <Field label={t.phone} required help={t.phoneHelp} error={errors.phone ? t.errPhone : undefined}>
              <Input
                size="lg"
                name="phone"
                type="tel"
                inputMode="tel"
                autoComplete="tel-national"
                placeholder="01XXXXXXXXX"
                value={values.phone}
                onChange={(e) => set('phone', e.target.value)}
              />
            </Field>
            <div className="grid gap-4 min-[420px]:grid-cols-2">
              <Field label={t.district} required error={errors.district ? t.errDistrict : undefined}>
                <Select size="lg" name="district" autoComplete="address-level1" value={values.district} onChange={(e) => set('district', e.target.value)} placeholder={t.districtPick}>
                  {DIVISIONS.map((div) => (
                    <optgroup key={div.id} label={div[lang]}>
                      {DISTRICTS.filter((d) => d.division === div.id).map((d) => (
                        <option key={d.id} value={d.id}>
                          {lang === 'bn' ? d.bn : d.en}
                        </option>
                      ))}
                    </optgroup>
                  ))}
                </Select>
              </Field>
              <Field label={t.area}>
                <Input size="lg" autoComplete="address-level2" placeholder={t.areaHint} value={values.area} onChange={(e) => set('area', e.target.value)} />
              </Field>
            </div>
            <Field label={t.address} required error={errors.address ? t.errAddress : undefined}>
              <Textarea rows={2} name="address" autoComplete="street-address" placeholder={t.addressHint} value={values.address} onChange={(e) => set('address', e.target.value)} className="text-md" />
            </Field>
            <Field label={t.note}>
              <Input size="lg" value={values.note} onChange={(e) => set('note', e.target.value)} />
            </Field>
          </div>
        </Section>

        <Section title={t.payment}>
          <fieldset className="flex flex-col gap-2.5">
            <legend className="sr-only">{t.payment}</legend>
            <PayOption name="payment" value="cod" checked={payment === 'cod'} onChange={() => setPayment('cod')} title={t.cod} text={t.codText} />
            <PayOption
              name="payment"
              value="advance"
              checked={payment === 'advance'}
              onChange={() => setPayment('advance')}
              title={t.advance}
              text={t.advanceText(money(order.advanceDiscountMinor))}
            />
          </fieldset>
        </Section>

        <Section title={t.summary}>
          <dl className="flex flex-col gap-2 rounded-xl border border-line bg-surface px-5 py-4 text-sm">
            <Row label={t.itemsLine(num(totals.itemCount))} value={money(totals.itemsMinor)} />
            <Row
              label={
                <>
                  {t.deliveryLine}
                  {district ? <span className="text-fg-subtle">, {isInsideDhaka(district.id) ? t.insideDhaka : t.outsideDhaka}</span> : null}
                </>
              }
              value={totals.deliveryMinor === null ? <span className="text-fg-subtle">{t.deliveryPending}</span> : money(totals.deliveryMinor)}
            />
            {totals.discountMinor ? <Row label={t.discount} value={<span className="text-ok">−{money(totals.discountMinor)}</span>} /> : null}
            <div className="mt-1 border-t border-line pt-3">
              <Row label={<span className="font-medium text-fg">{t.total}</span>} value={<span className="font-display text-lg font-semibold">{money(totals.totalMinor)}</span>} />
            </div>
          </dl>
          <p className="mt-3 text-xs text-fg-subtle">{t.expires(formatDateTime(order.expiresAt, 'datetime', { locale: lang === 'bn' ? 'bn-BD' : 'en-GB' }))}</p>
        </Section>

        <div className="flex items-center justify-center gap-2 pt-2 text-xs text-fg-subtle">
          <span>{t.protectedBy}</span>
          <Wordmark product="shield" size={10} />
        </div>
        {import.meta.env.DEV ? <p className="mt-3 text-center text-xs text-fg-faint">{t.demo}</p> : null}

        {/* Sticky action bar: the total is always visible next to the one thing to do. */}
        <div className="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/92 pb-[max(12px,env(safe-area-inset-bottom))] pt-3 backdrop-blur-md">
          <div className="mx-auto flex max-w-[480px] items-center gap-4 px-4">
            <div className="min-w-0 flex-1">
              {attempted && errorCount ? (
                <p role="alert" className="flex items-start gap-1.5 text-xs font-medium text-down">
                  <TriangleAlert className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                  {t.fixErrors}
                </p>
              ) : (
                <>
                  <p className="text-xs text-fg-subtle">{t.total}</p>
                  <p className="font-display text-xl font-semibold tabular-nums text-fg">{money(totals.totalMinor)}</p>
                </>
              )}
            </div>
            <Button type="submit" variant="accent" size="xl" className="shrink-0">
              {payment === 'advance' ? t.ctaAdvance : t.ctaCod}
            </Button>
          </div>
        </div>
      </form>
    </Frame>
  )
}

// ───────────────────────────── pieces ─────────────────────────────

export function Frame({ order, lang, onLang, children }: { order: Pick<CheckoutOrder, 'merchant'> | null; lang: Lang; onLang: (l: Lang) => void; children: ReactNode }) {
  return (
    <div className="mx-auto min-h-dvh w-full max-w-[480px] px-4">
      <div className="flex h-16 items-center justify-between gap-3">
        {order ? (
          <div className="flex min-w-0 items-center gap-2.5">
            <span aria-hidden="true" className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-inverse font-display text-xs font-semibold text-on-inverse">
              {order.merchant.initials}
            </span>
            <span className="truncate font-display text-md font-medium text-fg">{order.merchant.name}</span>
          </div>
        ) : (
          <Wordmark size="sm" />
        )}
        <LangToggle lang={lang} onLang={onLang} />
      </div>
      {children}
    </div>
  )
}

function LangToggle({ lang, onLang }: { lang: Lang; onLang: (l: Lang) => void }) {
  return (
    <div role="group" aria-label="Language / ভাষা" className="flex shrink-0 rounded-full border border-line bg-surface p-0.5 text-xs font-medium">
      {(['en', 'bn'] as const).map((l) => (
        <button
          key={l}
          type="button"
          lang={l}
          aria-pressed={lang === l}
          onClick={() => onLang(l)}
          className={cn(
            'h-8 min-w-11 rounded-full px-3 outline-none transition-colors focus-visible:ring-2 focus-visible:ring-accent/40',
            lang === l ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
            l === 'bn' && 'font-bengali',
          )}
        >
          {COPY[l].langName}
        </button>
      ))}
    </div>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="pb-8">
      <h2 id={id} className="mb-3 font-display text-md font-medium text-fg">
        {title}
      </h2>
      {children}
    </section>
  )
}

function Row({ label, value }: { label: ReactNode; value: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <dt className="text-fg-muted">{label}</dt>
      <dd className="tabular-nums text-fg">{value}</dd>
    </div>
  )
}

function LineItem({
  line,
  lang,
  money,
  num,
  onQty,
}: {
  line: CheckoutLine
  lang: Lang
  money: (minor: number) => string
  num: (n: number) => string
  onQty: (q: number) => void
}) {
  const t = COPY[lang]
  return (
    <li className="flex gap-3.5 p-3.5">
      {/* Fabric swatch standing in for the product photo. */}
      <span
        aria-hidden="true"
        className="size-16 shrink-0 rounded-lg shadow-[inset_0_0_0_1px_rgb(28_25_23/0.08)]"
        style={
          {
            background: `repeating-linear-gradient(135deg, rgb(255 255 255 / 0.07) 0 2px, transparent 2px 6px), ${line.swatch}`,
          } as CSSProperties
        }
      />
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex items-start justify-between gap-3">
          <p className="min-w-0 font-medium leading-snug text-fg">{line.name[lang]}</p>
          <p className="shrink-0 font-medium tabular-nums text-fg">{money(line.unitMinor * line.qty)}</p>
        </div>
        <p className="mt-0.5 text-sm text-fg-subtle">{line.variant[lang]}</p>
        <div className="mt-auto flex items-center justify-between gap-3 pt-2">
          <p className="text-xs tabular-nums text-fg-subtle">
            {money(line.unitMinor)} × {num(line.qty)}
          </p>
          <div className="flex items-center rounded-full border border-line-strong bg-bg" role="group" aria-label={line.name[lang]}>
            <StepButton label={t.remove1} disabled={line.qty <= 1} onClick={() => onQty(line.qty - 1)}>
              <Minus />
            </StepButton>
            <output aria-live="polite" aria-label={t.qtyOf(num(line.qty))} className="w-7 text-center text-sm font-medium tabular-nums text-fg">
              {num(line.qty)}
            </output>
            <StepButton label={t.add1} disabled={line.qty >= line.maxQty} onClick={() => onQty(line.qty + 1)}>
              <Plus />
            </StepButton>
          </div>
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
      className="flex size-9 items-center justify-center rounded-full text-fg outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-accent/40 disabled:text-fg-faint disabled:hover:bg-transparent [&_svg]:size-4"
    >
      {children}
    </button>
  )
}

function PayOption({ name, value, checked, onChange, title, text }: { name: string; value: string; checked: boolean; onChange: () => void; title: string; text: string }) {
  return (
    <label
      className={cn(
        'flex cursor-pointer items-start gap-3.5 rounded-xl border bg-surface p-4 transition-[border-color,box-shadow] duration-150',
        checked ? 'border-fg shadow-[0_0_0_1px_var(--color-fg)]' : 'border-line hover:border-line-strong',
      )}
    >
      <input type="radio" name={name} value={value} checked={checked} onChange={onChange} className="peer sr-only" />
      <span
        aria-hidden="true"
        className={cn(
          'mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full border-2 peer-focus-visible:ring-2 peer-focus-visible:ring-accent/40',
          checked ? 'border-fg' : 'border-line-strong',
        )}
      >
        {checked ? <span className="size-2.5 rounded-full bg-accent" /> : null}
      </span>
      <span className="min-w-0">
        <span className="block font-medium text-fg">{title}</span>
        <span className="mt-0.5 block text-sm text-fg-muted">{text}</span>
      </span>
    </label>
  )
}
