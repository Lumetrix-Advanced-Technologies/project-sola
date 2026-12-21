import { Suspense, useState, type ReactNode } from 'react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { checkout, checkoutKeys, type SubmitResult } from '@owletly/sdk/modules/checkout'
import { Shell, type Merchant } from '../components/Shell'
import { DeadLink, LoadError, PageSkeleton, isDeadLink } from '../components/States'
import { useDocTitle } from '../lib/hooks'
import type { Lang } from '../lib/lang'
import { appPathOf } from '../lib/route'
import { CheckoutForm } from './CheckoutForm'
import { useLoadedCheckoutCopy } from './copy'
import { AdvanceScreen, StatusScreen } from './lazy'
import { merchantOfLink } from './merchantOf'

/**
 * `/o/<token>`: one route for every checkout link. The payload says what the link is for:
 *  - an open cart / live / draft-order link → the order form;
 *  - a used link or an `order_status` link → the order status (polled);
 *  - an `advance_fee` link → the bKash payment step (or the status once paid).
 */
export function CheckoutRoute({ token, lang, onLang }: { token: string; lang: Lang; onLang: (l: Lang) => void }) {
  const [placed, setPlaced] = useState<SubmitResult | null>(null)
  const [dead, setDead] = useState<string | null>(null)
  const q = useOwletlyQuery(checkoutKeys.page(token), (c, { signal }) => checkout.getLink(c, token, { signal }), {
    staleTime: Infinity,
    retry: (n, e) => !(e.status >= 400 && e.status < 500) && n < 2,
  })
  const link = q.data
  // the seller, with the shop's own details and policies for every screen's footer (BUG-0600)
  const merchant: Merchant | null = link ? merchantOfLink(link, token) : null
  const t = useLoadedCheckoutCopy(lang)
  // Status and payment screens title themselves; the form page is "Shop: Confirm your order".
  const isForm = Boolean(link && !placed && !link.submitted && !link.status && link.link.purpose !== 'advance_fee' && link.link.purpose !== 'order_status')
  useDocTitle(t && isForm ? (merchant?.name ? `${merchant.name}: ${t.docTitle}` : t.docTitle) : null)

  const later = (node: ReactNode) => (
    <Suspense
      fallback={
        <Shell merchant={merchant} pending lang={lang} onLang={onLang}>
          <PageSkeleton lang={lang} />
        </Shell>
      }
    >
      {node}
    </Suspense>
  )

  if (placed) {
    return later(<StatusScreen token={placed.public_status_token} merchant={merchant} lang={lang} onLang={onLang} fromSubmit={placed} />)
  }
  if (dead || isDeadLink(q.error)) {
    return (
      <Shell merchant={merchant} lang={lang} onLang={onLang}>
        <DeadLink lang={lang} code={dead ?? q.error?.code} />
      </Shell>
    )
  }
  if (q.isPending || (!t && link && !link.submitted && !link.status && link.link.purpose !== 'advance_fee' && link.link.purpose !== 'order_status')) {
    return (
      <Shell merchant={null} pending lang={lang} onLang={onLang}>
        <PageSkeleton lang={lang} />
      </Shell>
    )
  }
  if (!link) {
    return (
      <Shell merchant={null} lang={lang} onLang={onLang}>
        <LoadError lang={lang} error={q.error} onRetry={() => void q.refetch()} />
      </Shell>
    )
  }

  const m = merchant ?? { name: '' }
  if (link.link.purpose === 'advance_fee' && link.advance && !link.advance.paid && link.link.state === 'open') {
    return later(<AdvanceScreen token={token} link={link} merchant={m} lang={lang} onLang={onLang} />)
  }
  if (link.submitted || link.status || link.link.purpose === 'order_status' || link.link.purpose === 'advance_fee') {
    return later(<StatusScreen token={link.submitted?.public_status_token ?? token} merchant={m} lang={lang} onLang={onLang} initial={link.status} />)
  }
  if (link.link.state !== 'open') {
    return (
      <Shell merchant={m} lang={lang} onLang={onLang}>
        <DeadLink lang={lang} code={`link_${link.link.state}`} />
      </Shell>
    )
  }
  return (
    <CheckoutForm
      token={token}
      link={link}
      lang={lang}
      onLang={onLang}
      onDead={setDead}
      onPlaced={(res) => {
        // The address bar becomes the tracking link: a reload or a shared screenshot keeps working.
        const path = appPathOf(res.status_url) ?? `/o/${res.public_status_token}`
        history.replaceState(null, '', path)
        setPlaced(res)
        window.scrollTo({ top: 0 })
      }}
    />
  )
}
