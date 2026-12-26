import { useId, useMemo } from 'react'
import { useSearchParams } from 'react-router'
import { Search, X } from 'lucide-react'
import { Badge, Button, DataTable, DateTime, Input, Select, type Column } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { STATUS_LABEL, connectionVerdict, filterConnections, platformLook, type ConnLevel } from '../../lib/connect'
import { connectionAsRow, globalAsRow, privacyReviewOverdue } from '../../lib/connectConnections'
import { count, plural, seconds } from '../../lib/format'
import { TenantRef, useTenantLookup } from '../../lib/tenants'
import { ConnectionDrawer, type ConnEntry } from './ConnectionDrawer'
import { useAllConnections, useTenantConnections } from './data'
import { LEVEL_OPTIONS, LevelPill, PlatformName, type ConnectCtx } from './shared'

const STATUS_OPTIONS = [
  { value: 'active', label: 'Active' },
  { value: 'paused', label: 'Paused by the owner' },
  { value: 'killed', label: 'Stopped by operations' },
  { value: 'error', label: 'Error' },
]

/**
 * Every connection of every workspace (connect's health rows: live connections, the first 200), filterable. Disconnected
 * connections come from the cross-workspace list (GET /ops/v1/connect/connections: ids and states, no names, not
 * audited): listed with Status "Disconnected" or a search, and a link to one opens it. That list also gives each
 * connection's failed imports. With a workspace chosen the list comes from GET /ops/v1/tenants/{tid}/connect/connections
 * instead: disconnected connections included, and the read is recorded in that workspace's audit log with the
 * operator's access reason.
 */
export function ConnectionsTab({ ctx }: { ctx: ConnectCtx }) {
  const [params, setParams] = useSearchParams()
  const { byId } = useTenantLookup()
  const ids = { tenant: useId(), platform: useId(), status: useId(), health: useId(), q: useId() }
  const filter = {
    tenant: params.get('tenant'),
    platform: params.get('platform'),
    status: params.get('status'),
    level: (params.get('health') as ConnLevel | null) ?? null,
    q: params.get('q'),
  }
  const openId = params.get('conn')
  const set = (key: string, value: string | null) => {
    const sp = new URLSearchParams(params)
    if (value) sp.set(key, value)
    else sp.delete(key)
    setParams(sp, { replace: true })
  }
  const tenantText = (id: string) => {
    const t = byId.get(id)
    return t ? `${t.name} ${t.slug}` : id
  }

  // one workspace: its own audited read (disconnected connections too), verdicts by the same rules as the health rows
  const scoped = filter.tenant
  const tq = useTenantConnections(scoped)
  const disabled = ctx.health.platformsDisabled
  const tenantRows = useMemo<ConnEntry[] | null>(
    () =>
      tq.data
        ? tq.data.map((conn) => {
            const row = connectionAsRow(conn)
            return { row, conn, verdict: connectionVerdict(row, { now: ctx.now, lagLimit: ctx.lagLimit, platformOff: disabled.includes(row.platform) }) }
          })
        : null,
    [tq.data, ctx.now, ctx.lagLimit, disabled],
  )
  const fromTenantRead = Boolean(scoped && tenantRows)

  // every workspace's connections: failed imports per connection, and the disconnected ones the health check leaves out
  const all = useAllConnections()
  const failedImports = useMemo(() => new Map((all.data ?? []).map((g) => [g.connection_id, g.failed_imports])), [all.data])
  const goneRows = useMemo<ConnEntry[]>(() => {
    const live = new Set(ctx.rows.map((r) => r.row.connection_id))
    return (all.data ?? [])
      .filter((g) => g.status === 'disconnected' && !live.has(g.connection_id))
      .map((g) => {
        const row = globalAsRow(g)
        return { row, global: g, verdict: connectionVerdict(row, { now: ctx.now, lagLimit: ctx.lagLimit }) }
      })
  }, [all.data, ctx.rows, ctx.now, ctx.lagLimit])
  // unscoped, disconnected connections are listed when asked for (Status) or searched for
  const withGone = !scoped && (filter.status === 'disconnected' || Boolean(filter.q?.trim()))
  const source: ConnEntry[] = scoped && tenantRows ? tenantRows : withGone ? [...ctx.rows, ...goneRows] : ctx.rows

  // A few hundred rows at most: filtering on every render is cheap.
  const shown = filterConnections(source, filter, tenantText)
  const tenantIds = [...new Set([...ctx.rows.map((r) => r.row.tenant_id), ...(scoped ? [scoped] : [])])]
  const platforms = [...new Set(source.map((r) => r.row.platform))]
  const filtered = Boolean(filter.tenant || filter.platform || filter.status || filter.level || filter.q)
  // a link to a disconnected connection opens it without choosing its workspace first
  const open = openId ? (source.find((r) => r.row.connection_id === openId) ?? (scoped ? undefined : goneRows.find((r) => r.row.connection_id === openId)) ?? null) : null
  const waiting = Boolean(scoped && tq.isPending) || Boolean(!scoped && openId && !open && all.isPending)
  const gone = fromTenantRead ? source.filter((r) => r.row.status === 'disconnected').length : goneRows.length
  const statusOptions = fromTenantRead || all.data ? [...STATUS_OPTIONS, { value: 'disconnected', label: 'Disconnected' }] : STATUS_OPTIONS
  const scopeName = scoped ? (byId.get(scoped)?.name ?? 'this workspace') : ''

  const columns: Column<ConnEntry>[] = [
    { id: 'tenant', header: 'Workspace', cell: ({ row }) => <TenantRef id={row.tenant_id} byId={byId} /> },
    {
      id: 'platform',
      header: 'Platform',
      cell: ({ row, conn }) => (
        <span className="flex min-w-0 flex-col">
          <PlatformName platform={row.platform} />
          {conn?.external_account_name ? <span className="truncate pl-7 text-xs text-fg-subtle">{conn.external_account_name}</span> : null}
        </span>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      hideOnMobile: true,
      cell: ({ row, conn }) => (
        <span className="flex flex-wrap gap-1">
          <Badge tone={row.status === 'active' ? 'ok' : row.status === 'error' ? 'down' : 'neutral'}>{STATUS_LABEL[row.status] ?? row.status}</Badge>
          {row.ops_killed ? <Badge tone="down">Stopped by ops</Badge> : null}
          {conn?.privacy_review ? (
            privacyReviewOverdue(conn.privacy_review) ? (
              <Badge tone="down">Privacy review overdue</Badge>
            ) : (
              <Badge tone="degraded">Privacy review</Badge>
            )
          ) : null}
          {row.mode === 'simulator' ? <Badge tone="info">Simulator</Badge> : null}
        </span>
      ),
    },
    {
      id: 'health',
      header: 'Health',
      cell: ({ row, verdict, conn, global }) => {
        const since = row.status === 'disconnected' ? (conn?.disconnected_at ?? global?.disconnected_at) : null
        return (
          <div className="flex min-w-0 flex-col gap-0.5">
            <span>
              <LevelPill verdict={verdict} />
            </span>
            {since ? (
              <span className="hidden text-xs text-fg-subtle lg:block">
                Since <DateTime value={since} format="date" />
              </span>
            ) : verdict.reasons[0] ? (
              <span className="hidden max-w-64 truncate text-xs text-fg-muted lg:block">{verdict.reasons[0]}</span>
            ) : row.last_error_code ? (
              <span className="hidden max-w-64 truncate text-xs text-fg-subtle lg:block">Last error {row.last_error_code}</span>
            ) : null}
          </div>
        )
      },
    },
    {
      id: 'lag',
      header: 'Last good sync',
      hideOnMobile: true,
      cell: ({ row }) =>
        row.last_success_at ? (
          <span className={row.status !== 'disconnected' && row.lag_seconds !== null && row.lag_seconds > ctx.lagLimit ? 'text-degraded' : 'text-fg-muted'}>
            <DateTime value={row.last_success_at} format="relative" />
            <span className="sr-only"> (lag {seconds(row.lag_seconds)})</span>
          </span>
        ) : (
          <span className="text-fg-subtle">Never</span>
        ),
    },
    {
      id: 'errors',
      header: 'Failed, 24 h',
      align: 'right',
      hideOnMobile: true,
      cell: ({ row }) => (
        <span className={row.error_rate > 0.2 ? 'text-down' : 'tabular-nums text-fg-muted'}>
          {count(row.failed_24h)} / {count(row.runs_24h)}
          {row.runs_24h ? <span className="block text-2xs text-fg-subtle">{Math.round(row.error_rate * 1000) / 10} %</span> : null}
        </span>
      ),
    },
    {
      id: 'limits',
      header: 'Rate-limited until',
      hideOnMobile: true,
      cell: ({ row }) =>
        row.rate_limited_until && Date.parse(row.rate_limited_until) > ctx.now ? (
          <span className="text-degraded">
            <DateTime value={row.rate_limited_until} format="time" />
          </span>
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
    {
      id: 'alerts',
      header: 'Alerts',
      align: 'right',
      hideOnMobile: true,
      cell: ({ row }) => {
        const failed = failedImports.get(row.connection_id) ?? 0
        const bits = [
          failed ? plural(failed, 'failed import') : '',
          row.open_alerts ? `${row.open_alerts} open ${row.open_alerts === 1 ? 'alert' : 'alerts'}` : '',
          row.dead_webhooks ? `${row.dead_webhooks} dead ${row.dead_webhooks === 1 ? 'webhook' : 'webhooks'}` : '',
          row.dirty_links && row.status !== 'disconnected' ? `${row.dirty_links} pushes waiting` : '',
        ].filter(Boolean)
        return bits.length ? <span className="text-xs text-degraded">{bits.join(', ')}</span> : <span className="text-fg-faint">None</span>
      },
    },
  ]

  return (
    <div className="flex flex-col gap-4">
      <div role="search" aria-label="Filter connections" className="flex flex-wrap items-end gap-3 rounded-lg border border-line bg-surface px-4 py-3">
        <div className="flex min-w-0 flex-1 basis-56 flex-col gap-1">
          <label htmlFor={ids.q} className="text-xs text-fg-subtle">
            Search
          </label>
          <Input id={ids.q} size="sm" leading={<Search className="size-4" aria-hidden="true" />} value={filter.q ?? ''} onChange={(e) => set('q', e.target.value || null)} placeholder="Workspace, platform or connection id" />
        </div>
        <FilterSelect id={ids.tenant} label="Workspace" value={filter.tenant} onChange={(v) => set('tenant', v)} options={tenantIds.map((id) => ({ value: id, label: byId.get(id)?.name ?? id.slice(0, 8) })).sort((a, b) => a.label.localeCompare(b.label))} all="Every workspace" />
        <FilterSelect id={ids.platform} label="Platform" value={filter.platform} onChange={(v) => set('platform', v)} options={platforms.map((p) => ({ value: p, label: platformLook(p).short }))} all="Every platform" />
        <FilterSelect id={ids.status} label="Status" value={filter.status} onChange={(v) => set('status', v)} options={statusOptions} all="Any status" />
        <FilterSelect id={ids.health} label="Health" value={filter.level} onChange={(v) => set('health', v)} options={LEVEL_OPTIONS} all="Any health" />
        {filtered ? (
          <Button
            size="sm"
            variant="ghost"
            icon={<X />}
            onClick={() => {
              const sp = new URLSearchParams(params)
              for (const k of ['tenant', 'platform', 'status', 'health', 'q']) sp.delete(k)
              setParams(sp, { replace: true })
            }}
          >
            Clear
          </Button>
        ) : null}
      </div>
      {scoped && tq.isError ? (
        <div className="flex flex-col gap-1">
          <ProblemNotice error={tq.error} onRetry={() => void tq.refetch()} retrying={tq.isFetching} compact />
          <p className="text-xs text-fg-muted">Showing {scopeName}’s live connections from the health check instead; disconnected ones are not in it.</p>
        </div>
      ) : null}
      <p className="text-xs text-fg-subtle" aria-live="polite">
        {fromTenantRead ? (
          <>
            {filtered && shown.length !== source.length ? `${count(shown.length)} of ${count(source.length)}` : count(source.length)} connections of {scopeName}
            {gone ? `, ${count(gone)} disconnected (listed last)` : ''}. Reading them was recorded in its audit log with your access reason.
          </>
        ) : (
          <>
            {filtered ? `${count(shown.length)} of ${count(source.length)} connections` : `${count(ctx.rows.length)} live connections, the ones needing attention first`}
            {ctx.rows.length >= 200 ? ' (the health check reports the first 200)' : ''}
            {withGone && gone ? `, ${count(gone)} disconnected (listed last)` : ''}.{' '}
            {!withGone && gone ? (
              <>
                {plural(gone, 'disconnected connection')} {gone === 1 ? 'is' : 'are'} listed with{' '}
                <button type="button" onClick={() => set('status', 'disconnected')} className="rounded-sm text-fg underline decoration-line-strong underline-offset-2 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-focus">
                  Status: Disconnected
                </button>{' '}
                or a search.
              </>
            ) : null}
          </>
        )}{' '}
        Lagging means no successful sync for more than {seconds(ctx.lagLimit)}.
      </p>
      <div className="min-w-0">
        <DataTable
          columns={columns}
          rows={waiting ? [] : shown}
          loading={waiting}
          getRowId={(r) => r.row.connection_id}
          onRowClick={(r) => set('conn', r.row.connection_id)}
          selectedId={openId ?? undefined}
          density="compact"
          caption="Connections across workspaces"
          empty={filtered ? 'No connection matches these filters.' : 'No workspace has connected a platform yet.'}
        />
      </div>
      <ConnectionDrawer ctx={ctx} entry={open} rows={source} missingId={openId && !open && !waiting ? openId : null} scoped={Boolean(scoped)} onClose={() => set('conn', null)} />
    </div>
  )
}

function FilterSelect({ id, label, value, onChange, options, all }: { id: string; label: string; value: string | null; onChange: (v: string | null) => void; options: { value: string; label: string }[]; all: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="text-xs text-fg-subtle">
        {label}
      </label>
      <Select id={id} size="sm" className="min-w-40" value={value ?? ''} options={[{ value: '', label: all }, ...options]} onChange={(e) => onChange(e.target.value || null)} />
    </div>
  )
}
