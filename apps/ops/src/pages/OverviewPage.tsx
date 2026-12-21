import { Link, useNavigate } from 'react-router'
import { OctagonX, RefreshCw, Route, Siren } from 'lucide-react'
import { ops, opsKeys, type BillingOverview, type ModuleHealthRow, type Overview } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, DataTable, DateTime, IconButton, Money, PageContainer, PageHeader, StatTile, Tooltip, buttonClass, cn, type Column } from '@owletly/ui'
import { ProportionBar } from '../components/BarList'
import { ModuleName } from '../components/ModuleName'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../components/QueryState'
import { billingTiles } from '../lib/billing'
import { useCan } from '../lib/access'
import { engagedSummary } from '../lib/contingency'
import { count, plural, rate, seconds } from '../lib/format'
import { COMPONENT_LABEL, ComponentPill, IncidentStatusBadge, ModuleHealthPill, SeverityBadge } from '../lib/status'
import { TenantRef, useTenantLookup } from '../lib/tenants'

const REFRESH_MS = 15_000

/** Platform at a glance: dependencies, throughput, queues, every module's health, and what is on fire. */
export function OverviewPage() {
  const q = useOwletlyQuery(opsKeys.overview(), (c, { signal }) => ops.overview(c, undefined, { signal }), { refetchInterval: REFRESH_MS, staleTime: 5_000 })
  const fresh = useOwletlyQuery([...opsKeys.overview(), 'fresh'], (c, { signal }) => ops.overview(c, { fresh: true }, { signal }), { enabled: false })
  const data = fresh.data && q.data && fresh.dataUpdatedAt > q.dataUpdatedAt ? fresh.data : q.data

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Overview"
        description="What needs an operator right now, then everything else."
        actions={
          <div className="flex items-center gap-2">
            {data ? (
              <span className="text-xs text-fg-subtle">
                Updated <DateTime value={data.generated_at} format="relative" />
              </span>
            ) : null}
            <Tooltip content="Read every module's health now (skips the cache)">
              <IconButton aria-label="Refresh now" loading={fresh.isFetching} onClick={() => void fresh.refetch()}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
          </div>
        }
      />
      {q.isPending ? (
        <PageSkeleton tiles={5} />
      ) : q.isError && !data ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : data ? (
        <OverviewBody data={data} />
      ) : null}
    </PageContainer>
  )
}

function OverviewBody({ data }: { data: Overview }) {
  const attention = data.modules.filter((m) => m.status !== 'ok' || m.killed_global || m.killed_tenants > 0 || m.jobs_dead > 0 || m.dead_letters > 0)
  const valueBdt = data.orders_today.value_minor.BDT ?? 0
  const otherCurrencies = Object.entries(data.orders_today.value_minor).filter(([c]) => c !== 'BDT')
  const jobsBad = data.jobs.failed + data.jobs.dead
  return (
    <div className="flex flex-col gap-8">
      <DependencyRail data={data} />

      <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        <StatTile
          label="Tenants"
          value={count(data.tenants.active ?? 0)}
          hint="active"
          className="col-span-2 md:col-span-1"
        />
        <StatTile
          label="Orders today"
          value={count(data.orders_today.count)}
          hint={
            <span title="Asia/Dhaka day, counted from sales.order.created">
              <Money minor={valueBdt} currency="BDT" fraction="auto" />
              {otherCurrencies.length ? ` +${otherCurrencies.length}` : ''}
            </span>
          }
        />
        <StatTile label="Events per minute" value={rate(data.events.per_minute)} hint={`last ${data.events.window_minutes} min`} />
        <StatTile
          label="Outbox lag"
          value={seconds(data.outbox.oldest_pending_seconds)}
          hint={`${count(data.outbox.pending)} pending`}
        />
        <StatTile label="Job failures" value={count(jobsBad)} hint={`${count(data.jobs.pending)} queued`} />
      </div>

      {data.billing ? <BillingTiles billing={data.billing} /> : null}

      <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_340px]">
        <section aria-labelledby="matrix-h" className="min-w-0">
          <SectionTitle
            id="matrix-h"
            description={attention.length ? `${plural(attention.length, 'module')} need a look.` : 'Every module reports healthy, with no kills, dead jobs or dead letters.'}
            aside={
              <Link to="/modules" className={buttonClass({ size: 'sm' })}>
                Manage modules
              </Link>
            }
          >
            Module health
          </SectionTitle>
          <HealthMatrix rows={data.modules} maintenanceActive={data.maintenance.active} />
        </section>

        <aside className="grid min-w-0 content-start gap-8 md:grid-cols-2 xl:grid-cols-1">
          <OpenIncidents counts={data.open_incidents} />
          <BangladeshRails />
          <KillSwitches total={data.kill_switches} />
          <TenantsCard data={data} />
          <Integrations data={data} />
        </aside>
      </div>
    </div>
  )
}

/** Platform billing (ADR-0021 Flow A): who pays owletly, who is being chased, and monthly recurring revenue per currency. */
function BillingTiles({ billing }: { billing: BillingOverview }) {
  const b = billingTiles(billing)
  return (
    <section aria-labelledby="billing-h">
      <SectionTitle
        id="billing-h"
        description={
          b.complete
            ? 'Subscriptions by status. MRR counts paid-up and dunning subscriptions, yearly prices divided by 12.'
            : `Partial: billing could not be read for every tenant${b.scanned ? ` (${count(b.scanned)} scanned)` : ''}.`
        }
        aside={
          <Link to="/modules/billing" className={buttonClass({ variant: 'link', size: 'sm' })}>
            Billing module
          </Link>
        }
      >
        Billing
      </SectionTitle>
      <div className="grid grid-cols-2 gap-3 xl:grid-cols-4">
        <StatTile label="Paying" value={count(b.active)} hint={b.trialing ? `${count(b.trialing)} in trial` : 'active'} />
        <StatTile
          label="Past due"
          value={<span className={b.pastDue ? 'text-degraded' : undefined}>{count(b.pastDue)}</span>}
          hint={b.grace ? `${count(b.grace)} in grace` : 'being reminded'}
        />
        <StatTile label="Suspended" value={<span className={b.suspended ? 'text-down' : undefined}>{count(b.suspended)}</span>} hint="for non-payment" />
        <StatTile
          label="MRR"
          value={
            b.mrr.length ? (
              <span className="flex flex-col">
                {b.mrr.map(([cur, minor], i) => (
                  <Money key={cur} minor={minor} currency={cur} fraction="auto" className={i ? 'text-base font-medium text-fg-muted' : undefined} />
                ))}
              </span>
            ) : (
              <Money minor={0} currency="BDT" fraction="auto" />
            )
          }
          hint={b.mrr.length > 1 ? 'per currency, not converted' : 'per month'}
        />
      </div>
    </section>
  )
}

function DependencyRail({ data }: { data: Overview }) {
  const comps = data.system.components
  const names = ['postgres', 'nats', 'redis', 'brain', ...Object.keys(comps).filter((k) => !(k in COMPONENT_LABEL))]
  return (
    <section aria-label="Platform dependencies" className="overflow-hidden rounded-lg border border-line bg-line">
      <ul className="grid gap-px sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-[repeat(4,minmax(0,1fr))_minmax(0,1.2fr)]">
        {names
          .filter((n) => comps[n])
          .map((n) => {
            const c = comps[n]
            return (
              <li key={n} className="flex min-w-0 items-start justify-between gap-3 bg-surface px-4 py-3">
                <div className="min-w-0">
                  <p className="text-sm font-medium text-fg">{COMPONENT_LABEL[n]?.name ?? n}</p>
                  <p className="mt-0.5 text-xs text-fg-subtle">
                    {c?.critical ? 'Critical' : 'Optional'}
                    {c && c.status !== 'disabled' ? `, ${c.latency_ms} ms` : ''}
                  </p>
                  {c?.error ? <p className="mt-1 break-words text-xs text-down">{c.error}</p> : null}
                </div>
                <ComponentPill c={c} />
              </li>
            )
          })}
        <li className="flex min-w-0 flex-col justify-center gap-1 bg-surface px-4 py-3 text-xs text-fg-muted sm:col-span-2 lg:col-span-4 xl:col-span-1">
          <p>
            <span className="text-fg-subtle">owletly API</span> <span className="font-mono text-fg">{data.system.info.version}</span>, up {seconds(data.system.uptime_seconds)}
          </p>
          <p>
            <span className="text-fg-subtle">Event relay</span> {data.outbox.mode}
          </p>
          <p>
            <span className="text-fg-subtle">Integrations</span> {data.integrations.mode}
          </p>
        </li>
      </ul>
    </section>
  )
}

function HealthMatrix({ rows, maintenanceActive }: { rows: ModuleHealthRow[]; maintenanceActive: boolean }) {
  const navigate = useNavigate()
  const columns: Column<ModuleHealthRow>[] = [
    {
      id: 'module',
      header: 'Module',
      accessor: (r) => r.name,
      sortable: true,
      cell: (r) => <ModuleName id={r.id} name={r.name} />,
    },
    {
      id: 'health',
      header: 'Health',
      accessor: (r) => (r.killed_global ? 0 : r.status === 'down' ? 1 : r.status === 'degraded' ? 2 : 3),
      sortable: true,
      cell: (r) => <ModuleHealthPill status={r.status} killed={r.killed_global} />,
    },
    {
      id: 'tenants',
      header: 'Tenants on',
      align: 'right',
      accessor: (r) => r.enabled_tenants,
      sortable: true,
      cell: (r) => (
        <span className="tabular-nums">
          {count(r.enabled_tenants)}
          <span className="text-fg-subtle"> / {count(r.enabled_tenants + r.disabled_tenants)}</span>
        </span>
      ),
    },
    {
      id: 'kills',
      header: 'Kill switch',
      hideOnMobile: true,
      accessor: (r) => (r.killed_global ? 1000 : r.killed_tenants),
      sortable: true,
      cell: (r) =>
        r.killed_global ? (
          <Badge tone="down" icon={<OctagonX />}>
            All tenants
          </Badge>
        ) : r.killed_tenants ? (
          <Badge tone="degraded" icon={<OctagonX />}>
            {plural(r.killed_tenants, 'tenant')}
          </Badge>
        ) : (
          <span className="text-fg-faint">None</span>
        ),
    },
    {
      id: 'jobs',
      header: 'Jobs',
      align: 'right',
      hideOnMobile: true,
      accessor: (r) => r.jobs_dead * 1e6 + r.jobs_failed * 1e3 + r.jobs_pending,
      sortable: true,
      cell: (r) => (
        <span className="inline-flex flex-wrap items-center justify-end gap-1.5 tabular-nums">
          {r.jobs_dead ? <Badge tone="down">{count(r.jobs_dead)} dead</Badge> : null}
          {r.jobs_failed ? <Badge tone="degraded">{count(r.jobs_failed)} failing</Badge> : null}
          <span className="text-fg-muted">{count(r.jobs_pending)} queued</span>
        </span>
      ),
    },
    {
      id: 'dead_letters',
      header: 'Dead letters',
      align: 'right',
      hideOnMobile: true,
      accessor: (r) => r.dead_letters,
      sortable: true,
      cell: (r) => <span className={cn('tabular-nums', r.dead_letters ? 'font-medium text-down' : 'text-fg-muted')}>{count(r.dead_letters)}</span>,
    },
    {
      id: 'maintenance',
      header: <span title="What this module does while maintenance mode is on: exempt modules keep serving, the rest answer 503">Maintenance</span>,
      hideOnMobile: true,
      accessor: (r) => (r.maintenance_exempt ? 1 : 0),
      cell: (r) =>
        r.maintenance_exempt ? (
          <span className="text-fg-muted">Exempt</span>
        ) : maintenanceActive ? (
          <Badge tone="degraded">Paused</Badge>
        ) : (
          <span className="text-fg-subtle">Pauses</span>
        ),
    },
  ]
  return (
    <div className="overflow-x-auto rounded-lg border border-line bg-surface owletly-scroll">
      <DataTable
        columns={columns}
        rows={rows}
        getRowId={(r) => r.id}
        density="compact"
        caption="Health of every registered module"
        onRowClick={(r) => navigate(`/modules/${r.id}`)}
        defaultSort={{ id: 'health', dir: 'asc' }}
      />
    </div>
  )
}

function OpenIncidents({ counts }: { counts: Record<string, number> }) {
  const params = { status: 'open' as const, limit: 5 }
  const q = useOwletlyQuery(opsKeys.incidents(params), (c, { signal }) => ops.listIncidents(c, params, { signal }), { refetchInterval: 30_000 })
  const total = counts.total ?? 0
  return (
    <section aria-labelledby="inc-h">
      <SectionTitle
        id="inc-h"
        aside={
          <Link to="/incidents" className={buttonClass({ variant: 'link', size: 'sm' })}>
            All incidents
          </Link>
        }
      >
        Open incidents
      </SectionTitle>
      <div className="rounded-lg border border-line bg-surface">
        {q.isError ? (
          <ProblemNotice error={q.error} compact className="m-3" />
        ) : total === 0 ? (
          <p className="flex items-center gap-2 px-4 py-3.5 text-sm text-fg-muted">
            <Siren className="size-4 text-fg-subtle" aria-hidden="true" />
            No open incidents.
          </p>
        ) : (
          <ul className="divide-y divide-line">
            {(q.data?.data ?? []).map((i) => (
              <li key={i.id}>
                <Link to={`/incidents/${i.code}`} className="block px-4 py-3 outline-none hover:bg-fg/3 focus-visible:bg-fg/4">
                  <div className="flex items-center gap-2">
                    <SeverityBadge severity={i.severity} />
                    <IncidentStatusBadge status={i.status} draft={i.draft} />
                    <span className="ml-auto font-mono text-2xs text-fg-subtle">{i.code}</span>
                  </div>
                  <p className="mt-1.5 line-clamp-2 text-sm text-fg">{i.title}</p>
                  <p className="mt-0.5 text-xs text-fg-subtle">
                    {i.module_id ? `${i.module_id}, ` : ''}opened <DateTime value={i.opened_at} format="relative" />
                  </p>
                </Link>
              </li>
            ))}
            {total > (q.data?.data.length ?? 0) && q.data ? <li className="px-4 py-2.5 text-xs text-fg-subtle">{count(total - q.data.data.length)} more open</li> : null}
          </ul>
        )}
      </div>
    </section>
  )
}

/** The Bangladesh contingency (D-585 / D-586) in one line: dormant, or what is engaged, with the way to the panel. */
function BangladeshRails() {
  const can = useCan()
  const allowed = can('ops.flag.read')
  const q = useOwletlyQuery(opsKeys.paymentsContingency(null), (c, { signal }) => ops.paymentsContingency(c, undefined, { signal }), { enabled: allowed, refetchInterval: 60_000, retry: false })
  if (!allowed) return null
  const s = q.data ? engagedSummary(q.data) : null
  return (
    <section aria-labelledby="bd-h">
      <SectionTitle
        id="bd-h"
        aside={
          <Link to="/payments/contingency" className={buttonClass({ variant: 'link', size: 'sm' })}>
            Contingency panel
          </Link>
        }
      >
        Bangladesh rails
      </SectionTitle>
      <div className={cn('rounded-lg border bg-surface px-4 py-3.5', !s || s.dormant ? 'border-line' : s.tone === 'down' ? 'border-down/40' : 'border-accent/50')}>
        {q.isError ? (
          <ProblemNotice error={q.error} compact />
        ) : !s ? (
          <p className="text-sm text-fg-subtle">Reading the switches…</p>
        ) : (
          <p className="flex items-start gap-2 text-sm text-fg-muted">
            <Route className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>
              {s.dormant ? 'bKash and Nagad on both sides; the card contingency is dormant.' : s.text}
              {q.data?.counsel.blocked ? ' Counsel has not cleared the card for subscriptions in live mode.' : ''}
            </span>
          </p>
        )}
      </div>
    </section>
  )
}

function KillSwitches({ total }: { total: number }) {
  const q = useOwletlyQuery(opsKeys.killSwitches(), (c, { signal }) => ops.listKillSwitches(c, { signal }), { enabled: total > 0, refetchInterval: 30_000 })
  const { byId } = useTenantLookup()
  return (
    <section aria-labelledby="ks-h">
      <SectionTitle id="ks-h">Kill switches</SectionTitle>
      <div className={cn('rounded-lg border bg-surface', total ? 'border-down/40' : 'border-line')}>
        {total === 0 ? (
          <p className="px-4 py-3.5 text-sm text-fg-muted">None engaged. Every enabled module is serving.</p>
        ) : (
          <ul className="divide-y divide-line">
            {(q.data?.data ?? []).map((k) => (
              <li key={k.id} className="px-4 py-3">
                <div className="flex items-center justify-between gap-2">
                  <ModuleName id={k.module_id} to={`/modules/${k.module_id}?tab=kill-switch`} />
                  <span className="text-xs">
                    <TenantRef id={k.tenant_id} byId={byId} />
                  </span>
                </div>
                <p className="mt-1 line-clamp-2 text-sm text-fg-muted">{k.reason}</p>
                <p className="mt-0.5 text-xs text-fg-subtle">
                  {k.engaged_by}, <DateTime value={k.engaged_at} format="relative" />
                </p>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}

function TenantsCard({ data }: { data: Overview }) {
  const t = data.tenants
  return (
    <section aria-labelledby="ten-h">
      <SectionTitle
        id="ten-h"
        aside={
          <Link to="/tenants" className={buttonClass({ variant: 'link', size: 'sm' })}>
            All tenants
          </Link>
        }
      >
        Tenants
      </SectionTitle>
      <div className="flex flex-col gap-4 rounded-lg border border-line bg-surface p-4">
        <ProportionBar
          label="Tenants by status"
          parts={[
            { key: 'active', label: 'Active', value: t.active ?? 0, className: 'bg-ok' },
            { key: 'suspended', label: 'Suspended', value: t.suspended ?? 0, className: 'bg-down' },
            { key: 'archived', label: 'Archived', value: t.archived ?? 0, className: 'bg-fg-faint' },
          ]}
        />
        {data.orders_today.by_tenant.length ? (
          <div>
            <p className="mb-1.5 text-xs text-fg-subtle">Orders today by tenant</p>
            <ul className="flex flex-col gap-1 text-sm">
              {data.orders_today.by_tenant.slice(0, 5).map((r) => (
                <li key={r.tenant_id} className="flex items-baseline justify-between gap-3">
                  <Link to={`/tenants/${r.tenant_id}`} className="truncate text-fg-muted hover:text-fg hover:underline">
                    {r.name}
                  </Link>
                  <span className="tabular-nums text-fg">{count(r.count)}</span>
                </li>
              ))}
            </ul>
          </div>
        ) : null}
      </div>
    </section>
  )
}

function Integrations({ data }: { data: Overview }) {
  const i = data.integrations
  return (
    <section aria-labelledby="int-h">
      <SectionTitle
        id="int-h"
        aside={
          <Link to="/system#integrations" className={buttonClass({ variant: 'link', size: 'sm' })}>
            Per tenant
          </Link>
        }
      >
        Integrations
      </SectionTitle>
      <div className="rounded-lg border border-line bg-surface p-4">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone={i.simulated ? 'info' : 'ok'}>{i.simulated ? 'Simulator mode' : 'Live mode'}</Badge>
          <Badge tone={i.brain_configured ? 'ok' : 'degraded'}>{i.brain_configured ? 'AI service (owletly-brain) configured' : 'AI service (owletly-brain) not configured'}</Badge>
        </div>
        <p className="mt-2 text-xs text-fg-subtle">
          {i.simulated ? 'Couriers, wallets, channels and calls answer from built-in simulators. No real parcel, payment or message leaves owletly.' : 'Providers with credentials talk to the real APIs.'}
        </p>
        <dl className="mt-3 flex flex-col gap-1.5 text-sm">
          {i.kinds.map((k) => (
            <div key={k.kind} className="grid grid-cols-[88px_1fr] gap-3">
              <dt className="capitalize text-fg-subtle">{k.kind}</dt>
              <dd className="min-w-0 text-fg-muted">{k.adapters.filter((a) => a !== 'simulator').join(', ') || 'simulator only'}</dd>
            </div>
          ))}
        </dl>
      </div>
    </section>
  )
}
