import { useEffect, useMemo, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Construction, Search } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type IntegrationsView, type MaintenanceInput, type MaintenanceView } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DataTable, DateTime, Field, Input, KeyValue, PageContainer, PageHeader, Skeleton, StatusPill, Switch, Textarea, useToast, type Column, type HealthStatus } from '@owletly/ui'
import { AuditTrail } from '../components/AuditTrail'
import { ModuleName } from '../components/ModuleName'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../components/QueryState'
import { NO_PERMISSION, useCan } from '../lib/access'
import { paymentCell } from '../lib/billing'
import { count, seconds } from '../lib/format'
import { COMPONENT_LABEL, ComponentPill } from '../lib/status'
import { AIDeploymentCard } from './system/AIDeploymentCard'
import { PlatformCredentialsPanel } from './system/PlatformCredentialsPanel'
import { TrainingExportCard } from './system/TrainingExportCard'

/** Versions, uptime, dependencies, the AI deployment, maintenance mode, ports, metrics, platform credential presence and integration modes. */
export function SystemPage() {
  const q = useOwletlyQuery(opsKeys.system(), (c, { signal }) => ops.system(c, { signal }), { refetchInterval: 15_000 })
  const { hash } = useLocation()
  useEffect(() => {
    if (!hash || !q.data) return
    requestAnimationFrame(() => document.getElementById(hash.slice(1))?.scrollIntoView({ block: 'start' }))
  }, [hash, q.data])
  const s = q.data

  return (
    <PageContainer width="wide">
      <PageHeader
        title="System"
        description="What is running, how long it has been up, and the platform switches that affect every tenant."
        meta={s ? <StatusPill status={s.status as HealthStatus} label={s.status === 'ok' ? 'All critical dependencies healthy' : undefined} /> : null}
      />
      {q.isPending ? (
        <PageSkeleton />
      ) : !s ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <div className="flex flex-col gap-8">
          <div className="grid gap-4 lg:grid-cols-2">
            <Card>
              <CardHeader title="Owletly API" description="This replica of owletly-core." />
              <CardBody>
                <KeyValue
                  items={[
                    { label: 'Version', value: s.info.version, mono: true, copy: s.info.version },
                    { label: 'Environment', value: s.info.env },
                    { label: 'Role', value: s.info.role },
                    { label: 'Go', value: s.info.go_version, mono: true },
                    { label: 'Started', value: <DateTime value={s.info.started_at} format="datetime" /> },
                    { label: 'Uptime', value: seconds(s.uptime_seconds) },
                    { label: 'Event relay', value: s.relay_mode ?? null },
                    { label: 'Integrations', value: s.integrations_mode ? <Badge tone={s.integrations_mode === 'live' ? 'ok' : 'info'}>{s.integrations_mode}</Badge> : null },
                    { label: 'Knowledge base', value: s.kb_available ? 'Mounted' : <Badge tone="degraded">Not mounted (OWLETLY_KB_DIR)</Badge> },
                    { label: 'Modules', value: s.modules ? `${count(s.modules.length)} registered` : null },
                  ]}
                />
              </CardBody>
            </Card>
            <Card>
              <CardHeader title="Dependencies" description="Critical ones take the platform down when they fail." />
              <ul className="divide-y divide-line border-t border-line">
                {Object.entries(s.components).map(([name, c]) => (
                  <li key={name} className="flex items-start justify-between gap-4 px-5 py-3">
                    <div className="min-w-0">
                      <p className="text-sm font-medium text-fg">
                        {COMPONENT_LABEL[name]?.name ?? name} {c.critical ? <Badge className="ml-1">Critical</Badge> : null}
                      </p>
                      <p className="mt-0.5 text-xs text-fg-subtle">{COMPONENT_LABEL[name]?.role ?? 'Platform dependency'}</p>
                      {c.error ? <p className="mt-1 break-words font-mono text-2xs text-down">{c.error}</p> : null}
                    </div>
                    <div className="flex shrink-0 flex-col items-end gap-1">
                      <ComponentPill c={c} />
                      {c.status !== 'disabled' ? <span className="text-xs tabular-nums text-fg-subtle">{c.latency_ms} ms</span> : null}
                    </div>
                  </li>
                ))}
              </ul>
            </Card>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <AIDeploymentCard ai={s.ai} />
          </div>

          <Maintenance initial={s.maintenance} />

          <div className="grid gap-8 lg:grid-cols-2">
            <section aria-labelledby="ports-h" className="min-w-0">
              <SectionTitle id="ports-h" description="Cross-module contracts and the module that provides each.">
                Ports
              </SectionTitle>
              <div className="overflow-hidden rounded-lg border border-line bg-surface">
                <DataTable
                  columns={[
                    { id: 'port', header: 'Port', cell: (p) => <span className="font-mono text-xs text-fg">{p.port}</span> },
                    {
                      id: 'provider',
                      header: 'Provided by',
                      cell: (p) =>
                        // The registry records "replace" (or nothing) when a port was swapped at startup rather than
                        // provided by a module, e.g. ops decorating identity's authenticator for maintenance mode.
                        !p.provider || p.provider === 'replace' ? (
                          <span className="text-fg-muted" title={`Registry provider: ${p.provider || 'none'}`}>
                            Replaced at startup, provider not recorded
                          </span>
                        ) : (
                          <ModuleName id={p.provider} to={`/modules/${p.provider}`} showId={false} />
                        ),
                    },
                  ]}
                  rows={s.ports ?? []}
                  getRowId={(p) => p.port}
                  density="compact"
                  empty="No ports registered."
                  caption="Ports"
                />
              </div>
            </section>
            <MetricsSummary />
          </div>

          <PlatformCredentialsPanel />

          <TrainingExportCard />

          <IntegrationModes />
        </div>
      )}
    </PageContainer>
  )
}

/** datetime-local (Asia/Dhaka wall time) ⇄ RFC 3339. */
function untilToLocal(until: string): string {
  if (!until) return ''
  const d = new Date(until)
  if (Number.isNaN(d.getTime())) return ''
  const dhaka = new Date(d.getTime() + 6 * 3600_000)
  return dhaka.toISOString().slice(0, 16)
}
function localToUntil(local: string): string {
  return local ? `${local}:00+06:00` : ''
}

function Maintenance({ initial }: { initial: MaintenanceView | undefined }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const can = useCan()
  const manage = can('ops.maintenance.manage')
  const q = useOwletlyQuery(opsKeys.maintenance(), (c, { signal }) => ops.getMaintenance(c, { signal }), { initialData: initial, refetchInterval: 15_000 })
  const m = q.data
  const [form, setForm] = useState(() => ({ enabled: m?.enabled ?? false, message: m?.message ?? '', until: untilToLocal(m?.until ?? ''), retry: String(m?.retry_after_seconds ?? 300) }))
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [reason, setReason] = useState('')
  const [synced, setSynced] = useState(m)
  if (m && m !== synced && !confirmOpen) {
    setSynced(m)
    setForm({ enabled: m.enabled, message: m.message, until: untilToLocal(m.until), retry: String(m.retry_after_seconds) })
  }
  const save = useOwletlyMutation((c, input: MaintenanceInput) => ops.setMaintenance(c, input), {
    onSuccess: (next) => {
      qc.setQueryData(opsKeys.maintenance(), next)
      void qc.invalidateQueries({ queryKey: opsKeys.system() })
      void qc.invalidateQueries({ queryKey: opsKeys.overview() })
      void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
    },
  })
  const fe = save.error instanceof ProblemError ? save.error.fieldErrors() : {}
  const retry = Number(form.retry)
  const dirty = m && (form.enabled !== m.enabled || form.message !== m.message || localToUntil(form.until) !== (m.until ? localToUntil(untilToLocal(m.until)) : '') || retry !== m.retry_after_seconds)
  const switchingOn = Boolean(m && form.enabled && !m.enabled)

  return (
    <section id="maintenance" aria-labelledby="maint-h" className="scroll-mt-20">
      <SectionTitle id="maint-h" description="Puts every merchant-facing request in a 503 with your message. Operators and sign-in keep working.">
        Maintenance mode
      </SectionTitle>
      <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_360px]">
        <Card className={m?.active ? 'border-degraded/50' : undefined}>
          <CardBody className="flex flex-col gap-5">
            {!m ? (
              <Skeleton className="h-40" />
            ) : (
              <>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex items-center gap-3">
                    {m.active ? <Badge tone="degraded" icon={<Construction />}>On now</Badge> : m.enabled ? <Badge>Window ended</Badge> : <Badge tone="ok">Off</Badge>}
                    <span className="text-sm text-fg-muted">
                      {m.active ? (m.until ? <>Ends <DateTime value={m.until} format="datetime" /></> : 'Until someone switches it off') : 'Merchants are being served normally.'}
                    </span>
                  </div>
                  <label className="flex items-center gap-2 text-sm font-medium text-fg">
                    <Switch checked={form.enabled} disabled={!manage} tone="ok" aria-label="Maintenance mode" onCheckedChange={(v) => setForm((f) => ({ ...f, enabled: v }))} />
                    {form.enabled ? 'On' : 'Off'}
                  </label>
                </div>
                <Field label="Message merchants see" error={fe.message ?? fe.maintenance_message} help="The detail of the 503. Say what is happening and when it ends.">
                  <Textarea rows={2} maxLength={500} value={form.message} disabled={!manage} onChange={(e) => setForm((f) => ({ ...f, message: e.target.value }))} />
                </Field>
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Ends at (Asia/Dhaka)" help="Leave empty to keep it on until switched off." error={fe.until ?? fe.maintenance_until}>
                    <Input type="datetime-local" value={form.until} disabled={!manage} onChange={(e) => setForm((f) => ({ ...f, until: e.target.value }))} />
                  </Field>
                  <Field label="Retry after (seconds)" help="Sent to clients so they back off." error={fe.retry_after_seconds ?? fe.maintenance_retry_after_seconds ?? (Number.isNaN(retry) || retry < 0 || retry > 86400 ? '0 to 86400' : undefined)}>
                    <Input type="number" min={0} max={86400} value={form.retry} disabled={!manage} onChange={(e) => setForm((f) => ({ ...f, retry: e.target.value }))} />
                  </Field>
                </div>
                {!m.guard_wired ? (
                  <p className="rounded-md bg-degraded/10 px-3 py-2 text-xs text-fg">
                    Only authenticated <span className="font-mono">/v1</span> requests honour maintenance on this build: the platform router does not call the ops guard yet, so public checkout pages keep serving.
                  </p>
                ) : null}
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="text-xs text-fg-subtle">
                    Keeps serving: {m.exempt_modules.join(', ')}
                    {m.allow_platform_admins ? ', platform admins' : ''}
                    {m.block_hooks ? '' : ', webhooks'}
                    {m.allowed_tenant_ids.length ? `, ${m.allowed_tenant_ids.length} allow-listed tenants` : ''}.{' '}
                    <Link to="/modules/ops?tab=settings" className="underline underline-offset-2 hover:text-fg">
                      Change exemptions
                    </Link>
                  </p>
                  <Button
                    variant={switchingOn ? 'danger' : 'primary'}
                    disabled={!manage || !dirty || Number.isNaN(retry) || retry < 0 || retry > 86400}
                    title={manage ? undefined : NO_PERMISSION}
                    onClick={() => {
                      setReason('')
                      setConfirmOpen(true)
                    }}
                  >
                    {switchingOn ? 'Turn on maintenance' : m.enabled && !form.enabled ? 'Turn off maintenance' : 'Save maintenance'}
                  </Button>
                </div>
                {save.error && !Object.keys(fe).length ? <ProblemNotice error={save.error} compact /> : null}
              </>
            )}
          </CardBody>
        </Card>
        <AuditTrail title="Maintenance and ops settings history" filter={{ resource: 'platform.module_settings', resource_id: 'ops:global' }} />
      </div>
      <ConfirmDialog
        open={confirmOpen}
        onClose={() => setConfirmOpen(false)}
        tone={switchingOn ? 'danger' : 'default'}
        title={switchingOn ? 'Put Owletly into maintenance?' : form.enabled ? 'Update maintenance?' : 'End maintenance?'}
        description={
          switchingOn
            ? 'Every merchant console and API request answers 503 with your message until it ends. Shoppers in chat get no replies from the agent.'
            : form.enabled
              ? 'The new message and window apply immediately.'
              : 'Merchants are served normally again within seconds.'
        }
        requireText={switchingOn ? 'maintenance' : undefined}
        confirmLabel={switchingOn ? 'Turn on maintenance' : form.enabled ? 'Save maintenance' : 'Turn off maintenance'}
        onConfirm={async () => {
          await save.mutateAsync({ enabled: form.enabled, message: form.message.trim(), until: localToUntil(form.until), retry_after_seconds: retry, reason: reason.trim() || undefined })
          toast({ tone: form.enabled ? 'degraded' : 'ok', title: form.enabled ? 'Maintenance is on' : 'Maintenance is off' })
        }}
      >
        <Field label="Reason" help="Recorded in the audit log.">
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Database upgrade, approved in INC-0004" />
        </Field>
      </ConfirmDialog>
    </section>
  )
}

function MetricsSummary() {
  const q = useOwletlyQuery(opsKeys.metrics(), (c, { signal }) => ops.metricsSummary(c, undefined, { signal }), { refetchInterval: 30_000 })
  const [needle, setNeedle] = useState('')
  const rows = useMemo(() => {
    const n = needle.trim().toLowerCase()
    return Object.entries(q.data?.totals ?? {})
      .filter(([k]) => !/_(sum|bucket)$/.test(k) && (!n || k.includes(n)))
      .map(([name, value]) => ({ name, value }))
      .sort((a, b) => a.name.localeCompare(b.name))
  }, [q.data, needle])
  const columns: Column<{ name: string; value: number }>[] = [
    { id: 'name', header: 'Metric', cell: (r) => <span className="font-mono text-xs text-fg">{r.name}</span> },
    { id: 'value', header: 'Total', align: 'right', cell: (r) => <span className="tabular-nums text-fg">{Number.isInteger(r.value) ? count(r.value) : r.value.toFixed(3)}</span> },
  ]
  return (
    <section aria-labelledby="metrics-h" className="min-w-0">
      <SectionTitle
        id="metrics-h"
        description="Counters on this replica since it started, summed over labels."
        aside={<Input aria-label="Filter metrics" size="sm" placeholder="shield_" value={needle} onChange={(e) => setNeedle(e.target.value)} leading={<Search className="size-4" />} className="w-full sm:w-44" />}
      >
        Metrics
      </SectionTitle>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} compact className="mb-3" /> : null}
      <div className="max-h-[420px] overflow-auto rounded-lg border border-line bg-surface owletly-scroll">
        <DataTable columns={columns} rows={rows} getRowId={(r) => r.name} loading={q.isPending} density="compact" stickyHeader empty={needle ? `No metric contains “${needle}”.` : 'No samples yet.'} caption="Metric totals" />
      </div>
    </section>
  )
}

type IntegrationRow = NonNullable<IntegrationsView['tenants']>[number]

function IntegrationModes() {
  const q = useOwletlyQuery(opsKeys.integrations(), (c, { signal }) => ops.integrations(c, { limit: 50 }, { signal }), { staleTime: 30_000 })
  const v = q.data
  const keys = useMemo(() => [...new Set((v?.tenants ?? []).flatMap((t) => Object.keys(t.providers)))].sort(), [v])
  const payKeys = useMemo(() => [...new Set((v?.tenants ?? []).flatMap((t) => Object.keys(t.payments ?? {})))].sort(), [v])
  const columns: Column<IntegrationRow>[] = [
    {
      id: 'tenant',
      header: 'Tenant',
      cell: (t) => (
        <Link to={`/tenants/${t.tenant_id}`} className="hover:underline">
          <span className="font-medium text-fg">{t.name}</span>
        </Link>
      ),
    },
    // Payments (ADR-0021 Flow B): can this tenant's shoppers pay with the provider right now, and if not, why.
    ...payKeys.map<Column<IntegrationRow>>((k) => ({
      id: `pay:${k}`,
      header: (
        <span className="whitespace-nowrap">
          Pay by <span className="font-mono text-2xs">{k}</span>
        </span>
      ),
      cell: (t) => {
        const c = paymentCell(t.payments?.[k])
        return c ? <Badge tone={c.tone}>{c.label}</Badge> : <span className="text-fg-faint">—</span>
      },
    })),
    ...keys.map<Column<IntegrationRow>>((k) => ({
      id: k,
      header: <span className="font-mono text-2xs">{k}</span>,
      hideOnMobile: true,
      cell: (t) => {
        const mode = t.providers[k]
        return mode ? <Badge tone={mode === 'live' ? 'ok' : mode === 'simulator' ? 'info' : 'neutral'}>{mode.replace(/_/g, ' ')}</Badge> : <span className="text-fg-faint">—</span>
      },
    })),
  ]
  return (
    <section id="integrations" aria-labelledby="integ-h" className="scroll-mt-20">
      <SectionTitle
        id="integ-h"
        description="Which provider each tenant talks to, and whether its shoppers can pay online with each payment provider (the country pack decides which are offered). Simulator means nothing leaves Owletly; credentials are never shown, only whether they are set (open a tenant to see them)."
      >
        Integration modes
      </SectionTitle>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} className="mb-3" /> : null}
      {v ? (
        <div className="mb-3 flex flex-wrap gap-2">
          <Badge tone={v.simulated ? 'info' : 'ok'}>{v.simulated ? 'Platform in simulator mode' : 'Platform in live mode'}</Badge>
          <Badge tone={v.brain_configured ? 'ok' : 'degraded'}>{v.brain_configured ? 'AI service (owletly-brain) configured' : 'AI service (owletly-brain) not configured'}</Badge>
        </div>
      ) : null}
      <div className="overflow-x-auto rounded-lg border border-line bg-surface owletly-scroll">
        <DataTable columns={columns} rows={v?.tenants ?? []} getRowId={(t) => t.tenant_id} loading={q.isPending} density="compact" empty="No tenants." caption="Integration modes per tenant" />
      </div>
    </section>
  )
}
