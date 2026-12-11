import { Link } from 'react-router'
import { ChevronRight, LifeBuoy, PackageX, Scale } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type AssistRequest } from '@owletly/sdk/modules/connect'
import { Badge, Button, DateTime, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../lib/access'
import { ASSIST_STATUS } from '../lib/decisions'
import { infoOf } from '../lib/platforms'
import { problemMessage } from '../lib/problem'
import { PlatformTile } from './bits'

/** "3 wait for you" / "Nothing waits" for a queue card. Exported for tests. */
export function waitingText(n: number | undefined): string {
  if (n === undefined) return '…'
  return n === 0 ? 'Nothing waits' : `${n} ${n === 1 ? 'waits' : 'wait'} for you`
}

/**
 * connect's human-in-the-loop queues on the Apps & channels home (alpha Phase 2): last units sold twice on Daraz or
 * Amazon (NEW-10, P2g) and settlement lines Owletly could not book by itself (NEW-12, P2h), each with what waits.
 */
export function DecisionQueues() {
  const lastUnit = useOwletlyQuery(connectKeys.lastUnit('pending_approval'), (c, { signal }) => connect.listLastUnit(c, 'pending_approval', { signal }), {
    staleTime: 30_000,
    retry: false,
  })
  const recon = useOwletlyQuery(connectKeys.reconciliation({ status: 'open' }), (c, { signal }) => connect.listReconciliation(c, { status: 'open' }, { signal }), {
    staleTime: 30_000,
    retry: false,
  })
  const cards = [
    {
      to: '/apps/last-unit',
      icon: <PackageX />,
      title: 'Last-unit decisions',
      text: 'Two channels sold the same last unit: cancel the Daraz or Amazon order, or keep both.',
      n: lastUnit.isError ? undefined : lastUnit.data?.data.length,
      failed: lastUnit.isError,
    },
    {
      to: '/apps/reconciliation',
      icon: <Scale />,
      title: 'Settlement reconciliation',
      text: 'Lines of a gateway’s settlement report that match no order, or another amount.',
      n: recon.isError ? undefined : recon.data?.data.length,
      failed: recon.isError,
    },
  ]
  return (
    <section aria-labelledby="queues-h" className="flex flex-col gap-3">
      <h2 id="queues-h" className="text-lg font-semibold text-fg">
        Your decisions
      </h2>
      <ul className="grid gap-3 sm:grid-cols-2">
        {cards.map((q) => (
          <li key={q.to}>
            <Link
              to={q.to}
              className={cn(
                'group flex h-full items-start gap-3 rounded-xl border bg-surface p-3 outline-none transition-colors duration-150 hover:border-line-strong focus-visible:ring-2 focus-visible:ring-focus',
                q.n ? 'border-degraded/40' : 'border-line',
              )}
            >
              <span className={cn('mt-0.5 shrink-0 [&_svg]:size-5', q.n ? 'text-degraded' : 'text-fg-subtle')} aria-hidden="true">
                {q.icon}
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-fg">{q.title}</span>
                  {q.failed ? <Badge>Not loaded</Badge> : <Badge tone={q.n ? 'degraded' : 'neutral'}>{waitingText(q.n)}</Badge>}
                </span>
                <span className="mt-0.5 block text-sm text-fg-muted">{q.text}</span>
              </span>
              <ChevronRight className="mt-0.5 size-4 shrink-0 text-fg-faint transition-transform duration-150 group-hover:translate-x-0.5" aria-hidden="true" />
            </Link>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** Requests worth showing: open and in-progress ones, and the latest finished ones with Owletly's answer. Exported for tests. */
export function visibleAssist(rows: readonly AssistRequest[], doneLimit = 3): AssistRequest[] {
  const live = rows.filter((r) => r.status === 'open' || r.status === 'in_progress')
  const done = rows.filter((r) => r.status === 'done').slice(0, doneLimit)
  return [...live, ...done]
}

/**
 * "Assist me" (NEW-22, P2k): the merchant asked Owletly's team to help connect a shop (for example when the WooCommerce
 * one-time code could not be placed). Shows what the team is doing or asks for; an open request can be withdrawn.
 */
export function AssistRequests({ canManage }: { canManage: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const q = useOwletlyQuery(connectKeys.assist(), (c, { signal }) => connect.listAssist(c, { signal }), { staleTime: 30_000, retry: false })
  const cancel = useOwletlyMutation((c, r: AssistRequest) => connect.cancelAssist(c, r.id), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: connectKeys.assist() })
      toast({ tone: 'neutral', title: 'Request withdrawn', description: `Owletly’s team no longer works on your ${infoOf(r.platform).short} connection.` })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not withdrawn', description: problemMessage(e) }),
  })
  const rows = visibleAssist(q.data?.data ?? [])
  if (!rows.length) return null
  return (
    <section aria-labelledby="assist-h" className="flex flex-col gap-3">
      <div>
        <h2 id="assist-h" className="flex items-center gap-2 text-lg font-semibold text-fg">
          <LifeBuoy className="size-4 text-fg-subtle" aria-hidden="true" />
          Help connecting
        </h2>
        <p className="text-sm text-fg-muted">Owletly’s team helps you connect these. They never ask for your passwords.</p>
      </div>
      <ul className="flex flex-col gap-2">
        {rows.map((r) => {
          const st = ASSIST_STATUS[r.status]
          const name = infoOf(r.platform).short
          return (
            <li key={r.id} className="flex flex-wrap items-start gap-3 rounded-xl border border-line bg-surface p-3">
              <PlatformTile platform={r.platform} size={36} />
              <div className="min-w-0 flex-1 basis-56">
                <p className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-fg">
                    {name}
                    {r.shop ? <span className="font-normal text-fg-muted"> · {r.shop}</span> : null}
                  </span>
                  <Badge tone={st.tone}>{st.label}</Badge>
                </p>
                {r.ops_note ? <p className="mt-1 text-sm text-fg">{r.ops_note}</p> : <p className="mt-1 text-sm text-fg-muted">Owletly’s team answers here.</p>}
                <p className="mt-1 text-xs text-fg-subtle">
                  Asked <DateTime value={r.created_at} format="relative" />
                  {r.connection_id ? (
                    <>
                      {' · '}
                      <Link to={`/apps/connections/${r.connection_id}`} className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                        Open the channel
                      </Link>
                    </>
                  ) : null}
                </p>
              </div>
              {r.status === 'open' ? (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={!canManage || cancel.isPending}
                  title={canManage ? undefined : NO_PERMISSION}
                  onClick={() => cancel.mutate(r)}
                  aria-label={`Withdraw the ${name} request`}
                >
                  Withdraw
                </Button>
              ) : null}
            </li>
          )
        })}
      </ul>
    </section>
  )
}
