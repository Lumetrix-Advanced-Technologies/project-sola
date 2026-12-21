import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { Ban, Check, CircleCheck, Hourglass, PackageCheck, PhoneCall, RotateCcw, Truck, Wallet } from 'lucide-react'
import { CopyButton, Skeleton, cn } from '@owletly/ui'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { checkout, checkoutKeys, tokenFromUrl, type CustomerStage, type PublicStatus, type SubmitResult } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import { ShopperFace } from '../components/ShopperFace'
import { Shell, type Merchant } from '../components/Shell'
import { DeadLink, LoadError, isDeadLink } from '../components/States'
import { useDocTitle } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { openIssuedLink } from '../lib/navigate'
import { AdvancePay } from './AdvancePay'
import { OnlinePay } from './OnlinePay'
import { failureKeyOf, methodOfProvider, onlineViewOf, paymentReturnOf, withoutPaymentReturn, type PaymentReturn } from './online'
import { useStatusCopy, type FullCopy } from './statusCopy'
import { statusDeliveryLabel } from './intl'
import { taxShown } from './form'
import { advanceNotice, paymentReturn, pollDelay, progressOf } from './status'

interface Props {
  /** A token the status endpoint accepts: public_status_token, a used checkout token or an advance token. */
  token: string
  merchant: Merchant | null
  lang: Lang
  onLang: (l: Lang) => void
  /** Status already in hand (from the link payload), shown at once and then polled. */
  initial?: PublicStatus
  /** The answer of a submit that just happened, shown while the full status loads. */
  fromSubmit?: SubmitResult
}

/** Read and clear shield's `?payment=` return marker once per page load. */
function useReturnMarker() {
  const [marker] = useState(() => paymentReturn(window.location.search))
  useEffect(() => {
    if (!marker) return
    const u = new URL(window.location.href)
    u.searchParams.delete('payment')
    history.replaceState(history.state, '', u.pathname + u.search + u.hash)
  }, [marker])
  return marker
}

/** How long a payments return marker holds the pay button back while the order catches up (webhook / pull lag). */
const BACK_FRESH_MS = 45_000

/**
 * Read and clear owletly payments' `?status=&payment_attempt=` return marker once per page load. It stays "fresh"
 * for BACK_FRESH_MS: long enough for the verified event to move the order, short enough that a lost event never
 * hides the pay button for good.
 */
function usePaymentsReturn(): { back: PaymentReturn | null; fresh: boolean } {
  const [back] = useState(() => paymentReturnOf(window.location.search))
  const [fresh, setFresh] = useState(back !== null)
  useEffect(() => {
    if (!back) return
    history.replaceState(history.state, '', withoutPaymentReturn(window.location.href))
    const id = window.setTimeout(() => setFresh(false), BACK_FRESH_MS)
    return () => window.clearTimeout(id)
  }, [back])
  return { back, fresh }
}

export function StatusScreen({ token, merchant, lang, onLang, initial, fromSubmit }: Props) {
  const t = useStatusCopy(lang)
  const f = fmtFor(lang)
  const marker = useReturnMarker()
  const { back, fresh } = usePaymentsReturn()
  const [mountedAt] = useState(() => Date.now())
  const q = useOwletlyQuery(checkoutKeys.status(token), (c, { signal }) => checkout.orderStatus(c, token, { signal }), {
    initialData: initial,
    initialDataUpdatedAt: initial ? mountedAt : undefined,
    staleTime: initial ? 3_000 : 0,
    // Back from the payment page and the order has not moved yet: look again every 2 s.
    refetchInterval: (query) => (fresh && query.state.data?.next_action.type === 'pay_online' ? 2_000 : pollDelay(query.state.data)),
    retry: (n, e) => !(e.status >= 400 && e.status < 500) && n < 2,
  })

  // A pay-first order was just placed: go straight to the payment page (this screen stays as the fallback).
  const sentToPay = useRef(false)
  useEffect(() => {
    const na = fromSubmit?.next_action
    if (sentToPay.current || na?.type !== 'pay_online' || !na.payment_url) return
    sentToPay.current = true
    openIssuedLink(na.payment_url)
  }, [fromSubmit])

  const s = q.data
  // Before any early return: a hook called only on some renders breaks React's hook order (error → data).
  const docNumber = s?.order_number ?? fromSubmit?.order_number ?? ''
  useDocTitle(docNumber ? `${merchant?.name ? `${merchant.name}: ` : ''}${t.orderNo} ${docNumber}` : null)
  if (!s && isDeadLink(q.error)) {
    return (
      <Shell merchant={merchant} lang={lang} onLang={onLang}>
        <DeadLink lang={lang} code={q.error?.code} />
      </Shell>
    )
  }
  if (!s && q.error && !fromSubmit) {
    return (
      <Shell merchant={merchant} lang={lang} onLang={onLang}>
        <LoadError lang={lang} error={q.error} onRetry={() => void q.refetch()} />
      </Shell>
    )
  }

  const stage: CustomerStage = s?.stage ?? fromSubmit?.stage ?? 'received'
  const action = s?.next_action ?? fromSubmit?.next_action
  const orderNumber = s?.order_number ?? fromSubmit?.order_number ?? ''
  const totals = s?.totals ?? fromSubmit?.totals
  const polling = Boolean(s ? pollDelay(s) : true)
  const copy = t.stage[stage] ?? t.stage.received!
  const callWaiting = action?.type === 'await_call'
  // shield's advance: payable once its link exists; before that the link is being issued (BUG-0563), not expired
  const advance = advanceNotice(action)
  const payWaiting = advance === 'pay'
  const payAdvance = payWaiting || advance === 'preparing'
  const tax = taxShown(totals)
  const payment = s?.payment ?? fromSubmit?.payment
  const online = onlineViewOf({ next_action: action ?? { type: 'none' }, payment }, action, back, fresh)
  const o = t.online
  const onlineHead =
    online === 'pay'
      ? { title: o.payTitle, text: o.payText }
      : online === 'checking'
        ? { title: o.checkingTitle, text: o.checkingText }
        : online === 'paid'
          ? { title: o.paidTitle, text: o.paidText }
          : online === 'review'
            ? { title: o.reviewTitle, text: o.reviewText }
            : online === 'failed'
              ? { title: o.failedTitle, text: o.failed[failureKeyOf(action?.failure_code ?? payment?.failure_code)] ?? o.failed.generic ?? '' }
              : null
  const headline = onlineHead
    ? onlineHead.title
    : payAdvance
      ? t.payTitle
      : advance === 'expired'
        ? t.payExpiredTitle
        : callWaiting
          ? t.callTitle
          : copy.title
  const subline = onlineHead
    ? onlineHead.text
    : payAdvance
      ? t.payText
      : advance === 'expired'
        ? t.payExpired
        : callWaiting
          ? t.callText
          : copy.text
  const paidOnlineKey = methodOfProvider(payment?.provider, payment?.method)
  // The rare, earned moment gets the hop (motion.md): the order was placed just now (and nothing is left to do), or
  // the shopper is back from paying and the payment is confirmed. A tracking link opened later stays calm.
  const celebrate =
    (Boolean(fromSubmit) && !onlineHead && !payAdvance && !callWaiting && stage === 'received') ||
    ((Boolean(back) || marker === 'paid') && (online === 'paid' || payment?.state === 'paid'))

  return (
    <Shell merchant={merchant} lang={lang} onLang={onLang}>
      <div className="pb-4 pt-1">
        <p className="text-sm text-fg-muted">
          {t.orderNo} <span className="font-medium tabular-nums text-fg" lang="en">{orderNumber}</span>
          {s?.placed_at ? <span className="text-fg-subtle">, {t.placedOn(f.date(s.placed_at))}</span> : null}
        </p>

        <div className="mt-5 flex items-start gap-4" aria-live="polite">
          <StageMark
            stage={stage}
            celebrate={celebrate}
            hop={Boolean(fromSubmit) && !celebrate && !payAdvance && !onlineHead}
            waiting={online === 'paid' || online === 'review' ? 'paid' : online === 'checking' ? 'check' : online ? 'pay' : callWaiting ? 'call' : payAdvance ? 'pay' : null}
          />
          <div className="min-w-0 pt-0.5">
            <h1 className="font-display text-[26px] font-semibold leading-tight tracking-[-0.015em] text-fg">{headline}</h1>
            <p className="mt-1.5 text-fg-muted">{subline}</p>
          </div>
        </div>

        {marker ? (
          <p role="status" className={cn('mt-5 rounded-lg border px-4 py-3 text-sm', marker === 'paid' ? 'border-ok/30 bg-ok/8 text-fg' : marker === 'failed' ? 'border-down/30 bg-down/6 text-fg' : 'border-line bg-surface-2 text-fg')}>
            {t.advReturn[marker]}
          </p>
        ) : null}

        {online && online !== 'checking' ? null : <Stepper t={t} stage={stage} />}

        {online ? <OnlinePay token={token} view={online} action={action} payment={payment} currency={totals?.currency} lang={lang} /> : null}

        {online && online !== 'checking' ? <Stepper t={t} stage={stage} /> : null}

        {payWaiting && action?.payment_url ? (
          <section className="mt-8 rounded-xl border border-line bg-surface p-5" aria-label={t.payTitle}>
            <div className="mb-4 flex items-baseline justify-between gap-4">
              <span className="text-sm text-fg-muted">{t.advAmount}</span>
              <span className="font-display text-2xl font-semibold tabular-nums text-fg">
                <Amount minor={action.amount_minor ?? 0} currency={action.currency ?? totals?.currency} lang={lang} />
              </span>
            </div>
            <AdvancePay
              token={tokenFromUrl(action.payment_url)}
              amountMinor={action.amount_minor ?? 0}
              currency={action.currency ?? totals?.currency}
              lang={lang}
              paymentUrl={action.payment_url}
              site={merchant?.site /* the shop's policies (one per workspace): the consent box before paying, BUG-0600 */}
            />
          </section>
        ) : null}

        {advance === 'preparing' ? (
          <p role="status" className="mt-8 rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg">
            {t.payPreparing}
          </p>
        ) : null}

        {s?.tracking ? (
          <Block title={t.tracking}>
            <dl className="flex flex-col gap-2.5 text-sm">
              <Row label={t.courier} value={<span className="capitalize">{s.tracking.courier}</span>} />
              <Row
                label={t.trackingId}
                value={
                  <span className="flex items-center gap-1.5">
                    <span className="font-mono text-[13px]" lang="en">
                      {s.tracking.tracking_id}
                    </span>
                    <CopyButton text={s.tracking.tracking_id} label={`${t.trackingId}: ${s.tracking.tracking_id}`} className="size-11 shrink-0" />
                  </span>
                }
              />
            </dl>
          </Block>
        ) : null}

        <Block title={t.items}>
          {s ? (
            <ul className="divide-y divide-line">
              {s.lines.map((l) => (
                <li key={l.product_id} className="flex items-baseline justify-between gap-4 py-2.5 text-sm">
                  <span className="min-w-0 text-fg">
                    {l.name} <span className="tabular-nums text-fg-subtle">× {f.num(Number(l.qty))}</span>
                  </span>
                  <Amount minor={l.line_total_minor} currency={totals?.currency} lang={lang} className="shrink-0 text-fg" />
                </li>
              ))}
            </ul>
          ) : (
            <div className="flex flex-col gap-2 py-1" aria-hidden="true">
              <Skeleton className="h-4 w-4/5" />
              <Skeleton className="h-4 w-3/5" />
            </div>
          )}
          {totals ? (
            <dl className="mt-3 flex flex-col gap-2 border-t border-line pt-3.5 text-sm">
              <Row label={t.itemsLine(f.num(totals.item_count))} value={<Amount minor={totals.items_minor} currency={totals.currency} lang={lang} />} />
              <Row
                label={statusDeliveryLabel(s, t, lang)}
                value={totals.delivery_minor === 0 ? <span className="text-ok">{t.free}</span> : <Amount minor={totals.delivery_minor} currency={totals.currency} lang={lang} />}
              />
              {totals.discount_minor > 0 ? (
                <Row
                  label={t.discount}
                  value={
                    <span className="text-ok">
                      −<Amount minor={totals.discount_minor} currency={totals.currency} lang={lang} />
                    </span>
                  }
                />
              ) : null}
              {tax && !tax.included ? <Row label={t.taxLine(tax.label)} value={<Amount minor={tax.minor} currency={totals.currency} lang={lang} />} /> : null}
              <Row label={<span className="font-medium text-fg">{t.total}</span>} value={<Amount minor={totals.total_minor} currency={totals.currency} lang={lang} className="font-display text-lg font-semibold" />} />
              {tax?.included ? <p className="text-right text-xs text-fg-subtle">{t.taxIncluded(tax.label)}</p> : null}
              {totals.paid_minor > 0 ? <Row label={t.paid} value={<Amount minor={totals.paid_minor} currency={totals.currency} lang={lang} />} /> : null}
              {stage === 'returned' || stage === 'cancelled' ? null : totals.due_minor > 0 ? (
                <Row
                  label={<span className="font-medium text-fg">{(s?.payment_method ?? 'cod') === 'cod' ? t.due : t.dueNow}</span>}
                  value={<Amount minor={totals.due_minor} currency={totals.currency} lang={lang} className="font-medium" />}
                />
              ) : totals.paid_minor > 0 ? (
                <p className="text-right text-xs font-medium text-ok">{t.paidInFull}</p>
              ) : null}
            </dl>
          ) : null}
          {payment && (payment.state === 'paid' || payment.state === 'needs_review') ? (
            <p className="mt-3 text-xs text-fg-subtle">
              {t.paymentMethod}: {o.paidOnline[paidOnlineKey === 'bkash' || paidOnlineKey === 'card' ? paidOnlineKey : 'other']}
            </p>
          ) : payment && (payment.state === 'awaiting_payment' || payment.state === 'failed') ? (
            <p className="mt-3 text-xs text-fg-subtle">
              {t.paymentMethod}: {o.payingOnline[paidOnlineKey === 'bkash' || paidOnlineKey === 'card' ? paidOnlineKey : 'other']}
            </p>
          ) : s?.payment_method ? (
            <p className="mt-3 text-xs text-fg-subtle">
              {t.paymentMethod}: {t.wallet[s.payment_method] ?? t.wallet[paidOnlineKey] ?? s.payment_method}
            </p>
          ) : null}
        </Block>

        <p className="mt-6 flex items-center gap-2 text-xs text-fg-subtle">
          {polling ? (
            <>
              <span className="size-2 animate-pulse-dot rounded-full bg-accent" aria-hidden="true" />
              {t.autoUpdate}
            </>
          ) : s?.updated_at ? (
            t.updatedAt(f.date(s.updated_at))
          ) : null}
        </p>
      </div>
    </Shell>
  )
}

function StageMark({ stage, waiting, celebrate, hop }: { stage: CustomerStage; waiting: 'call' | 'pay' | 'check' | 'paid' | null; celebrate: boolean; hop: boolean }) {
  // Waiting for the provider's answer: the shop-coloured face glances around. Just placed or just paid: it hops, smiling.
  if (waiting === 'check' || celebrate) {
    return <ShopperFace mood={celebrate ? 'happy' : 'wait'} size={56} className="shrink-0 text-[var(--merchant)]" />
  }
  const icon =
    waiting === 'call' ? (
      <PhoneCall />
    ) : waiting === 'pay' ? (
      <Wallet />
    ) : waiting === 'paid' ? (
      <CircleCheck />
    ) : stage === 'delivered' ? (
      <CircleCheck />
    ) : stage === 'shipped' ? (
      <Truck />
    ) : stage === 'confirmed' ? (
      <PackageCheck />
    ) : stage === 'cancelled' ? (
      <Ban />
    ) : stage === 'returned' ? (
      <RotateCcw />
    ) : stage === 'received' ? (
      <Check />
    ) : (
      <Hourglass />
    )
  const final = stage === 'delivered' || waiting === 'paid'
  const off = stage === 'cancelled' || stage === 'returned'
  return (
    <span
      aria-hidden="true"
      className={cn(
        // co-hop: the order is in but a step follows (a confirmation call): the badge itself hops once
        'flex size-14 shrink-0 items-center justify-center rounded-full [&_svg]:size-6',
        hop && 'co-hop',
        off ? 'bg-surface-2 text-fg-muted' : final ? 'bg-ok/12 text-ok' : waiting ? 'bg-accent-fill text-on-accent' : 'bg-inverse text-on-inverse',
      )}
    >
      {icon}
    </span>
  )
}

function Stepper({ t, stage }: { t: FullCopy; stage: CustomerStage }) {
  const p = progressOf(stage)
  if (p.off) return null
  return (
    <ol className="mt-8 grid grid-cols-4" aria-label={t.steps.join(', ')}>
      {t.steps.map((label, i) => {
        const done = i < p.done && i !== p.current
        const current = i === p.current
        return (
          <li key={label} aria-current={current ? 'step' : undefined} className="relative flex flex-col items-center text-center">
            {i > 0 ? <span aria-hidden="true" className={cn('absolute right-1/2 top-[11px] h-0.5 w-full', i < p.done || current ? 'bg-fg' : 'bg-line-strong')} /> : null}
            <span
              aria-hidden="true"
              className={cn(
                'relative z-10 flex size-6 items-center justify-center rounded-full border-2 bg-bg',
                done ? 'border-fg bg-fg text-on-inverse' : current ? 'border-fg' : 'border-line-strong',
              )}
            >
              {done ? <Check className="size-3.5" strokeWidth={3} /> : current ? <span className="size-2.5 animate-pulse-dot rounded-full bg-accent" /> : null}
            </span>
            <span className={cn('mt-2 text-xs leading-tight', done || current ? 'font-medium text-fg' : 'text-fg-subtle')}>{label}</span>
            <span className="sr-only">: {done ? t.stepState.done : current ? t.stepState.current : t.stepState.todo}</span>
          </li>
        )
      })}
    </ol>
  )
}

function Block({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section className="mt-9" aria-labelledby={id}>
      <h2 id={id} className="mb-2 font-display text-md font-medium text-fg">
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
