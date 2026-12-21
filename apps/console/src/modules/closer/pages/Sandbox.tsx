import { useEffect, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from 'react'
import { Link } from 'react-router'
import { ExternalLink, Link2, Megaphone, Pencil, Play, RotateCcw, SendHorizontal, Square, UserPlus } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import type { CloserChannel, QuickReplyButton, SandboxInput } from '@owletly/sdk/modules/closer'
import { useOwletlyQuery } from '@owletly/sdk/react'
import {
  Avatar,
  Badge,
  Button,
  CopyButton,
  EmptyState,
  IconButton,
  Input,
  Money,
  PageContainer,
  PageHeader,
  Skeleton,
  OwlMark,
  SuccessBurst,
  Switch,
  Tooltip,
  Wordmark,
  buttonClass,
  cn,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ChannelGlyph } from '../components/ChannelGlyph'
import { CloserNav } from '../components/CloserNav'
import { ProblemNotice } from '../components/ProblemNotice'
import { CHANNEL_LABEL, HANDOFF_LABEL } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { langOf } from '../lib/text'
import { MessageBubble } from '../inbox/MessageBubble'
import { useCatalogPrompts, type Prompt } from '../sandbox/prompts'
import { QuotedFacts } from '../sandbox/QuotedFacts'
import { StageTrack } from '../sandbox/StageTrack'
import { TurnTrace } from '../sandbox/TurnTrace'
import { useSandbox } from '../sandbox/useSandbox'

const CHANNELS: CloserChannel[] = ['messenger', 'instagram', 'whatsapp']
const LANG_NAME = { bn: 'বাংলা', en: 'English', banglish: 'Banglish' } as const

/**
 * The agent is composing: the owlKEEPER owl looks up and tilts its head while it thinks (a calm 2.4 s loop, still
 * under reduced motion). Owner-facing only; shoppers never see the owl (brand §9).
 */
function Typing() {
  return (
    <div className="flex items-end gap-2 px-1 py-1" role="status" aria-live="polite" aria-busy="true">
      <OwlMark size={28} state="thinking" product="keeper" />
      <span className="rounded-2xl rounded-bl-md border border-accent/25 bg-accent-soft px-3.5 py-2 text-xs text-fg-muted">owlKEEPER is writing a reply…</span>
    </div>
  )
}

function Section({ title, children, aside }: { title: string; children: ReactNode; aside?: ReactNode }) {
  return (
    <section className="flex flex-col gap-2.5">
      <div className="flex items-baseline justify-between gap-3">
        <h2 className="font-display text-[15px] font-medium text-fg">{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  )
}

/** The moment the agent closes: the order page it issued, ready to open as the customer would. */
function CheckoutMoment({ url, total, currency, items }: { url: string; total: number; currency: string; items: number }) {
  return (
    <div className="owletly-pop relative overflow-hidden rounded-xl border border-accent/40 bg-surface shadow-md" style={{ '--pop-origin': 'top center' } as CSSProperties}>
      <div aria-hidden="true" className="absolute -right-10 -top-10 size-36 rounded-full bg-accent-soft" />
      <div className="relative flex flex-col gap-3 p-5">
        <div className="flex items-center gap-3">
          {/* the sale closed: the owl hops once with a puff of feathers (rare, earned; still under reduced motion) */}
          <SuccessBurst size={34} product="keeper" label="Checkout link issued" />
          <p className="font-display text-lg font-semibold text-fg">Checkout link issued</p>
        </div>
        <p className="max-w-md text-sm text-fg-muted">
          The agent priced the cart from your catalog and sent a one-tap order page. The customer checks the details and confirms; owletly creates the order.
        </p>
        <div className="flex flex-wrap items-end gap-x-6 gap-y-2">
          <div>
            <p className="text-xs text-fg-subtle">
              {items} item{items === 1 ? '' : 's'}, before delivery
            </p>
            <Money fraction="auto" minor={total} currency={currency} className="text-2xl font-semibold tracking-[-0.01em] text-fg" tabular={false} />
          </div>
          <div className="flex min-w-0 flex-1 basis-56 items-center gap-1 rounded-md border border-line bg-surface-2/70 px-2.5 py-1.5">
            <Link2 className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate font-mono text-2xs text-fg-muted">{url.replace(/^https?:\/\//, '')}</span>
            <CopyButton text={url} size="xs" label="Copy link" />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          <a href={url} target="_blank" rel="noreferrer noopener" className={buttonClass({ variant: 'accent', size: 'md' })}>
            Open it as the customer
            <ExternalLink />
          </a>
          <Link to="/checkout" className={buttonClass({ variant: 'ghost', size: 'md' })}>
            See it in checkout links
          </Link>
        </div>
      </div>
    </div>
  )
}

export function Component() {
  const perms = usePermissions()
  const [channel, setChannel] = useState<CloserChannel>('messenger')
  const sb = useSandbox(channel)
  const catalog = useCatalogPrompts()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { staleTime: 5 * 60_000 })
  const [text, setText] = useState('')
  const [fromAd, setFromAd] = useState(false)
  const [editingName, setEditingName] = useState(false)
  const [playing, setPlaying] = useState<{ step: number; of: number } | null>(null)
  const stopRef = useRef(false)
  const scroller = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)

  const can = perms.can(PERM.conversationManage)
  const conv = sb.conversation
  const ctx = conv?.context
  const shop = me.data?.tenant?.name ?? 'Your shop'
  const checkoutUrl = sb.last?.checkout_url ?? (sb.started ? ctx?.checkout_url : undefined)
  const cart = ctx?.cart ?? []
  const cartTotal = cart.reduce((n, l) => n + (l.unit_price_minor ?? 0) * l.qty, 0)
  const aiOff = conv && !conv.autopilot && sb.started

  useEffect(() => {
    const el = scroller.current
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
  }, [sb.messages.length, sb.pending])

  function payloadFor(base: Omit<SandboxInput, 'channel' | 'external_user_id'>): Omit<SandboxInput, 'channel' | 'external_user_id'> {
    if (!fromAd) return base
    const pick = catalog.script?.product.name ?? 'New collection'
    return {
      ...base,
      referral: {
        ad_id: 'try-the-agent-ad',
        campaign_id: 'try-the-agent',
        source: 'ADS',
        headline: `${pick}: order on ${CHANNEL_LABEL[channel]}`,
      },
    }
  }

  async function say(base: Omit<SandboxInput, 'channel' | 'external_user_id'>) {
    const res = await sb.send.mutateAsync(payloadFor(base))
    if (fromAd) setFromAd(false) // an ad click happens once
    return res
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault()
    const t = text.trim()
    if (!t || sb.send.isPending) return
    setText('')
    void say({ text: t }).catch(() => setText(t))
  }

  async function playSale() {
    const script = catalog.script
    if (!script || !sb.session) return
    stopRef.current = false
    const steps = script.steps(sb.session.name.split(' ')[0] ?? sb.session.name)
    try {
      if (sb.started) await sb.reset.mutateAsync(undefined)
      for (let i = 0; i < steps.length; i++) {
        if (stopRef.current) break
        setPlaying({ step: i + 1, of: steps.length })
        const res = await say({ text: steps[i]! })
        if (res.handoff_reason || res.skipped || res.checkout_url || res.order_id) break
        await new Promise((r) => setTimeout(r, 900))
      }
    } catch {
      /* the error is shown under the chat */
    } finally {
      setPlaying(null)
    }
  }

  const style = productStyle('keeper')

  if (!perms.loading && !can) {
    return (
      <div style={style}>
        <CloserNav className="px-4 lg:px-6" />
        <PageContainer>
          <EmptyState
            title="Trying the agent needs the sales or admin role"
            description="Each test message runs a real turn through your workspace's AI agent, so it is limited to people who manage conversations. Ask the workspace owner for access."
          />
        </PageContainer>
      </div>
    )
  }

  const busy = sb.send.isPending || Boolean(playing)
  return (
    <div style={style}>
      <CloserNav className="px-4 lg:px-6" />
      <PageContainer width="wide" className="lg:py-6">
        <PageHeader
          title="Try your agent"
          description="Chat with your own AI sales agent as a customer would, in Bengali, English or Banglish. It quotes today's catalog prices and closes with a checkout link. Nothing reaches real customers."
          actions={
            <>
              <Tooltip content="Clear what the agent remembers and start this chat again">
                <span>
                  <Button icon={<RotateCcw />} onClick={() => sb.reset.mutate(undefined)} loading={sb.reset.isPending} disabled={!sb.started || busy}>
                    Start over
                  </Button>
                </span>
              </Tooltip>
              <Button icon={<UserPlus />} variant="ghost" onClick={sb.newCustomer} disabled={busy}>
                New customer
              </Button>
            </>
          }
        />

        <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,500px)_minmax(0,1fr)] xl:gap-10">
          {/* ── The customer's phone ── */}
          <div className="flex min-w-0 flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-sm lg:sticky lg:top-[calc(var(--topbar-h)+16px)]">
            <div className="flex items-center gap-3 border-b border-line px-4 py-3">
              <Avatar name={shop} size={34} />
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium text-fg">{shop}</p>
                <p className="flex items-center gap-1 whitespace-nowrap text-2xs text-fg-subtle">
                  <ChannelGlyph channel={channel} className="size-3" />
                  <span>
                    {CHANNEL_LABEL[channel]}
                    <span className="hidden sm:inline">, answered by</span>
                  </span>
                  <span className="hidden sm:inline-flex">
                    <Wordmark product="closer" size="xs" className="translate-y-px" />
                  </span>
                </p>
              </div>
              <div role="group" aria-label="Channel" className="flex rounded-full border border-line p-0.5">
                {CHANNELS.map((ch) => (
                  <Tooltip key={ch} content={CHANNEL_LABEL[ch]}>
                    <button
                      type="button"
                      aria-pressed={ch === channel}
                      aria-label={CHANNEL_LABEL[ch]}
                      disabled={busy}
                      onClick={() => {
                        // Switching channel stops a scripted sale (the buttons are disabled while one runs anyway).
                        stopRef.current = true
                        setPlaying(null)
                        setChannel(ch)
                      }}
                      className={cn(
                        'flex size-8 items-center justify-center rounded-full transition-colors disabled:opacity-50',
                        ch === channel ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
                      )}
                    >
                      <ChannelGlyph channel={ch} />
                    </button>
                  </Tooltip>
                ))}
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-line bg-surface-2/50 px-4 py-2 text-xs">
              {editingName && sb.session ? (
                <form
                  className="flex items-center gap-2"
                  onSubmit={(e) => {
                    e.preventDefault()
                    setEditingName(false)
                  }}
                >
                  <label htmlFor="sb-name" className="text-fg-subtle">
                    Customer
                  </label>
                  <Input
                    id="sb-name"
                    size="sm"
                    autoFocus
                    value={sb.session.name}
                    maxLength={60}
                    onChange={(e) => sb.update({ name: e.target.value })}
                    onBlur={() => setEditingName(false)}
                    className="w-40"
                  />
                </form>
              ) : (
                <span className="flex items-center gap-1.5 text-fg-muted">
                  You are <span lang={langOf(sb.session?.name)} className="font-medium text-fg">{sb.session?.name ?? '…'}</span>
                  {!sb.started ? (
                    <IconButton size="sm" aria-label="Change the customer's name" onClick={() => setEditingName(true)}>
                      <Pencil />
                    </IconButton>
                  ) : null}
                </span>
              )}
              <label className="flex items-center gap-2 text-fg-muted">
                <Megaphone className="size-3.5" aria-hidden="true" />
                Arrive from an ad
                <Switch size="sm" checked={fromAd} onCheckedChange={setFromAd} aria-label="Next message arrives from an ad click" disabled={busy} />
              </label>
            </div>

            {/* On large screens the whole phone (composer included) fits the first screen: 490 px is the page header plus the phone's chrome. */}
            <div
              ref={scroller}
              className="owletly-scroll flex h-[min(560px,62dvh)] flex-col gap-3 overflow-y-auto bg-bg px-4 py-4 lg:h-[clamp(340px,calc(100dvh-490px),560px)]"
              aria-live="polite"
            >
              {sb.messagesLoading ? (
                <div className="flex flex-col gap-3" aria-hidden="true">
                  <Skeleton className="ml-auto h-10 w-1/2 rounded-2xl" />
                  <Skeleton className="h-16 w-2/3 rounded-2xl" />
                </div>
              ) : !sb.started ? (
                <div className="m-auto flex max-w-sm flex-col items-center gap-4 py-6 text-center">
                  <OwlMark size={44} state="idle-blink" product="keeper" />
                  <div>
                    <p className="font-display text-lg font-medium text-fg">Message your shop</p>
                    <p className="mt-1 text-sm text-fg-muted">Write the way your customers do, or watch a whole sale from “how much?” to checkout link.</p>
                  </div>
                  <Button variant="accent" size="lg" icon={<Play />} onClick={() => void playSale()} disabled={!catalog.script || busy || !sb.session}>
                    Play a full sale
                  </Button>
                  {catalog.script ? (
                    <p className="text-xs text-fg-subtle">
                      Three messages about {catalog.script.product.name} ({catalog.script.product.codes[0]})
                    </p>
                  ) : catalog.loading ? (
                    <Skeleton className="h-3 w-48" />
                  ) : (
                    <p className="text-xs text-fg-subtle">Add a product with a code and sizes in Stock to play a scripted sale.</p>
                  )}
                </div>
              ) : (
                sb.messages.map((m) => (
                  <MessageBubble
                    key={m.id}
                    m={m}
                    mirror
                    compactMeta
                    showUnderstanding={false}
                    onQuickReply={(b: QuickReplyButton) => void say({ text: b.title, payload: b.payload }).catch(() => undefined)}
                  />
                ))
              )}
              {sb.pending ? (
                <>
                  {sb.pending.text ? (
                    <div className="flex flex-col items-end">
                      <p lang={langOf(sb.pending.text)} className="max-w-[85%] rounded-2xl rounded-br-md bg-inverse px-3.5 py-2 text-[14px] text-on-inverse opacity-80">
                        {sb.pending.text}
                      </p>
                    </div>
                  ) : null}
                  <Typing />
                </>
              ) : null}
              {aiOff && !sb.pending ? (
                <div className="mx-auto mt-2 flex max-w-sm flex-col items-center gap-2 rounded-lg border border-line bg-surface px-4 py-3 text-center">
                  <p className="text-sm text-fg">
                    The agent handed this chat to your team
                    {conv?.handoff_reason ? ` (${HANDOFF_LABEL[conv.handoff_reason]?.toLowerCase() ?? conv.handoff_reason})` : ''}. In a real chat it would now wait under “Needs a human”.
                  </p>
                  <div className="flex gap-2">
                    <Button size="sm" onClick={() => sb.resumeAi.mutate(undefined)} loading={sb.resumeAi.isPending}>
                      Hand back to the AI
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => sb.reset.mutate(undefined)} loading={sb.reset.isPending}>
                      Start over
                    </Button>
                  </div>
                </div>
              ) : null}
            </div>

            {sb.send.error ? <ProblemNotice error={sb.send.error} compact className="mx-3 mt-3" /> : null}
            {sb.reset.error ? <ProblemNotice error={sb.reset.error} compact className="mx-3 mt-3" /> : null}

            <div className="border-t border-line">
              <div className="owletly-scroll flex gap-1.5 overflow-x-auto px-3 pb-1 pt-2.5" role="group" aria-label="Example messages">
                {catalog.loading
                  ? [0, 1, 2].map((i) => <Skeleton key={i} className="h-8 w-36 shrink-0 rounded-full" />)
                  : catalog.prompts.map((p: Prompt) => (
                      <button
                        key={p.id}
                        type="button"
                        disabled={busy || !sb.session}
                        onClick={() => void say(p.input).catch(() => undefined)}
                        className="flex shrink-0 flex-col items-start rounded-xl border border-line-strong bg-surface px-3 py-1.5 text-left transition-colors hover:border-fg-faint hover:bg-surface-2 disabled:opacity-50"
                      >
                        <span lang={p.lang === 'bn' ? 'bn' : undefined} className="max-w-56 truncate text-sm text-fg">
                          {p.text}
                        </span>
                        <span className="text-2xs text-fg-subtle">
                          {p.hint}, {LANG_NAME[p.lang]}
                        </span>
                      </button>
                    ))}
              </div>
              <form onSubmit={onSubmit} className="flex items-center gap-2 px-3 pb-3 pt-2">
                <Input
                  ref={input}
                  aria-label="Message as the customer"
                  placeholder={playing ? `Playing the sale, message ${playing.step} of ${playing.of}…` : 'Type like a customer: “A2 er dam koto?”'}
                  value={text}
                  lang={langOf(text)}
                  onChange={(e) => setText(e.target.value)}
                  disabled={Boolean(playing) || !sb.session}
                  size="lg"
                  className="flex-1"
                />
                {playing ? (
                  <Button
                    size="lg"
                    icon={<Square />}
                    onClick={() => {
                      stopRef.current = true
                    }}
                  >
                    Stop
                  </Button>
                ) : (
                  <IconButton type="submit" aria-label="Send" variant="primary" size="lg" loading={sb.send.isPending} disabled={!text.trim()}>
                    <SendHorizontal />
                  </IconButton>
                )}
              </form>
            </div>
          </div>

          {/* ── What the agent is doing ── */}
          <div className="flex min-w-0 flex-col gap-7">
            <div className="rounded-xl border border-line bg-surface px-4 pb-4 pt-5 sm:px-6">
              <StageTrack stage={sb.started ? conv?.stage : undefined} started={sb.started} />
            </div>

            {checkoutUrl && sb.started ? <CheckoutMoment url={checkoutUrl} total={cartTotal} currency={cart[0]?.currency ?? 'BDT'} items={cart.reduce((n, l) => n + l.qty, 0)} /> : null}

            <Section title="Prices it quoted" aside={<span className="text-xs text-fg-subtle">From your catalog, for today</span>}>
              <QuotedFacts context={sb.started ? ctx : undefined} />
            </Section>

            {sb.started && sb.messages.some((m) => m.direction === 'in') ? (
              <Section
                title="What it understood"
                aside={
                  conv ? (
                    <Link to={`/closer/c/${conv.id}`} className="text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
                      Open as an inbox thread
                    </Link>
                  ) : null
                }
              >
                <TurnTrace messages={sb.messages} last={sb.last} />
              </Section>
            ) : (
              <Section title="What it understands">
                <ul className="grid gap-2 text-sm text-fg-muted sm:grid-cols-3">
                  {[
                    ['Language', 'Bengali script, English or Banglish, and it answers in kind.'],
                    ['Intent', 'Price, stock, ordering, order status, complaints, asking for a person.'],
                    ['Details', 'Product codes, size, colour, quantity, mobile number and address.'],
                  ].map(([t, d]) => (
                    <li key={t} className="rounded-lg border border-line bg-surface px-3.5 py-3">
                      <p className="font-medium text-fg">{t}</p>
                      <p className="mt-0.5 text-xs">{d}</p>
                    </li>
                  ))}
                </ul>
              </Section>
            )}

            {conv?.ad_referral && sb.started ? (
              <p className="flex items-center gap-2 text-xs text-fg-muted">
                <Badge icon={<Megaphone />}>Ad</Badge>
                This chat is attributed to the ad {conv.ad_referral.ad_id ? <span className="font-mono">{conv.ad_referral.ad_id}</span> : null}. In a real chat, its order would count toward that campaign.
              </p>
            ) : null}
          </div>
        </div>
      </PageContainer>
    </div>
  )
}
