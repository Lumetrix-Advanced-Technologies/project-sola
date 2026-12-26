import { useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { BookOpen, Building2, Globe2, RefreshCw, Scale, ShieldOff, Undo2, X } from 'lucide-react'
import type { ContingencyPanel, ContingencySwitch, ContingencyTenant } from '@owletly/sdk/modules/ops'
import { ops, opsKeys } from '@owletly/sdk/modules/ops'
import { Badge, Button, DateTime, IconButton, Money, PageContainer, PageHeader, Select, Skeleton, Tooltip, buttonClass, cn } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ProblemNotice } from '../../components/QueryState'
import { useAuditedQuery } from '../../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { providerState, railLabel, subscriptionStatus } from '../../lib/billing'
import { SWITCH_TEXT, billingSide, effectiveAt, engagedSummary, overrideAt, switchLook, switchName, tenantSummary } from '../../lib/contingency'
import { useTenantLookup } from '../../lib/tenants'
import { CounselDialog } from './CounselDialog'
import { ProcedureDialog, type ProcedureKind } from './ProcedureDialog'
import { CounselNote, SwitchDialog } from './SwitchDialog'

const SHOPPER_RAILS = ['payments.provider.bkash.enabled', 'payments.provider.nagad.enabled', 'payments.bd_card_contingency']
const SHOPPER_GUARDS = ['payments.provider.sslcommerz.enabled', 'payments.live_mode', 'payments.provider.stripe.enabled']
const SUBSCRIPTION_RAILS = ['billing.provider.bkash.enabled', 'billing.provider.nagad.enabled', 'billing.bd_card_contingency']
const SUBSCRIPTION_GUARDS = ['billing.suspend_on_nonpayment', 'billing.live_mode']

/** The shopper-side provider a switch stands for (for the workspace's readiness line). */
const SHOPPER_PROVIDER: Record<string, string> = {
  'payments.provider.bkash.enabled': 'bkash',
  'payments.provider.nagad.enabled': 'nagad',
  'payments.bd_card_contingency': 'sslcommerz',
}

interface Scope {
  id: string
  slug: string
  name: string
}

/**
 * ops → Payments → Bangladesh contingency (founders 2026-12-03, D-585 / D-586). bKash and Nagad stay the Bangladesh
 * rails; if either rejects owletly, operators switch it off here and open the dormant card contingency on both sides. The
 * page shows who pays whom and through whose account before it shows any switch: shoppers always pay the business owner's
 * own account (owletly runs the software, never the money); business owners pay owletly. Reading it changes nothing; every
 * change is an audited flag write with a reason and a typed scope.
 */
export function ContingencyPage() {
  const [search, setSearch] = useSearchParams()
  const tenantId = search.get('tenant')
  const { reason } = useAccessReason()
  const { tenants, byId, isPending: tenantsPending } = useTenantLookup()
  const can = useCan()
  const canWrite = can('ops.flag.write')
  const canSettings = can('ops.settings.write')
  const q = useAuditedQuery([...opsKeys.paymentsContingency(tenantId), reason], (c) =>
    ops.paymentsContingency(c, tenantId ? { tenant_id: tenantId, reason: reason || undefined } : undefined),
  )
  const [procedure, setProcedure] = useState<ProcedureKind | null>(null)
  const [editing, setEditing] = useState<ContingencySwitch | null>(null)
  const [counselOpen, setCounselOpen] = useState(false)

  const row = tenantId ? byId.get(tenantId) : undefined
  const scope: Scope | null = tenantId ? { id: tenantId, slug: row?.slug ?? tenantId, name: q.data?.tenant?.name ?? row?.name ?? 'this workspace' } : null
  const bdTenants = tenants.filter((t) => t.country?.toUpperCase() === 'BD')
  const setScope = (id: string | null) => {
    const next = new URLSearchParams(search)
    if (id) next.set('tenant', id)
    else next.delete('tenant')
    setSearch(next, { replace: true })
  }

  return (
    <PageContainer width="wide">
      <PageHeader
        crumbs={<span>Payments</span>}
        title="Bangladesh contingency"
        description="If bKash or Nagad rejects Owletly, switch it off here and open card payments instead, for shoppers and for Owletly’s own subscriptions. Everything is dormant until an operator switches it on."
        actions={
          <div className="flex items-center gap-2">
            {q.data ? (
              <span className="text-xs text-fg-subtle">
                Read <DateTime value={q.data.generated_at} format="relative" />
              </span>
            ) : null}
            <Tooltip content="Read the switches again">
              <IconButton aria-label="Refresh" loading={q.isFetching} onClick={() => void q.refetch()}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
            <Link to={`/${q.data?.runbook ?? 'kb/runbooks/payments.md'}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              <BookOpen aria-hidden="true" />
              Runbook
            </Link>
          </div>
        }
      >
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-surface px-4 py-3">
          <span className="flex items-center gap-1.5 text-sm text-fg-subtle">
            {tenantId ? <Building2 className="size-4" aria-hidden="true" /> : <Globe2 className="size-4" aria-hidden="true" />}
            <span id="cg-scope">Showing</span>
          </span>
          <Select
            aria-labelledby="cg-scope"
            size="sm"
            className="min-w-0 sm:min-w-72"
            value={tenantId ?? ''}
            disabled={tenantsPending}
            options={[
              { value: '', label: 'Every Bangladeshi workspace (global)' },
              ...bdTenants.map((t) => ({ value: t.id, label: `${t.name} (${t.slug})` })),
              ...(tenantId && row && !bdTenants.includes(row) ? [{ value: row.id, label: `${row.name} (${row.slug}, ${row.country})` }] : []),
            ]}
            onChange={(e) => setScope(e.target.value || null)}
          />
          <p className="text-xs text-fg-subtle sm:ml-auto">
            {tenantId
              ? 'Switches below change this workspace only (a pilot). Reading it is recorded in its audit log.'
              : 'Switches below change every workspace without its own override. Only Bangladeshi workspaces ever see the card contingency.'}
          </p>
        </div>
      </PageHeader>

      {q.isPending ? (
        <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading">
          <Skeleton className="h-20 rounded-lg" />
          <Skeleton className="h-[520px] rounded-xl" />
        </div>
      ) : q.isError && !q.data ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : q.data ? (
        <Body
          panel={q.data}
          scope={scope}
          canWrite={canWrite}
          canSettings={canSettings}
          onProcedure={setProcedure}
          onEdit={setEditing}
          onCounsel={() => setCounselOpen(true)}
        />
      ) : null}

      {procedure && q.data ? <ProcedureDialog kind={procedure} panel={q.data} tenant={scope} onClose={() => setProcedure(null)} /> : null}
      {editing && q.data ? <SwitchDialog sw={editing} tenant={scope} counsel={q.data.counsel} onClose={() => setEditing(null)} /> : null}
      {counselOpen && q.data ? <CounselDialog counsel={q.data.counsel} onClose={() => setCounselOpen(false)} /> : null}
    </PageContainer>
  )
}

function Body({
  panel,
  scope,
  canWrite,
  canSettings,
  onProcedure,
  onEdit,
  onCounsel,
}: {
  panel: ContingencyPanel
  scope: Scope | null
  canWrite: boolean
  canSettings: boolean
  onProcedure: (k: ProcedureKind) => void
  onEdit: (sw: ContingencySwitch) => void
  onCounsel: () => void
}) {
  const summary = engagedSummary(panel)
  const t = panel.tenant
  const atTenant = scope !== null
  const anyOverrideHere = panel.switches.some((s) => overrideAt(s, atTenant) !== null && s.kind !== 'live_mode' && s.key !== 'payments.provider.stripe.enabled')
  const notBangladesh = t && !t.bangladesh
  const bill = billingSide(panel.billing)
  const byKey = new Map(panel.switches.map((s) => [s.key, s]))
  const pick = (keys: string[]) => keys.map((k) => byKey.get(k)).filter((s): s is ContingencySwitch => Boolean(s))

  return (
    <div className="flex flex-col gap-6">
      <section
        aria-label="What is in force"
        className={cn(
          'flex flex-wrap items-center gap-x-6 gap-y-3 rounded-lg border px-5 py-4',
          summary.dormant ? 'border-dashed border-line-strong bg-surface' : summary.tone === 'down' ? 'border-down/40 bg-down/6' : 'border-accent/40 bg-accent-soft',
        )}
      >
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium text-fg">{summary.text}</p>
          {t ? (
            <p className="mt-1 text-sm text-fg-muted">
              {t.name}: {tenantSummary(panel, t)}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Tooltip content={!canWrite ? NO_PERMISSION : undefined}>
            <span tabIndex={!canWrite ? 0 : undefined} className="inline-flex">
              <Button variant="danger" icon={<ShieldOff />} disabled={!canWrite || Boolean(notBangladesh)} onClick={() => onProcedure('rejection')}>
                A wallet rejected Owletly
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={!canWrite ? NO_PERMISSION : !anyOverrideHere ? 'Nothing is set at this scope.' : undefined}>
            <span tabIndex={!canWrite || !anyOverrideHere ? 0 : undefined} className="inline-flex">
              <Button variant="secondary" icon={<Undo2 />} disabled={!canWrite || !anyOverrideHere} onClick={() => onProcedure('stand_down')}>
                Stand down
              </Button>
            </span>
          </Tooltip>
        </div>
      </section>

      <section aria-label="Who pays whom" className="grid overflow-hidden rounded-xl border border-line bg-surface lg:grid-cols-2">
        <Lane
          title="Shoppers pay business owners"
          subtitle="Flow B, payments. Each payment goes straight into the business owner’s own provider account, under the owner’s own agreement with that provider."
          from="Shopper"
          to="Business owner’s own account"
          toNote="The business owner is the seller. Owletly never receives, holds or forwards this money and takes no cut."
          aside="Owletly’s part: the pages, the verification with the provider and the records. Never the account."
          rails={pick(SHOPPER_RAILS)}
          guards={pick(SHOPPER_GUARDS)}
          atTenant={atTenant}
          canWrite={canWrite}
          onEdit={onEdit}
          railNote={(sw) => (t?.bangladesh ? shopperReadiness(t, SHOPPER_PROVIDER[sw.key]) : null)}
        />
        <Lane
          title="Business owners pay Owletly"
          subtitle="Flow A, billing. The business owners’ subscriptions are Owletly’s only revenue."
          from="Business owner"
          to="Owletly"
          toNote={`Invoices read “Lumetrix · Owletly team” on every rail (B-01). bKash and Nagad: in BDT, into Owletly’s own settlement accounts (held by Lumetrix, ADR-0028). Card: ${bill?.issuer ?? 'Lumetrix · Owletly team'}, in ${bill?.currency ?? 'USD'}.`}
          rails={pick(SUBSCRIPTION_RAILS)}
          guards={pick(SUBSCRIPTION_GUARDS)}
          atTenant={atTenant}
          canWrite={canWrite}
          onEdit={onEdit}
          className="border-t border-line lg:border-l lg:border-t-0"
          railNote={(sw) => {
            if (sw.key === 'billing.bd_card_contingency') return <CounselLine panel={panel} />
            return null
          }}
        />
      </section>

      <div className="grid gap-6 lg:grid-cols-2 2xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_380px]">
        <section aria-labelledby="cg-counsel" className="rounded-lg border border-line bg-surface p-5">
          <div className="mb-3 flex flex-wrap items-start justify-between gap-3">
            <h2 id="cg-counsel" className="flex items-center gap-2 font-display text-lg font-medium text-fg">
              <Scale className="size-4 text-fg-subtle" aria-hidden="true" />
              Counsel gate
            </h2>
            {panel.counsel.available ? (
              <Tooltip content={!canSettings ? NO_PERMISSION : undefined}>
                <span tabIndex={!canSettings ? 0 : undefined} className="inline-flex">
                  <Button size="sm" variant="secondary" disabled={!canSettings} onClick={onCounsel}>
                    {panel.counsel.counsel_cleared ? 'Withdraw clearance' : 'Record counsel’s clearance'}
                  </Button>
                </span>
              </Tooltip>
            ) : null}
          </div>
          {panel.counsel.available ? (
            <>
              <dl className="mb-3 grid grid-cols-2 gap-2 text-sm sm:grid-cols-3">
                <Fact label="Money" value={panel.counsel.live ? 'Live' : 'Test only'} />
                <Fact label="Counsel" value={panel.counsel.counsel_cleared ? 'Cleared' : 'Not cleared'} />
                <Fact label="Card for subscriptions" value={panel.counsel.blocked ? 'Refused' : 'Allowed'} />
              </dl>
              <CounselNote counsel={panel.counsel} engaging={false} />
            </>
          ) : (
            <p className="text-sm text-fg-muted">The billing module does not report a counsel gate (not deployed).</p>
          )}
        </section>

        <section aria-labelledby="cg-billing" className="rounded-lg border border-line bg-surface p-5">
          <h2 id="cg-billing" className="mb-3 font-display text-lg font-medium text-fg">
            Owletly’s accounts
          </h2>
          {bill ? (
            <div className="flex flex-col gap-4 text-sm">
              <dl className="grid grid-cols-2 gap-2">
                <Fact label="Card invoices issued by" value={bill.issuer ?? '—'} />
                <Fact label="Card currency" value={bill.currency ?? '—'} />
                <Fact label="Mode" value={bill.mode ?? '—'} />
                <Fact label="On the card rail" value={`${bill.cardRailWorkspaces} ${bill.cardRailWorkspaces === 1 ? 'workspace' : 'workspaces'}`} />
              </dl>
              <div>
                <p className="mb-1.5 text-xs text-fg-subtle">The team’s own accounts (business owners pay Owletly into these)</p>
                <ul className="flex flex-wrap gap-1.5">
                  {bill.platform.map((p) => (
                    <li key={p.name}>
                      <Badge tone={p.ready ? 'ok' : 'degraded'}>
                        {railLabel(p.name)} {p.ready ? 'ready' : 'not set up'}
                      </Badge>
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          ) : (
            <p className="text-sm text-fg-muted">The billing module does not report its side (not deployed).</p>
          )}
        </section>

        <AuditTrail
          title="Recent switch changes"
          filter={{ resource: 'platform.feature_flags', action: 'ops.flag' }}
          match={(e) => Object.prototype.hasOwnProperty.call(SWITCH_TEXT, e.resource_id)}
          className="lg:col-span-2 2xl:col-span-1"
        />
      </div>

      {t ? <WorkspaceSide t={t} /> : null}
    </div>
  )
}

function Lane({
  title,
  subtitle,
  from,
  to,
  toNote,
  aside,
  rails,
  guards,
  atTenant,
  canWrite,
  onEdit,
  railNote,
  className,
}: {
  title: string
  subtitle: string
  from: string
  to: string
  toNote: string
  aside?: string
  rails: ContingencySwitch[]
  guards: ContingencySwitch[]
  atTenant: boolean
  canWrite: boolean
  onEdit: (sw: ContingencySwitch) => void
  railNote: (sw: ContingencySwitch) => ReactNode
  className?: string
}) {
  return (
    <div className={cn('flex min-w-0 flex-col p-5 sm:p-6', className)}>
      <h2 className="font-display text-xl font-semibold text-fg">{title}</h2>
      <p className="mt-1 max-w-[62ch] text-sm text-fg-muted">{subtitle}</p>

      {/* The money's path: payer at the top, the rails in between, the account it lands in at the bottom. */}
      <div className="relative mt-5 pl-9">
        <span aria-hidden="true" className="absolute bottom-6 left-[13px] top-4 w-0.5 rounded-full bg-line-strong" />
        <Endpoint label={from} kind="from" />
        <ul className="flex flex-col">
          {rails.map((sw) => (
            <RailRow key={sw.key} sw={sw} atTenant={atTenant} canWrite={canWrite} onEdit={onEdit} note={railNote(sw)} />
          ))}
        </ul>
        <Endpoint label={to} kind="to" note={toNote} />
      </div>
      {aside ? <p className="mt-4 rounded-md border border-dashed border-line-strong px-3 py-2 text-xs text-fg-muted">{aside}</p> : null}

      {guards.length ? (
        <div className="mt-5 border-t border-line pt-4">
          <h3 className="mb-2 text-sm font-medium text-fg">Guards on this side</h3>
          <ul className="flex flex-col divide-y divide-line">
            {guards.map((sw) => (
              <GuardRow key={sw.key} sw={sw} atTenant={atTenant} canWrite={canWrite} onEdit={onEdit} />
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  )
}

function Endpoint({ label, kind, note }: { label: string; kind: 'from' | 'to'; note?: string }) {
  return (
    <div className={cn('relative', kind === 'from' ? 'pb-3' : 'pt-3')}>
      <span aria-hidden="true" className="absolute -left-9 top-[3px] flex size-7 items-center justify-center rounded-full border-2 border-fg bg-surface">
        <span className={cn('rounded-full bg-fg', kind === 'from' ? 'size-2' : 'size-3')} />
      </span>
      <p className="pt-1 text-sm font-semibold text-fg">{kind === 'from' ? `${label} pays` : `Into: ${label}`}</p>
      {note ? <p className="mt-0.5 max-w-[60ch] text-xs text-fg-muted">{note}</p> : null}
    </div>
  )
}

function SourceLine({ sw, atTenant }: { sw: ContingencySwitch; atTenant: boolean }) {
  const here = overrideAt(sw, atTenant)
  const others = sw.overrides.length
  return (
    <span className="text-xs text-fg-subtle">
      {here !== null ? (atTenant ? 'Set for this workspace' : 'Set globally') : atTenant ? (sw.global !== null ? 'From the global value' : 'Default') : 'Default'}
      {atTenant ? `; everywhere else ${switchLook(sw.kind, sw.global_effective).word.toLowerCase()}` : others ? `; ${others} workspace ${others === 1 ? 'override' : 'overrides'}` : ''}
    </span>
  )
}

function RailRow({ sw, atTenant, canWrite, onEdit, note }: { sw: ContingencySwitch; atTenant: boolean; canWrite: boolean; onEdit: (sw: ContingencySwitch) => void; note: ReactNode }) {
  const on = effectiveAt(sw, atTenant)
  const look = switchLook(sw.kind, on)
  const contingency = sw.kind === 'contingency'
  const text = SWITCH_TEXT[sw.key]
  return (
    <li className="relative py-3">
      <RailNode kind={sw.kind} on={on} />
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <div className="min-w-0 flex-1">
          <p className={cn('flex flex-wrap items-center gap-2 text-md font-medium', on || contingency ? 'text-fg' : 'text-fg-muted line-through decoration-down/60')}>
            {switchName(sw.key)}
            {contingency ? <span className="text-xs font-normal text-fg-subtle no-underline">contingency</span> : null}
          </p>
          {text?.account ? <p className="text-sm text-fg-muted">{text.account}</p> : null}
          <p className="mt-0.5 font-mono text-2xs text-fg-faint">{sw.key}</p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Badge tone={look.tone} className={cn(contingency && !on && 'border border-dashed border-line-strong bg-transparent')}>
            {look.word}
          </Badge>
          <ChangeButton sw={sw} canWrite={canWrite} onEdit={onEdit} />
        </div>
      </div>
      <div className="mt-1">
        <SourceLine sw={sw} atTenant={atTenant} />
      </div>
      {!sw.registered ? <p className="mt-1 text-xs text-degraded">The {sw.module} module is not deployed: this switch does nothing.</p> : null}
      {note ? <div className="mt-2">{note}</div> : null}
    </li>
  )
}

function GuardRow({ sw, atTenant, canWrite, onEdit }: { sw: ContingencySwitch; atTenant: boolean; canWrite: boolean; onEdit: (sw: ContingencySwitch) => void }) {
  const on = effectiveAt(sw, atTenant)
  const look = switchLook(sw.kind, on)
  const text = SWITCH_TEXT[sw.key]
  return (
    <li className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 py-2.5">
      <div className="min-w-0 flex-1">
        <p className="text-sm text-fg">
          {switchName(sw.key)} <span className="font-mono text-2xs text-fg-faint">{sw.key}</span>
        </p>
        <p className="text-xs text-fg-muted">{text?.account ?? sw.purpose}</p>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <Badge tone={look.tone}>{look.word}</Badge>
        <ChangeButton sw={sw} canWrite={canWrite} onEdit={onEdit} />
      </div>
    </li>
  )
}

function ChangeButton({ sw, canWrite, onEdit }: { sw: ContingencySwitch; canWrite: boolean; onEdit: (sw: ContingencySwitch) => void }) {
  return (
    <Tooltip content={!canWrite ? NO_PERMISSION : undefined}>
      <span tabIndex={!canWrite ? 0 : undefined} className="inline-flex">
        <Button size="sm" variant="ghost" disabled={!canWrite || !sw.registered} onClick={() => onEdit(sw)} aria-label={`Change ${switchName(sw.key)} (${sw.key})`}>
          Change
        </Button>
      </span>
    </Tooltip>
  )
}

/** The rail's node: a filled dot when money can flow, a struck dot when killed, a dashed ring while dormant. */
function RailNode({ kind, on }: { kind: string; on: boolean }) {
  const base = 'absolute -left-9 top-[15px] flex size-7 items-center justify-center rounded-full'
  if (kind === 'contingency' && !on) {
    return (
      <span aria-hidden="true" className={cn(base, 'bg-surface')}>
        <span className="size-4 rounded-full border-2 border-dashed border-fg-subtle" />
      </span>
    )
  }
  if (!on) {
    return (
      <span aria-hidden="true" className={cn(base, 'bg-surface')}>
        <span className="flex size-4 items-center justify-center rounded-full bg-down text-bg">
          <X className="size-3" strokeWidth={3} />
        </span>
      </span>
    )
  }
  return (
    <span aria-hidden="true" className={cn(base, 'bg-surface')}>
      <span className={cn('size-3.5 rounded-full', kind === 'contingency' ? 'bg-accent ring-4 ring-accent/20' : 'bg-ok')} />
    </span>
  )
}

function CounselLine({ panel }: { panel: ContingencyPanel }) {
  const c = panel.counsel
  if (!c.available) return null
  return (
    <p className={cn('flex items-start gap-1.5 text-xs', c.blocked ? 'text-down' : 'text-fg-muted')}>
      <Scale className="mt-px size-3.5 shrink-0" aria-hidden="true" />
      {c.blocked
        ? 'Refused in live mode until counsel’s clearance is recorded (counsel gate below).'
        : c.live
          ? 'Live money: counsel’s clearance is recorded.'
          : 'Test only: allowed. Live use waits on counsel (Bangladesh Bank card limits, Lumetrix’s tax exposure).'}
    </p>
  )
}

/** For one workspace: whether its shoppers can pay by this provider now, and why not. */
function shopperReadiness(t: ContingencyTenant, provider: string | undefined): ReactNode {
  if (!provider) return null
  const p = t.payment_providers.find((x) => x.name === provider)
  if (!p) return null
  const state = providerState(p)
  const why =
    provider === 'sslcommerz' && p.available && !p.enabled
      ? 'available; the business owner has not switched it on in Payments → Providers yet'
      : provider === 'sslcommerz' && p.reason === 'contingency_off'
        ? 'not offered (contingency dormant here)'
        : state.label.toLowerCase()
  return (
    <p className="flex items-center gap-1.5 text-xs text-fg-muted">
      <Building2 className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
      <span>
        {t.name}: {why}
      </span>
    </p>
  )
}

function WorkspaceSide({ t }: { t: ContingencyTenant }) {
  const s = t.subscription
  const st = s ? subscriptionStatus(s.status) : null
  return (
    <section aria-labelledby="cg-ws" className="rounded-lg border border-line bg-surface p-5">
      <div className="mb-4 flex flex-wrap items-baseline justify-between gap-3">
        <h2 id="cg-ws" className="font-display text-lg font-medium text-fg">
          {t.name}
        </h2>
        <Link to={`/tenants/${t.tenant_id}`} className="text-sm text-fg-muted underline underline-offset-2 hover:text-fg">
          Open the tenant
        </Link>
      </div>
      {!t.bangladesh ? <p className="mb-4 text-sm text-fg-muted">Country {t.country}: the Bangladesh contingency never applies to this workspace.</p> : null}
      <div className="grid gap-6 lg:grid-cols-2">
        <div>
          <h3 className="mb-2 text-sm font-medium text-fg">Its Owletly subscription</h3>
          {s ? (
            <dl className="grid grid-cols-2 gap-2 text-sm">
              <Fact label="Plan" value={`${s.plan}, ${st?.label.toLowerCase() ?? s.status}`} />
              <Fact label="Paid by" value={t.on_card_rail ? 'Card, through Stripe' : s.rail === 'bkash' ? 'bKash or Nagad' : railLabel(s.rail)} />
              <Fact label="Billed by" value={s.legal_issuer || '—'} />
              <Fact label="Price" value={<Money minor={s.amount.minor} currency={s.amount.currency} fraction="auto" />} />
            </dl>
          ) : (
            <p className="text-sm text-fg-muted">Billing did not report a subscription.</p>
          )}
          {t.on_card_rail ? <p className="mt-2 text-xs text-fg-muted">On the card rail: running card subscriptions continue even after the switch goes off, until the business owner cancels.</p> : null}
        </div>
        <div>
          <h3 className="mb-2 text-sm font-medium text-fg">How its shoppers can pay online</h3>
          <ul className="flex flex-col divide-y divide-line text-sm">
            {t.payment_providers.map((p) => {
              const state = providerState(p)
              return (
                <li key={p.name} className="flex items-center justify-between gap-3 py-2">
                  <span className="text-fg">{p.name === 'sslcommerz' ? 'SSLCommerz (card)' : railLabel(p.name)}</span>
                  <Badge tone={state.tone}>{workspaceProviderLabel(p, state.label)}</Badge>
                </li>
              )
            })}
          </ul>
          <p className="mt-2 text-xs text-fg-subtle">Readiness of the business owner’s own credentials. Values never leave the Owletly API (owletly-core).</p>
        </div>
      </div>
    </section>
  )
}

/** A Flow B provider's state for one workspace, in the owner's terms where the generic reason would mislead. */
function workspaceProviderLabel(p: ContingencyTenant['payment_providers'][number], generic: string): string {
  if (p.reason === 'contingency_off') return 'Contingency dormant'
  if (p.available && !p.enabled && (!p.reason || p.reason === 'disabled_for_tenant')) return 'Not switched on by the owner'
  return generic
}

function Fact({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="min-w-0 rounded-md border border-line px-2.5 py-2">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="break-words font-medium text-fg">{value}</dd>
    </div>
  )
}
