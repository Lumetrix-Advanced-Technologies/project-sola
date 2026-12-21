import { useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, CalendarPlus, LifeBuoy, RefreshCw, Replace } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type ActionView, type EventRecord, type TenantBilling, type TenantDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  ConfirmDialog,
  DataTable,
  DateTime,
  Field,
  Input,
  KeyValue,
  Money,
  Select,
  Skeleton,
  Textarea,
  Tooltip,
  buttonClass,
  formatMoney,
  useToast,
  type Column,
  type KeyValueItem,
} from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { RefreshRead } from '../../components/RefreshRead'
import { useAuditedQuery } from '../../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import {
  INVOICE_STATUS,
  catalogPlans,
  collectionLabel,
  foldInvoiceEvents,
  isUnpaid,
  monthlyRevenueMinor,
  railLabel,
  subscriptionStatus,
  type InvoiceRow,
} from '../../lib/billing'
import { count } from '../../lib/format'

/** billing's manifest action keys (services/core/internal/modules/billing/domain.go). */
export const BILLING_ACTION = {
  setPlan: 'billing.set_plan',
  extendTrial: 'billing.extend_trial',
  markPaid: 'billing.mark_invoice_paid',
  reactivate: 'billing.reactivate_tenant',
  sync: 'billing.sync_from_stripe',
} as const

/** How far back the invoice list reads billing's events (the outbox keeps published events about 7 days). */
const INVOICE_LOOKBACK_DAYS = 400

type Pending =
  | { kind: 'set_plan' }
  | { kind: 'extend_trial' }
  | { kind: 'mark_paid'; invoice?: InvoiceRow }
  | { kind: 'reactivate' }
  | { kind: 'sync' }
  | null

export const billingKey = (tid: string) => [...opsKeys.tenant(tid), 'billing'] as const

/**
 * The workspace's owletly subscription (ADR-0021 Flow A) and the operator levers for it. Every button runs one of
 * billing's own manifest actions through the generic action runner (POST /ops/v1/modules/billing/actions/{key}),
 * so validation, confirmation of dangerous actions and the audit record are the platform's, never this page's.
 */
export function BillingPanel({ t }: { t: TenantDetail }) {
  const { reason } = useAccessReason()
  const can = useCan()
  const runner = can('ops.action.run')
  // audited reads (billing, then its invoice events): on opening, another reason or Refresh, never on a timer
  const q = useAuditedQuery([...billingKey(t.id), reason], (c) => ops.tenantBilling(c, t.id, { reason: reason || undefined }), {
    retry: (n, e) => !(e.status === 503 || e.status === 404) && n < 2,
  })
  const actionsQ = useOwletlyQuery(opsKeys.actions('billing'), (c, { signal }) => ops.listActions(c, 'billing', { signal }), { staleTime: 60_000, retry: false })
  const [since] = useState(() => new Date(Date.now() - INVOICE_LOOKBACK_DAYS * 86_400_000).toISOString())
  // billing lists the invoices itself (BUG-0453); billing's invoice events (about 7 days) only stand in when it cannot
  const served: InvoiceRow[] | undefined = q.data?.invoices ?? undefined
  const eventsQ = useAuditedQuery(
    [...billingKey(t.id), 'invoice-events', reason],
    (c) => ops.moduleEvents(c, 'billing', { kind: 'published', type: 'billing.invoice.', tenant_id: t.id, since, limit: 200, reason: reason || undefined }),
    { enabled: q.isSuccess && !served, retry: false },
  )
  // shown once billing has been read: the invoice events are read again only when billing served no invoices
  const refresh = () => Promise.all([q.refetch(), served ? null : eventsQ.refetch()])
  const [pending, setPending] = useState<Pending>(null)

  const actions = useMemo(() => new Map((actionsQ.data?.data ?? []).map((a) => [a.key, a] as const)), [actionsQ.data])
  const b = q.data
  const invoices = useMemo(() => served ?? foldInvoiceEvents((eventsQ.data?.data ?? []) as EventRecord[]), [served, eventsQ.data])
  const open = invoices.filter((i) => i.status === 'open')

  const header = (
    <SectionTitle
      id="billing-h"
      description="What this workspace pays Owletly. Every button runs one of billing’s own actions: validated, confirmed and audited by the platform."
      aside={
        <>
          {q.isSuccess ? <RefreshRead label="Refresh billing" onRefresh={refresh} refreshing={q.isFetching || eventsQ.isFetching} readAt={q.dataUpdatedAt} /> : null}
          <Link to={`/modules/billing?tab=actions&tenant=${t.id}`} className={buttonClass({ size: 'sm' })}>
            All billing actions
          </Link>
        </>
      }
    >
      Billing
    </SectionTitle>
  )

  if (q.isPending) {
    return (
      <section aria-labelledby="billing-h">
        {header}
        <Skeleton className="h-64 w-full rounded-lg" />
      </section>
    )
  }
  if (q.isError || !b) {
    const off = q.error instanceof ProblemError && q.error.is('billing_unavailable')
    return (
      <section aria-labelledby="billing-h">
        {header}
        {off ? (
          <Card>
            <CardBody>
              <p className="text-sm text-fg-muted">The billing module is not running on this API replica, so this workspace’s subscription cannot be read here.</p>
            </CardBody>
          </Card>
        ) : (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        )}
      </section>
    )
  }

  const s = b.subscription
  const st = subscriptionStatus(s.status)
  const mrr = monthlyRevenueMinor(s)
  const has = (key: string) => actions.has(key)
  const button = (key: string, label: string, icon: ReactNode, onClick: () => void, variant: 'secondary' | 'primary' | 'danger' = 'secondary') => {
    const a = actions.get(key)
    if (!a) return null
    const why = !runner ? NO_PERMISSION : !a.runnable ? 'Billing does not run actions on this API replica.' : undefined
    return (
      <Tooltip key={key} content={why ?? a.description}>
        <span>
          <Button size="sm" variant={variant} icon={icon} disabled={Boolean(why)} onClick={onClick}>
            {label}
          </Button>
        </span>
      </Tooltip>
    )
  }

  const facts: KeyValueItem[] = [
    { label: 'Price', value: s.amount.minor ? <><Money minor={s.amount.minor} currency={s.amount.currency || s.currency} fraction="auto" /> per {s.interval || 'month'}</> : 'Free' },
    { label: 'Legal issuer', value: s.legal_issuer || '—' },
    { label: 'Billing currency', value: s.currency || '—' },
    ...(s.trial_end ? [{ label: 'Trial ends', value: <DateTime value={s.trial_end} format="datetime" /> }] : []),
    ...(s.current_period_end ? [{ label: 'Period ends', value: <DateTime value={s.current_period_end} format="datetime" /> }] : []),
    { label: 'In good standing', value: b.in_good_standing ? 'Yes' : 'No' },
    ...(s.checkout_pending ? [{ label: 'Card checkout', value: 'Opened, not adopted yet' }] : []),
  ]

  const invoiceColumns: Column<InvoiceRow>[] = [
    { id: 'number', header: 'Invoice', cell: (r) => <span className="font-mono text-xs text-fg">{r.number || r.id.slice(0, 8)}</span> },
    { id: 'kind', header: 'Kind', hideOnMobile: true, cell: (r) => <span className="capitalize text-fg-muted">{r.kind || '—'}</span> },
    {
      id: 'period',
      header: 'Period',
      hideOnMobile: true,
      cell: (r) =>
        r.period_start ? (
          <span className="text-xs text-fg-muted">
            <DateTime value={r.period_start} format="date" /> to {r.period_end ? <DateTime value={r.period_end} format="date" /> : '—'}
          </span>
        ) : (
          '—'
        ),
    },
    { id: 'amount', header: 'Amount', align: 'right', cell: (r) => <Money minor={r.amount_minor} currency={r.currency || s.currency} fraction="auto" /> },
    { id: 'due', header: 'Due', hideOnMobile: true, cell: (r) => (r.due_at ? <DateTime value={r.due_at} format="date" /> : '—') },
    {
      id: 'status',
      header: 'Status',
      cell: (r) => {
        const v = INVOICE_STATUS[r.status] ?? { label: r.status, tone: 'neutral' as const }
        return <Badge tone={v.tone}>{v.label}</Badge>
      },
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (r) =>
        r.status === 'open' && has(BILLING_ACTION.markPaid) ? (
          <Button size="sm" variant="ghost" disabled={!runner} title={runner ? undefined : NO_PERMISSION} onClick={() => setPending({ kind: 'mark_paid', invoice: r })}>
            Mark paid
          </Button>
        ) : null,
    },
  ]

  return (
    <section aria-labelledby="billing-h">
      {header}
      <Card>
        {/* The four facts an operator asks first. */}
        <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-t-lg border-b border-line bg-line">
          <Fact label="Plan" value={<span className="font-display text-lg font-semibold capitalize text-fg">{s.plan || '—'}</span>} hint={s.cancel_at_period_end ? 'Cancels at period end' : t.plan !== s.plan ? `Tenant label: ${t.plan}` : undefined} />
          <Fact
            label="Status"
            value={
              <Badge tone={st.tone} className="text-sm">
                {st.label}
              </Badge>
            }
            hint={st.meaning}
          />
          <Fact label="Rail" value={<span className="font-display text-lg font-semibold text-fg">{railLabel(s.rail)}</span>} hint={collectionLabel(s.collection)} />
          <Fact
            label="MRR"
            value={
              <span className="font-display text-lg font-semibold tabular-nums text-fg">
                <Money minor={mrr.minor} currency={mrr.currency || s.currency} fraction="auto" />
              </span>
            }
            hint={mrr.minor ? 'counted in the platform MRR' : s.status === 'trialing' ? 'trials add nothing yet' : 'adds nothing to MRR'}
          />
        </dl>

        <CardBody className="flex flex-col gap-6">
          {isUnpaid(s.status) ? (
            <p role="status" className="rounded-lg border border-degraded/40 bg-degraded/8 px-4 py-3 text-sm text-fg">
              {s.status === 'suspended'
                ? 'Billing suspended this workspace for non-payment. Mark the invoice paid when money arrived outside the rail, or lift the suspension to give the merchant time.'
                : 'An invoice is overdue and billing is sending reminders.'}
              {s.past_due_since ? (
                <>
                  {' '}
                  Overdue since <DateTime value={s.past_due_since} format="date" />.
                </>
              ) : null}
            </p>
          ) : null}

          <div className="flex flex-wrap gap-2">
            {button(BILLING_ACTION.setPlan, 'Set plan', <Replace />, () => setPending({ kind: 'set_plan' }))}
            {s.status === 'trialing' ? button(BILLING_ACTION.extendTrial, 'Extend trial', <CalendarPlus />, () => setPending({ kind: 'extend_trial' })) : null}
            {open.length || isUnpaid(s.status) ? button(BILLING_ACTION.markPaid, 'Mark invoice paid', <BadgeCheck />, () => setPending({ kind: 'mark_paid', invoice: open[0] }), 'danger') : null}
            {s.status === 'suspended' || s.status === 'grace' ? button(BILLING_ACTION.reactivate, 'Lift billing suspension', <LifeBuoy />, () => setPending({ kind: 'reactivate' }), 'primary') : null}
            {/* BUG-0991: a Bangladeshi workspace stays on its wallet rail until its card contingency checkout is adopted, so
                billing's checkout_pending also offers the sync that adopts one whose webhooks were lost (BUG-0572) */}
            {s.rail === 'stripe' || s.checkout_pending ? button(BILLING_ACTION.sync, 'Sync from Stripe', <RefreshCw />, () => setPending({ kind: 'sync' })) : null}
          </div>

          <KeyValue items={facts} />

          <div>
            <p className="mb-1.5 text-xs font-medium text-fg-subtle">What the plan includes</p>
            <div className="flex flex-wrap gap-1.5">
              {b.entitlements.modules.length ? b.entitlements.modules.map((m) => <Badge key={m}>{m}</Badge>) : <span className="text-sm text-fg-subtle">No modules listed</span>}
            </div>
            {Object.keys(b.entitlements.limits).length ? (
              <p className="mt-2 text-xs text-fg-muted">
                {Object.entries(b.entitlements.limits)
                  .map(([k, v]) => `${k.replace(/_/g, ' ')} ${count(v)}`)
                  .join(', ')}
                . Anything not listed is unlimited.
              </p>
            ) : null}
          </div>

          <div>
            <div className="mb-2 flex flex-wrap items-baseline justify-between gap-2">
              <p className="text-sm font-medium text-fg">Invoices</p>
              <p className="text-xs text-fg-subtle">
                {served
                  ? b.invoices_more
                    ? `The latest ${served.length} from billing; older ones are in billing’s records.`
                    : 'From billing.'
                  : 'Folded from billing’s invoice events; the event log keeps about 7 days.'}
              </p>
            </div>
            {eventsQ.isError && !served ? <ProblemNotice error={eventsQ.error} compact className="mb-2" /> : null}
            <div className="overflow-hidden rounded-lg border border-line">
              <DataTable
                columns={invoiceColumns}
                rows={invoices}
                getRowId={(r) => r.id}
                loading={eventsQ.isPending && !served}
                density="compact"
                caption="Invoices of this workspace"
                empty={served ? 'No invoices yet.' : 'No invoice events in the log. Older invoices are in the console’s billing page.'}
              />
            </div>
          </div>
        </CardBody>
      </Card>

      <BillingActionDialogs tenant={t} billing={b} actions={actions} openInvoices={open} pending={pending} onClose={() => setPending(null)} />
    </section>
  )
}

function Fact({ label, value, hint }: { label: string; value: ReactNode; hint?: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 bg-surface px-4 py-3.5">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="min-w-0">{value}</dd>
      {hint ? <dd className="text-xs text-fg-muted">{hint}</dd> : null}
    </div>
  )
}

// ───────────────────────────── action dialogs ─────────────────────────────

function BillingActionDialogs({
  tenant,
  billing,
  actions,
  openInvoices,
  pending,
  onClose,
}: {
  tenant: TenantDetail
  billing: TenantBilling
  actions: Map<string, ActionView>
  openInvoices: InvoiceRow[]
  pending: Pending
  onClose: () => void
}) {
  const qc = useQueryClient()
  const client = useOwletlyClient()
  const { toast } = useToast()
  const s = billing.subscription
  const [planCode, setPlanCode] = useState('')
  const [days, setDays] = useState('')
  const [invoiceId, setInvoiceId] = useState('')
  const [reference, setReference] = useState('')
  const [why, setWhy] = useState('')
  const catalogQ = useOwletlyQuery(opsKeys.settings('billing'), (c, { signal }) => ops.getSettings(c, 'billing', null, { signal }), { enabled: pending?.kind === 'set_plan', staleTime: 30_000 })
  const plans = catalogPlans(catalogQ.data?.effective)

  const reset = () => {
    setPlanCode('')
    setDays('')
    setInvoiceId('')
    setReference('')
    setWhy('')
  }
  const close = () => {
    reset()
    onClose()
  }

  async function run(key: string, input: Record<string, unknown> | undefined, done: string) {
    const a = actions.get(key)
    if (!a) throw new Error('This billing action is not available.')
    const reason = why.trim()
    if (a.dangerous && reason.length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this run.')
    try {
      await ops.runAction(client, 'billing', key, { input, tenant_id: tenant.id, confirm: a.dangerous || undefined, reason: reason || undefined })
    } catch (e) {
      throw e instanceof ProblemError ? new Error(problemText(e)) : e
    }
    await Promise.all([
      qc.invalidateQueries({ queryKey: billingKey(tenant.id) }),
      qc.invalidateQueries({ queryKey: opsKeys.tenant(tenant.id) }),
      qc.invalidateQueries({ queryKey: opsKeys.overview() }),
      qc.invalidateQueries({ queryKey: opsKeys.actions('billing') }),
      qc.invalidateQueries({ queryKey: ['ops', 'audit'] }),
    ])
    toast({ tone: 'ok', title: done })
    reset()
  }

  const reasonField = (required: boolean) => (
    <Field label="Reason" required={required} help="Recorded in the audit log next to this run.">
      <Textarea rows={2} value={why} onChange={(e) => setWhy(e.target.value)} />
    </Field>
  )

  const k = pending?.kind
  const chosenInvoice = openInvoices.find((i) => i.id === (invoiceId || (pending?.kind === 'mark_paid' ? pending.invoice?.id : '')))
  const markInvoiceId = invoiceId || (pending?.kind === 'mark_paid' ? (pending.invoice?.id ?? '') : '')

  return (
    <>
      <ConfirmDialog
        open={k === 'set_plan'}
        onClose={close}
        size="md"
        title={`Set the plan of ${tenant.name}?`}
        description={actions.get(BILLING_ACTION.setPlan)?.description}
        confirmLabel="Set plan"
        onConfirm={async () => {
          if (!planCode) throw new Error('Choose a plan.')
          await run(BILLING_ACTION.setPlan, { plan_code: planCode, reason: why.trim() || undefined }, `${tenant.name} is on ${planCode} now`)
        }}
      >
        <div className="flex flex-col gap-4">
          <Field label="Plan" required help={catalogQ.isError ? 'The plan catalog could not be read; type the plan code.' : `Prices in ${s.currency}. Plans not sold in ${s.currency} are refused by billing.`}>
            {plans.length ? (
              <Select
                value={planCode}
                onChange={(e) => setPlanCode(e.target.value)}
                options={[
                  { value: '', label: catalogQ.isPending ? 'Loading plans…' : 'Choose a plan' },
                  ...plans.map((p) => {
                    const price = p.prices[s.currency]
                    return {
                      value: p.code,
                      label: `${p.name} (${p.code})${price ? `, ${formatMinor(price.amount_minor, s.currency)} per ${price.interval ?? 'month'}` : `, not sold in ${s.currency}`}${p.code === s.plan ? ', current' : ''}`,
                      disabled: !price,
                    }
                  }),
                ]}
              />
            ) : (
              <Input value={planCode} onChange={(e) => setPlanCode(e.target.value.trim())} placeholder="growth" />
            )}
          </Field>
          {reasonField(false)}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={k === 'extend_trial'}
        onClose={close}
        size="md"
        title={`Extend the trial of ${tenant.name}?`}
        description={
          <>
            {actions.get(BILLING_ACTION.extendTrial)?.description}
            {s.trial_end ? (
              <>
                {' '}
                It ends <DateTime value={s.trial_end} format="date" /> now.
              </>
            ) : null}
          </>
        }
        confirmLabel="Extend trial"
        onConfirm={async () => {
          const n = Number(days)
          if (!Number.isInteger(n) || n < 1 || n > 90) throw new Error('Enter a whole number of days from 1 to 90.')
          await run(BILLING_ACTION.extendTrial, { days: n, reason: why.trim() || undefined }, `Trial of ${tenant.name} extended by ${n} days`)
        }}
      >
        <div className="flex flex-col gap-4">
          <Field label="Days to add" required help="1 to 90.">
            <Input type="number" inputMode="numeric" min={1} max={90} value={days} onChange={(e) => setDays(e.target.value)} className="max-w-32" />
          </Field>
          {reasonField(false)}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={k === 'mark_paid'}
        onClose={close}
        tone="danger"
        size="md"
        title={chosenInvoice ? `Mark ${chosenInvoice.number} paid?` : 'Mark an invoice paid?'}
        description={actions.get(BILLING_ACTION.markPaid)?.description}
        requireText={chosenInvoice?.number || tenant.slug}
        confirmLabel="Mark invoice paid"
        onConfirm={async () => {
          if (!/^[0-9a-f-]{36}$/i.test(markInvoiceId)) throw new Error('Choose an open invoice, or paste its id.')
          if (reference.trim().length < 3) throw new Error('Enter the payment reference (at least 3 characters).')
          await run(BILLING_ACTION.markPaid, { invoice_id: markInvoiceId, reference: reference.trim() }, `${chosenInvoice?.number ?? 'Invoice'} marked paid`)
        }}
      >
        <div className="flex flex-col gap-4">
          <Field label="Invoice" required help={openInvoices.length ? undefined : 'No open invoice in the recent event log. Paste the invoice id from the console or the audit log.'}>
            {openInvoices.length ? (
              <Select
                value={markInvoiceId}
                onChange={(e) => setInvoiceId(e.target.value)}
                options={[
                  { value: '', label: 'Choose an open invoice' },
                  ...openInvoices.map((i) => ({ value: i.id, label: `${i.number}, ${formatMinor(i.amount_minor, i.currency)}${i.due_at ? `, due ${i.due_at.slice(0, 10)}` : ''}` })),
                ]}
              />
            ) : (
              <Input value={invoiceId} onChange={(e) => setInvoiceId(e.target.value.trim())} placeholder="01a2…" className="font-mono" />
            )}
          </Field>
          <Field label="Payment reference" required help="The bKash transaction id checked in the merchant portal, or the bank transfer reference. Stored as manual:<reference>.">
            <Input value={reference} onChange={(e) => setReference(e.target.value)} maxLength={120} />
          </Field>
          {reasonField(true)}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={k === 'reactivate'}
        onClose={close}
        size="md"
        title={`Lift the billing suspension of ${tenant.name}?`}
        description={actions.get(BILLING_ACTION.reactivate)?.description}
        confirmLabel="Lift suspension"
        onConfirm={async () => {
          const n = days.trim() ? Number(days) : undefined
          if (n !== undefined && (!Number.isInteger(n) || n < 1 || n > 60)) throw new Error('Enter a whole number of days from 1 to 60, or leave it empty.')
          await run(BILLING_ACTION.reactivate, { days: n, reason: why.trim() || undefined }, `${tenant.name} is active again`)
        }}
      >
        <div className="flex flex-col gap-4">
          <Field label="Days before billing may suspend again" help="Leave empty for billing’s grace_days setting. 1 to 60.">
            <Input type="number" inputMode="numeric" min={1} max={60} value={days} onChange={(e) => setDays(e.target.value)} className="max-w-32" />
          </Field>
          {reasonField(false)}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={k === 'sync'}
        onClose={close}
        size="md"
        title={`Sync ${tenant.name} from Stripe?`}
        description={actions.get(BILLING_ACTION.sync)?.description}
        confirmLabel="Sync from Stripe"
        onConfirm={async () => {
          await run(BILLING_ACTION.sync, {}, `${tenant.name} synced from Stripe`)
        }}
      >
        <div className="flex flex-col gap-4">
          {s.checkout_pending && s.rail !== 'stripe' ? (
            <p className="text-sm text-fg-muted">
              This workspace still pays on its own rail, but a card checkout it opened has not been adopted. If the merchant paid it and Stripe’s
              webhooks were lost, the sync adopts it and moves the workspace to the card; an unpaid checkout changes nothing.
            </p>
          ) : null}
          {reasonField(false)}
        </div>
      </ConfirmDialog>
    </>
  )
}

function problemText(e: ProblemError): string {
  const fields = e.errors.map((x) => `${x.field}: ${x.message}`).join('; ')
  return [e.detail || e.title, fields].filter(Boolean).join(' ') + (e.code ? ` (${e.code})` : '')
}

/** Plain-text money for <option> labels (৳4,990, $12): the Money component cannot render inside an option. */
function formatMinor(minor: number, currency: string): string {
  try {
    return formatMoney(minor, { currency, fraction: 'auto' })
  } catch {
    return `${currency} ${(minor / 100).toFixed(2)}`
  }
}
