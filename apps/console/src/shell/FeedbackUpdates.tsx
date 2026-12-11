import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Inbox } from 'lucide-react'
import { notify, notifyKeys, unreadFeedback, type FeedbackItem, type FeedbackStatus } from '@owletly/sdk/modules/notify'
import { useOwletlyClient, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { Badge, DateTime, Drawer, IconButton, Tooltip, type Tone } from '@owletly/ui'

const STATUS: Record<FeedbackStatus, { label: string; tone: Tone }> = {
  new: { label: 'Received', tone: 'info' },
  triaged: { label: 'Sorted', tone: 'info' },
  in_progress: { label: 'In progress', tone: 'accent' },
  fixed: { label: 'Fixed', tone: 'ok' },
  released: { label: 'Released', tone: 'ok' },
  resolved: { label: 'Resolved', tone: 'ok' },
  wont_fix: { label: 'Closed', tone: 'neutral' },
  duplicate: { label: 'Merged', tone: 'neutral' },
}

/**
 * The tester's own reports and Owletly's answers (D-1127): every report is acknowledged at once (where it went, which
 * team has it) and each status change — in progress, fixed, released — shows here. A dot counts the updates not read
 * yet; opening the list marks them read. Shown once the person has sent a report.
 */
export function FeedbackUpdates() {
  const session = useSession()
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  // what was new when the list opened stays marked while it is open (reading it marks it read on the server)
  const [fresh, setFresh] = useState<ReadonlySet<string>>(new Set())
  const mine = useOwletlyQuery(notifyKeys.myFeedback(), (c, { signal }) => notify.myFeedback(c, { limit: 20 }, { signal }), {
    enabled: Boolean(session),
    staleTime: 60_000,
    retry: false,
  })
  const items = mine.data?.data ?? []
  const unread = unreadFeedback(items)
  if (!items.length) return null

  const show = () => {
    setFresh(new Set(items.filter((f) => f.update?.unread).map((f) => f.id)))
    setOpen(true)
    if (unread) {
      void notify
        .markFeedbackSeen(client)
        .then(() => qc.invalidateQueries({ queryKey: notifyKeys.myFeedback() }))
        .catch(() => undefined)
    }
  }
  const label = unread ? `Your reports: ${unread} new ${unread === 1 ? 'update' : 'updates'}` : 'Your reports'

  return (
    <>
      <Tooltip content={label}>
        <span className="relative inline-flex">
          <IconButton aria-label={label} onClick={show}>
            <Inbox />
          </IconButton>
          {unread ? (
            <span aria-hidden="true" className="pointer-events-none absolute -right-0.5 -top-0.5 flex min-w-4 items-center justify-center rounded-full bg-accent px-1 text-2xs font-semibold leading-4 text-on-accent">
              {unread}
            </span>
          ) : null}
        </span>
      </Tooltip>
      <Drawer open={open} onClose={() => setOpen(false)} title="Your reports" description="What you sent the Owletly team, and what happened to it.">
        <ul className="flex flex-col gap-3 p-5">
          {items.map((f) => (
            <ReportRow key={f.id} item={f} fresh={fresh.has(f.id)} />
          ))}
        </ul>
      </Drawer>
    </>
  )
}

function ReportRow({ item: f, fresh }: { item: FeedbackItem; fresh: boolean }) {
  const st = STATUS[f.status] ?? { label: f.status, tone: 'neutral' as Tone }
  return (
    <li className="flex flex-col gap-2 rounded-md border border-line px-3 py-2.5">
      <div className="flex items-start justify-between gap-2">
        <p className="line-clamp-3 min-w-0 break-words text-sm text-fg">{f.text.replace(/\s*\(screen \d+x\d+\)\s*$/, '')}</p>
        <Badge tone={st.tone}>{st.label}</Badge>
      </div>
      {f.update ? (
        <p className={`text-sm ${fresh ? 'text-fg' : 'text-fg-muted'}`}>
          {fresh ? (
            <>
              <span aria-hidden="true" className="mr-1.5 inline-block size-1.5 translate-y-[-1px] rounded-full bg-accent align-middle" />
              <span className="sr-only">New: </span>
            </>
          ) : null}
          {f.update.message}
        </p>
      ) : null}
      <span className="text-xs text-fg-subtle">
        Sent <DateTime value={f.created_at} format="relative" />
        {f.update && f.update.code !== 'received' ? (
          <>
            {' '}
            · updated <DateTime value={f.update.at} format="relative" />
          </>
        ) : null}
        {f.released_in ? ` · in ${f.released_in}` : ''}
      </span>
    </li>
  )
}
