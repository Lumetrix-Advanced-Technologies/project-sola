import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { CalendarClock, Play } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DataTable, DateTime, Tooltip, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION, useCan } from '../lib/access'
import { deskKeys, runAction, useReadAction } from '../lib/actions'
import { CHANGE_LOOK, changeLine, changeState, parseTaxSchedule, type TaxRateChange } from '../lib/taxSchedule'
import { countryName } from '../lib/taxRegimes'
import { ProblemNotice, SectionTitle } from './QueryState'

/**
 * Tax-rate changes with advance notice (P2t, founders P2-11): every scheduled statutory change, whether the owners of
 * that country were told, and what the switch moved on the day (workspaces, tax codes, products). Schedule one with a
 * rate override that has an effective date and a source (Operator overrides, below on this page).
 */
export function TaxRateSchedule({ now = new Date() }: { now?: Date }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const q = useReadAction<unknown>(deskKeys.taxChanges(), 'books', 'books.tax_rate_changes', { run: false }, { enabled: canRun })
  const [confirm, setConfirm] = useState(false)
  const s = parseTaxSchedule(q.data)
  const cols: Column<TaxRateChange>[] = [
    { id: 'when', header: 'From', cell: (c) => <span className="tabular-nums font-medium text-fg">{c.effective_from}</span> },
    { id: 'country', header: 'Country', cell: (c) => countryName(c.country) },
    { id: 'rate', header: 'Change', cell: (c) => <span className="tabular-nums">{changeLine(c)}</span> },
    {
      id: 'state',
      header: 'State',
      cell: (c) => {
        const st = changeState(c, s.noticeDays, now)
        return (
          <span className="flex flex-col gap-0.5">
            <Badge tone={CHANGE_LOOK[st].tone}>{CHANGE_LOOK[st].label}</Badge>
            {c.notice_sent_at && !c.applied_at ? (
              <span className="text-2xs text-fg-subtle">
                told <DateTime value={c.notice_sent_at} format="date" />
              </span>
            ) : null}
          </span>
        )
      },
    },
    {
      id: 'moved',
      header: 'Moved',
      hideOnMobile: true,
      cell: (c) =>
        c.applied_at ? (
          <span className="text-xs text-fg-muted">
            {c.workspaces} workspaces, {c.codes_updated} tax codes, {c.products_updated} products
            {c.products_skipped ? <span className="block text-fg-subtle">Skipped: {c.products_skipped}</span> : null}
          </span>
        ) : (
          <span className="text-xs text-fg-faint">—</span>
        ),
    },
    { id: 'source', header: 'Source', hideOnMobile: true, cell: (c) => <span className="break-words text-xs text-fg-muted">{c.source || '—'}</span> },
  ]
  return (
    <section aria-labelledby="tax-schedule-h" id="tax-schedule" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="tax-schedule-h"
        description={`A statutory rate change is applied automatically with notice (P2-11): owners of every workspace in that country are told ${s.noticeDays} days before, and on the date their books tax code and products move to the new rate. Schedule one with an operator override that has an effective date and a source. Not tax advice.`}
        aside={
          <Tooltip content={canRun ? 'Send due notices and apply changes whose date has come, now (the job runs hourly).' : NO_PERMISSION}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<Play />} disabled={!canRun} onClick={() => setConfirm(true)}>
                Run the switch now…
              </Button>
            </span>
          </Tooltip>
        }
      >
        <span className="inline-flex items-center gap-2">
          <CalendarClock className="size-4 text-fg-subtle" aria-hidden="true" />
          Scheduled rate changes
        </span>
      </SectionTitle>
      {canRun && s.undated.length ? (
        <p role="status" className="rounded-lg border border-degraded/30 bg-degraded/6 px-3 py-2.5 text-sm text-fg">
          Rate overrides without an effective date: {s.undated.join(', ')}. They apply to billing, sales and new workspaces
          but never move the tax codes stored in merchants' books. Give each an effective date (today for an immediate
          change), then run the switch.
        </p>
      ) : null}
      {!canRun ? (
        <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <DataTable columns={cols} rows={s.changes} loading={q.isPending} getRowId={(c) => c.id || `${c.country}:${c.code}:${c.effective_from}`} density="compact" caption="Scheduled tax-rate changes" empty="No rate change is scheduled." />
      )}
      <ConfirmDialog
        open={confirm}
        onClose={() => setConfirm(false)}
        title="Run the tax-rate switch now?"
        description="Owners of changes inside the notice window are told now, and every change whose date has come is applied: books tax codes and products move to the new rate, audited per workspace. Changes already done are not repeated."
        confirmLabel="Run now"
        onConfirm={async () => {
          try {
            await runAction(client, 'books', 'books.tax_rate_changes', { run: true }, { reason: 'run the tax-rate switch now' })
          } catch (e) {
            throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
          }
          void qc.invalidateQueries({ queryKey: deskKeys.taxChanges() })
          toast({ tone: 'ok', title: 'Tax-rate switch ran', description: 'Notices and changes that were due are done.' })
          setConfirm(false)
        }}
      />
    </section>
  )
}
