import { useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { MonitorPlay, Plus, Search } from 'lucide-react'
import type { LiveSession, LiveSessionStatus } from '@owletly/sdk/modules/live'
import {
  Button,
  Card,
  DataTable,
  DateTime,
  EmptyState,
  Input,
  StatTile,
  TabList,
  Tabs,
  Tooltip,
  buttonClass,
  formatMoneyCompact,
  type Column,
} from '@owletly/ui'
import { LIVE_BUTTON, LivePage } from '../components/LivePage'
import { LiveDot, SessionStatusBadge } from '../components/bits'
import { PLATFORM_LABEL } from '../lib/labels'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useOverview, useSessions } from '../lib/queries'
import { bpPercent, clock } from '../lib/format'
import { useNow } from '../lib/time'

type StatusFilter = 'all' | LiveSessionStatus

function whenOf(s: LiveSession): string | null {
  return s.status === 'ended' ? s.ended_at : s.status === 'live' ? s.started_at : s.scheduled_at
}

function conversion(s: LiveSession): string {
  const claims = s.counts?.claims ?? 0
  if (!claims) return '—'
  return `${Math.round(((s.counts?.ordered ?? 0) / claims) * 100)}%`
}

/** A session on air right now: the shortest path to its control room. */
function OnAirCard({ session }: { session: LiveSession }) {
  const now = useNow(1000)
  const started = session.started_at ? Date.parse(session.started_at) : now
  return (
    <Card className="flex flex-wrap items-center gap-x-6 gap-y-3 border-product/40 px-5 py-4">
      <div className="flex min-w-0 flex-1 items-center gap-3">
        <LiveDot />
        <div className="min-w-0">
          <p className="truncate font-display text-md font-medium text-fg">{session.title}</p>
          <p className="text-sm text-fg-muted">
            On air for <span className="tabular-nums text-fg">{clock((now - started) / 1000)}</span> on {PLATFORM_LABEL[session.platform]}
            {session.current_code ? (
              <>
                , showing <span className="font-mono text-[12px] font-medium text-fg">{session.current_code}</span>
              </>
            ) : null}
          </p>
        </div>
      </div>
      <dl className="flex gap-6 text-sm">
        <div>
          <dt className="text-xs text-fg-subtle">Comments</dt>
          <dd className="tabular-nums text-fg">{session.counts?.comments ?? 0}</dd>
        </div>
        <div>
          <dt className="text-xs text-fg-subtle">Held now</dt>
          <dd className="tabular-nums text-fg">{session.counts?.locked ?? 0}</dd>
        </div>
        <div>
          <dt className="text-xs text-fg-subtle">Ordered</dt>
          <dd className="tabular-nums text-fg">{session.counts?.ordered ?? 0}</dd>
        </div>
      </dl>
      <Link to={`/live/sessions/${session.id}`} className={buttonClass({ variant: 'primary', className: LIVE_BUTTON })}>
        <MonitorPlay aria-hidden="true" />
        Open control room
      </Link>
    </Card>
  )
}

export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const [status, setStatus] = useState<StatusFilter>('all')
  const [q, setQ] = useState('')
  const [query, setQuery] = useState('')
  const params = useMemo(() => ({ status: status === 'all' ? undefined : status, q: query || undefined }), [status, query])
  const sessions = useSessions(params)
  const onAir = useSessions({ status: 'live' })
  const overview = useOverview()
  const rows = sessions.data?.pages.flatMap((p) => p.data)
  const live = onAir.data?.pages.flatMap((p) => p.data) ?? []
  const ov = overview.data

  const columns: Column<LiveSession>[] = [
    {
      id: 'title',
      header: 'Session',
      cell: (s) => (
        <div className="flex min-w-0 flex-col">
          <Link
            to={`/live/sessions/${s.id}`}
            className="truncate font-medium text-fg hover:underline focus-visible:outline-2 focus-visible:outline-offset-2"
            onClick={(e) => e.stopPropagation()}
          >
            {s.title}
          </Link>
          <span className="text-xs text-fg-subtle">
            {PLATFORM_LABEL[s.platform]}
            {s.featured.length ? `, ${s.featured.length} products` : ''}
          </span>
        </div>
      ),
    },
    { id: 'status', header: 'Status', cell: (s) => <SessionStatusBadge status={s.status} /> },
    {
      id: 'when',
      header: 'When',
      cell: (s) => (
        <span className="text-fg-muted">
          <DateTime value={whenOf(s)} />
        </span>
      ),
      accessor: (s) => whenOf(s) ?? '',
      hideOnMobile: true,
    },
    { id: 'comments', header: 'Comments', align: 'right', accessor: (s) => s.counts?.comments ?? 0, hideOnMobile: true },
    { id: 'claims', header: 'Holds', align: 'right', accessor: (s) => s.counts?.claims ?? 0 },
    { id: 'ordered', header: 'Ordered', align: 'right', accessor: (s) => s.counts?.ordered ?? 0 },
    { id: 'conversion', header: 'Conversion', align: 'right', cell: (s) => conversion(s), hideOnMobile: true },
  ]

  const newButton = (
    <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
      <span>
        <Button variant="primary" icon={<Plus />} disabled={!canManage} onClick={() => navigate('/live/new')}>
          New session
        </Button>
      </span>
    </Tooltip>
  )

  return (
    <LivePage
      title="Live sessions"
      description="Viewers comment a product code. owletly holds the stock and sends them a private checkout link while you are still on air."
      actions={newButton}
    >
      {live.map((s) => (
        <OnAirCard key={s.id} session={s} />
      ))}

      <section aria-label="Last 30 days" className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        <StatTile label="Sessions" value={ov ? ov.sessions : '—'} hint="30 days" loading={overview.isPending} />
        <StatTile label="Comments" value={ov ? ov.comments.toLocaleString('en-IN') : '—'} hint="30 days" loading={overview.isPending} />
        <StatTile label="Holds" value={ov ? ov.claims.toLocaleString('en-IN') : '—'} hint="30 days" loading={overview.isPending} />
        <StatTile label="Conversion" value={ov ? bpPercent(ov.conversion_bp) : '—'} hint="of holds ordered" loading={overview.isPending} />
        <StatTile
          label="Live revenue"
          value={ov ? formatMoneyCompact(ov.revenue_minor, { currency: ov.currency }) : '—'}
          hint="30 days"
          loading={overview.isPending}
          className="col-span-2 md:col-span-1"
        />
      </section>
      {overview.isError ? <ProblemNotice error={overview.error} onRetry={() => void overview.refetch()} compact /> : null}

      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <Tabs value={status} onValueChange={(v) => setStatus(v as StatusFilter)}>
            <TabList
              aria-label="Filter by status"
              items={[
                { value: 'all', label: 'All' },
                { value: 'live', label: 'Live', count: live.length || undefined },
                { value: 'scheduled', label: 'Scheduled' },
                { value: 'ended', label: 'Ended' },
              ]}
            />
          </Tabs>
          <form
            role="search"
            className="w-full sm:w-72"
            onSubmit={(e) => {
              e.preventDefault()
              setQuery(q.trim())
            }}
          >
            <Input
              aria-label="Search sessions"
              placeholder="Search by title"
              leading={<Search />}
              value={q}
              onChange={(e) => {
                setQ(e.target.value)
                if (!e.target.value) setQuery('')
              }}
            />
          </form>
        </div>
        {sessions.isError ? (
          <ProblemNotice error={sessions.error} onRetry={() => void sessions.refetch()} />
        ) : (
          <DataTable
            caption="Live sessions"
            columns={columns}
            rows={rows}
            getRowId={(s) => s.id}
            loading={sessions.isPending}
            onRowClick={(s) => navigate(`/live/sessions/${s.id}`)}
            hasMore={sessions.hasNextPage}
            onLoadMore={() => void sessions.fetchNextPage()}
            loadingMore={sessions.isFetchingNextPage}
            empty={
              <EmptyState
                size="sm"
                title={query || status !== 'all' ? 'No sessions match' : 'No live sessions yet'}
                description={
                  query || status !== 'all'
                    ? 'Try another status or search.'
                    : 'Create a session, feature the products you will show, then go live and let comments sell for you.'
                }
                action={
                  canManage && !query && status === 'all' ? (
                    <Button variant="primary" icon={<Plus />} onClick={() => navigate('/live/new')}>
                      New session
                    </Button>
                  ) : undefined
                }
              />
            }
          />
        )}
      </section>
    </LivePage>
  )
}
