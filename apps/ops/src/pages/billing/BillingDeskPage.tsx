import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, CircleAlert, FileWarning, RefreshCw, UserRoundCheck, XCircle } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  ConfirmDialog,
  DataTable,
  DateTime,
  Field,
  IconButton,
  Input,
  Money,
  PageContainer,
  PageHeader,
  Select,
  TabList,
  TabPanel,
  Tabs,
  Textarea,
  Tooltip,
  buttonClass,
  cn,
  useToast,
  type Column,
} from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { deskKeys, runAction, useReadAction } from '../../lib/actions'
import {
  REFUND_LOOK,
  REFUND_REASON,
  REVIEW_LOOK,
  binDigits,
  dueLabel,
  needsOperator,
  parseWithholdingQueue,
  resolutionInput,
  type PendingCertificate,
  type RefundRow,
  type Resolution,
  type WithholdingReview,
} from '../../lib/desk'
import { railLabel } from '../../lib/billing'
import { listOf } from '../../lib/monthEnd'
import { shortId } from '../../lib/format'
import { TokenGrantsDesk } from './TokenGrantsDesk'

const TABS = ['withholding', 'refunds', 'tokens'] as const
type DeskTab = (typeof TABS)[number]

/**
 * ops → Billing desk: the human-in-the-loop queues of Owletly's own billing. VAT withholding (P2-07: BIN plus an
 * operator's review, the Mushak-6.6 certificate deadline, the named chaser) and refunds of duplicate payments (P2-09:
 * back to the paying wallet unless the merchant asks in writing for a credit). Every decision is an audited billing
 * action; reading a queue runs its list action on demand (never on a timer).
 */
export function BillingDeskPage() {
  const [params, setParams] = useSearchParams()
  const raw = params.get('tab') ?? ''
  const tab: DeskTab = (TABS as readonly string[]).includes(raw) ? (raw as DeskTab) : 'withholding'
  return (
    <PageContainer width="wide">
      <Tabs
        value={tab}
        onValueChange={(v) =>
          setParams(
            (p) => {
              const n = new URLSearchParams(p)
              if (v === 'withholding') n.delete('tab')
              else n.set('tab', v)
              return n
            },
            { replace: true },
          )
        }
      >
        <PageHeader
          title="Billing desk"
          description="Owletly’s own billing queues that wait for a person: VAT withholding declarations and certificates, refunds the providers could not make, and token grants waiting for a second operator."
          actions={
            <Link to="/modules/billing?tab=settings" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              Billing settings
            </Link>
          }
        >
          <TabList
            aria-label="Billing desk sections"
            items={[
              { value: 'withholding', label: 'VAT withholding' },
              { value: 'refunds', label: 'Refunds' },
              { value: 'tokens', label: 'Token grants' },
            ]}
          />
        </PageHeader>
        <TabPanel value="withholding">
          <WithholdingDesk />
        </TabPanel>
        <TabPanel value="refunds">
          <RefundsDesk />
        </TabPanel>
        <TabPanel value="tokens">
          <TokenGrantsDesk />
        </TabPanel>
      </Tabs>
    </PageContainer>
  )
}

// ── VAT withholding (P2u) ─────────────────────────────────────────────────────────────────────

function WithholdingDesk({ now = new Date() }: { now?: Date }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const q = useReadAction<unknown>(deskKeys.withholding(), 'billing', 'billing.withholding_queue', {}, { enabled: canRun })
  const [review, setReview] = useState<{ row: WithholdingReview; approve: boolean } | null>(null)
  if (!canRun) return <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
  if (q.isError) return <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
  const w = parseWithholdingQueue(q.data)

  const reviewCols: Column<WithholdingReview>[] = [
    {
      id: 'ws',
      header: 'Workspace',
      cell: (r) => (
        <Link to={`/tenants/${r.tenant_id}`} className="font-medium text-fg hover:underline">
          {r.workspace}
        </Link>
      ),
    },
    { id: 'legal', header: 'Legal name', cell: (r) => r.legal_name || <span className="text-fg-subtle">not given</span> },
    {
      id: 'bin',
      header: 'BIN',
      cell: (r) => (
        <span className="flex flex-wrap items-center gap-1.5">
          <code className="text-xs">{r.tax_id || '—'}</code>
          {r.bin_valid ? null : <Badge tone="down">{binDigits(r.tax_id).length} digits</Badge>}
        </span>
      ),
    },
    { id: 'state', header: 'Review', hideOnMobile: true, cell: (r) => <Badge tone={(REVIEW_LOOK[r.withholding_review] ?? REVIEW_LOOK['']!).tone}>{(REVIEW_LOOK[r.withholding_review] ?? REVIEW_LOOK['']!).label}</Badge> },
    { id: 'at', header: 'Declared', hideOnMobile: true, cell: (r) => (r.declared_at ? <DateTime value={r.declared_at} format="date" /> : '—') },
    {
      id: 'act',
      header: <span className="sr-only">Decide</span>,
      align: 'right',
      cell: (r) => (
        <span className="flex justify-end gap-1.5">
          <Button size="sm" variant="secondary" icon={<XCircle />} onClick={() => setReview({ row: r, approve: false })} aria-label={`Reject the declaration of ${r.workspace}`}>
            Reject
          </Button>
          <Button size="sm" icon={<BadgeCheck />} disabled={!r.bin_valid} onClick={() => setReview({ row: r, approve: true })} aria-label={`Approve the declaration of ${r.workspace}`}>
            Approve
          </Button>
        </span>
      ),
    },
  ]
  const certCols: Column<PendingCertificate>[] = [
    {
      id: 'ws',
      header: 'Workspace',
      cell: (c) => (
        <Link to={`/tenants/${c.tenant_id}`} className="font-medium text-fg hover:underline">
          {c.workspace}
        </Link>
      ),
    },
    { id: 'inv', header: 'Invoice', cell: (c) => <code className="text-xs">{c.number}</code> },
    { id: 'cust', header: 'Customer', hideOnMobile: true, cell: (c) => `${c.customer_name || '—'}${c.customer_bin ? ` (BIN ${c.customer_bin})` : ''}` },
    { id: 'vat', header: 'VAT withheld', align: 'right', cell: (c) => <Money minor={c.vat_withheld_minor} currency={c.currency} /> },
    { id: 'due', header: 'Certificate', cell: (c) => <Badge tone={c.late ? 'down' : 'degraded'}>{dueLabel(c.due_at, now)}</Badge> },
    {
      id: 'told',
      header: 'Owner told',
      hideOnMobile: true,
      cell: (c) => (c.overdue_notified_at ? 'late notice sent' : c.reminded_at ? 'reminded' : <span className="text-fg-subtle">not yet</span>),
    },
  ]

  return (
    <div className="flex flex-col gap-8">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <ChaserCard named={w.chaser.named} name={w.chaser.name} email={w.chaser.email} days={w.certificateDays} />
        <Tooltip content="Read the queue again (an audited action)">
          <IconButton aria-label="Refresh the withholding queue" loading={q.isFetching} onClick={() => void q.refetch()}>
            <RefreshCw />
          </IconButton>
        </Tooltip>
      </div>
      <section aria-labelledby="wh-reviews-h" className="flex flex-col gap-3">
        <SectionTitle
          id="wh-reviews-h"
          description="A Bangladeshi workspace that says it withholds VAT at source pays invoices net of VAT only after you approve. Check the BIN on the NBR’s register and that the customer is a limited company or has a turnover of Tk 10 crore or more. Until then its invoices carry the full VAT."
        >
          Declarations to review
        </SectionTitle>
        <DataTable columns={reviewCols} rows={w.reviews} loading={q.isPending} getRowId={(r) => r.tenant_id} density="compact" caption="Withholding declarations waiting for review" empty="No declaration waits for review." />
      </section>
      <section aria-labelledby="wh-late-h" className="flex flex-col gap-3">
        <SectionTitle id="wh-late-h" description={`Invoices paid net of VAT whose Mushak-6.6 certificate is past its ${w.certificateDays}-day deadline. The named chaser gets this list daily.`}>
          Late certificates
        </SectionTitle>
        <DataTable columns={certCols} rows={w.late} loading={q.isPending} getRowId={(c) => c.invoice_id} density="compact" caption="Late Mushak-6.6 certificates" empty="No certificate is late." />
      </section>
      <section aria-labelledby="wh-up-h" className="flex flex-col gap-3">
        <SectionTitle id="wh-up-h" description="Certificates not due yet. Owners are reminded before the deadline (withholding.reminder_days_before).">
          Certificates coming due
        </SectionTitle>
        <DataTable columns={certCols} rows={w.upcoming} loading={q.isPending} getRowId={(c) => c.invoice_id} density="compact" caption="Mushak-6.6 certificates coming due" empty="No certificate is pending." />
      </section>
      <ReviewDialog review={review} onClose={() => setReview(null)} />
    </div>
  )
}

function ChaserCard({ named, name, email, days }: { named: boolean; name: string; email: string; days: number }) {
  return (
    <div className={cn('flex max-w-3xl items-start gap-3 rounded-lg border px-4 py-3', named ? 'border-line bg-surface' : 'border-degraded/40 bg-degraded/6')}>
      {named ? <UserRoundCheck className="mt-0.5 size-4 text-ok" aria-hidden="true" /> : <CircleAlert className="mt-0.5 size-4 text-degraded" aria-hidden="true" />}
      <p className="text-sm text-fg">
        {named ? (
          <>
            <span className="font-medium">{name}</span> chases late certificates ({email}). Certificates are due {days} days after payment.
          </>
        ) : (
          <>
            <span className="font-medium">Nobody is named to chase late certificates yet.</span> P2-07 asks for a named person: set <code>withholding.chaser_name</code> and{' '}
            <code>chaser_email</code> in{' '}
            <Link to="/modules/billing?tab=settings" className="underline">
              billing settings
            </Link>
            . The queue below still lists them.
          </>
        )}
      </p>
    </div>
  )
}

function ReviewDialog({ review, onClose }: { review: { row: WithholdingReview; approve: boolean } | null; onClose: () => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const r = review?.row
  return (
    <ConfirmDialog
      open={review !== null}
      onClose={() => {
        setNote('')
        onClose()
      }}
      tone={review?.approve ? 'danger' : 'default'}
      requireText={review?.approve ? r?.workspace : undefined}
      size="md"
      title={review ? (review.approve ? `Approve ${r!.workspace}’s withholding?` : `Reject ${r!.workspace}’s withholding?`) : ''}
      description={
        review?.approve
          ? `Its invoices are then issued net of VAT (about 13 % less), settled by a Mushak-6.6 certificate within the deadline. BIN ${r?.tax_id}, legal name ${r?.legal_name || 'not given'}.`
          : 'Its invoices keep the full VAT. The owner may declare again with a corrected BIN.'
      }
      confirmLabel={review?.approve ? 'Approve' : 'Reject'}
      onConfirm={async () => {
        if (!review || !r) return
        if (note.trim().length < 3) throw new Error('Note what you checked (the NBR register entry, the turnover evidence): it is kept with the review.')
        try {
          await runAction(client, 'billing', 'billing.review_withholding', { approve: review.approve, note: note.trim() }, { tenantId: r.tenant_id, confirm: true, reason: note.trim() })
        } catch (e) {
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        void qc.invalidateQueries({ queryKey: deskKeys.withholding() })
        toast({ tone: 'ok', title: review.approve ? 'Withholding approved' : 'Withholding rejected', description: `${r.workspace}. Audited with your note.` })
        setNote('')
        onClose()
      }}
    >
      <Field label="What you checked" required help="Kept with the review and in the audit log.">
        <Textarea rows={2} value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} placeholder="BIN found on the NBR register; limited company" />
      </Field>
    </ConfirmDialog>
  )
}

// ── refunds (P2c) ──────────────────────────────────────────────────────────────────────────────

const REFUND_FILTERS = [
  { value: 'manual_required', label: 'Needs you' },
  { value: 'failed', label: 'Failed' },
  { value: 'pending', label: 'Refunding' },
  { value: 'credit_requested', label: 'Credits' },
  { value: 'refunded', label: 'Refunded' },
  { value: '', label: 'All' },
]

function RefundsDesk() {
  const can = useCan()
  const canRun = can('ops.action.run')
  const [status, setStatus] = useState('manual_required')
  const q = useReadAction<unknown>(deskKeys.refunds(status), 'billing', 'billing.list_refunds', status ? { status, limit: 200 } : { limit: 200 }, { enabled: canRun })
  const [resolving, setResolving] = useState<RefundRow | null>(null)
  if (!canRun) return <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
  const rows = listOf<RefundRow>(q.data)
  const cols: Column<RefundRow>[] = [
    { id: 'at', header: 'Created', cell: (r) => <DateTime value={r.created_at} format="date" /> },
    {
      id: 'ws',
      header: 'Workspace',
      cell: (r) => (
        <Link to={`/tenants/${r.tenant_id}`} className="font-mono text-xs text-fg hover:underline">
          {shortId(r.tenant_id)}
        </Link>
      ),
    },
    { id: 'why', header: 'Why', hideOnMobile: true, cell: (r) => REFUND_REASON[r.reason] ?? r.reason },
    { id: 'amount', header: 'Amount', align: 'right', cell: (r) => <Money minor={r.amount_minor} currency={r.currency} /> },
    { id: 'via', header: 'Paid with', hideOnMobile: true, cell: (r) => <span className="text-xs">{railLabel(r.provider)} · <code>{r.payment_ref}</code></span> },
    {
      id: 'status',
      header: 'Status',
      cell: (r) => (
        <span className="flex flex-col gap-0.5">
          <Badge tone={(REFUND_LOOK[r.status] ?? { tone: 'neutral' }).tone}>{REFUND_LOOK[r.status]?.label ?? r.status}</Badge>
          {r.failure ? <span className="text-2xs text-fg-subtle">{r.failure}</span> : null}
        </span>
      ),
    },
    {
      id: 'act',
      header: <span className="sr-only">Resolve</span>,
      align: 'right',
      cell: (r) =>
        needsOperator(r) ? (
          <Button size="sm" onClick={() => setResolving(r)}>
            Resolve…
          </Button>
        ) : r.resolved_by ? (
          <span className="text-xs text-fg-subtle">{r.resolved_by}</span>
        ) : null,
    },
  ]
  return (
    <section aria-labelledby="refunds-h" className="flex flex-col gap-3">
      <SectionTitle
        id="refunds-h"
        description="A duplicate payment goes back to the wallet or card it came from, automatically where the provider allows. A credit instead of a refund needs the merchant’s request in writing (P2-09)."
        aside={
          <Field label="Show" className="w-40">
            <Select size="sm" value={status} onChange={(e) => setStatus(e.target.value)} options={REFUND_FILTERS} />
          </Field>
        }
      >
        Refunds
      </SectionTitle>
      {q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={q.isPending} getRowId={(r) => r.id} density="compact" caption="Refunds" empty={status === 'manual_required' ? 'No refund needs you.' : 'No refund here.'} />
      )}
      <ResolveDialog refund={resolving} onClose={() => setResolving(null)} />
    </section>
  )
}

function ResolveDialog({ refund, onClose }: { refund: RefundRow | null; onClose: () => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [resolution, setResolution] = useState<Resolution>('retry')
  const [reference, setReference] = useState('')
  const [written, setWritten] = useState('')
  const reset = () => {
    setResolution('retry')
    setReference('')
    setWritten('')
  }
  return (
    <ConfirmDialog
      open={refund !== null}
      onClose={() => {
        reset()
        onClose()
      }}
      tone="danger"
      size="md"
      title="Resolve this refund"
      description={refund ? `${REFUND_REASON[refund.reason] ?? refund.reason}: paid with ${railLabel(refund.provider)} (${refund.payment_ref}).` : ''}
      confirmLabel="Resolve"
      onConfirm={async () => {
        if (!refund) return
        const built = resolutionInput(refund.id, resolution, reference, written)
        if ('error' in built) throw new Error(built.error)
        try {
          await runAction(client, 'billing', 'billing.resolve_refund', built.input, { tenantId: refund.tenant_id, confirm: true, reason: resolution })
        } catch (e) {
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        void qc.invalidateQueries({ queryKey: ['ops', 'desk', 'refunds'] })
        toast({ tone: 'ok', title: 'Refund resolved', description: 'Audited with your name.' })
        reset()
        onClose()
      }}
    >
      <div className="flex flex-col gap-3">
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-fg">What happened</legend>
          {(
            [
              ['retry', 'Refund again on the provider'],
              ['refunded', 'I refunded it by hand in the provider’s panel'],
              ['credit', 'The merchant asked in writing for a credit instead'],
            ] as const
          ).map(([v, label]) => (
            <label key={v} className="flex items-center gap-2 text-sm text-fg">
              <input type="radio" name="resolution" value={v} checked={resolution === v} onChange={() => setResolution(v)} />
              {label}
            </label>
          ))}
        </fieldset>
        {resolution === 'refunded' ? (
          <Field label="Provider’s refund reference" required>
            <Input value={reference} maxLength={160} onChange={(e) => setReference(e.target.value)} />
          </Field>
        ) : null}
        {resolution === 'credit' ? (
          <Field label="The written request" required help="Where the merchant asked for a credit, such as the email’s date and subject.">
            <Input value={written} maxLength={160} onChange={(e) => setWritten(e.target.value)} />
          </Field>
        ) : null}
        {resolution === 'credit' ? (
          <p className="flex items-start gap-2 text-xs text-fg-muted">
            <FileWarning className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            Without a written request the money goes back to where it came from: a credit kept without one looks like stored value.
          </p>
        ) : null}
      </div>
    </ConfirmDialog>
  )
}
