import { useEffect, useState } from 'react'
import { Wallet } from 'lucide-react'
import { cn } from '@owletly/ui'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { checkout, checkoutKeys, type PublicLink } from '@owletly/sdk/modules/checkout'
import { Amount } from '../components/Amount'
import { ShopperFace } from '../components/ShopperFace'
import { Shell, type Merchant } from '../components/Shell'
import { useDocTitle } from '../lib/hooks'
import { type Lang } from '../lib/lang'
import { AdvancePay } from './AdvancePay'
import { useStatusCopy } from './statusCopy'
import { paymentReturn } from './status'

/** An `advance_fee` link that is still payable: the amount, why, and the wallet buttons. */
export function AdvanceScreen({ token, link, merchant, lang, onLang }: { token: string; link: PublicLink; merchant: Merchant; lang: Lang; onLang: (l: Lang) => void }) {
  const t = useStatusCopy(lang)
  const [marker] = useState(() => paymentReturn(window.location.search))
  useEffect(() => {
    if (!marker) return
    const u = new URL(window.location.href)
    u.searchParams.delete('payment')
    history.replaceState(history.state, '', u.pathname + u.search + u.hash)
  }, [marker])
  // Back from the wallet while shield is still confirming: watch the link until it reports paid.
  useOwletlyQuery(checkoutKeys.page(token), (c, { signal }) => checkout.getLink(c, token, { signal }), {
    enabled: marker === 'pending' || marker === 'paid',
    refetchInterval: 5_000,
  })
  useDocTitle(merchant.name ? `${merchant.name}: ${t.advTitle}` : t.advTitle)
  const adv = link.advance
  if (!adv) return null
  const currency = adv.currency || 'BDT'
  return (
    <Shell merchant={merchant} lang={lang} onLang={onLang}>
      <div className="flex flex-col items-center pb-4 pt-6 text-center">
        {marker === 'pending' || marker === 'paid' ? (
          // back from the wallet, the shop is confirming the payment: the shop-coloured face glances around
          <ShopperFace mood="wait" size={56} className="text-[var(--merchant)]" />
        ) : (
          <span aria-hidden="true" className="flex size-14 items-center justify-center rounded-full bg-accent-fill text-on-accent [&_svg]:size-6">
            <Wallet />
          </span>
        )}
        <h1 className="mt-5 font-display text-[26px] font-semibold leading-tight tracking-[-0.015em] text-fg">{t.advTitle}</h1>
        {link.status?.order_number ? (
          <p className="mt-1.5 text-sm text-fg-muted">{t.advFor(link.status.order_number)}</p>
        ) : null}
        <p className="mt-6 font-display text-5xl font-semibold tabular-nums tracking-[-0.02em] text-fg">
          <Amount minor={adv.amount_minor} currency={currency} lang={lang} />
        </p>
        <p className="mt-4 max-w-[40ch] text-fg-muted">{t.advText}</p>
      </div>

      {marker ? (
        <p role="status" className={cn('mb-5 rounded-lg border px-4 py-3 text-sm', marker === 'failed' ? 'border-down/30 bg-down/6' : 'border-line bg-surface-2')}>
          {t.advReturn[marker]}
        </p>
      ) : null}

      <AdvancePay token={token} amountMinor={adv.amount_minor} currency={currency} lang={lang} fallbackProviders={adv.methods.filter((m): m is 'bkash' | 'nagad' => m === 'bkash' || m === 'nagad')} className="mt-2" />

      {link.status ? (
        <dl className="mt-10 flex flex-col gap-2 border-t border-line pt-5 text-sm">
          <div className="flex items-baseline justify-between gap-4">
            <dt className="text-fg-muted">{t.total}</dt>
            <dd className="tabular-nums text-fg">
              <Amount minor={link.status.totals.total_minor} currency={link.status.totals.currency} lang={lang} />
            </dd>
          </div>
          <div className="flex items-baseline justify-between gap-4">
            <dt className="text-fg-muted">{t.due}</dt>
            <dd className="tabular-nums text-fg">
              <Amount minor={Math.max(0, link.status.totals.due_minor - adv.amount_minor)} currency={link.status.totals.currency} lang={lang} />
            </dd>
          </div>
        </dl>
      ) : null}
    </Shell>
  )
}
