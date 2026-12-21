import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { CalendarCheck, CheckCheck, DownloadCloud, Lock, XCircle } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DataTable, DateTime, Field, Select, Textarea, Tooltip, formatMoney, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION, useCan } from '../lib/access'
import { deskKeys, runAction, useReadAction } from '../lib/actions'
import { MONTH_STATE, closedTotal, latestPerPair, listOf, monthName, monthState, pairLine, previousMonth, recentMonths, type FXProposal, type FetchResult, type RevenueMonth } from '../lib/monthEnd'
import { ProblemNotice, SectionTitle } from './QueryState'

type Decision = 'approve' | 'reject' | 'close'

/**
 * Month-end rates for the AUD total (P2d, founders P2-08 "automated management with HITL"): the rates billing proposed
 * for a month, a person's approval or rejection once the month has ended, and closing the month (its AUD total frozen
 * per holder). Every step is an audited billing action with the operator's name.
 */
export function MonthEndPanel({ now = new Date() }: { now?: Date }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [month, setMonth] = useState(() => previousMonth(now))
  const [decision, setDecision] = useState<Decision | null>(null)
  const [fetching, setFetching] = useState(false)
  const [fetchNote, setFetchNote] = useState<string | null>(null)
  const proposals = useReadAction<unknown>(deskKeys.fx(month), 'billing', 'billing.list_fx_proposals', { month }, { enabled: canRun })
  const months = useReadAction<unknown>(deskKeys.months(), 'billing', 'billing.list_revenue_months', {}, { enabled: canRun })
  const all = listOf<FXProposal>(proposals.data)
  const closed = listOf<RevenueMonth>(months.data)
  const state = monthState(month, all, closed, now)
  const look = MONTH_STATE[state]
  const latest = latestPerPair(all)

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: deskKeys.fx(month) })
    void qc.invalidateQueries({ queryKey: deskKeys.months() })
    void qc.invalidateQueries({ queryKey: ['ops', 'billing'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
  }

  const fetchNow = async () => {
    setFetching(true)
    setFetchNote(null)
    try {
      const r = await runAction<FetchResult>(client, 'billing', 'billing.fetch_fx_rates', { month })
      setFetchNote(r.skipped ? `Nothing fetched: ${r.skipped}.` : r.errors?.length ? `Fetched with problems: ${r.errors.join('; ')}` : `Fetched ${r.proposals.length} rates.`)
      refresh()
    } catch (e) {
      setFetchNote(e instanceof ProblemError ? `${e.detail || e.title} (${e.status} ${e.code})` : 'The rates could not be fetched.')
    } finally {
      setFetching(false)
    }
  }

  const cols: Column<FXProposal>[] = [
    { id: 'pair', header: 'Rate', cell: (p) => <span className="font-medium tabular-nums text-fg">{pairLine(p)}</span> },
    { id: 'asof', header: 'Published', cell: (p) => <span className="tabular-nums">{p.as_of}</span> },
    { id: 'source', header: 'Source', hideOnMobile: true, cell: (p) => <span className="text-xs text-fg-muted">{p.source}</span> },
    {
      id: 'status',
      header: 'Status',
      cell: (p) => (
        <Badge tone={p.status === 'approved' ? 'ok' : p.status === 'rejected' ? 'down' : 'degraded'}>
          {p.status === 'proposed' ? 'Proposed' : p.status === 'approved' ? 'Approved' : 'Rejected'}
        </Badge>
      ),
    },
    {
      id: 'by',
      header: 'Reviewed',
      hideOnMobile: true,
      cell: (p) =>
        p.reviewed_by ? (
          <span className="text-xs text-fg-muted">
            {p.reviewed_by}
            {p.reviewed_at ? (
              <>
                , <DateTime value={p.reviewed_at} format="date" />
              </>
            ) : null}
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">
            fetched <DateTime value={p.fetched_at} format="relative" />
          </span>
        ),
    },
  ]

  return (
    <section aria-labelledby="month-end-h" id="month-end" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="month-end-h"
        description="Month-end rates from the Reserve Bank of Australia and Bangladesh Bank, proposed automatically. A person approves them once the month has ended, then closes the month to freeze its AUD total. Voided invoices reverse in the month they are voided."
      >
        Month-end rates and closing
      </SectionTitle>
      <div className="rounded-lg border border-line bg-surface">
        <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line px-4 py-3">
          <div className="flex flex-wrap items-end gap-3">
            <Field label="Month" className="w-44">
              <Select size="sm" value={month} onChange={(e) => setMonth(e.target.value)} options={recentMonths(13, now).map((m) => ({ value: m, label: monthName(m) }))} />
            </Field>
            <div className="flex flex-col gap-1 pb-0.5">
              <Badge tone={look.tone}>{look.label}</Badge>
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            <Tooltip content={canRun ? 'Read the published rates now (the job does this every 6 hours).' : NO_PERMISSION}>
              <span className="inline-flex">
                <Button size="sm" variant="secondary" icon={<DownloadCloud />} loading={fetching} disabled={!canRun || state === 'closed'} onClick={() => void fetchNow()}>
                  Fetch now
                </Button>
              </span>
            </Tooltip>
            <Button size="sm" variant="secondary" icon={<XCircle />} disabled={!canRun || state !== 'to_review'} onClick={() => setDecision('reject')}>
              Reject…
            </Button>
            <Button size="sm" icon={<CheckCheck />} disabled={!canRun || state !== 'to_review'} onClick={() => setDecision('approve')}>
              Approve rates…
            </Button>
            <Button size="sm" variant="danger" icon={<Lock />} disabled={!canRun || state !== 'approved'} onClick={() => setDecision('close')}>
              Close month…
            </Button>
          </div>
        </div>
        <div className="flex flex-col gap-3 p-4">
          <p className="text-sm text-fg-muted" aria-live="polite">
            {monthName(month)}: {look.next}
            {fetchNote ? <span className="block text-fg">{fetchNote}</span> : null}
          </p>
          {!canRun ? (
            <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
          ) : proposals.isError ? (
            <ProblemNotice error={proposals.error} compact onRetry={() => void proposals.refetch()} retrying={proposals.isFetching} />
          ) : (
            <DataTable
              columns={cols}
              rows={latest}
              loading={proposals.isPending}
              getRowId={(p) => p.id}
              density="compact"
              caption={`Rates proposed for ${monthName(month)}`}
              empty="No rates proposed for this month yet."
            />
          )}
        </div>
      </div>
      <ClosedMonths months={closed} loading={months.isPending && canRun} />
      <DecisionDialog
        decision={decision}
        month={month}
        onClose={() => setDecision(null)}
        onDone={(text) => {
          toast({ tone: 'ok', title: text, description: 'Audited with your name.' })
          refresh()
          setDecision(null)
        }}
      />
    </section>
  )
}

function ClosedMonths({ months, loading }: { months: RevenueMonth[]; loading: boolean }) {
  const cols: Column<RevenueMonth>[] = [
    { id: 'month', header: 'Month', cell: (m) => <span className="font-medium text-fg">{monthName(m.month)}</span> },
    {
      id: 'total',
      header: 'Net revenue',
      align: 'right',
      cell: (m) => {
        const t = closedTotal(m)
        return t === null ? '—' : <span className="tabular-nums">{formatMoney(t, { currency: m.reporting_currency })}</span>
      },
    },
    {
      id: 'closed',
      header: 'Closed',
      hideOnMobile: true,
      cell: (m) => (
        <span className="text-xs text-fg-muted">
          {m.closed_by}, <DateTime value={m.closed_at} format="date" />
        </span>
      ),
    },
    { id: 'rates', header: 'Rates used', hideOnMobile: true, cell: (m) => <span className="text-xs text-fg-muted">{m.rates.map((r) => `${r.from}→${r.to} ${r.rate}`).join(' · ') || '—'}</span> },
  ]
  return (
    <div className="flex flex-col gap-2">
      <h3 className="flex items-center gap-2 text-sm font-medium text-fg">
        <CalendarCheck className="size-4 text-fg-subtle" aria-hidden="true" />
        Closed months
      </h3>
      <DataTable columns={cols} rows={months} loading={loading} getRowId={(m) => m.month} density="compact" caption="Closed revenue months" empty="No month closed yet." />
    </div>
  )
}

function DecisionDialog({ decision, month, onClose, onDone }: { decision: Decision | null; month: string; onClose: () => void; onDone: (text: string) => void }) {
  const client = useOwletlyClient()
  const [note, setNote] = useState('')
  const name = monthName(month)
  const close = decision === 'close'
  return (
    <ConfirmDialog
      open={decision !== null}
      onClose={() => {
        setNote('')
        onClose()
      }}
      tone={close ? 'danger' : 'default'}
      requireText={close ? month : undefined}
      size="md"
      title={decision === 'approve' ? `Approve the rates for ${name}?` : decision === 'reject' ? `Reject the rates for ${name}?` : `Close ${name}?`}
      description={
        decision === 'approve'
          ? 'Each rate enters the FX table dated as published and converts that month’s revenue into AUD. Check them against their sources first.'
          : decision === 'reject'
            ? 'The rates stay out of the revenue report. Fetch them again or enter them by hand, then approve.'
            : 'The month’s AUD total per holder and the rates used are frozen. A closed month never changes; a later void reverses in the month it is voided.'
      }
      confirmLabel={decision === 'approve' ? 'Approve' : decision === 'reject' ? 'Reject' : 'Close month'}
      onConfirm={async () => {
        if (decision === 'reject' && note.trim().length < 3) throw new Error('Say why the rates are wrong: the note is kept with them.')
        try {
          if (close) await runAction(client, 'billing', 'billing.close_month', { month, note: note.trim() || undefined }, { confirm: true, reason: note.trim() || `close ${month}` })
          else await runAction(client, 'billing', 'billing.review_fx_rates', { month, decision, note: note.trim() || undefined }, { reason: note.trim() || undefined })
        } catch (e) {
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        setNote('')
        onDone(decision === 'approve' ? `Rates for ${name} approved` : decision === 'reject' ? `Rates for ${name} rejected` : `${name} closed`)
      }}
    >
      <Field label={decision === 'reject' ? 'What is wrong' : 'Note'} required={decision === 'reject'} help="Kept with the rates and in the audit log.">
        <Textarea rows={2} value={note} maxLength={500} onChange={(e) => setNote(e.target.value)} />
      </Field>
    </ConfirmDialog>
  )
}
