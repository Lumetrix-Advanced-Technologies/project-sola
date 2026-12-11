import { useState } from 'react'
import { ExternalLink, FlaskConical, LockKeyhole, TriangleAlert } from 'lucide-react'
import { Button, cn } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { shield, shieldKeys, type AdvanceProvider, type WalletProvider } from '@owletly/sdk/modules/shield'
import { Amount } from '../components/Amount'
import { fmtFor, type Lang } from '../lib/lang'
import { navigate } from '../lib/navigate'
import { appPathOf } from '../lib/route'
import { advanceChoices, disclosureLines, isSimulatorUrl, lastTryFailed, payStartUrl, type AdvanceChoice } from './advance'
import { useStatusCopy } from './statusCopy'

/**
 * The advance fee's pay buttons. The token is the checkout `advance_fee` link token. Since 2026-12-02 shield
 * collects the advance through owletly payments: the shopper pays by bKash (Nagad is Owletly's own subscription rail
 * only, founders 2026-12-07), shield opens (or resumes) a
 * payments attempt and answers with its `next_action` (the wallet's page, or the simulator's TEST page), and the
 * shopper comes back here with `?payment=…`. Bangladesh's statements are shown before the buttons, Bangla first.
 * While the Bangladesh card contingency is on, a card button (the shop's own SSLCommerz store) sits under the wallets,
 * with the line that says the shop is paid directly. checkout never touches the money itself.
 */
export function AdvancePay({
  token,
  amountMinor,
  currency = 'BDT',
  lang,
  paymentUrl,
  fallbackProviders = ['bkash'],
  className,
}: {
  token: string
  amountMinor: number
  currency?: string
  lang: Lang
  /** The advance page link, offered when the wallet cannot be opened from here. */
  paymentUrl?: string
  fallbackProviders?: WalletProvider[]
  className?: string
}) {
  const t = useStatusCopy(lang)
  const f = fmtFor(lang)
  const [failed, setFailed] = useState(false)
  // shield's own view: which wallets this store takes, an open attempt to resume, the statements to show
  const view = useOwletlyQuery(shieldKeys.advance(token), (c, { signal }) => shield.getAdvance(c, token, { signal }), { staleTime: 30_000, retry: false })
  const choices = advanceChoices(view.data, fallbackProviders)
  const closed = view.data && (view.data.status === 'expired' || view.data.status === 'closed')
  const pay = useOwletlyMutation(
    async (c, provider: AdvanceProvider) => {
      const back = new URL(window.location.href)
      back.searchParams.delete('payment')
      try {
        return await shield.payAdvance(c, token, { provider, return_url: back.toString() })
      } catch (e) {
        // shield only returns shoppers to the shop's own link origin (no open redirects). When this page is
        // served elsewhere (a preview host), let shield bring them back to the payment link instead.
        if (e instanceof ProblemError && e.errors.some((x) => x.field === 'return_url')) return shield.payAdvance(c, token, { provider })
        throw e
      }
    },
    {
      onSuccess: (r) => {
        const url = payStartUrl(r)
        if (url) window.location.assign(url)
        else setFailed(true)
      },
      onError: () => setFailed(true),
    },
  )

  if (closed) return <p className={cn('text-sm text-fg-muted', className)}>{t.advClosed}</p>

  const amountMinorShown = view.data?.amount_minor ?? amountMinor
  const cur = view.data?.currency ?? currency
  const amount = f.money(amountMinorShown, cur)
  const appPath = appPathOf(paymentUrl)
  const resuming = choices.find((c) => c.resumeUrl)
  const lines = disclosureLines(view.data?.disclosures, lang)
  const walletName = (p: string) => t.wallet[p] ?? p
  // the card contingency's button names the card, not the gateway; the wallets keep "Pay with bKash"
  const label = (c: AdvanceChoice) => (c.card ? (c.resumeUrl ? t.advCardContinue : t.advCard) : c.resumeUrl ? t.advContinue(walletName(c.provider)) : t.payWith(walletName(c.provider)))
  return (
    <div className={className}>
      {lines.length ? (
        <section aria-labelledby="adv-terms" className="mb-6 rounded-xl border border-line bg-surface px-4 py-4 text-left">
          <h2 id="adv-terms" className="text-sm font-medium text-fg">
            {t.advBeforePay}
          </h2>
          <ul className="mt-2.5 flex flex-col gap-2.5 text-sm">
            {lines.map((d) => (
              <li key={d.key} className="flex gap-2.5">
                <span aria-hidden="true" className="mt-2 size-1 shrink-0 rounded-full bg-fg-subtle" />
                <span className="min-w-0">
                  <span lang="bn" className="block leading-6 text-fg">
                    {d.bn}
                  </span>
                  {d.en ? <span className="mt-0.5 block text-xs leading-5 text-fg-muted">{d.en}</span> : null}
                </span>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {choices.length > 1 ? <p className="mb-2.5 text-sm font-medium text-fg">{t.advChoose}</p> : null}
      {resuming ? <p className="mb-2.5 text-sm text-fg-muted">{resuming.card ? t.advCardStarted : t.advStarted(walletName(resuming.provider))}</p> : null}
      {lastTryFailed(view.data) && !resuming ? (
        <p role="status" className="mb-2.5 text-sm text-fg">
          {t.advLastFailed}
        </p>
      ) : null}
      <div className="flex flex-col gap-2.5">
        {choices.map((c) => {
          const button = (
            <Button
              key={c.provider}
              variant={c.primary ? 'primary' : 'secondary'}
              size="xl"
              fullWidth
              loading={pay.isPending && pay.variables === c.provider}
              disabled={pay.isPending}
              aria-describedby={c.card ? 'adv-card-note' : undefined}
              onClick={() => {
                setFailed(false)
                if (c.resumeUrl) window.location.assign(c.resumeUrl)
                else pay.mutate(c.provider)
              }}
            >
              {label(c)}
              <span className="font-normal opacity-80">
                {' '}
                <Amount minor={amountMinorShown} currency={cur} lang={lang} />
              </span>
            </Button>
          )
          if (!c.card) return button
          // who is paid, said where the card is chosen: the shop, directly, on SSLCommerz's page (D-587)
          return (
            <div key={c.provider}>
              {button}
              <p id="adv-card-note" className="mt-2 px-3 text-center text-xs text-fg-muted" lang={lang === 'bn' && c.note_bn ? 'bn' : undefined}>
                <LockKeyhole className="mr-1 inline size-3.5 align-[-2px]" aria-hidden="true" />
                {f.pick(c.note, c.note_bn) || t.advCardNote}
              </p>
            </div>
          )
        })}
      </div>
      <span className="sr-only" aria-live="polite">
        {pay.isPending ? `${t.payStarting} (${amount})` : ''}
      </span>
      {resuming && isSimulatorUrl(resuming.resumeUrl) ? (
        <p className="mt-3 flex items-center justify-center gap-1.5 text-xs text-fg-muted">
          <FlaskConical className="size-3.5" aria-hidden="true" />
          {t.advTestPage}
        </p>
      ) : null}
      {view.data?.expires_at ? <p className="mt-3 text-center text-xs text-fg-subtle">{t.payBy(f.date(view.data.expires_at))}</p> : null}
      {failed ? (
        <div role="alert" className="mt-3 flex items-start gap-2 text-sm text-down">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <span>
            {t.payFailed}
            {appPath && appPath !== window.location.pathname ? (
              <button type="button" onClick={() => navigate(appPath)} className="ml-1 inline-flex items-center gap-1 font-medium text-fg underline underline-offset-4">
                {t.openPayPage}
                <ExternalLink className="size-3.5" aria-hidden="true" />
              </button>
            ) : null}
          </span>
        </div>
      ) : null}
    </div>
  )
}
