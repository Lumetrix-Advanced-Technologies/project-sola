import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Banknote, FlaskConical, TriangleAlert } from 'lucide-react'
import { Button, cn } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { checkout, checkoutKeys, type NextAction, type PublicOnlinePayment, type PublicStatus } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import { fmtFor, type Lang } from '../lib/lang'
import { openIssuedLink } from '../lib/navigate'
import { isTestMode, onlineChoicesOf, payPageKey, type OnlineView } from './online'
import { useStatusCopy } from './statusCopy'

interface Props {
  /** The token the status endpoint accepts (tracking link or used checkout link): also the one /pay and /cod take. */
  token: string
  view: Exclude<OnlineView, null>
  action: NextAction | undefined
  payment: PublicOnlinePayment | undefined
  currency: string | undefined
  lang: Lang
}

/**
 * The pay-first part of the status page: the button to the payment page, the "checking" wait after coming back,
 * and after a failure the retry. The cash-on-delivery fallback shows whenever the server offers it, beside the pay
 * button too (switching cancels the open attempt, BUG-0456). Money is never taken here: the buttons only open the
 * provider's page or ask the shop to switch the order to cash on delivery.
 */
export function OnlinePay({ token, view, action, payment, currency, lang }: Props) {
  const t = useStatusCopy(lang)
  const o = t.online
  const f = fmtFor(lang)
  const qc = useQueryClient()
  const [leaving, setLeaving] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  // back from the provider's page through the browser's back/forward cache: the page comes back frozen mid-"leaving"
  // (pay button spinning, cash on delivery disabled), although the shopper is here to choose again
  useEffect(() => {
    const onShow = (e: PageTransitionEvent) => {
      if (e.persisted) setLeaving(false)
    }
    window.addEventListener('pageshow', onShow)
    return () => window.removeEventListener('pageshow', onShow)
  }, [])
  // the line under the pay button names the page the shopper goes to; SSLCommerz's also says the shop is paid directly
  const key = payPageKey(action?.provider ?? payment?.provider, payment?.method)
  const amountMinor = action?.amount_minor ?? payment?.amount_minor ?? 0
  const cur = action?.currency ?? payment?.currency ?? currency
  const test = isTestMode(payment?.mode)

  const settle = (st: PublicStatus) => qc.setQueryData(checkoutKeys.status(token), st)
  const explain = (e: unknown) => {
    const code = e instanceof ProblemError ? e.code : ''
    if (code === 'already_paid' || code === 'cod_chosen') void qc.invalidateQueries({ queryKey: checkoutKeys.status(token) })
    setErr(o.actionErr[code] ?? o.actionErr.generic ?? '')
  }
  const retry = useOwletlyMutation((c) => checkout.payOnline(c, token), {
    onSuccess: (st) => {
      settle(st)
      const url = st.next_action.type === 'pay_online' ? st.next_action.payment_url : undefined
      if (url) {
        setLeaving(true)
        openIssuedLink(url)
      }
    },
    onError: explain,
  })
  const cod = useOwletlyMutation((c) => checkout.chooseCOD(c, token), { onSuccess: settle, onError: explain })
  const busy = retry.isPending || cod.isPending
  // which buttons this view renders (BUG-0456: cash on delivery beside the pay button too), decided in online.ts
  const ways = onlineChoicesOf(view, action, payment)
  const codButton = ways.cod ? (
    <div>
      <Button
        variant="secondary"
        size="xl"
        fullWidth
        icon={<Banknote />}
        loading={cod.isPending}
        disabled={busy || leaving}
        onClick={() => (setErr(null), cod.mutate())}
      >
        {cod.isPending ? o.switching : o.useCod}
      </Button>
      <p className="mt-2 text-center text-xs text-fg-subtle">{o.codHint}</p>
    </div>
  ) : null
  const errLine = err ? (
    <p role="alert" className="flex items-start gap-2 text-sm text-down">
      <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      {err}
    </p>
  ) : null

  // checking: the headline says it all, and no pay button may show while the provider's answer is on its way.
  if (view === 'checking') return null
  if (!ways.panel) {
    return test ? <TestNote text={o.test} className="mt-5" /> : null
  }

  const url = action?.payment_url
  if (ways.panel === 'pay' && url) {
    return (
      <section className="mt-8 rounded-xl border border-line bg-surface p-5" aria-label={o.payTitle}>
        <div className="mb-4 flex items-baseline justify-between gap-4">
          <span className="text-sm text-fg-muted">{o.amount}</span>
          <span className="font-display text-2xl font-semibold tabular-nums text-fg">
            <Amount minor={amountMinor} currency={cur} lang={lang} />
          </span>
        </div>
        {test ? <TestNote text={o.test} className="mb-4" /> : null}
        <Button
          variant="accent"
          size="xl"
          fullWidth
          loading={leaving}
          disabled={busy}
          onClick={() => {
            setLeaving(true)
            openIssuedLink(url)
          }}
        >
          {leaving ? t.payStarting : o.payWith[key]?.(f.money(amountMinor, cur))}
        </Button>
        <p className="mt-3 text-center text-xs text-fg-subtle">
          {o.leaving[key]}
          {action?.expires_at ? ` ${o.payBy(f.date(action.expires_at))}` : ''}
        </p>
        {codButton || errLine ? <div className="mt-5 flex flex-col gap-3">{codButton}{errLine}</div> : null}
      </section>
    )
  }

  // failed: say what happened, then the ways forward the server offers.
  return (
    <section className="mt-8 flex flex-col gap-3" aria-label={o.failedTitle}>
      {ways.retry ? (
        <Button variant="accent" size="xl" fullWidth loading={retry.isPending} disabled={busy} onClick={() => (setErr(null), retry.mutate())}>
          {retry.isPending ? o.retrying : o.tryAgain}
          {retry.isPending ? null : (
            <span className="font-normal opacity-80">
              {' '}
              <Amount minor={amountMinor} currency={cur} lang={lang} />
            </span>
          )}
        </Button>
      ) : null}
      {codButton}
      {!ways.retry && !ways.cod ? <p className="text-sm text-fg-muted">{o.noRetry}</p> : null}
      {test ? <TestNote text={o.test} /> : null}
      {errLine}
    </section>
  )
}

function TestNote({ text, className }: { text: string; className?: string }) {
  return (
    <p className={cn('flex items-center gap-2 rounded-md border border-dashed border-degraded/50 bg-degraded/8 px-3 py-2 text-xs font-medium text-fg', className)}>
      <FlaskConical className="size-3.5 shrink-0 text-degraded" aria-hidden="true" />
      {text}
    </p>
  )
}
