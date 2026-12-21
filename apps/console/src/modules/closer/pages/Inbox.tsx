import { useCallback, useMemo, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { Bot, CircleAlert, PlugZap, Sparkles } from 'lucide-react'
import { Drawer, EmptyState, Skeleton, OwlDot, StatusPill, buttonClass, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CloserNav } from '../components/CloserNav'
import { ChannelGlyph } from '../components/ChannelGlyph'
import { ProblemNotice } from '../components/ProblemNotice'
import { CHANNEL_LABEL } from '../lib/labels'
import { useMedia } from '../lib/media'
import { usePermissions, useTeam } from '../lib/permissions'
import { ConversationList, VIEWS, type InboxView } from '../inbox/ConversationList'
import { ContextRail } from '../inbox/ContextRail'
import { useConversation, useOverview } from '../inbox/hooks'
import { MessageListSkeleton } from '../inbox/MessageList'
import { Thread } from '../inbox/Thread'

const RAIL_QUERY = '(min-width: 1360px)'

/** Shown in the thread pane before a conversation is picked: the state of the inbox and the agent. */
function InboxAtAGlance() {
  const o = useOverview()
  if (o.isPending) {
    return (
      <div className="mx-auto flex w-full max-w-lg flex-col gap-3 p-8" aria-hidden="true">
        <Skeleton className="h-6 w-1/2" />
        <Skeleton className="h-20" />
        <Skeleton className="h-28" />
      </div>
    )
  }
  if (o.isError) return <ProblemNotice error={o.error} title="The inbox summary did not load" onRetry={() => void o.refetch()} className="m-6" />
  const { counts, agent, channel_accounts, integrations_mode, brain } = o.data
  const tiles = [
    { label: 'Open', value: counts.open ?? 0, to: '?view=open' },
    { label: 'Needs a human', value: counts.handoff ?? 0, to: '?view=handoff' },
    { label: 'Unread', value: counts.unread ?? 0, to: '?view=unread' },
    // The API has no autopilot filter, so this one is a figure, not a link to a view.
    { label: 'AI off', value: counts.autopilot_off ?? 0, to: null },
  ]
  return (
    <div className="owletly-scroll flex-1 overflow-y-auto">
      <div className="mx-auto flex w-full max-w-xl flex-col gap-6 px-6 py-10">
        <div>
          <h2 className="font-display text-xl font-semibold text-fg">Pick a conversation</h2>
          <p className="mt-1 text-sm text-fg-muted">The agent answers first. Chats it hands over wait under “Needs a human”.</p>
        </div>
        <ul className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-4">
          {tiles.map((t) => (
            <li key={t.label} className="flex">
              {t.to ? (
                <Link to={`/closer${t.to}`} className="flex flex-1 flex-col bg-surface px-4 py-3 focus-visible:-outline-offset-2 transition-colors hover:bg-surface-2 focus-visible:bg-surface-2">
                  <span className="text-xs text-fg-subtle">{t.label}</span>
                  <span className={cn('mt-0.5 text-2xl font-semibold tabular-nums text-fg', t.label === 'Needs a human' && t.value > 0 && 'text-degraded')}>{t.value}</span>
                </Link>
              ) : (
                <div className="flex flex-1 flex-col bg-surface px-4 py-3">
                  <span className="text-xs text-fg-subtle">{t.label}</span>
                  <span className="mt-0.5 text-2xl font-semibold tabular-nums text-fg">{t.value}</span>
                </div>
              )}
            </li>
          ))}
        </ul>
        <div className="rounded-lg border border-line bg-surface">
          <div className="flex items-start gap-3 border-b border-line px-4 py-3">
            <Bot className="mt-0.5 size-4 shrink-0 text-fg-muted" aria-hidden="true" />
            <div className="min-w-0 flex-1 text-sm">
              <p className="font-medium text-fg">
                {agent.autopilot_paused ? 'AI replies are paused for the workspace' : !o.data.autopilot_flag ? 'Autopilot is switched off' : 'The AI agent is answering'}
              </p>
              <p className="text-xs text-fg-subtle">
                {agent.autopilot_paused && agent.paused_reason
                  ? agent.paused_reason
                  : agent.brain_degraded
                    ? 'The language service is degraded, so replies use safe templates.'
                    : brain === 'owletly-brain'
                      ? 'Understanding and replies come from the owletly AI, with catalog prices only.'
                      : 'Using the built-in fallback for understanding and replies.'}
              </p>
            </div>
            <StatusPill status={agent.autopilot_paused || !o.data.autopilot_flag ? 'degraded' : agent.brain_degraded ? 'degraded' : 'ok'} label={agent.autopilot_paused ? 'Paused' : agent.brain_degraded ? 'Degraded' : 'Live'} />
          </div>
          <ul className="divide-y divide-line">
            {channel_accounts.length === 0 ? (
              <li className="flex items-center gap-3 px-4 py-3 text-sm text-fg-muted">
                <PlugZap className="size-4 shrink-0" aria-hidden="true" />
                No page or number is connected yet. Ask your admin to connect Messenger, Instagram or WhatsApp.
              </li>
            ) : (
              channel_accounts.map((a) => (
                <li key={a.id} className="flex items-center gap-3 px-4 py-2.5 text-sm">
                  <ChannelGlyph channel={a.channel} className="text-fg-muted" />
                  <span className="min-w-0 flex-1 truncate text-fg">
                    {a.name || a.account_id}
                    <span className="ml-1.5 text-xs text-fg-subtle">{CHANNEL_LABEL[a.channel]}</span>
                  </span>
                  <StatusPill
                    status={a.status === 'connected' ? 'ok' : a.status === 'needs_attention' ? 'degraded' : 'down'}
                    label={a.status === 'connected' ? 'Connected' : a.status === 'needs_attention' ? 'Needs attention' : 'Disconnected'}
                  />
                </li>
              ))
            )}
          </ul>
          {integrations_mode === 'simulator' ? (
            <p className="flex items-center gap-2 border-t border-line bg-surface-2/60 px-4 py-2 text-xs text-fg-muted">
              <CircleAlert className="size-3.5 shrink-0" aria-hidden="true" />
              Channels run in simulator mode: nothing reaches real customers.
            </p>
          ) : null}
        </div>
        <Link to="/closer/try" className={cn(buttonClass({ variant: 'secondary' }), 'self-start')}>
          <Sparkles />
          Try the agent in Bengali, English or Banglish
        </Link>
      </div>
    </div>
  )
}

export function Component() {
  const { conversationId } = useParams()
  const [sp, setSp] = useSearchParams()
  const viewParam = sp.get('view') as InboxView | null
  const view: InboxView = viewParam && VIEWS.some((v) => v.id === viewParam) ? viewParam : 'open'
  const channel = sp.get('channel') ?? ''
  const q = sp.get('q') ?? ''
  const perms = usePermissions()
  const team = useTeam()
  const wide = useMedia(RAIL_QUERY)
  const [detailsOpen, setDetailsOpen] = useState(false)
  const [insert, setInsert] = useState<{ text: string; nonce: number } | null>(null)
  const conv = useConversation(conversationId)

  const teamName = useCallback((id: string) => team.data?.find((u) => u.id === id)?.name, [team.data])
  const onChange = useCallback(
    (next: { view?: InboxView; channel?: string; q?: string }) => {
      setSp(
        (prev) => {
          const p = new URLSearchParams(prev)
          for (const [k, v] of Object.entries(next)) {
            if (v === undefined) continue
            if (!v || (k === 'view' && v === 'open')) p.delete(k)
            else p.set(k, v)
          }
          return p
        },
        { replace: true },
      )
    },
    [setSp],
  )
  const onInsert = useCallback((text: string) => {
    setInsert({ text, nonce: Date.now() })
    setDetailsOpen(false)
  }, [])

  // Opening another conversation closes the details drawer.
  const [detailsFor, setDetailsFor] = useState(conversationId)
  if (conversationId !== detailsFor) {
    setDetailsFor(conversationId)
    setDetailsOpen(false)
  }
  const style = useMemo(() => productStyle('keeper'), [])
  const c = conv.data

  return (
    <div style={style} className="flex h-[calc(100dvh-var(--topbar-h))] min-h-[520px] flex-col">
      <CloserNav
        className="px-4 lg:px-6"
        aside={
          <span className="hidden items-center gap-1.5 text-xs text-fg-subtle sm:inline-flex">
            <OwlDot size={7} />
            Replies appear as they arrive
          </span>
        }
      />
      <div className="flex min-h-0 flex-1">
        <ConversationList
          view={view}
          channel={channel}
          q={q}
          onChange={onChange}
          selectedId={conversationId}
          teamName={teamName}
          myId={perms.userId}
          className={cn('w-full shrink-0 border-line bg-surface md:w-[320px] md:border-r', conversationId && 'hidden md:flex')}
        />
        <div className={cn('min-h-0 min-w-0 flex-1 flex-col', conversationId ? 'flex' : 'hidden md:flex')}>
          {!conversationId ? (
            <InboxAtAGlance />
          ) : conv.isPending ? (
            <div className="flex flex-1 flex-col">
              <div className="flex items-center gap-3 border-b border-line bg-surface px-4 py-3">
                <Skeleton className="size-8.5 rounded-full" />
                <div className="flex flex-col gap-1.5">
                  <Skeleton className="h-3.5 w-40" />
                  <Skeleton className="h-3 w-24" />
                </div>
              </div>
              <MessageListSkeleton />
            </div>
          ) : conv.isError ? (
            conv.error.status === 404 ? (
              <EmptyState
                title="This conversation is not here"
                description="It may belong to another workspace, or the link is mistyped."
                action={
                  <Link to="/closer" className={buttonClass({ variant: 'secondary' })}>
                    Back to the inbox
                  </Link>
                }
              />
            ) : (
              <ProblemNotice error={conv.error} title="The conversation did not load" onRetry={() => void conv.refetch()} className="m-4" />
            )
          ) : c ? (
            <Thread conversation={c} perms={perms} teamName={teamName} showDetailsButton={!wide} onOpenDetails={() => setDetailsOpen(true)} insert={insert} />
          ) : null}
        </div>
        {c && wide ? (
          <aside aria-label="Customer, cart and actions" className="owletly-scroll w-[340px] shrink-0 overflow-y-auto border-l border-line bg-surface">
            <ContextRail conversation={c} perms={perms} team={team.data ?? []} onInsert={onInsert} />
          </aside>
        ) : null}
      </div>
      {c && !wide ? (
        <Drawer open={detailsOpen} onClose={() => setDetailsOpen(false)} title={c.customer_name || 'Conversation details'} description="Customer, cart, orders and controls" width={380}>
          <ContextRail conversation={c} perms={perms} team={team.data ?? []} onInsert={onInsert} />
        </Drawer>
      ) : null}
    </div>
  )
}
