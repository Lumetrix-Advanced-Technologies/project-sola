import { useCallback, useMemo, useRef, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Gift, RotateCw, Sparkles, TriangleAlert } from 'lucide-react'
import { Button, Skeleton, Spinner } from '@owletly/ui'
import { Empty } from '../components/Empty'
import { newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { canPlay, play, playKeys, wonVoucher, type PublicGame, type PublicPrize, type PublicResult } from '@owletly/sdk/modules/play'
import { themedMerchant } from '../checkout/merchantOf'
import { Shell } from '../components/Shell'
import { ShopperFace } from '../components/ShopperFace'
import { DeadLink, LoadError, isDeadLink } from '../components/States'
import { prefersReducedMotion, useDocTitle } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { Confetti } from './Confetti'
import { PLAY_COPY, type PlayCopy } from './copy'
import { ScratchCard } from './ScratchCard'
import { VoucherTicket } from './VoucherTicket'
import { Wheel, type WheelPhase } from './Wheel'

type Phase = 'idle' | 'playing' | 'animating' | 'revealed'

/** `/play/<token>`: spin-the-wheel or scratch-card. The server draws the prize; the page animates to it. */
export default function PlayRoute({ token, lang, onLang }: { token: string; lang: Lang; onLang: (l: Lang) => void }) {
  const t = PLAY_COPY[lang]
  const q = useOwletlyQuery(playKeys.game(token), (c, { signal }) => play.getGame(c, token, { signal }), {
    staleTime: Infinity,
    retry: (n, e) => !(e.status >= 400 && e.status < 500) && n < 2,
  })
  const [dead, setDead] = useState<string | null>(null)
  const game = q.data
  const f = fmtFor(lang)
  useDocTitle(game ? f.pick(game.campaign.theme.title || game.campaign.name, game.campaign.theme.title_bn || game.campaign.name_bn) : t.docTitle)

  if (dead || isDeadLink(q.error)) {
    return (
      <Shell merchant={null} lang={lang} onLang={onLang}>
        <DeadLink lang={lang} code={dead ?? q.error?.code} />
      </Shell>
    )
  }
  if (q.isPending) {
    return (
      <Shell merchant={null} pending lang={lang} onLang={onLang}>
        <GameSkeleton lang={lang} />
      </Shell>
    )
  }
  if (!game) {
    return (
      <Shell merchant={null} lang={lang} onLang={onLang}>
        <LoadError lang={lang} error={q.error} onRetry={() => void q.refetch()} />
      </Shell>
    )
  }
  return <Game token={token} game={game} lang={lang} onLang={onLang} onDead={setDead} />
}

function Game({ token, game, lang, onLang, onDead }: { token: string; game: PublicGame; lang: Lang; onLang: (l: Lang) => void; onDead: (c: string) => void }) {
  const t = PLAY_COPY[lang]
  const f = fmtFor(lang)
  const qc = useQueryClient()
  const { campaign, segments } = game
  const theme = campaign.theme
  const isWheel = campaign.kind === 'spin_wheel'

  // The shop's primary is the page accent (Shell → merchantVars): the button takes it when a label reaches AA on it,
  // otherwise the button is ink and the colour stays on the wheel and dots. Without one, the shop's own colour (the
  // merchant's); no owletly colour ever (D-587).
  const accent = theme.primary || undefined
  // The shop as its checkout shows it (footer choice included, BUG-0625), the game theme's name / logo / colour on top.
  const merchant = themedMerchant(game.merchant, theme)
  const shop = merchant?.name ?? ''

  const [phase, setPhase] = useState<Phase>('idle')
  const [result, setResult] = useState<PublicResult & { plays_remaining?: number }>()
  const [problem, setProblem] = useState<string | null>(null)
  const [auto, setAuto] = useState(false)
  const [round, setRound] = useState(0)
  // One key per play intent: a retried tap (flaky network) replays the stored draw instead of failing.
  const intent = useRef(newIdempotencyKey())

  const playM = useOwletlyMutation((c) => play.playGame(c, token, { idempotencyKey: intent.current }), {
    onSuccess: (r) => {
      setResult(r)
      setPhase('animating')
    },
    onError: (e) => {
      setPhase('idle')
      setAuto(false)
      if (isDeadLink(e)) {
        onDead(e.code)
        return
      }
      if (e.status === 409) {
        // already played / campaign changed state: the game payload now says what to show
        void qc.invalidateQueries({ queryKey: playKeys.game(token) })
        return
      }
      setProblem(e.isNetwork ? 'network' : e.status === 429 ? 'rate_limited' : (t.problem[e.code] ? e.code : 'generic'))
    },
  })

  const start = (viaButton: boolean) => {
    if (phase !== 'idle') return
    setProblem(null)
    setPhase('playing')
    if (viaButton && !isWheel) setAuto(true)
    playM.mutate()
  }

  const resultRef = useRef<HTMLDivElement>(null)
  const revealed = useCallback(() => {
    setPhase('revealed')
    intent.current = newIdempotencyKey()
    // The play button is gone now: take keyboard and screen-reader users to the result.
    requestAnimationFrame(() => {
      resultRef.current?.focus({ preventScroll: true })
      resultRef.current?.scrollIntoView({ block: 'nearest', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    })
  }, [])

  const playAgain = () => {
    setResult(undefined)
    setAuto(false)
    setPhase('idle')
    setRound((r) => r + 1)
    void qc.invalidateQueries({ queryKey: playKeys.game(token) })
  }

  const landOn = useMemo(() => {
    if (!result) return null
    if (result.segment_index >= 0) return result.segment_index
    const i = segments.findIndex((s) => s.id === result.prize?.id)
    return i >= 0 ? i : 0
  }, [result, segments])

  const title = f.pick(theme.title || campaign.name, theme.title_bn || campaign.name_bn)
  const subtitle = f.pick(theme.subtitle, theme.subtitle_bn)
  const ctaLabel = f.pick(theme.cta_label || (isWheel ? t.spin : t.scratch), theme.cta_label_bn || (lang === 'bn' ? (isWheel ? t.spin : t.scratch) : undefined))
  const live = phase !== 'idle' || result
  const won = result?.outcome === 'win' ? (result.voucher ?? null) : null
  const confettiOn = phase === 'revealed' && won && theme.confetti !== false && !prefersReducedMotion()

  const shell = (children: ReactNode) => (
    <Shell merchant={merchant} lang={lang} onLang={onLang} accent={accent}>
      {children}
    </Shell>
  )

  // ── not playable right now (and not mid-play): say why, and show any prize already won ──
  if (!live && !canPlay(game)) {
    const st = t.state[game.state] ?? t.state.ended!
    const prev = game.result
    const voucher = wonVoucher(prev)
    return shell(
      <div className="pb-6 pt-2">
        {voucher ? (
          <>
            <Header title={st.title} subtitle={st.text} />
            <div className="mt-8">
              <VoucherTicket prize={prev?.prize ?? null} voucher={voucher} lang={lang} shop={shop} heading={t.yourPrize} />
            </div>
          </>
        ) : (
          <Empty
            icon={<Gift aria-hidden="true" />}
            title={prev?.outcome === 'nothing' ? t.nothingTitle : st.title}
            description={
              game.state === 'not_started' && campaign.starts_at
                ? t.opensOn(f.date(campaign.starts_at))
                : prev?.outcome === 'nothing'
                  ? `${f.pick(prev.prize?.label, prev.prize?.label_bn)}. ${t.nothingText}`
                  : st.text
            }
          />
        )}
      </div>,
    )
  }

  const wheelPhase: WheelPhase = phase === 'playing' ? 'winding' : phase === 'animating' ? 'spinning' : phase === 'revealed' ? 'stopped' : 'idle'
  const busy = phase === 'playing' || phase === 'animating'

  return shell(
    <div className="pb-6 pt-1">
      <Header title={title} subtitle={subtitle} ends={campaign.ends_at ? t.endsOn(f.date(campaign.ends_at, 'date')) : undefined} />

      <div className="relative mt-8">
        {isWheel ? (
          <Wheel segments={segments} landOn={landOn} phase={wheelPhase} lang={lang} onStopped={revealed} />
        ) : (
          <ScratchCard
            key={round}
            face={<ScratchFace t={t} lang={lang} result={result} pending={phase === 'playing'} />}
            ready={Boolean(result)}
            autoReveal={auto}
            disabled={phase === 'revealed' || (!canPlay(game) && !result)}
            label={t.scratchHere}
            onFirstScratch={() => start(false)}
            onRevealed={revealed}
          />
        )}
        {confettiOn ? <Confetti colors={[...segments.map((s) => s.color).filter(Boolean), 'var(--color-product)']} /> : null}
      </div>

      {phase !== 'revealed' ? (
        <div className="mt-8 flex flex-col items-center">
          <Button
            variant="accent"
            size="xl"
            className="min-w-56"
            icon={isWheel ? <RotateCw /> : <Sparkles />}
            loading={busy}
            disabled={busy}
            onClick={() => start(true)}
          >
            {busy ? (isWheel ? t.spinning : t.scratching) : ctaLabel}
          </Button>
          {!isWheel && phase === 'idle' ? <p className="mt-3 max-w-[34ch] text-center text-sm text-fg-subtle">{t.scratchHint}</p> : null}
          {problem ? (
            <p role="alert" className="mt-4 flex max-w-[40ch] items-start gap-2 text-sm text-down">
              <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              {t.problem[problem] ?? t.problem.generic}
            </p>
          ) : null}
        </div>
      ) : null}

      <div ref={resultRef} tabIndex={-1} aria-live="polite" className="mt-8 scroll-mt-6 outline-none">
        {phase === 'revealed' && result ? (
          won ? (
            <VoucherTicket prize={result.prize} voucher={won} lang={lang} shop={shop} heading={t.wonTitle} />
          ) : (
            <div className="text-center">
              {/* The scratch card already says it on its face; the wheel needs the words. */}
              {isWheel ? <h2 className="font-display text-2xl font-semibold text-fg">{f.pick(result.prize?.label, result.prize?.label_bn) || t.nothingTitle}</h2> : null}
              <p className="mx-auto mt-2 max-w-[36ch] text-fg-muted">{t.nothingText}</p>
            </div>
          )
        ) : null}
        {phase === 'revealed' && (result?.plays_remaining ?? 0) > 0 ? (
          <div className="mt-6 flex flex-col items-center gap-2">
            <p className="text-sm text-fg-muted">{t.playsLeft(f.num(result?.plays_remaining ?? 0))}</p>
            <Button variant="secondary" size="xl" icon={<RotateCw />} onClick={playAgain}>
              {t.playAgain}
            </Button>
          </div>
        ) : null}
      </div>

      {phase === 'idle' ? <Prizes t={t} lang={lang} segments={segments} /> : null}
    </div>,
  )
}

function Header({ title, subtitle, ends }: { title: string; subtitle?: string; ends?: string }) {
  return (
    <header className="text-center">
      <h1 className="mx-auto max-w-[20ch] font-display text-[28px] font-semibold leading-tight tracking-[-0.015em] text-fg">{title}</h1>
      {subtitle ? <p className="mx-auto mt-2 max-w-[38ch] text-fg-muted">{subtitle}</p> : null}
      {ends ? <p className="mt-2 text-sm text-fg-subtle">{ends}</p> : null}
    </header>
  )
}

function ScratchFace({ t, lang, result, pending }: { t: PlayCopy; lang: Lang; result?: PublicResult; pending: boolean }) {
  const f = fmtFor(lang)
  if (result) {
    const label = f.pick(result.prize?.label, result.prize?.label_bn)
    return (
      <div>
        <p className="text-sm text-fg-muted">{result.outcome === 'win' ? t.wonTitle : t.nothingTitle}</p>
        <p className="mt-1 font-display text-3xl font-semibold leading-tight text-fg">{label}</p>
      </div>
    )
  }
  return pending ? <Spinner className="size-6 text-fg-subtle" /> : <Gift className="size-8 text-fg-faint" aria-hidden="true" />
}

function Prizes({ t, lang, segments }: { t: PlayCopy; lang: Lang; segments: PublicPrize[] }) {
  const f = fmtFor(lang)
  const prizes = segments.filter((s) => s.type !== 'nothing')
  if (!prizes.length) return null
  return (
    <section className="mx-auto mt-12 max-w-[380px]" aria-labelledby="prizes-title">
      <h2 id="prizes-title" className="font-display text-md font-medium text-fg">
        {t.prizesTitle}
      </h2>
      <ul className="mt-3 divide-y divide-line border-y border-line">
        {prizes.map((p) => (
          <li key={p.id} className="flex items-start gap-3 py-3">
            <span aria-hidden="true" className="mt-1.5 size-2.5 shrink-0 rounded-full" style={{ background: p.color || 'var(--color-product)' }} />
            <div className="min-w-0">
              <p className="font-medium text-fg">{f.pick(p.label, p.label_bn)}</p>
              <p className="text-sm text-fg-subtle">
                {[
                  p.min_order_minor > 0 ? t.minOrder(f.money(p.min_order_minor)) : null,
                  p.type === 'percent_off' && p.max_discount_minor ? t.upTo(f.money(p.max_discount_minor)) : null,
                  p.validity_days ? t.validDays(f.num(p.validity_days)) : null,
                ]
                  .filter(Boolean)
                  .join(', ')}
              </p>
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** The game is on its way: the wheel's outline in the page sheen, with the shop's face peeking from the middle. */
function GameSkeleton({ lang }: { lang: Lang }) {
  return (
    <div role="status" aria-busy="true" aria-label={lang === 'bn' ? 'লোড হচ্ছে' : 'Loading'} className="flex flex-col items-center pt-2">
      <Skeleton className="h-7 w-2/3" />
      <Skeleton className="mt-3 h-4 w-1/2" />
      <div className="relative mt-8 grid size-[300px] place-items-center">
        <Skeleton className="absolute inset-0 rounded-full" />
        <ShopperFace mood="wait" size={60} className="relative text-fg-faint" />
      </div>
      <Skeleton className="mt-8 h-13 w-56 rounded-xl" />
    </div>
  )
}
