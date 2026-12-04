import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowDown } from 'lucide-react'
import type { Message } from '@owletly/sdk/modules/closer'
import { Button, Skeleton, cn, formatDateTime } from '@owletly/ui'
import { ProblemNotice } from '../components/ProblemNotice'
import { useMessages } from './hooks'
import { MessageBubble } from './MessageBubble'

function dayKey(iso: string): string {
  return formatDateTime(iso, 'date')
}

function dayLabel(iso: string): string {
  const today = formatDateTime(new Date(), 'date')
  const yesterday = formatDateTime(new Date(Date.now() - 86_400_000), 'date')
  const d = dayKey(iso)
  return d === today ? 'Today' : d === yesterday ? 'Yesterday' : d
}

export function MessageListSkeleton() {
  return (
    <div className="flex flex-col gap-4 p-5" aria-hidden="true">
      <Skeleton className="h-12 w-2/3 rounded-2xl" />
      <Skeleton className="ml-auto h-16 w-3/5 rounded-2xl" />
      <Skeleton className="h-9 w-1/2 rounded-2xl" />
      <Skeleton className="ml-auto h-12 w-2/3 rounded-2xl" />
    </div>
  )
}

/** The thread, oldest at the top. Keeps the view pinned to the newest message unless the reader scrolled up. */
export function MessageList({ conversationId, teamName, header }: { conversationId: string; teamName: (id: string) => string | undefined; header?: ReactNode }) {
  const q = useMessages(conversationId)
  const scroller = useRef<HTMLDivElement>(null)
  const pinned = useRef(true)
  const prevHeight = useRef(0)
  const loadingOlder = useRef(false)
  const [away, setAway] = useState(false)

  const messages = useMemo<Message[]>(() => {
    const all = q.data?.pages.flatMap((p) => p.data) ?? []
    // Pages arrive newest first; de-duplicate (polling can overlap a page boundary) and show oldest first.
    const seen = new Set<string>()
    const out: Message[] = []
    for (const m of all) {
      if (seen.has(m.id)) continue
      seen.add(m.id)
      out.push(m)
    }
    return out.reverse()
  }, [q.data])

  // Another conversation opens at its newest message.
  const [forId, setForId] = useState(conversationId)
  if (conversationId !== forId) {
    setForId(conversationId)
    setAway(false)
  }
  useEffect(() => {
    pinned.current = true
  }, [conversationId])

  useLayoutEffect(() => {
    const el = scroller.current
    if (!el) return
    if (loadingOlder.current) {
      // Keep the reader's place when older messages are prepended.
      el.scrollTop = el.scrollHeight - prevHeight.current
      loadingOlder.current = false
    } else if (pinned.current) {
      el.scrollTop = el.scrollHeight
    }
    prevHeight.current = el.scrollHeight
  }, [messages])

  const newest = messages[messages.length - 1]
  return (
    <div
      ref={scroller}
      onScroll={(e) => {
        const el = e.currentTarget
        pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
        if (away === pinned.current) setAway(!pinned.current)
      }}
      className="owletly-scroll relative min-h-0 flex-1 overflow-y-auto bg-bg"
      aria-busy={q.isPending || undefined}
    >
      {header}
      {q.isPending ? (
        <MessageListSkeleton />
      ) : q.isError ? (
        <div className="p-4">
          <ProblemNotice error={q.error} title="Messages did not load" onRetry={() => void q.refetch()} />
        </div>
      ) : (
        <div role="log" aria-label="Messages" aria-live="polite" className="flex flex-col gap-3 px-4 py-5 sm:px-6">
          {q.hasNextPage ? (
            <div className="flex justify-center">
              <Button
                size="sm"
                variant="ghost"
                loading={q.isFetchingNextPage}
                onClick={() => {
                  loadingOlder.current = true
                  prevHeight.current = scroller.current?.scrollHeight ?? 0
                  void q.fetchNextPage()
                }}
              >
                Load earlier messages
              </Button>
            </div>
          ) : null}
          {messages.length === 0 ? <p className="py-10 text-center text-sm text-fg-subtle">No messages in this conversation yet.</p> : null}
          {messages.map((m, i) => {
            const prev = messages[i - 1]
            const newDay = !prev || dayKey(prev.created_at) !== dayKey(m.created_at)
            const sameRun = prev && !newDay && prev.sender === m.sender && prev.direction === m.direction
            return (
              <Fragment key={m.id}>
                {newDay ? (
                  // A static divider, not a sticky pill: a floating label would cover message text while scrolling.
                  <div role="separator" aria-label={dayLabel(m.created_at)} className="flex items-center gap-3 py-1">
                    <span className="h-px flex-1 bg-line" aria-hidden="true" />
                    <span className="text-2xs font-medium text-fg-subtle" aria-hidden="true">
                      {dayLabel(m.created_at)}
                    </span>
                    <span className="h-px flex-1 bg-line" aria-hidden="true" />
                  </div>
                ) : null}
                <div className={cn(sameRun && '-mt-1.5')}>
                  <MessageBubble m={m} teamName={teamName} />
                </div>
              </Fragment>
            )
          })}
        </div>
      )}
      {away && newest ? (
        <div className="pointer-events-none sticky bottom-3 flex justify-center">
          <Button
            size="sm"
            className="pointer-events-auto shadow-md"
            icon={<ArrowDown />}
            onClick={() => {
              pinned.current = true
              setAway(false)
              scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: 'smooth' })
            }}
          >
            Newest
          </Button>
        </div>
      ) : null}
    </div>
  )
}
