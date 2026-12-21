import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { Bot, Megaphone, MessageSquareReply, Search, UserRound, X } from 'lucide-react'
import type { CloserChannel, Conversation, ConversationListParams } from '@owletly/sdk/modules/closer'
import { Avatar, Button, EmptyState, IconButton, Input, Select, Skeleton, OwlDot, Tooltip, cn, formatRelative } from '@owletly/ui'
import { ChannelGlyph } from '../components/ChannelGlyph'
import { ProblemNotice } from '../components/ProblemNotice'
import { CHANNEL_LABEL, STAGE_LABEL, billedTypeHint, billedTypeLabel } from '../lib/labels'
import { langOf } from '../lib/text'
import { useConversations, useOverview } from './hooks'

export type InboxView = 'open' | 'handoff' | 'unread' | 'mine' | 'unassigned' | 'pending' | 'closed'

export const VIEWS: { id: InboxView; label: string; count?: string }[] = [
  { id: 'open', label: 'Open', count: 'open' },
  { id: 'handoff', label: 'Needs a human', count: 'handoff' },
  { id: 'unread', label: 'Unread', count: 'unread' },
  { id: 'mine', label: 'Mine' },
  { id: 'unassigned', label: 'Unassigned' },
  { id: 'pending', label: 'Pending', count: 'pending' },
  { id: 'closed', label: 'Closed', count: 'closed' },
]

export function viewParams(view: InboxView, channel: string, q: string): ConversationListParams {
  const p: ConversationListParams = {}
  if (view === 'open') p.status = 'open'
  if (view === 'pending') p.status = 'pending'
  if (view === 'closed') p.status = 'closed'
  if (view === 'handoff') p.stage = 'handoff'
  if (view === 'unread') p.unread = true
  if (view === 'mine') p.assignee = 'me'
  if (view === 'unassigned') p.assignee = 'none'
  if (channel) p.channel = channel as CloserChannel
  if (q.trim()) p.q = q.trim()
  return p
}

function preview(c: Conversation): string {
  const lm = c.last_message
  if (!lm) return 'No messages yet'
  const who = lm.direction === 'in' ? '' : lm.sender === 'ai' ? 'AI: ' : lm.sender === 'human' ? 'You: ' : ''
  const body = lm.body || (lm.type === 'image' ? 'Photo' : lm.type === 'audio' ? 'Voice note' : lm.type === 'template' ? 'Template message' : lm.type)
  return who + body
}

function Row({ c, selected, teamName, myId, search }: { c: Conversation; selected: boolean; teamName: (id: string) => string | undefined; myId: string | null; search: string }) {
  const unread = c.unread_count > 0
  const name = c.customer_name || 'Unknown customer'
  const assignee = c.assignee_user_id ? (c.assignee_user_id === myId ? 'You' : (teamName(c.assignee_user_id) ?? 'A teammate')) : null
  const handoff = c.stage === 'handoff'
  const at = c.last_message_at ?? c.created_at
  return (
    <li>
      <Link
        to={`/closer/c/${c.id}${search}`}
        aria-current={selected ? 'true' : undefined}
        className={cn(
          'group relative flex gap-3 border-b border-line px-4 py-3 focus-visible:-outline-offset-2 transition-colors duration-100',
          'hover:bg-surface-2/70 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--color-focus)]',
          selected && 'bg-surface-2 shadow-[inset_2px_0_0_var(--color-product)]',
        )}
      >
        <span className="relative mt-0.5 shrink-0">
          <Avatar name={name} size={36} />
          <span className="absolute -bottom-1 -right-1 flex size-5 items-center justify-center rounded-full border border-line bg-surface text-fg-muted">
            <ChannelGlyph channel={c.channel} className="size-3" />
          </span>
        </span>
        <span className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="flex items-baseline gap-2">
            <span lang={langOf(name)} className={cn('min-w-0 flex-1 truncate text-sm', unread ? 'font-semibold text-fg' : 'font-medium text-fg')}>
              {name}
            </span>
            <time dateTime={at} className={cn('shrink-0 text-2xs tabular-nums', unread ? 'font-medium text-fg' : 'text-fg-subtle')}>
              {formatRelative(at).replace(' ago', '')}
            </time>
          </span>
          <span className="flex items-center gap-2">
            <span lang={langOf(c.last_message?.body)} className={cn('min-w-0 flex-1 truncate text-xs', unread ? 'text-fg' : 'text-fg-muted')}>
              {preview(c)}
            </span>
            {unread ? (
              <span className="flex h-4.5 min-w-4.5 shrink-0 items-center justify-center rounded-full bg-inverse px-1 text-2xs font-semibold tabular-nums text-on-inverse">
                <span className="sr-only">Unread messages: </span>
                {c.unread_count}
              </span>
            ) : null}
          </span>
          <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-2xs text-fg-subtle">
            <span className={cn('inline-flex items-center gap-1', handoff && 'font-medium text-degraded')}>{STAGE_LABEL[c.stage] ?? c.stage}</span>
            {c.autopilot ? (
              <span className="inline-flex items-center gap-1 text-fg-muted">
                <OwlDot size={6} />
                AI on
              </span>
            ) : (
              <span className="inline-flex items-center gap-1">
                <UserRound className="size-3" aria-hidden="true" />
                Human
              </span>
            )}
            {assignee ? <span className="truncate">{assignee}</span> : null}
            <BilledType c={c} />
            {c.ad_referral ? (
              <span className="inline-flex items-center gap-1">
                <Megaphone className="size-3" aria-hidden="true" />
                Ad
              </span>
            ) : null}
          </span>
        </span>
      </Link>
    </li>
  )
}

/**
 * What the thread's customer conversation was charged as: "Auto-reply" (rules and templates only) or "AI chat" (the AI
 * replied); nothing when no conversation was metered (founders, 2026-12-12: sellers see what they paid for).
 */
export function BilledType({ c, className }: { c: Pick<Conversation, 'billed_type'>; className?: string }) {
  const label = billedTypeLabel(c)
  if (!label || !c.billed_type) return null
  const ai = c.billed_type === 'ai_chat'
  return (
    <span
      title={billedTypeHint(c.billed_type)}
      className={cn('inline-flex items-center gap-1 rounded-sm px-1 font-medium', ai ? 'bg-accent-soft text-accent-strong' : 'bg-surface-2 text-fg-muted', className)}
    >
      {ai ? <Bot className="size-3" aria-hidden="true" /> : <MessageSquareReply className="size-3" aria-hidden="true" />}
      <span className="sr-only">Charged as </span>
      {label}
    </span>
  )
}

function RowSkeleton() {
  return (
    <div className="flex gap-3 border-b border-line px-4 py-3" aria-hidden="true">
      <Skeleton className="size-9 rounded-full" />
      <div className="flex flex-1 flex-col gap-2 py-0.5">
        <Skeleton className="h-3 w-2/3" />
        <Skeleton className="h-3 w-full" />
        <Skeleton className="h-2.5 w-1/2" />
      </div>
    </div>
  )
}

export interface ConversationListProps {
  view: InboxView
  channel: string
  q: string
  onChange: (next: { view?: InboxView; channel?: string; q?: string }) => void
  selectedId?: string
  teamName: (id: string) => string | undefined
  myId: string | null
  className?: string
}

export function ConversationList({ view, channel, q, onChange, selectedId, teamName, myId, className }: ConversationListProps) {
  const [draft, setDraft] = useState(q)
  const overview = useOverview()
  const params = useMemo(() => viewParams(view, channel, q), [view, channel, q])
  const list = useConversations(params)
  const rows = list.data?.pages.flatMap((p) => p.data) ?? []
  const searchRef = useRef<HTMLInputElement>(null)
  const { search } = useLocation()

  // Debounce the search box into the URL.
  useEffect(() => {
    if (draft === q) return
    const t = setTimeout(() => onChange({ q: draft }), 300)
    return () => clearTimeout(t)
  }, [draft, q, onChange])

  const counts = overview.data?.counts ?? {}
  return (
    <section aria-label="Conversations" className={cn('flex min-h-0 flex-col', className)}>
      <div className="flex flex-col gap-2 border-b border-line px-3 py-3">
        <div className="flex gap-2">
          <Input
            ref={searchRef}
            aria-label="Search conversations"
            placeholder="Search chats"
            title="Search by name, message text or thread id"
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape' && draft) {
                setDraft('')
                onChange({ q: '' })
              }
            }}
            leading={<Search />}
            trailing={
              draft ? (
                <IconButton
                  size="sm"
                  aria-label="Clear search"
                  onClick={() => {
                    setDraft('')
                    onChange({ q: '' })
                    searchRef.current?.focus()
                  }}
                >
                  <X />
                </IconButton>
              ) : undefined
            }
            className="flex-1"
          />
          <Select
            aria-label="Channel"
            value={channel}
            onChange={(e) => onChange({ channel: e.target.value })}
            options={[{ value: '', label: 'All channels' }, ...(['messenger', 'instagram', 'whatsapp'] as const).map((c) => ({ value: c, label: CHANNEL_LABEL[c] }))]}
            className="w-[124px] shrink-0"
          />
        </div>
        <div role="group" aria-label="Show" className="flex flex-wrap gap-1">
          {VIEWS.map((v) => {
            const active = v.id === view
            const n = v.count ? counts[v.count] : undefined
            return (
              <button
                key={v.id}
                type="button"
                aria-pressed={active}
                onClick={() => onChange({ view: v.id })}
                className={cn(
                  'flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2 text-xs transition-colors',
                  active ? 'bg-inverse font-medium text-on-inverse' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
                )}
              >
                {v.label}
                {n !== undefined && n > 0 ? <span className={cn('tabular-nums', active ? 'opacity-75' : 'text-fg-subtle')}>{n}</span> : null}
              </button>
            )
          })}
        </div>
      </div>

      <div className="owletly-scroll min-h-0 flex-1 overflow-y-auto" aria-busy={list.isPending || undefined}>
        {list.isPending ? (
          Array.from({ length: 7 }, (_, i) => <RowSkeleton key={i} />)
        ) : list.isError ? (
          <div className="p-3">
            <ProblemNotice error={list.error} title="Conversations did not load" onRetry={() => void list.refetch()} />
          </div>
        ) : rows.length === 0 ? (
          <EmptyState
            size="sm"
            title={q ? 'No conversation matches' : view === 'handoff' ? 'Nobody is waiting for a person' : 'Nothing here'}
            description={
              q
                ? 'Try a shorter name, a phone number or words from the message.'
                : view === 'handoff'
                  ? 'When the agent hands a chat over, it lands here.'
                  : 'New Messenger, Instagram and WhatsApp chats appear here as they arrive.'
            }
            action={
              q || channel ? (
                <Button
                  size="sm"
                  onClick={() => {
                    setDraft('')
                    onChange({ q: '', channel: '' })
                  }}
                >
                  Clear filters
                </Button>
              ) : (
                <Link to="/closer/try" className="text-sm font-medium text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                  Try the agent yourself
                </Link>
              )
            }
          />
        ) : (
          <ul aria-label={`${rows.length} conversations`}>
            {rows.map((c) => (
              <Row key={c.id} c={c} selected={c.id === selectedId} teamName={teamName} myId={myId} search={search} />
            ))}
          </ul>
        )}
        {list.hasNextPage ? (
          <div className="flex justify-center py-3">
            <Button size="sm" variant="ghost" loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
              Load older conversations
            </Button>
          </div>
        ) : null}
      </div>
      {overview.data && (overview.data.agent.autopilot_paused || overview.data.agent.brain_degraded) ? (
        <Tooltip content={overview.data.agent.paused_reason || 'Replies use safe templates until the language service recovers.'}>
          <p tabIndex={0} className="border-t border-line bg-degraded/10 px-4 py-2 text-xs text-fg focus-visible:-outline-offset-2">
            {overview.data.agent.autopilot_paused ? 'AI replies are paused for the whole workspace.' : 'The language service is degraded: replies use templates.'}
          </p>
        </Tooltip>
      ) : null}
    </section>
  )
}
