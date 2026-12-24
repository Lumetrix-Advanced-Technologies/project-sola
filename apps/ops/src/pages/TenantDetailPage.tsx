import { useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ChevronLeft, OctagonX, Pause, Pencil, Play } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type TenantDetail, type TenantModule, type TenantStatus, type UpdateTenantInput } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DataTable,
  DateTime,
  Dialog,
  EmptyState,
  Field,
  Input,
  JsonViewer,
  KeyValue,
  Money,
  PageContainer,
  PageHeader,
  Select,
  StatTile,
  Textarea,
  Tooltip,
  buttonClass,
  useToast,
  type Column,
} from '@owletly/ui'
import { AuditTrail } from '../components/AuditTrail'
import { BarList } from '../components/BarList'
import { EnablementSwitch } from '../components/EnablementSwitch'
import { ModuleName } from '../components/ModuleName'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../components/QueryState'
import { RefreshRead } from '../components/RefreshRead'
import { useAuditedQuery } from '../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../lib/access'
import { count } from '../lib/format'
import { TenantStatusBadge, jobStatusLabel } from '../lib/status'
import { BillingPanel } from './tenant/BillingPanel'
import { TokensPanel } from './tenant/TokensPanel'
import { ConnectPanel } from './tenant/ConnectPanel'
import { PaymentProvidersCard } from './tenant/PaymentProvidersCard'
import { PosDayCard } from './tenant/PosDayCard'

const PLANS = ['trial', 'demo', 'starter', 'growth', 'scale', 'enterprise', 'internal']

/** One tenant: who it is, what it is doing, which modules it has, and the levers to change that. */
export function TenantDetailPage() {
  const { tid = '' } = useParams()
  const { reason } = useAccessReason()
  // Audited read (ops.tenant_data.viewed); the operator's stated reason goes with it. Read on opening, on another
  // reason and on Refresh, never on a timer (lib/audited.ts).
  const q = useAuditedQuery([...opsKeys.tenant(tid), reason], (c) => ops.getTenant(c, tid, { reason: reason || undefined }))

  if (q.isError && q.error instanceof ProblemError && (q.error.status === 404 || q.error.status === 400)) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title="No tenant with this id"
          description="It may have been deleted, or the link is incomplete."
          action={
            <Link to="/tenants" className={buttonClass({ variant: 'primary' })}>
              All tenants
            </Link>
          }
        />
      </PageContainer>
    )
  }

  return (
    <PageContainer width="wide">
      {q.isPending ? (
        <>
          <PageHeader title="Tenant" crumbs={<BackToTenants />} />
          <PageSkeleton tiles={4} />
        </>
      ) : q.isError || !q.data ? (
        <>
          <PageHeader title="Tenant" crumbs={<BackToTenants />} />
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        </>
      ) : (
        <TenantBody t={q.data} refresh={<RefreshRead onRefresh={() => q.refetch()} refreshing={q.isFetching} readAt={q.dataUpdatedAt} />} />
      )}
    </PageContainer>
  )
}

function BackToTenants() {
  return (
    <Link to="/tenants" className="inline-flex items-center gap-1 hover:text-fg">
      <ChevronLeft className="size-4" aria-hidden="true" />
      Tenants
    </Link>
  )
}

type StatusChange = { to: TenantStatus } | null

function TenantBody({ t, refresh }: { t: TenantDetail; refresh: ReactNode }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const can = useCan()
  const manage = can('ops.tenant.manage')
  const [change, setChange] = useState<StatusChange>(null)
  const [changeReason, setChangeReason] = useState('')
  const [editOpen, setEditOpen] = useState(false)
  const u = t.usage

  const update = useOwletlyMutation((c, input: UpdateTenantInput) => ops.updateTenant(c, t.id, input), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['ops', 'tenants'] })
      void qc.invalidateQueries({ queryKey: opsKeys.overview() })
      void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
    },
  })

  const moduleColumns: Column<TenantModule>[] = [
    { id: 'module', header: 'Module', cell: (r) => <ModuleName id={r.module_id} name={r.name} to={`/modules/${r.module_id}?tenant=${t.id}`} /> },
    { id: 'tier', header: 'Tier', hideOnMobile: true, cell: (r) => <span className="capitalize text-fg-muted">{r.tier}</span> },
    { id: 'deps', header: 'Needs', hideOnMobile: true, cell: (r) => <span className="font-mono text-2xs text-fg-subtle">{r.depends_on.join(', ') || '—'}</span> },
    {
      id: 'killed',
      header: 'Kill switch',
      cell: (r) =>
        r.killed ? (
          <Link to={`/modules/${r.module_id}?tab=kill-switch${r.killed_scope === 'tenant' ? `&tenant=${t.id}` : ''}`}>
            <Badge tone="down" icon={<OctagonX />}>
              {r.killed_scope === 'global' ? 'Killed for all' : 'Killed here'}
            </Badge>
          </Link>
        ) : (
          <span className="text-fg-faint">None</span>
        ),
    },
    {
      id: 'enabled',
      header: 'Enabled',
      align: 'right',
      cell: (r) => (
        <Tooltip content={r.tier === 'platform' ? 'Platform module: always on' : manage ? (r.enabled ? 'Turn off for this tenant' : 'Turn on for this tenant') : NO_PERMISSION}>
          <span>
            <EnablementSwitch tenantId={t.id} tenantName={t.name} moduleId={r.module_id} moduleName={r.name} enabled={r.enabled} disabled={!manage || r.tier === 'platform'} />
          </span>
        </Tooltip>
      ),
    },
  ]

  const statusActions =
    t.status === 'active'
      ? [{ to: 'suspended' as const, label: 'Suspend', icon: <Pause /> }]
      : t.status === 'suspended'
        ? [
            { to: 'active' as const, label: 'Reactivate', icon: <Play /> },
            { to: 'archived' as const, label: 'Archive', icon: <Archive /> },
          ]
        : [{ to: 'active' as const, label: 'Reactivate', icon: <Play /> }]

  const valueToday = Object.entries(u.order_value_today_minor)

  return (
    <>
      <PageHeader
        crumbs={<BackToTenants />}
        title={t.name}
        description={
          <>
            <span className="font-mono">{t.slug}</span>, joined <DateTime value={t.created_at} format="date" />
          </>
        }
        meta={
          <>
            <TenantStatusBadge status={t.status} />
            <Badge className="capitalize">{t.plan}</Badge>
            <Badge>
              {t.country}, {t.currency}
            </Badge>
            <Badge>{t.locale}</Badge>
            <span className="text-xs text-fg-subtle">{t.timezone}</span>
          </>
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {refresh}
            <Button icon={<Pencil />} disabled={!manage} title={manage ? undefined : NO_PERMISSION} onClick={() => setEditOpen(true)}>
              Edit details
            </Button>
            {statusActions.map((a) => (
              <Button
                key={a.to}
                variant={a.to === 'active' ? 'primary' : 'danger'}
                icon={a.icon}
                disabled={!manage}
                title={manage ? undefined : NO_PERMISSION}
                onClick={() => {
                  setChangeReason('')
                  setChange({ to: a.to })
                }}
              >
                {a.label}
              </Button>
            ))}
          </div>
        }
      />

      {t.status === 'suspended' ? (
        <p role="status" className="mb-6 rounded-lg border border-down/30 bg-down/8 px-4 py-3 text-sm text-fg">
          This tenant is suspended: every console and API request answers 403 <span className="font-mono text-xs">tenant_suspended</span>. Webhooks are still stored.
        </p>
      ) : null}

      <div className="mb-8 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile
          label="Orders today"
          value={count(u.orders_today)}
          hint={valueToday.length ? valueToday.map(([cur, v]) => <Money key={cur} minor={v} currency={cur} fraction="auto" />) : undefined}
        />
        <StatTile label="Orders, last 7 days" value={count(u.orders_7d)} />
        <StatTile label="Events, last 24 h" value={count(u.events_24h)} hint={u.last_activity_at ? <>latest <DateTime value={u.last_activity_at} format="relative" /></> : 'no activity'} />
        <StatTile label="Dead letters" value={count(u.dead_letters)} hint={`${count(u.open_incidents)} open incidents`} />
      </div>

      <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_380px]">
        <div className="flex min-w-0 flex-col gap-8">
          <section aria-labelledby="mods-h">
            <SectionTitle id="mods-h" description="Turning a module off answers 403 for this tenant; its data is kept. Dependencies are checked.">
              Modules
            </SectionTitle>
            <div className="overflow-hidden rounded-lg border border-line bg-surface">
              <DataTable columns={moduleColumns} rows={t.module_states} getRowId={(r) => r.module_id} density="compact" caption="Modules for this tenant" />
            </div>
          </section>

          <BillingPanel t={t} />

          <TokensPanel t={t} />

          <ConnectPanel t={t} />

          <PosDayCard t={t} />

          <section aria-labelledby="act-h" className="grid gap-4 md:grid-cols-2">
            <Card>
              <CardHeader title="Events by source" description="Last 24 hours." />
              <CardBody>
                <BarList label="Events in the last 24 hours by source module" items={Object.entries(u.events_by_source_24h).map(([k, v]) => ({ key: k, label: k, value: v }))} empty="No events in the last 24 hours." />
              </CardBody>
            </Card>
            <Card>
              <CardHeader title="Background jobs" description="This tenant's jobs by status." />
              <CardBody className="flex flex-col gap-4">
                <BarList label="Jobs by status" items={Object.entries(u.jobs).map(([k, v]) => ({ key: k, label: jobStatusLabel(k), value: v }))} empty="No jobs." />
                <Link to={`/jobs?tenant=${t.id}`} className="text-sm text-fg-muted underline underline-offset-2 hover:text-fg">
                  Open this tenant’s jobs
                </Link>
              </CardBody>
            </Card>
          </section>
        </div>

        <aside className="flex min-w-0 flex-col gap-4">
          {t.kill_switches.length ? (
            <Card className="border-down/40">
              <CardHeader title="Kill switches for this tenant" />
              <ul className="divide-y divide-line border-t border-line">
                {t.kill_switches.map((k) => (
                  <li key={k.id} className="px-5 py-3">
                    <ModuleName id={k.module_id} to={`/modules/${k.module_id}?tab=kill-switch&tenant=${t.id}`} />
                    <p className="mt-1 text-sm text-fg-muted">{k.reason}</p>
                    <p className="mt-0.5 text-xs text-fg-subtle">
                      {k.engaged_by}, <DateTime value={k.engaged_at} format="relative" />
                    </p>
                  </li>
                ))}
              </ul>
            </Card>
          ) : null}
          <PaymentProvidersCard t={t} />
          <Card>
            <CardHeader title="Overrides" description="Where this tenant differs from the platform defaults." />
            <CardBody className="flex flex-col gap-4">
              <div>
                <p className="mb-1.5 text-xs font-medium text-fg-subtle">Settings</p>
                {u.settings_overrides.length ? (
                  <div className="flex flex-wrap gap-2">
                    {u.settings_overrides.map((mid) => (
                      <ModuleName key={mid} id={mid} showId={false} to={`/modules/${mid}?tab=settings&tenant=${t.id}`} className="rounded-sm border border-line px-2 py-1 text-sm" />
                    ))}
                  </div>
                ) : (
                  <p className="text-sm text-fg-subtle">None</p>
                )}
              </div>
              <div>
                <p className="mb-1.5 text-xs font-medium text-fg-subtle">Flags</p>
                {Object.keys(u.flag_overrides).length ? (
                  <ul className="flex flex-col gap-1 text-sm">
                    {Object.entries(u.flag_overrides).map(([key, on]) => (
                      <li key={key} className="flex items-center justify-between gap-3">
                        <Link to={`/modules/${key.split('.')[0]}?tab=flags&tenant=${t.id}`} className="truncate font-mono text-xs text-fg hover:underline">
                          {key}
                        </Link>
                        <Badge tone={on ? 'ok' : 'neutral'}>{on ? 'On' : 'Off'}</Badge>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="text-sm text-fg-subtle">None</p>
                )}
              </div>
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Details" />
            <CardBody className="flex flex-col gap-4">
              <KeyValue
                items={[
                  { label: 'Tenant id', value: t.id, mono: true, copy: t.id },
                  { label: 'Audit entries, 30 days', value: count(u.audit_entries_30d) },
                  { label: 'Updated', value: <DateTime value={t.updated_at} format="datetime" /> },
                ]}
              />
              {t.metadata && Object.keys(t.metadata).length ? <JsonViewer value={t.metadata} expandDepth={1} maxHeight={220} /> : null}
            </CardBody>
          </Card>
          <AuditTrail
            title="Operator changes"
            // Status, details and module enablement (ops.tenant.*, ops.tenant_module.*); operator reads are left out.
            filter={{ tenant_id: t.id, action: 'ops.tenant' }}
            match={(e) => e.action !== 'ops.tenant_data.viewed'}
          />
          <Link to={`/audit?tenant_id=${t.id}`} className={buttonClass({ size: 'sm' })}>
            Everything in this tenant’s audit log
          </Link>
        </aside>
      </div>

      <ConfirmDialog
        open={change !== null}
        onClose={() => setChange(null)}
        tone={change?.to === 'active' ? 'default' : 'danger'}
        title={change?.to === 'suspended' ? `Suspend ${t.name}?` : change?.to === 'archived' ? `Archive ${t.name}?` : `Reactivate ${t.name}?`}
        description={
          change?.to === 'suspended'
            ? 'Every person and API key of this tenant gets 403 on every request until it is reactivated. Shoppers’ checkout links stop working. Data is kept.'
            : change?.to === 'archived'
              ? 'The tenant is closed. It stays readable here, but nobody can use it.'
              : 'Its team and integrations can use Owletly again immediately.'
        }
        requireText={change?.to === 'active' ? undefined : t.slug}
        confirmLabel={change?.to === 'suspended' ? 'Suspend tenant' : change?.to === 'archived' ? 'Archive tenant' : 'Reactivate tenant'}
        onConfirm={async () => {
          if (!change) return
          if (change.to !== 'active' && changeReason.trim().length < 3) throw new Error('Give a reason: it is recorded in the tenant’s audit log.')
          await update.mutateAsync({ status: change.to, reason: changeReason.trim() || undefined })
          await qc.invalidateQueries({ queryKey: opsKeys.tenant(t.id) })
          toast({ tone: change.to === 'active' ? 'ok' : 'down', title: change.to === 'active' ? `${t.name} reactivated` : change.to === 'suspended' ? `${t.name} suspended` : `${t.name} archived` })
        }}
      >
        <Field label="Reason" required={change?.to !== 'active'} help="Recorded in the tenant’s audit log.">
          <Textarea rows={2} value={changeReason} onChange={(e) => setChangeReason(e.target.value)} placeholder={change?.to === 'suspended' ? 'Chargeback dispute, billing hold' : undefined} />
        </Field>
      </ConfirmDialog>

      <EditTenantDialog
        open={editOpen}
        tenant={t}
        onClose={() => setEditOpen(false)}
        onSave={async (input) => {
          await update.mutateAsync(input)
          await qc.invalidateQueries({ queryKey: opsKeys.tenant(t.id) })
          toast({ tone: 'ok', title: 'Tenant details saved' })
        }}
      />
    </>
  )
}

function EditTenantDialog({ open, tenant, onClose, onSave }: { open: boolean; tenant: TenantDetail; onClose: () => void; onSave: (input: UpdateTenantInput) => Promise<void> }) {
  const [form, setForm] = useState({ name: tenant.name, plan: tenant.plan, timezone: tenant.timezone, locale: tenant.locale, reason: '' })
  const [error, setError] = useState<unknown>(null)
  const [saving, setSaving] = useState(false)
  const fe = error instanceof ProblemError ? error.fieldErrors() : {}
  const reset = () => {
    setForm({ name: tenant.name, plan: tenant.plan, timezone: tenant.timezone, locale: tenant.locale, reason: '' })
    setError(null)
  }
  const changed: UpdateTenantInput = {}
  if (form.name.trim() !== tenant.name) changed.name = form.name.trim()
  if (form.plan !== tenant.plan) changed.plan = form.plan
  if (form.timezone.trim() !== tenant.timezone) changed.timezone = form.timezone.trim()
  if (form.locale.trim() !== tenant.locale) changed.locale = form.locale.trim()
  const dirty = Object.keys(changed).length > 0
  return (
    <Dialog
      open={open}
      onClose={() => {
        reset()
        onClose()
      }}
      title="Edit tenant details"
      description="Changes apply immediately and are audited with before and after."
      footer={
        <>
          <Button
            variant="ghost"
            onClick={() => {
              reset()
              onClose()
            }}
          >
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={!dirty}
            onClick={async () => {
              setSaving(true)
              setError(null)
              try {
                await onSave({ ...changed, reason: form.reason.trim() || undefined })
                reset()
                onClose()
              } catch (e) {
                setError(e)
              } finally {
                setSaving(false)
              }
            }}
          >
            Save details
          </Button>
        </>
      }
    >
      <form className="grid gap-4 sm:grid-cols-2" onSubmit={(e) => e.preventDefault()}>
        <Field label="Business name" error={fe.name} className="sm:col-span-2">
          <Input value={form.name} onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))} />
        </Field>
        <Field label="Plan label" error={fe.plan} help="Only the label. To change what the workspace pays and gets, use Set plan under Billing.">
          <Select value={form.plan} onChange={(e) => setForm((f) => ({ ...f, plan: e.target.value }))} options={[...new Set([...PLANS, tenant.plan])].map((p) => ({ value: p, label: p[0]?.toUpperCase() + p.slice(1) }))} />
        </Field>
        <Field label="Locale" error={fe.locale}>
          <Input value={form.locale} onChange={(e) => setForm((f) => ({ ...f, locale: e.target.value }))} />
        </Field>
        <Field label="Time zone" error={fe.timezone} className="sm:col-span-2">
          <Input value={form.timezone} onChange={(e) => setForm((f) => ({ ...f, timezone: e.target.value }))} />
        </Field>
        <Field label="Reason" help="Recorded in the audit log." className="sm:col-span-2">
          <Textarea rows={2} value={form.reason} onChange={(e) => setForm((f) => ({ ...f, reason: e.target.value }))} />
        </Field>
        {error ? <ProblemNotice error={error} compact className="sm:col-span-2" shownOnFields={['name', 'plan', 'timezone', 'locale']} /> : null}
      </form>
    </Dialog>
  )
}
