import { lazy, Suspense, useId, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { keepPreviousData, useQueryClient } from '@tanstack/react-query'
import { Minus, Plus, Ticket, TriangleAlert } from 'lucide-react'
import { Button, Field, Input, Select, Spinner, Textarea, cn } from '@owletly/ui'
import { newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { checkout, checkoutKeys, type PaymentOption, type PublicLine, type PublicLink, type PublicOrderTotals, type SubmitRequest, type SubmitResult } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import { Shell } from '../components/Shell'
import { merchantOf } from './merchantOf'
import { isDeadLink } from '../components/States'
import { Thumb } from '../components/Thumb'
import { useDebounced, useWide } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { useCheckoutCopy, type CheckoutCopy } from './copy'
import { preloadStatus } from './lazy'
import { LinkExpiry, Notice } from './bits'

const loadVoucherField = () => import('./VoucherField')
const VoucherField = lazy(loadVoucherField)
const DesktopSummary = lazy(() => import('./DesktopSummary'))
const RemovedLine = lazy(() => import('./LineExtras').then((m) => ({ default: m.RemovedLine })))
const VariantPick = lazy(() => import('./LineExtras').then((m) => ({ default: m.VariantPick })))
import {
  FIELD_ORDER,
  canEditLines,
  choiceLine,
  shopperOptions,
  clampQty,
  effectiveDistrict,
  groupCode,
  initialState,
  isOnlineChoice,
  isVoucherProblem,
  localDelivery,
  localItems,
  quoteRequest,
  submitRequest,
  taxShown,
  validate,
  type FieldIssue,
  type FieldKey,
  type FormErrors,
  type FormState,
  type TaxShown,
} from './form'

interface Props {
  token: string
  link: PublicLink
  lang: Lang
  onLang: (l: Lang) => void
  onPlaced: (res: SubmitResult) => void
  onDead: (code: string) => void
}

export function CheckoutForm({ token, link, lang, onLang, onPlaced, onDead }: Props) {
  const t = useCheckoutCopy(lang)
  const f = fmtFor(lang)
  const qc = useQueryClient()
  const formRef = useRef<HTMLFormElement>(null)
  const alertRef = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<FormState>(() => initialState(link))
  const [errors, setErrors] = useState<FormErrors>({})
  const [attempted, setAttempted] = useState(false)
  const [banner, setBanner] = useState<string | null>(null)
  const [voucherDraft, setVoucherDraft] = useState('')
  const [voucherErr, setVoucherErr] = useState<string | null>(null)
  const [voucherOpen, setVoucherOpen] = useState(false)
  const idem = useRef<{ sig: string; key: string } | null>(null)
  const currency = link.totals?.currency ?? link.delivery?.currency ?? 'BDT'
  const editable = canEditLines(link)
  const wide = useWide()

  // ── live quote: debounced, keeps the previous answer on screen while the next one loads ──
  const qreq = useMemo(() => quoteRequest(state, link), [state, link])
  const qkey = JSON.stringify(qreq)
  const debouncedKey = useDebounced(qkey, 350)
  const quote = useOwletlyQuery(
    [...checkoutKeys.page(token), 'quote', debouncedKey],
    (c, { signal }) => checkout.quote(c, token, JSON.parse(debouncedKey) as SubmitRequest, { signal }),
    { enabled: !link.quote_error, placeholderData: keepPreviousData, staleTime: 60_000, retry: false },
  )
  const quoteSettling = qkey !== debouncedKey || quote.isFetching

  // A refused voucher comes back as a 422 on the quote: drop it, keep what the customer typed, say why.
  const qErr = quote.error
  const [seenQErr, setSeenQErr] = useState(qErr)
  if (qErr !== seenQErr) {
    setSeenQErr(qErr)
    if (qErr && isVoucherProblem(qErr.code)) {
      setVoucherErr(qErr.code)
      setState((s) => (s.voucher ? { ...s, voucher: '' } : s))
    }
  }

  const district = effectiveDistrict(state, link)
  const local = localItems(state, link)
  const qd = quote.data
  const totals: Pick<PublicOrderTotals, 'items_minor' | 'item_count' | 'discount_minor' | 'delivery_minor' | 'total_minor'> & { deliveryKnown: boolean } = qd
    ? qd.delivery_known
      ? { ...qd.totals, deliveryKnown: true }
      : // Before a district is chosen the server prices some zone; never show a total that includes a charge
        // the shopper has not seen yet.
        { ...qd.totals, delivery_minor: 0, total_minor: qd.totals.total_minor - qd.totals.delivery_minor, deliveryKnown: false }
    : (() => {
        const del = localDelivery(link, district)
        const disc = link.totals?.discount_minor ?? 0
        return {
          items_minor: local.itemsMinor,
          item_count: local.itemCount,
          discount_minor: disc,
          delivery_minor: del ?? 0,
          total_minor: local.itemsMinor - disc + (del ?? 0),
          deliveryKnown: del !== null,
        }
      })()
  // The tax as the server names it (VAT, GST, none): only a server quote knows it (BUG-0549).
  const tax = taxShown(qd?.totals)
  const voucherApplied = Boolean(state.voucher && qd?.voucher_applied && !quoteSettling)
  // Pay-first: the order is saved unpaid and the shopper goes straight to the provider's page.
  const online = isOnlineChoice(state.payment)

  // ── submit ──
  const submit = useOwletlyMutation((c, v: { req: SubmitRequest; key: string }) => checkout.submit(c, token, v.req, { idempotencyKey: v.key }), {
    onSuccess: (res) => onPlaced(res),
    onError: async (e) => {
      if (isDeadLink(e)) {
        onDead(e.code)
        return
      }
      const { explainSubmitError } = await import('./submitErrors')
      const why = explainSubmitError(e, t)
      if (why.kind === 'fields') {
        setErrors(why.errors)
        setBanner(null)
        focusFirst(why.errors)
        return
      }
      if (why.kind === 'voucher') {
        setVoucherErr(why.code)
        setState((s) => ({ ...s, voucher: '' }))
      } else if (why.refreshPage) void qc.invalidateQueries({ queryKey: checkoutKeys.page(token) })
      setBanner(why.text || null)
      requestAnimationFrame(() => alertRef.current?.scrollIntoView({ block: 'center', behavior: 'smooth' }))
    },
  })

  const set = <K extends keyof FormState>(k: K, v: FormState[K]) => {
    setState((s) => {
      const next = { ...s, [k]: v }
      if (attempted) setErrors(validate(next, link))
      return next
    })
  }

  function focusFirst(errs: FormErrors) {
    const key = FIELD_ORDER.find((k) => errs[k]) ?? (Object.keys(errs)[0] as FieldKey | undefined)
    if (!key) return
    const name = key.startsWith('variant:') ? `variant-${key.slice(8)}` : key
    requestAnimationFrame(() => {
      const el = formRef.current?.elements.namedItem(name)
      const target = el instanceof RadioNodeList ? (el[0] as HTMLElement | undefined) : el
      if (target instanceof HTMLElement) {
        target.focus({ preventScroll: true })
        target.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }
    })
  }

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    if (submit.isPending) return
    setAttempted(true)
    const errs = validate(state, link)
    setErrors(errs)
    if (Object.keys(errs).length) {
      setBanner(null)
      focusFirst(errs)
      return
    }
    setBanner(null)
    preloadStatus()
    const req = submitRequest(state, link)
    // One key per intent: a retry of the same details replays; changed details are a new attempt.
    const sig = JSON.stringify(req)
    if (!idem.current || idem.current.sig !== sig) idem.current = { sig, key: newIdempotencyKey() }
    submit.mutate({ req, key: idem.current.key })
  }

  const applyVoucher = () => {
    const code = voucherDraft.replace(/[\s-]/g, '').toUpperCase()
    setVoucherErr(null)
    if (!code) return
    set('voucher', code)
  }

  const errorCount = Object.keys(errors).length
  const fieldError = (key: FieldKey) => issueText(t, key, errors[key])
  const lines = link.lines ?? []
  // The option picker on the line already asks for a variant; other quote problems get a notice.
  const quoteProblem = link.quote_error ?? (qErr && !isVoucherProblem(qErr.code) && qErr.code !== 'variant_required' ? { code: qErr.code, message: qErr.detail ?? '' } : null)

  const summary = (
    <Summary
      t={t}
      lang={lang}
      currency={currency}
      totals={totals}
      tax={tax}
      settling={quoteSettling && !quote.isError}
      districtName={districtLabel(qd?.district, link, f)}
      voucher={voucherApplied ? state.voucher : ''}
      payment={state.payment}
    />
  )

  return (
    <Shell
      merchant={merchantOf(link.merchant)}
      lang={lang}
      onLang={onLang}
      wide
      barSpace
    >
      <form ref={formRef} onSubmit={onSubmit} noValidate className="grid items-start gap-x-12 lg:grid-cols-[minmax(0,1fr)_360px]">
        <div className="min-w-0">
          <header className="pb-7 pt-1">
            <h1 className="font-display text-[26px] font-semibold leading-tight tracking-[-0.015em] text-fg">{t.title}</h1>
            <p className="mt-2 max-w-[52ch] text-fg-muted">{t.subtitle}</p>
          </header>

          {quoteProblem ? (
            <Notice tone="warn" className="mb-6">
              {t.problem[quoteProblem.code] ?? quoteProblem.message ?? t.problem.generic}
            </Notice>
          ) : null}

          <Section title={t.items} aside={!editable && lines.length ? <span className="text-xs text-fg-subtle">{t.fixedCart}</span> : null}>
            <ul className="divide-y divide-line border-y border-line" aria-describedby={errors.lines ? 'lines-error' : undefined}>
              {state.lines.map((ls) => {
                const line = lines.find((l) => l.product_id === ls.key)
                if (!line) return null
                const activeCount = state.lines.filter((x) => !x.removed).length
                return (
                  <LineRow
                    key={ls.key}
                    line={line}
                    qty={ls.qty}
                    removed={ls.removed}
                    variantId={ls.variantId}
                    lang={lang}
                    canEdit={editable && line.editable}
                    canRemove={editable && line.editable && activeCount > 1}
                    variantError={fieldError(`variant:${ls.key}`)}
                    quotedUnit={qd?.lines.find((q) => q.product_id === (ls.variantId || ls.key))?.unit_price_minor}
                    onQty={(q) => set('lines', state.lines.map((x) => (x.key === ls.key ? { ...x, qty: clampQty(q, Math.min(Number(line.max_qty) || 1, link.rules?.max_qty_per_line || Infinity)) } : x)))}
                    onRemoved={(r) => set('lines', state.lines.map((x) => (x.key === ls.key ? { ...x, removed: r } : x)))}
                    onVariant={(v) => set('lines', state.lines.map((x) => (x.key === ls.key ? { ...x, variantId: v } : x)))}
                  />
                )
              })}
            </ul>
            {errors.lines ? (
              <p id="lines-error" role="alert" className="mt-2 text-sm font-medium text-down">
                {errors.lines.message ?? t.problem.generic}
              </p>
            ) : null}
          </Section>

          <Section title={t.delivery}>
            <div className="flex flex-col gap-4">
              <Field label={t.name} required error={fieldError('name')}>
                <Input size="lg" name="name" autoComplete="name" value={state.name} onChange={(e) => set('name', e.target.value)} />
              </Field>
              <Field
                label={t.phone}
                required={!link.prefill?.has_phone}
                help={link.prefill?.has_phone && link.prefill.phone_masked ? t.phoneKeep(link.prefill.phone_masked) : t.phoneHelp}
                error={fieldError('phone')}
              >
                <Input
                  size="lg"
                  name="phone"
                  type="tel"
                  inputMode="tel"
                  autoComplete="tel-national"
                  placeholder={link.prefill?.has_phone && link.prefill.phone_masked ? link.prefill.phone_masked : '01XXXXXXXXX'}
                  value={state.phone}
                  onChange={(e) => set('phone', e.target.value)}
                  lang="en"
                />
              </Field>

              {link.prefill?.has_address ? (
                <fieldset className="flex flex-col gap-2">
                  <legend className="sr-only">{t.delivery}</legend>
                  <ChoiceCard
                    name="addressMode"
                    checked={state.addressMode === 'saved'}
                    onChange={() => set('addressMode', 'saved')}
                    title={t.savedAddress}
                    text={[link.prefill.address?.line1_hint, link.prefill.address?.area, link.prefill.address?.district].filter(Boolean).join(', ')}
                  />
                  <ChoiceCard name="addressMode" checked={state.addressMode === 'new'} onChange={() => set('addressMode', 'new')} title={t.newAddress} />
                </fieldset>
              ) : null}

              {state.addressMode === 'new' ? (
                <>
                  <div className="grid gap-4 min-[440px]:grid-cols-2">
                    <Field label={t.district} required error={fieldError('district')}>
                      <Select size="lg" name="district" autoComplete="address-level1" value={state.district} onChange={(e) => set('district', e.target.value)} placeholder={t.districtPick}>
                        {(link.divisions ?? []).map((div) => (
                          <optgroup key={div.id} label={f.pick(div.name, div.name_bn)}>
                            {(link.districts ?? [])
                              .filter((d) => d.division === div.id)
                              .map((d) => (
                                <option key={d.id} value={d.id}>
                                  {f.pick(d.name, d.name_bn)}
                                </option>
                              ))}
                          </optgroup>
                        ))}
                      </Select>
                    </Field>
                    <Field label={t.area} required={Boolean(link.rules?.require_address_area)} error={fieldError('area')}>
                      <Input size="lg" name="area" autoComplete="address-level2" placeholder={t.areaHint} value={state.area} onChange={(e) => set('area', e.target.value)} />
                    </Field>
                  </div>
                  <Field label={t.address} required error={fieldError('line1')}>
                    <Textarea rows={2} name="line1" autoComplete="street-address" placeholder={t.addressHint} value={state.line1} onChange={(e) => set('line1', e.target.value)} className="text-md" />
                  </Field>
                </>
              ) : link.rules?.require_address_area && !link.prefill?.address?.area ? (
                <Field label={t.area} required error={fieldError('area')}>
                  <Input size="lg" name="area" autoComplete="address-level2" placeholder={t.areaHint} value={state.area} onChange={(e) => set('area', e.target.value)} />
                </Field>
              ) : null}

              <Field label={t.note}>
                <Input size="lg" name="note" placeholder={t.noteHint} value={state.note} onChange={(e) => set('note', e.target.value)} />
              </Field>
            </div>
          </Section>

          {shopperOptions(link.payment?.options).length ? (
            <Section title={t.payment}>
              <fieldset className="flex flex-col gap-2" aria-describedby={errors.payment ? 'payment-error' : undefined}>
                <legend className="sr-only">{t.payment}</legend>
                {shopperOptions(link.payment?.options).map((o) => (
                  <PayChoice key={o.method} option={o} lang={lang} t={t} checked={state.payment === o.method} onChange={() => set('payment', o.method)} />
                ))}
              </fieldset>
              {errors.payment ? (
                <p id="payment-error" role="alert" className="mt-2 text-sm font-medium text-down">
                  {fieldError('payment')}
                </p>
              ) : null}
            </Section>
          ) : null}

          {link.rules?.vouchers_enabled && link.link.kind === 'cart' ? (
            <div className="pb-9">
              {voucherOpen || state.voucher ? (
                <Suspense fallback={<div className="h-[74px]" aria-busy="true" />}>
                  <VoucherField
                    t={t}
                    draft={voucherDraft}
                    applied={voucherApplied ? state.voucher : ''}
                    error={voucherErr}
                    checking={Boolean(state.voucher) && quoteSettling}
                    autoFocus={voucherOpen && !state.voucher}
                    onDraft={(v) => {
                      setVoucherDraft(v)
                      if (voucherErr) setVoucherErr(null)
                    }}
                    onApply={applyVoucher}
                    onRemove={() => {
                      set('voucher', '')
                      setVoucherDraft('')
                    }}
                  />
                </Suspense>
              ) : (
                <button
                  type="button"
                  onPointerEnter={() => void loadVoucherField()}
                  onPointerDown={() => void loadVoucherField()}
                  onFocus={() => void loadVoucherField()}
                  onClick={() => {
                    // Keys typed while the field loads must not land in the address box.
                    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
                    setVoucherOpen(true)
                  }}
                  className="-mx-1 flex h-11 items-center gap-2 rounded-md px-1 font-medium text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
                >
                  <Ticket className="size-4 text-fg-subtle" aria-hidden="true" />
                  {t.haveVoucher}
                </button>
              )}
            </div>
          ) : null}

          <div className="lg:hidden">
            <Section title={t.summary}>{summary}</Section>
            {banner ? (
              <div ref={alertRef}>
                <Notice tone="error">{banner}</Notice>
              </div>
            ) : null}
            <LinkExpiry t={t} f={f} expiresAt={link.link.expires_at} />
          </div>
        </div>

        {/* Desktop: the summary rides along with the form (phones never download it). */}
        {wide ? (
          <Suspense fallback={<div className="hidden lg:block" />}>
            <DesktopSummary
              t={t}
              summary={summary}
              banner={banner}
              errorText={attempted && errorCount ? t.fixErrors(f.num(errorCount)) : null}
              pending={submit.isPending}
              disabled={Boolean(link.quote_error)}
              online={online}
              expires={<LinkExpiry t={t} f={f} expiresAt={link.link.expires_at} />}
            />
          </Suspense>
        ) : null}

        {/* Phones: the total is always beside the one thing to do. */}
        <div className="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/94 pb-[max(12px,env(safe-area-inset-bottom))] pt-3 backdrop-blur-md lg:hidden">
          <div className="mx-auto flex max-w-[520px] items-center gap-4 px-4">
            <div className="min-w-0 flex-1" aria-live="polite">
              {attempted && errorCount ? (
                <p className="flex items-start gap-1.5 text-sm font-medium text-down">
                  <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                  {t.fixErrors(f.num(errorCount))}
                </p>
              ) : (
                <>
                  <p className="text-xs text-fg-subtle">{t.total}</p>
                  <p className={cn('font-display text-xl font-semibold tabular-nums text-fg transition-opacity', quoteSettling && 'opacity-60')}>
                    <Amount minor={totals.total_minor} currency={currency} lang={lang} />
                  </p>
                </>
              )}
            </div>
            <Button type="submit" variant="accent" size="xl" className="shrink-0" loading={submit.isPending} disabled={Boolean(link.quote_error)}>
              {submit.isPending ? (online ? t.placingPay : t.placing) : online ? t.ctaPay : t.ctaPlace}
            </Button>
          </div>
        </div>
      </form>
    </Shell>
  )
}

function issueText(t: CheckoutCopy, key: FieldKey, issue: FieldIssue | undefined): string | undefined {
  if (!issue) return undefined
  const field = key.startsWith('variant:') ? 'variant' : key
  return t.err[field]?.[issue.kind] ?? issue.message ?? t.err[field]?.required ?? t.problem.generic
}

// ───────────────────────────── pieces ─────────────────────────────

function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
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
function districtLabel(name: string | undefined, link: PublicLink, f: ReturnType<typeof fmtFor>): string {
  if (!name) return ''
  const d = link.districts?.find((x) => x.name === name || x.id === name)
  return d ? f.pick(d.name, d.name_bn) : name
}

/** "M, red" — leaving out what the product name already says ("Three-Piece (L)" needs no "L"). */
function attributesText(line: PublicLine, name: string): string {
  const values = line.variant ? [line.variant] : Object.values(line.attributes ?? {}).filter(Boolean)
  return values.filter((v) => !new RegExp(`\\b${v.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\b`, 'i').test(name)).join(', ')
}

function LineRow({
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

function ChoiceCard({ name, checked, onChange, title, text }: { name: string; checked: boolean; onChange: () => void; title: ReactNode; text?: ReactNode }) {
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

function PayChoice({ option, lang, t, checked, onChange }: { option: PaymentOption; lang: Lang; t: CheckoutCopy; checked: boolean; onChange: () => void }) {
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

function Summary({
  t,
  lang,
  currency,
  totals,
  tax,
  settling,
  districtName,
  voucher,
  payment,
}: {
  t: CheckoutCopy
  lang: Lang
  currency: string
  totals: { items_minor: number; item_count: number; discount_minor: number; delivery_minor: number; total_minor: number; deliveryKnown: boolean }
  tax: TaxShown | null
  settling: boolean
  districtName: string
  voucher: string
  payment: string
}) {
  const f = fmtFor(lang)
  return (
    <dl className="flex flex-col gap-2.5 text-sm" aria-busy={settling || undefined}>
      <Row label={t.itemsLine(f.num(totals.item_count))} value={<Amount minor={totals.items_minor} currency={currency} lang={lang} />} />
      <Row
        label={districtName && totals.deliveryKnown ? t.deliveryTo(districtName) : t.deliveryLine}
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
          {t.total}
          {settling ? <Spinner className="size-3.5 text-fg-subtle" label={t.updating} /> : null}
        </dt>
        <dd className={cn('font-display text-xl font-semibold tabular-nums text-fg transition-opacity', settling && 'opacity-60')}>
          <Amount minor={totals.total_minor} currency={currency} lang={lang} />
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

function Row({ label, value }: { label: ReactNode; value: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4">
      <dt className="text-fg-muted">{label}</dt>
      <dd className="tabular-nums text-fg">{value}</dd>
    </div>
  )
}

