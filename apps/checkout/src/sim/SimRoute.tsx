import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowLeft, Check, FlaskConical, Undo2, X } from 'lucide-react'
import { Button, Skeleton, cn } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type SimOutcome, type SimPage } from '@owletly/sdk/modules/payments'
import { Amount } from '../components/Amount'
import { LangToggle } from '../components/Shell'
import { ShopperFace } from '../components/ShopperFace'
import { prefersReducedMotion, useDocTitle } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { SIM_COPY, outcomeOfStatus, providerName, safeReturnUrl, type SimCopy } from './copy'

/** How long the outcome stays on screen before the payer is sent back (long enough to read it). */
const RETURN_AFTER_MS = 1600

/**
 * `/pay/sim/<token>`: the payment simulator's TEST page. In simulator mode every provider page (bKash, a Stripe
 * card page, Stripe onboarding, Stripe's billing portal) is replaced by this one: it shows who is paid, how much and
 * in which currency, and lets the tester pick the provider's answer. The buttons call the public simulator API, which
 * delivers the signed webhooks the real provider would send; then the payer goes back to the return URL owletly issued.
 * The billing portal has nothing to choose: it only leads back to the console.
 *
 * It must never pass for a real bank, wallet or card page: hazard tape, a dashed specimen frame, "TEST" in the
 * title, no provider logo or colours, and no input of any kind.
 */
export default function SimRoute({ token, lang, onLang }: { token: string; lang: Lang; onLang: (l: Lang) => void }) {
  const t = SIM_COPY[lang]
  useDocTitle(t.docTitle)
  const q = useOwletlyQuery(paymentsKeys.simSession(token), (c, { signal }) => payments.simSession(c, token, { signal }), {
    retry: (n, e) => !(e.status >= 400 && e.status < 500) && n < 2,
    staleTime: Infinity,
  })
  const [chosen, setChosen] = useState<SimOutcome | null>(null)
  const done = useOwletlyMutation((c, outcome: SimOutcome) => payments.simComplete(c, token, outcome))
  const page = done.data ?? q.data

  return (
    <SimFrame t={t} lang={lang} onLang={onLang}>
      {q.isPending ? (
        <div className="flex flex-col gap-3 pt-2" aria-busy="true">
          <Skeleton className="h-8 w-1/2" />
          <Skeleton className="h-4 w-4/5" />
          <Skeleton className="mt-6 h-56 w-full rounded-xl" />
        </div>
      ) : !page ? (
        <Unavailable t={t} error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Session t={t} lang={lang} page={page} chosen={chosen} working={done.isPending} error={done.error} onChoose={(o) => (setChosen(o), done.mutate(o))} />
      )}
    </SimFrame>
  )
}

function SimFrame({ t, lang, onLang, children }: { t: SimCopy; lang: Lang; onLang: (l: Lang) => void; children: ReactNode }) {
  return (
    <div className="min-h-dvh">
      {/*
        The one loud thing on the page: caution tape in ink and beak gold, top and bottom. It reads as a test rig,
        never as a bank, a wallet or a shop: no provider logo or colour, no input of any kind.
      */}
      <Tape label={t.tape} lang={lang} />
      <header className="mx-auto flex h-16 w-full max-w-[520px] items-center justify-between gap-3 px-4">
        <span className="flex min-w-0 items-center gap-2 text-sm text-fg-muted">
          <FlaskConical className="size-4 shrink-0 text-degraded" aria-hidden="true" />
          <span className="truncate">{t.header}</span>
          <span className={cn('shrink-0 rounded-xs border border-dashed border-degraded/70 bg-degraded/10 px-1.5 py-0.5 text-2xs font-semibold text-degraded', lang === 'bn' ? 'font-bengali' : 'font-mono tracking-[0.08em]')}>
            {t.testChip}
          </span>
        </span>
        <LangToggle lang={lang} onLang={onLang} />
      </header>
      <main className="mx-auto w-full max-w-[520px] px-4 pb-16">{children}</main>
      <Tape label={t.tape} lang={lang} quiet />
    </div>
  )
}

function Tape({ label, lang, quiet }: { label: string; lang: Lang; quiet?: boolean }) {
  return (
    <div
      role={quiet ? undefined : 'note'}
      aria-label={quiet ? undefined : label}
      aria-hidden={quiet || undefined}
      className={cn('flex items-center justify-center bg-[repeating-linear-gradient(-45deg,var(--color-ink)_0_14px,var(--color-beak)_14px_28px)]', quiet ? 'h-3' : 'h-11')}
    >
      {quiet ? null : (
        <span className={cn('rounded-sm bg-beak px-2.5 py-1 text-[13px] font-semibold text-ink ring-2 ring-ink', lang === 'bn' ? 'font-bengali' : 'font-mono tracking-[0.08em]')} lang={lang}>
          {label}
        </span>
      )}
    </div>
  )
}

function Session({
  t,
  lang,
  page,
  chosen,
  working,
  error,
  onChoose,
}: {
  t: SimCopy
  lang: Lang
  page: SimPage
  chosen: SimOutcome | null
  working: boolean
  error: unknown
  onChoose: (o: SimOutcome) => void
}) {
  const f = fmtFor(lang)
  const kind = page.kind in t.title ? page.kind : 'payment'
  const onboarding = page.kind === 'onboarding'
  // the billing portal (BUG-0492): no amount and nothing to choose, only the way back to the console
  const portal = page.kind === 'portal'
  const noAmount = onboarding || portal
  const billing = page.owner === 'billing'
  const [openedAt] = useState(() => Date.now())
  // the server's answer (a portal or onboarding link past its expiry, or a session that expired before the click:
  // BUG-0999, where the portal page stayed open forever), or a page left open past its expiry
  const expired = page.status === 'expired' || (!page.finished && new Date(page.expires_at).getTime() < openedAt)
  const returnUrl = safeReturnUrl(page.redirect_url)
  const outcome = chosen ?? outcomeOfStatus(page.status)
  const hints = onboarding ? t.onboardingHint : t.outcomeHint

  return (
    <>
      <header className="pb-6 pt-2">
        <h1 className="font-display text-[26px] font-semibold leading-tight tracking-[-0.015em] text-fg">{t.title[kind]}</h1>
        <p className="mt-2 max-w-[52ch] text-fg-muted">{t.lede}</p>
      </header>

      {/* Dashed frame: a specimen, not a receipt. */}
      <section aria-label={t.title[kind]} className="rounded-xl border-2 border-dashed border-line-strong bg-surface px-5 py-4">
        {!noAmount ? (
          <p className="pb-3 font-display text-[40px] font-semibold leading-none tracking-[-0.02em] text-fg tabular-nums">
            <Amount minor={page.amount.minor} currency={page.amount.currency} lang={lang} />
          </p>
        ) : null}
        <dl className="divide-y divide-line text-sm">
          {/* Flow A (billing): the workspace pays owletly. Flow B (payments): the shopper pays the shop. */}
          {!noAmount ? <Row label={t.payee} value={billing ? t.platform : page.merchant || '—'} /> : null}
          {(billing || onboarding) && page.merchant ? <Row label={t.workspace} value={page.merchant} /> : null}
          {!noAmount ? <Row label={t.currency} value={<span lang="en">{page.amount.currency}</span>} /> : null}
          {page.price ? (
            <Row
              label={t.plan}
              value={
                <>
                  {page.price.name}, <Amount minor={page.price.amount.minor} currency={page.price.amount.currency} lang={lang} /> {t.every[page.price.interval] ?? page.price.interval}
                  {page.trial_days ? <span className="block text-xs text-fg-subtle">{t.trial(f.num(page.trial_days))}</span> : null}
                </>
              }
            />
          ) : null}
          {page.description && !portal ? <Row label={t.forWhat} value={page.description} /> : null}
          <Row label={t.standsIn} value={t.simulated(providerName(page.provider))} />
          {page.methods.length && !portal ? <Row label={t.methods} value={page.methods.map((m) => t.method[m] ?? m).join(', ')} /> : null}
          {!page.finished && !expired ? <Row label={t.openUntil} value={f.date(page.expires_at)} /> : null}
        </dl>
      </section>

      {expired ? (
        <Expired t={t} kind={page.kind} returnUrl={returnUrl} />
      ) : page.finished || chosen ? (
        <Outcome t={t} outcome={working ? null : outcome} returnUrl={working ? null : returnUrl} finishedBefore={!chosen} />
      ) : portal ? (
        <section className="mt-8" aria-labelledby="sim-q">
          <h2 id="sim-q" className="mb-2 font-display text-md font-medium text-fg">
            {t.question.portal}
          </h2>
          <p className="max-w-[52ch] text-sm text-fg-muted">{t.portalText}</p>
          {returnUrl ? (
            <a href={returnUrl} className="mt-5 inline-flex h-11 items-center gap-2 rounded-lg border border-line-strong px-4 font-medium text-fg hover:bg-surface-2">
              <ArrowLeft className="size-4" aria-hidden="true" />
              {t.portalBack}
            </a>
          ) : (
            <p className="mt-4 text-sm text-fg-subtle">{t.closeHint}</p>
          )}
        </section>
      ) : (
        <section className="mt-8" aria-labelledby="sim-q">
          <h2 id="sim-q" className="mb-3 font-display text-md font-medium text-fg">
            {t.question[kind]}
          </h2>
          <div className="flex flex-col gap-2.5">
            {page.outcomes.map((o) => (
              <div key={o}>
                <Button
                  variant={o === 'approve' ? 'primary' : o === 'decline' ? 'secondary' : 'ghost'}
                  size="xl"
                  fullWidth
                  disabled={working}
                  icon={o === 'approve' ? <Check /> : o === 'decline' ? <X /> : <Undo2 />}
                  onClick={() => onChoose(o)}
                >
                  {t.outcome[o] ?? o}
                </Button>
                <p className="mt-1 px-1 text-xs text-fg-subtle">{hints[o as keyof typeof hints]}</p>
              </div>
            ))}
          </div>
        </section>
      )}

      {error ? (
        <p role="alert" className="mt-4 text-sm text-down">
          {error instanceof ProblemError && error.detail ? error.detail : t.errorText}
        </p>
      ) : null}

      <p className="mt-10 break-all font-mono text-2xs text-fg-faint" lang="en">
        {t.reference} {page.token.slice(0, 24)}…
      </p>
    </>
  )
}

/** The answer the simulator gave, then the way back (automatic after a moment, or the button). */
function Outcome({ t, outcome, returnUrl, finishedBefore }: { t: SimCopy; outcome: ReturnType<typeof outcomeOfStatus> | null; returnUrl: string | null; finishedBefore: boolean }) {
  const sent = useRef(false)
  useEffect(() => {
    if (!returnUrl || finishedBefore || sent.current) return
    sent.current = true
    const id = window.setTimeout(() => window.location.assign(returnUrl), prefersReducedMotion() ? 2400 : RETURN_AFTER_MS)
    return () => window.clearTimeout(id)
  }, [returnUrl, finishedBefore])

  if (!outcome) {
    return (
      <p role="status" aria-busy="true" className="mt-8 flex items-center gap-3 text-sm text-fg-muted">
        <ShopperFace mood="wait" size={36} className="text-degraded" />
        {t.working}
      </p>
    )
  }
  const good = outcome === 'approve'
  return (
    <section role="status" className="mt-8">
      <p className="flex items-center gap-3 font-display text-xl font-semibold text-fg">
        {good && !finishedBefore ? (
          // the test went through: the face hops once (still under reduced motion)
          <ShopperFace mood="happy" size={40} className="text-ok" />
        ) : (
          <span aria-hidden="true" className={cn('flex size-10 items-center justify-center rounded-full [&_svg]:size-5', good ? 'bg-ok/12 text-ok' : 'bg-surface-2 text-fg-muted')}>
            {good ? <Check /> : outcome === 'decline' ? <X /> : <Undo2 />}
          </span>
        )}
        {finishedBefore ? t.finishedTitle : t.done[outcome]}
      </p>
      <p className="mt-2 text-sm text-fg-muted">{t.doneText[finishedBefore ? 'other' : outcome]}</p>
      {returnUrl ? (
        <div className="mt-5">
          {!finishedBefore ? (
            <p className="mb-3 flex items-center gap-2 text-sm text-fg-muted">
              <span className="size-2 animate-pulse-dot rounded-full bg-degraded" aria-hidden="true" />
              {t.returning}
            </p>
          ) : null}
          <a href={returnUrl} className="inline-flex h-11 items-center gap-2 rounded-lg border border-line-strong px-4 font-medium text-fg hover:bg-surface-2">
            <ArrowLeft className="size-4" aria-hidden="true" />
            {t.returnNow}
          </a>
        </div>
      ) : (
        <p className="mt-4 text-sm text-fg-subtle">{t.closeHint}</p>
      )}
    </section>
  )
}

/**
 * A session past its expiry (BUG-0999): nothing to choose any more, only the way back the server gave. The billing
 * portal leads back to the console; an onboarding link to its refresh URL, where the console offers a new link; a
 * payment to the shop's return URL. Never sent there automatically: the tester reads why first.
 */
function Expired({ t, kind, returnUrl }: { t: SimCopy; kind: SimPage['kind']; returnUrl: string | null }) {
  const text = kind === 'portal' ? t.expiredPortal : kind === 'onboarding' ? t.expiredOnboarding : t.expired
  const back = kind === 'portal' ? t.portalBack : kind === 'onboarding' ? t.newLink : t.returnNow
  return (
    <section role="status" className="mt-6">
      <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg">{text}</p>
      {returnUrl ? (
        <a href={returnUrl} className="mt-5 inline-flex h-11 items-center gap-2 rounded-lg border border-line-strong px-4 font-medium text-fg hover:bg-surface-2">
          <ArrowLeft className="size-4" aria-hidden="true" />
          {back}
        </a>
      ) : (
        <p className="mt-4 text-sm text-fg-subtle">{t.closeHint}</p>
      )}
    </section>
  )
}

function Unavailable({ t, error, onRetry }: { t: SimCopy; error: unknown; onRetry: () => void }) {
  const gone = error instanceof ProblemError && (error.status === 404 || error.status === 410)
  return (
    <section className="pt-6">
      <h1 className="font-display text-[26px] font-semibold leading-tight text-fg">{gone ? t.notFoundTitle : t.title.payment}</h1>
      <p className="mt-2 max-w-[52ch] text-fg-muted">{gone ? t.notFoundText : t.errorText}</p>
      {!gone ? (
        <Button className="mt-6" onClick={onRetry}>
          {t.retry}
        </Button>
      ) : null}
    </section>
  )
}

function Row({ label, value }: { label: ReactNode; value: ReactNode }) {
  return (
    <div className="grid grid-cols-[minmax(96px,38%)_1fr] gap-4 py-2.5">
      <dt className="text-fg-muted">{label}</dt>
      <dd className="min-w-0 break-words text-fg">{value}</dd>
    </div>
  )
}
