import { useMemo } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ops, opsKeys, type MetricSample } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Card, CardBody, CardHeader, DataTable, DateTime, KeyValue, Skeleton, type Column } from '@owletly/ui'
import { BarList } from '../../components/BarList'
import { ModuleName } from '../../components/ModuleName'
import { ProblemNotice } from '../../components/QueryState'
import { count, plural } from '../../lib/format'
import { HealthPanel } from '../../panels/HealthPanel'
import { ShieldCalibrationCard } from './ShieldCalibrationCard'
import type { ModuleTabProps } from './ModuleDetailPage'

function chips(values: string[] | undefined, mono = true) {
  if (!values?.length) return null
  return (
    <span className="flex flex-wrap gap-1">
      {values.map((v) => (
        <Badge key={v} className={mono ? 'font-mono' : undefined}>
          {v}
        </Badge>
      ))}
    </span>
  )
}

const CAPS: Record<string, string> = {
  router: 'API (/v1)',
  public_router: 'Public API',
  hook_router: 'Webhooks',
  subscriber: 'Event consumer',
  action_runner: 'Actions',
  health_checker: 'Health check',
  starter: 'Background starter',
  seeder: 'Demo seed',
  migrations: 'Migrations',
}

interface MetricRow {
  name: string
  total: number
  series: number
  declared: boolean
}

function sumByName(samples: MetricSample[]): Map<string, { total: number; series: number }> {
  const out = new Map<string, { total: number; series: number }>()
  for (const s of samples) {
    const cur = out.get(s.name) ?? { total: 0, series: 0 }
    cur.total += s.value
    cur.series += 1
    out.set(s.name, cur)
  }
  return out
}

export function OverviewTab({ module: m }: ModuleTabProps) {
  const qc = useQueryClient()
  const man = m.manifest
  const detail = useOwletlyQuery(opsKeys.module(man.id), (c, { signal }) => ops.getModule(c, man.id, { signal }), { enabled: false })
  const metrics = useOwletlyQuery(opsKeys.moduleMetrics(man.id), (c, { signal }) => ops.moduleMetrics(c, man.id, { signal }), { refetchInterval: 30_000 })
  const globalKill = m.kill_switches.some((k) => k.tenant_id === null)
  const stats = m.event_stats

  const metricRows = useMemo<MetricRow[]>(() => {
    if (!metrics.data) return []
    const sums = sumByName(metrics.data.process)
    const declared = new Set(metrics.data.declared)
    const names = [...new Set([...metrics.data.declared, ...sums.keys()])]
    return names
      .filter((n) => declared.has(n) || !/_(sum|bucket|count)$/.test(n))
      .map((n) => ({ name: n, total: sums.get(n)?.total ?? sums.get(`${n}_count`)?.total ?? 0, series: sums.get(n)?.series ?? sums.get(`${n}_count`)?.series ?? 0, declared: declared.has(n) }))
      .sort((a, b) => Number(b.declared) - Number(a.declared) || a.name.localeCompare(b.name))
  }, [metrics.data])

  const httpTotal = metrics.data?.http.reduce((s, x) => s + x.value, 0) ?? 0
  const httpErrors = metrics.data?.http.filter((x) => (x.labels?.status ?? '').startsWith('5')).reduce((s, x) => s + x.value, 0) ?? 0

  const metricColumns: Column<MetricRow>[] = [
    { id: 'name', header: 'Metric', cell: (r) => <span className="font-mono text-xs text-fg">{r.name}</span> },
    { id: 'series', header: 'Series', align: 'right', hideOnMobile: true, cell: (r) => <span className="tabular-nums text-fg-muted">{r.series || '—'}</span> },
    {
      id: 'value',
      header: 'Value',
      align: 'right',
      cell: (r) => (r.series ? <span className="tabular-nums text-fg">{Number.isInteger(r.total) ? count(r.total) : r.total.toFixed(3)}</span> : <span className="text-xs text-fg-subtle">Not observed yet</span>),
    },
  ]

  const consumerRows = (m.consumers ?? []).map((c) => ({ ...c, processed: stats?.consumers_24h[c.name]?.processed ?? 0, dead: stats?.consumers_24h[c.name]?.dead ?? 0 }))

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <HealthPanel
        health={m.health}
        killed={globalKill}
        checkedAt={detail.dataUpdatedAt || undefined}
        refreshing={detail.isFetching}
        onRefresh={() => {
          void qc.invalidateQueries({ queryKey: opsKeys.module(man.id), exact: true })
        }}
      />

      <Card>
        <CardHeader title="Last 24 hours" description="Events this module published, its outbox backlog and its jobs." />
        <CardBody className="flex flex-col gap-5">
          <div className="grid grid-cols-3 gap-3 text-sm">
            <div>
              <p className="text-fg-subtle">Outbox pending</p>
              <p className="mt-0.5 text-lg font-semibold tabular-nums text-fg">{count(stats?.outbox_pending ?? 0)}</p>
            </div>
            <div>
              <p className="text-fg-subtle">Dead letters</p>
              <p className={`mt-0.5 text-lg font-semibold tabular-nums ${stats?.dead_letters ? 'text-down' : 'text-fg'}`}>{count(stats?.dead_letters ?? 0)}</p>
            </div>
            <div>
              <p className="text-fg-subtle">Jobs</p>
              <p className="mt-0.5 text-sm text-fg">
                {Object.entries(m.jobs ?? {}).length
                  ? Object.entries(m.jobs ?? {})
                      .map(([k, v]) => `${count(v)} ${k}`)
                      .join(', ')
                  : 'None'}
              </p>
            </div>
          </div>
          <div>
            <p className="mb-2 text-xs font-medium text-fg-subtle">Published by type</p>
            <BarList
              label="Events published in the last 24 hours, by type"
              tone="product"
              items={Object.entries(stats?.published_24h_by_type ?? {}).map(([k, v]) => ({ key: k, label: <span className="font-mono text-xs">{k}</span>, value: v }))}
              empty="Nothing published in the last 24 hours."
            />
          </div>
          <Link to="?tab=events" className="text-sm text-fg-muted underline underline-offset-2 hover:text-fg">
            Browse this module’s events
          </Link>
        </CardBody>
      </Card>

      {man.id === 'shield' ? <ShieldCalibrationCard /> : null}

      <Card className="xl:col-span-2">
        <CardHeader
          title="Metrics"
          description={metrics.data ? metrics.data.note : 'Declared metrics with their current values.'}
          actions={metrics.data ? <span className="text-xs text-fg-subtle">Read <DateTime value={metrics.data.generated_at} format="relative" /></span> : null}
        />
        {metrics.isPending ? (
          <CardBody>
            <Skeleton className="h-32" />
          </CardBody>
        ) : metrics.isError ? (
          <CardBody>
            <ProblemNotice error={metrics.error} onRetry={() => void metrics.refetch()} compact />
          </CardBody>
        ) : (
          <>
            <div className="flex flex-wrap gap-x-8 gap-y-2 border-t border-line px-5 py-3 text-sm">
              <span>
                <span className="text-fg-subtle">HTTP requests on this replica </span>
                <span className="tabular-nums text-fg">{count(httpTotal)}</span>
              </span>
              <span>
                <span className="text-fg-subtle">5xx </span>
                <span className={`tabular-nums ${httpErrors ? 'font-medium text-down' : 'text-fg'}`}>{count(httpErrors)}</span>
              </span>
            </div>
            <div className="border-t border-line">
              <DataTable columns={metricColumns} rows={metricRows} getRowId={(r) => r.name} density="compact" empty="This module declares no metrics." caption="Module metrics" />
            </div>
          </>
        )}
      </Card>

      <Card>
        <CardHeader title="Manifest" description="What this module declares to the platform." />
        <CardBody>
          <KeyValue
            items={[
              { label: 'Depends on', value: m.manifest.depends_on.length ? <span className="flex flex-wrap gap-2">{m.manifest.depends_on.map((d) => <ModuleName key={d} id={d} to={`/modules/${d}`} showId={false} />)}</span> : 'Nothing' },
              { label: 'Provides ports', value: chips(m.ports) },
              { label: 'Publishes', value: chips(man.publishes) },
              { label: 'Consumes', value: chips(man.consumes) },
              { label: 'Integrations', value: chips(man.integrations) },
              { label: 'Permissions', value: man.permissions.length ? plural(man.permissions.length, 'permission') : null },
              {
                label: 'Capabilities',
                value: m.capabilities
                  ? chips(
                      Object.entries(m.capabilities)
                        .filter(([, v]) => v)
                        .map(([k]) => CAPS[k] ?? k),
                      false,
                    )
                  : null,
              },
              { label: 'Tenant overrides', value: m.settings_overrides ? plural(m.settings_overrides, 'tenant') : 'None' },
            ]}
          />
        </CardBody>
      </Card>

      <div className="flex flex-col gap-4">
        <Card>
          <CardHeader title="Consumers" description="Event handlers this module runs, with deliveries in the last 24 hours." />
          {consumerRows.length ? (
            <ul className="divide-y divide-line border-t border-line">
              {consumerRows.map((c) => (
                <li key={c.name} className="flex items-start justify-between gap-4 px-5 py-2.5">
                  <div className="min-w-0">
                    <p className="truncate font-mono text-xs text-fg">{c.name}</p>
                    <p className="mt-0.5 truncate font-mono text-2xs text-fg-subtle">{c.types.join(', ')}</p>
                  </div>
                  <div className="shrink-0 text-right text-xs tabular-nums">
                    <p className="text-fg">{count(c.processed)} processed</p>
                    {c.dead ? <p className="font-medium text-down">{count(c.dead)} dead</p> : <p className="text-fg-subtle">{c.max_attempts} attempts max</p>}
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <CardBody>
              <p className="text-sm text-fg-subtle">This module consumes no events.</p>
            </CardBody>
          )}
        </Card>
        {m.migrations?.length ? (
          <Card>
            <CardHeader title="Migrations" description="Schema versions applied to this database." />
            <ul className="divide-y divide-line border-t border-line text-sm">
              {m.migrations.map((mg) => (
                <li key={mg.version} className="flex items-center justify-between gap-3 px-5 py-2">
                  <span className="min-w-0 truncate">
                    <span className="mr-2 font-mono text-xs text-fg-subtle">{String(mg.version).padStart(4, '0')}</span>
                    <span className="text-fg">{mg.name ?? 'migration'}</span>
                  </span>
                  <span className="shrink-0 text-xs text-fg-subtle">{mg.applied_at ? <DateTime value={mg.applied_at} format="date" /> : <Badge tone="degraded">Pending</Badge>}</span>
                </li>
              ))}
            </ul>
          </Card>
        ) : null}
      </div>
    </div>
  )
}
