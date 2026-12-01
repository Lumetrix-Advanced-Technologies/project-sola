import { memo, useMemo, useState } from 'react'
import { CircleCheck, CircleX, Hand, MessageSquareReply } from 'lucide-react'
import type { LiveComment } from '@sola/sdk/modules/live'
import { Button, EmptyState, Spinner, cn } from '@sola/ui'
import { COMMENT_ACTION, REPLY_STATUS, reasonLabel } from '../lib/labels'
import { dhakaTime } from '../lib/format'
import { CommentText, ParsedChips } from './CommentText'
import { Bn, StateBadge } from './bits'

export type FeedFilter = 'all' | 'claims' | 'questions' | 'attention' | 'chat'

/** Comments a person should look at: the parser could not finish the job. */
const ATTENTION = new Set(['unknown_code', 'needs_variant', 'out_of_stock'])

export function feedMatch(c: LiveComment, f: FeedFilter): boolean {
  switch (f) {
    case 'all':
      return true
    case 'claims':
      return c.action === 'claimed' || c.action === 'duplicate'
    case 'questions':
      return c.parsed?.intent === 'price'
    case 'attention':
      return ATTENTION.has(c.action) || (c.action === 'ignored' && c.action_reason !== 'session_not_live')
    case 'chat':
      return c.action === 'none' && c.parsed?.intent !== 'price'
  }
}

/** What happened, in a sentence: "Held ×2 (M) for 15 minutes", "Price question, answered". */
function outcomeLine(c: LiveComment): string {
  const reason = reasonLabel(c.action_reason)
  if (c.action === 'claimed') return reason ? `Held. ${reason}` : 'Held, checkout link sent'
  if (c.action === 'none') return reason || 'No action'
  return reason
}

export const CommentRow = memo(function CommentRow({
  comment: c,
  fresh,
  canClaim,
  onClaim,
}: {
  comment: LiveComment
  fresh: boolean
  canClaim: boolean
  onClaim: (c: LiveComment) => void
}) {
  const meta = COMMENT_ACTION[c.action] ?? COMMENT_ACTION.none
  const reply = REPLY_STATUS[c.reply_status]
  const quiet = c.action === 'none' && c.parsed?.intent !== 'price'
  const manual = canClaim && !c.claim_id && (ATTENTION.has(c.action) || c.action === 'ignored' || (c.action === 'none' && c.parsed?.intent === 'claim'))
  return (
    <li className={cn('group relative flex gap-3 px-4 py-3', fresh && 'live-arrive')}>
      <span
        aria-hidden="true"
        className={cn(
          'mt-2 size-1.5 shrink-0 rounded-full',
          c.action === 'claimed' ? 'bg-ok' : ATTENTION.has(c.action) ? 'bg-degraded' : c.action === 'duplicate' ? 'bg-info' : 'bg-line-strong',
        )}
      />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <Bn className="truncate text-sm font-medium text-fg">{c.author_name || 'Viewer'}</Bn>
          <span className="text-xs tabular-nums text-fg-subtle">{dhakaTime(c.commented_at)}</span>
          {c.source === 'simulated' ? <span className="text-2xs text-fg-subtle">simulated</span> : null}
        </div>
        <CommentText text={c.text} parsed={c.parsed} className={cn('mt-0.5', quiet && 'text-fg-muted')} />
        {!quiet || c.parsed?.code ? (
          <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1">
            <StateBadge meta={meta} />
            <ParsedChips parsed={c.parsed} />
            {outcomeLine(c) && c.action !== 'none' ? <span className="text-xs text-fg-muted">{outcomeLine(c)}</span> : null}
            {c.action === 'none' && c.parsed?.intent === 'price' ? <span className="text-xs text-fg-muted">{reasonLabel(c.action_reason)}</span> : null}
            {reply && c.reply_status !== 'none' ? (
              <span
                className={cn('inline-flex items-center gap-1 text-xs', c.reply_status === 'failed' ? 'text-down' : 'text-fg-subtle')}
                title={c.reply_error || undefined}
              >
                {c.reply_status === 'sent' ? (
                  <CircleCheck className="size-3" aria-hidden="true" />
                ) : c.reply_status === 'failed' ? (
                  <CircleX className="size-3" aria-hidden="true" />
                ) : (
                  <MessageSquareReply className="size-3" aria-hidden="true" />
                )}
                {reply.label}
                {c.reply_status === 'failed' && c.reply_error ? `: ${c.reply_error.replace(/_/g, ' ')}` : ''}
              </span>
            ) : null}
          </div>
        ) : null}
      </div>
      {manual ? (
        <Button size="sm" variant="ghost" icon={<Hand />} onClick={() => onClaim(c)} aria-label={`Hold stock by hand for ${c.author_name || 'this viewer'}: “${c.text.slice(0, 40)}”`} className="shrink-0 self-start opacity-100 lg:opacity-0 lg:group-hover:opacity-100 lg:focus-visible:opacity-100">
          Hold
        </Button>
      ) : null}
    </li>
  )
})

const FILTERS: Array<{ value: FeedFilter; label: string }> = [
  { value: 'all', label: 'All' },
  { value: 'claims', label: 'Claims' },
  { value: 'questions', label: 'Questions' },
  { value: 'attention', label: 'Needs a look' },
  { value: 'chat', label: 'Chat' },
]

export function FeedList({
  comments,
  fresh,
  canClaim,
  onClaim,
  loading,
  hasOlder,
  loadingOlder,
  onLoadOlder,
  emptyHint,
}: {
  comments: LiveComment[]
  fresh: Set<string>
  canClaim: boolean
  onClaim: (c: LiveComment) => void
  loading: boolean
  hasOlder: boolean
  loadingOlder: boolean
  onLoadOlder: () => void
  emptyHint: string
}) {
  const [filter, setFilter] = useState<FeedFilter>('all')
  const counts = useMemo(() => {
    const out: Record<FeedFilter, number> = { all: comments.length, claims: 0, questions: 0, attention: 0, chat: 0 }
    for (const c of comments) for (const f of ['claims', 'questions', 'attention', 'chat'] as const) if (feedMatch(c, f)) out[f]++
    return out
  }, [comments])
  const shown = filter === 'all' ? comments : comments.filter((c) => feedMatch(c, filter))
  return (
    <>
      <div role="group" aria-label="Show comments" className="flex gap-1 overflow-x-auto border-b border-line px-3 py-2 [scrollbar-width:none]">
        {FILTERS.map((f) => (
          <button
            key={f.value}
            type="button"
            aria-pressed={filter === f.value}
            onClick={() => setFilter(f.value)}
            className={cn(
              'inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--live-ink)]',
              filter === f.value ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:bg-surface-2 hover:text-fg',
            )}
          >
            {f.label}
            <span className={cn('tabular-nums', filter === f.value ? 'opacity-70' : 'text-fg-subtle')}>{counts[f.value]}</span>
          </button>
        ))}
      </div>
      <div className="sola-scroll min-h-0 flex-1 overflow-y-auto" aria-live="polite" aria-relevant="additions" aria-busy={loading || undefined}>
        {loading && comments.length === 0 ? (
          <div className="flex items-center justify-center gap-2 py-16 text-sm text-fg-subtle">
            <Spinner /> Connecting to the live feed
          </div>
        ) : shown.length === 0 ? (
          <EmptyState size="sm" title={filter === 'all' ? 'No comments yet' : 'Nothing here'} description={filter === 'all' ? emptyHint : 'No comment in this group yet.'} />
        ) : (
          <ul className="divide-y divide-line">
            {shown.map((c) => (
              <CommentRow key={c.id} comment={c} fresh={fresh.has(c.id)} canClaim={canClaim} onClaim={onClaim} />
            ))}
          </ul>
        )}
        {hasOlder ? (
          <div className="flex justify-center border-t border-line py-3">
            <Button size="sm" variant="ghost" loading={loadingOlder} onClick={onLoadOlder}>
              Load earlier comments
            </Button>
          </div>
        ) : null}
      </div>
    </>
  )
}
