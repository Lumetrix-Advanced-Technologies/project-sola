import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ExternalLink, FlaskConical, LockKeyhole, TriangleAlert } from 'lucide-react'
import { Button, cn } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { checkout, checkoutKeys, type PublicSite } from '@owletly/sdk/modules/checkout'
import { shield, shieldKeys, type AdvanceProvider, type WalletProvider } from '@owletly/sdk/modules/shield'
import { Amount } from '../components/Amount'
import { isDeadLink } from '../components/States'
import { fmtFor, type Lang } from '../lib/lang'
import { navigate } from '../lib/navigate'
import { appPathOf, parseRoute } from '../lib/route'
import { NETWORK_NOTICE_VERSION } from '../lib/networkNotice'
import { advanceChoices, disclosureLines, isSimulatorUrl, lastTryFailed, payRefusalOf, payStartUrl, providerName, type AdvanceChoice, type PayRefusal } from './advance'
import { ConsentBox } from './ConsentBox'
import { isConsentStale, needsConsent, payAfterConsent } from './consent'
import { useStatusCopy } from './statusCopy'

/** checkout's public page queries (`checkoutKeys.page`, `checkoutKeys.status`): the link and the order status pages. */
const PUBLIC_PAGES = [...checkoutKeys.all, 'public'] as const

/**
 * The advance fee's pay buttons. The token is the checkout `advance_fee` link token. Since 2026-12-02 shield
 * collects the advance through owletly payments: the shopper pays by bKash (Nagad is Owletly's own subscription rail
 * only, founders 2026-12-07), shield opens (or resumes) a
 * payments attempt and answers with its `next_action` (the wallet's page, or the simulator's TEST page), and the
 * shopper comes back here with `?payment=…`. Bangladesh's statements are shown before the buttons, Bangla first.
 * While the Bangladesh card contingency is on, a card button (the shop's own SSLCommerz store) sits under the wallets,
 * with the line that says the shop is paid directly. checkout never touches the money itself. When the shop published
 * its terms, refund or privacy policy, the shopper ticks the (unchecked) box agreeing to them first; checkout records
 * that consent (the versions this page shows) before shield's pay is called, which refuses without it (BUG-0600,
 * `payAfterConsent`).
 */
export function AdvancePay({
  token,
  amountMinor,
  currency = 'BDT',
  lang,
  paymentUrl,
  fallbackProviders = ['bkash'],
  site,
  className,
}: {
  token: string
  amountMinor: number
  currency?: string
  lang: Lang
  /** The advance page link, offered when the wallet cannot be opened from here. */
  paymentUrl?: string
  fallbackProviders?: WalletProvider[]
  /** The shop's published policies (the advance link's `site`): the consent box before paying. */
  site?: Pick<PublicSite, 'policies' | 'consent_policies'>
  className?: string
}) {
  const t = useStatusCopy(lang)
  const f = fmtFor(lang)
  const qc = useQueryClient()
  const [failed, setFailed] = useState(false)
  // the shop recorded a payment since the link was sent and shield replaced the advance, without a link to go to (BUG-1011)
  const [changed, setChanged] = useState<Extract<PayRefusal, { kind: 'changed' }> | null>(null)
  // the unchecked box agreeing to the shop's policies, recorded before the pay starts (BUG-0600)
  const client = useOwletlyClient()
  const askConsent = needsConsent(site, true)
  const [consent, setConsent] = useState(false)
  const [consentErr, setConsentErr] = useState<'required' | 'failed' | 'changed' | null>(null)
  const [recording, setRecording] = useState<string | null>(null)
  // shield's own view: which wallets this store takes, an open attempt to resume, the statements to show
  const view = useOwletlyQuery(shieldKeys.advance(token), (c, { signal }) => shield.getAdvance(c, token, { signal }), { staleTime: 30_000, retry: false })
  const choices = advanceChoices(view.data, fallbackProviders)
  // this link no longer opens (replaced by a newer advance's link, expired): never offer the amount it showed
  const dead = isDeadLink(view.error)
  const closed = dead || (view.data && (view.data.status === 'expired' || view.data.status === 'closed'))
  // the page around it (the advance link, or the order status naming the advance's current link) looks again: it then
  // shows the dead link, or the status's newer link
  const refreshPage = () => void qc.invalidateQueries({ queryKey: PUBLIC_PAGES })
  // the shop changed a policy since the page loaded: the box asks again, for the versions the reloaded page shows
  const askAgain = () => {
    setConsent(false)
    setConsentErr('changed')
    refreshPage()
  }
  useEffect(() => {
    if (dead) void qc.invalidateQueries({ queryKey: PUBLIC_PAGES })
  }, [dead, qc])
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
      onError: (e) => {
        if (isDeadLink(e)) {
          refreshPage()
          return
        }
        if (isConsentStale(e)) {
          askAgain() // shield found no consent to the policies published now (422 consent_required)
          return
        }
        const why = payRefusalOf(e instanceof ProblemError ? e.problem : undefined)
        switch (why.kind) {
          case 'failed':
            setFailed(true)
            return
          case 'moved': {
            // the advance's new link (the one paid on no longer opens): it shows the new amount and why. On that
            // link's own page the old entry is replaced, so Back does not lead to a dead link.
            const here = parseRoute(window.location.pathname)
            navigate(why.path, { replace: here.name === 'order' && here.token === token })
            return
          }
          default:
            // replaced without a link to go to, or closed: shield's view of this link shows the new state
            setChanged(why.kind === 'changed' ? why : null)
            void qc.invalidateQueries({ queryKey: shieldKeys.advance(token) })
        }
      },
    },
  )

  if (closed) return <p className={cn('text-sm text-fg-muted', className)}>{t.advClosed}</p>

  const start = async (c: AdvanceChoice) => {
    setFailed(false)
    setChanged(null)
    if (askConsent && consent) setRecording(c.provider)
    const step = await payAfterConsent({
      site,
      ticked: consent,
      record: (accepted) => checkout.consent(client, token, accepted, { networkNoticeVersion: NETWORK_NOTICE_VERSION }),
      pay: () => (c.resumeUrl ? window.location.assign(c.resumeUrl) : pay.mutate(c.provider)),
    }).finally(() => setRecording(null))
    switch (step.kind) {
      case 'required':
        setConsentErr('required')
        return
      case 'changed':
        askAgain()
        return
      case 'failed':
        if (isDeadLink(step.error)) refreshPage()
        else setConsentErr('failed')
    }
  }

  const amountMinorShown = view.data?.amount_minor ?? amountMinor
  const cur = view.data?.currency ?? currency
  const amount = f.money(amountMinorShown, cur)
  const appPath = appPathOf(paymentUrl)
  const resuming = choices.find((c) => c.resumeUrl)
  const lines = disclosureLines(view.data?.disclosures, lang)
  const walletName = (p: string) => providerName(p, t.wallet, view.data?.provider_options, lang)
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

      {askConsent ? (
        <ConsentBox
          site={site}
          token={token}
          lang={lang}
          checked={consent}
          onChange={(v) => {
            setConsent(v)
            if (v) setConsentErr(null)
          }}
          error={consentErr}
          className="mb-5 text-left"
        />
      ) : null}
      {choices.length > 1 ? <p className="mb-2.5 text-sm font-medium text-fg">{t.advChoose}</p> : null}
      {resuming ? <p className="mb-2.5 text-sm text-fg-muted">{resuming.card ? t.advCardStarted : t.advStarted(walletName(resuming.provider))}</p> : null}
      {changed ? (
        <p role="status" className="mb-2.5 text-sm font-medium text-fg">
          {t.advAmountChanged(changed.amountMinor != null ? f.money(changed.amountMinor, changed.currency ?? cur) : null)}
        </p>
      ) : null}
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
              loading={(pay.isPending && pay.variables === c.provider) || recording === c.provider}
              disabled={pay.isPending || recording !== null}
              aria-describedby={c.card ? 'adv-card-note' : undefined}
              onClick={() => void start(c)}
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
