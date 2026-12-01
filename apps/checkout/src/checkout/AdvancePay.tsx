import { useState } from 'react'
import { ExternalLink, TriangleAlert } from 'lucide-react'
import { Button, cn } from '@sola/ui'
import { ProblemError } from '@sola/sdk'
import { useSolaMutation, useSolaQuery } from '@sola/sdk/react'
import { shield, shieldKeys, type WalletProvider } from '@sola/sdk/modules/shield'
import { Amount } from '../components/Amount'
import { fmtFor, type Lang } from '../lib/lang'
import { navigate } from '../lib/navigate'
import { appPathOf } from '../lib/route'
import { useStatusCopy } from './statusCopy'

/**
 * bKash / Nagad buttons for an advance fee. The token is the checkout `advance_fee` link token (the one in
 * `next_action.payment_url`); shield answers with the wallet's checkout URL and brings the customer back to
 * this page with `?payment=…`. checkout never touches the money itself.
 */
export function AdvancePay({
  token,
  amountMinor,
  currency = 'BDT',
  lang,
  paymentUrl,
  fallbackProviders = ['bkash', 'nagad'],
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
  // shield's own view of the request: which wallets this store takes and whether it is still payable.
  const view = useSolaQuery(shieldKeys.advance(token), (c, { signal }) => shield.getAdvance(c, token, { signal }), { staleTime: 30_000, retry: false })
  const providers = view.data?.providers?.length ? view.data.providers : fallbackProviders
  const closed = view.data && (view.data.status === 'expired' || view.data.status === 'closed')
  const pay = useSolaMutation(
    async (c, provider: WalletProvider) => {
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
      onSuccess: (r) => window.location.assign(r.redirect_url),
      onError: () => setFailed(true),
    },
  )

  if (closed) return <p className={cn('text-sm text-fg-muted', className)}>{t.advClosed}</p>

  const amount = f.money(view.data?.amount_minor ?? amountMinor, view.data?.currency ?? currency)
  const appPath = appPathOf(paymentUrl)
  return (
    <div className={className}>
      <div className="flex flex-col gap-2.5">
        {providers.map((p, i) => (
          <Button
            key={p}
            variant={i === 0 ? 'primary' : 'secondary'}
            size="xl"
            fullWidth
            loading={pay.isPending && pay.variables === p}
            disabled={pay.isPending}
            onClick={() => {
              setFailed(false)
              pay.mutate(p)
            }}
          >
            {t.payWith(t.wallet[p] ?? p)}
            <span className="font-normal opacity-80">
              {' '}
              <Amount minor={view.data?.amount_minor ?? amountMinor} currency={view.data?.currency ?? currency} lang={lang} />
            </span>
          </Button>
        ))}
      </div>
      <span className="sr-only" aria-live="polite">
        {pay.isPending ? `${t.payStarting} (${amount})` : ''}
      </span>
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
