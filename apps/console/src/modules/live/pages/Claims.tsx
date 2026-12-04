import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { Undo2 } from 'lucide-react'
import { live, type LiveClaim, type LiveClaimStatus } from '@owletly/sdk/modules/live'
import { useOwletlyClient } from '@owletly/sdk/react'
import { ConfirmDialog, CopyButton, DataTable, DateTime, EmptyState, IconButton, Money, TabList, Tabs, Tooltip, type Column, useToast } from '@owletly/ui'
import { LivePage } from '../components/LivePage'
import { Bn, HoldRing, StateBadge } from '../components/bits'
import { CLAIM_STATUS, reasonLabel } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useClaims, useInvalidateLive, useSessions } from '../lib/queries'
import { clock, holdProgress, qty } from '../lib/format'
import { useNow } from '../lib/time'

type Filter = 'all' | LiveClaimStatus

function Timer({ claim, now }: { claim: LiveClaim; now: number }) {
  const { left, fraction } = holdProgress(claim.created_at, claim.expires_at, now)
  const label = left > 0 ? `${clock(left)} left` : 'Expiring'
  return (
    <span className="inline-flex items-center gap-2">
      <HoldRing fraction={fraction} size={22} label={label} />
      <span className={fraction <= 0.2 ? 'font-medium text-degraded tabular-nums' : 'tabular-nums text-fg-muted'}>{label}</span>
    </span>
  )
}

/** Every hold across sessions: who holds what, until when, and what became of it. */
export function Component() {
  const client = useOwletlyClient()
  const { toast } = useToast()
  const invalidate = useInvalidateLive()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const [filter, setFilter] = useState<Filter>('locked')
  const params = useMemo(() => ({ status: filter === 'all' ? undefined : filter }), [filter])
  const claims = useClaims(params)
  const sessions = useSessions({ limit: 100 })
  const [releasing, setReleasing] = useState<LiveClaim | null>(null)
  const rows = claims.data?.pages.flatMap((p) => p.data)
  const anyLocked = rows?.some((c) => c.status === 'locked') ?? false
  const now = useNow(1000, anyLocked)
  const titles = useMemo(() => new Map((sessions.data?.pages.flatMap((p) => p.data) ?? []).map((s) => [s.id, s.title])), [sessions.data])

  const columns: Column<LiveClaim>[] = [
    { id: 'status', header: 'Status', cell: (c) => <StateBadge meta={CLAIM_STATUS[c.status]} /> },
    {
      id: 'product',
      header: 'Product',
      cell: (c) => (
        <div className="flex min-w-0 flex-col">
          <span className="flex items-baseline gap-1.5">
            <span className="font-mono text-[12px] font-semibold text-fg">{c.code}</span>
            <span className="truncate text-fg">{c.product_name}</span>
          </span>
          <span className="truncate text-xs text-fg-subtle">
            {c.variant_label ? `${c.variant_label}, ` : ''}
            {c.sku}
          </span>
        </div>
      ),
    },
    {
      id: 'viewer',
      header: 'Viewer',
      cell: (c) => (
        <div className="flex min-w-0 flex-col">
          <Bn className="truncate text-fg">{c.author_name || 'Viewer'}</Bn>
          <Link
            to={`/live/sessions/${c.session_id}`}
            className="truncate text-xs text-fg-subtle hover:text-fg hover:underline"
            onClick={(e) => e.stopPropagation()}
          >
            {titles.get(c.session_id) ?? 'Open session'}
          </Link>
        </div>
      ),
    },
    {
      id: 'qty',
      header: 'Qty',
      align: 'right',
      cell: (c) => (
        <span className="tabular-nums" title={c.requested_qty !== c.qty ? `Asked for ${qty(c.requested_qty)}` : undefined}>
          {qty(c.qty)}
        </span>
      ),
      hideOnMobile: true,
    },
    { id: 'value', header: 'Value', align: 'right', cell: (c) => <Money minor={c.status === 'ordered' && c.order_total_minor ? c.order_total_minor : c.value_minor} currency={c.currency} fraction="auto" /> },
    {
      id: 'when',
      header: 'Timer or outcome',
      cell: (c) =>
        c.status === 'locked' ? (
          <Timer claim={c} now={now} />
        ) : c.status === 'ordered' && c.order_id ? (
          <span className="flex flex-col">
            <Link to={`/sales/orders/${c.order_id}`} className="font-mono text-[12px] text-fg hover:underline" onClick={(e) => e.stopPropagation()}>
              {c.order_number || 'Order'}
            </Link>
            <span className="text-xs text-fg-subtle">
              <DateTime value={c.ordered_at} />
            </span>
          </span>
        ) : (
          <span className="flex flex-col">
            <span className="text-fg-muted">{reasonLabel(c.release_reason) || CLAIM_STATUS[c.status].label}</span>
            <span className="text-xs text-fg-subtle">
              <DateTime value={c.expired_at ?? c.released_at ?? c.cancelled_at ?? c.updated_at} />
            </span>
          </span>
        ),
      hideOnMobile: true,
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (c) =>
        canManage && c.status === 'locked' ? (
          <span className="inline-flex items-center" onClick={(e) => e.stopPropagation()}>
            {c.checkout_url ? <CopyButton text={c.checkout_url} label="Copy checkout link" size="sm" /> : null}
            <Tooltip content="Release: the link stops working and the stock goes back on sale">
              <IconButton aria-label={`Release ${c.code} held for ${c.author_name}`} size="sm" onClick={() => setReleasing(c)}>
                <Undo2 />
              </IconButton>
            </Tooltip>
          </span>
        ) : null,
    },
  ]

  return (
    <LivePage
      title="Held stock"
      description="Every hold made from live comments. A hold keeps the stock for its viewer until the timer runs out or the order is placed."
    >
      <Tabs value={filter} onValueChange={(v) => setFilter(v as Filter)}>
        <TabList
          aria-label="Filter holds by status"
          items={[
            { value: 'locked', label: 'Held now' },
            { value: 'ordered', label: 'Ordered' },
            { value: 'expired', label: 'Expired' },
            { value: 'released', label: 'Released' },
            { value: 'cancelled', label: 'Cancelled' },
            { value: 'all', label: 'All' },
          ]}
        />
      </Tabs>
      {claims.isError ? (
        <ProblemNotice error={claims.error} onRetry={() => void claims.refetch()} />
      ) : (
        <DataTable
          caption="Live holds"
          columns={columns}
          rows={rows}
          getRowId={(c) => c.id}
          loading={claims.isPending}
          hasMore={claims.hasNextPage}
          onLoadMore={() => void claims.fetchNextPage()}
          loadingMore={claims.isFetchingNextPage}
          empty={
            <EmptyState
              size="sm"
              title={filter === 'locked' ? 'Nothing is held right now' : 'No holds here'}
              description={
                filter === 'locked'
                  ? 'When a viewer comments a featured code during a live, the stock they claim is held here with its timer.'
                  : 'Try another status.'
              }
            />
          }
        />
      )}
      <ConfirmDialog
        open={Boolean(releasing)}
        onClose={() => setReleasing(null)}
        title={releasing ? `Release ${releasing.code} held for ${releasing.author_name || 'this viewer'}?` : 'Release hold?'}
        description="The checkout link stops working and the stock goes back on sale straight away."
        confirmLabel="Release hold"
        tone="danger"
        onConfirm={async () => {
          if (!releasing) return
          try {
            const c = await live.releaseClaim(client, releasing.id, { reason: 'released_by_staff' })
            invalidate(c.session_id)
            toast({ title: `${c.code} released`, description: 'The stock is back on sale.', tone: 'ok' })
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </LivePage>
  )
}
