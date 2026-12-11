import { useState, type ChangeEvent } from 'react'
import { Link } from 'react-router'
import { FileUp, RotateCw } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type Connection, type SettlementImport } from '@owletly/sdk/modules/connect'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, Dialog, Field, Money, Skeleton, Textarea, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../lib/access'
import { SETTLEMENT_CSV_HEADER, SETTLEMENT_STATUS, settlementCsvProblem } from '../lib/decisions'
import { problemMessage, ProblemNotice } from '../lib/problem'

/**
 * A channel's gateway settlement reports (NEW-12, P2h): imported automatically where the gateway offers them, or as a
 * CSV; every matched line books its fee (also a fee kept on a refund) as an expense; the rest goes to the
 * reconciliation queue. "Match again" re-runs an import's open lines once their cause is fixed (recovery).
 */
export function Settlements({ connection: c, canManage }: { connection: Connection; canManage: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [importing, setImporting] = useState(false)
  const q = useOwletlyQuery(connectKeys.settlements(c.id), (cl, { signal }) => connect.listSettlements(cl, c.id, { signal }), { staleTime: 15_000 })
  const rerun = useOwletlyMutation((cl, s: SettlementImport) => connect.rerunSettlement(cl, s.id), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: connectKeys.settlements(c.id) })
      void qc.invalidateQueries({ queryKey: ['connect', 'reconciliation'] })
      toast({ tone: r.resolved ? 'ok' : 'neutral', title: r.resolved ? `${r.resolved} ${r.resolved === 1 ? 'line' : 'lines'} matched` : 'Nothing new matched', description: r.resolved ? 'They are booked now.' : 'Fix the cause shown in the queue, then try again.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not matched', description: problemMessage(e) }),
  })
  const rows = q.data?.data ?? []
  const queued = rows.reduce((n, s) => n + s.queued, 0)

  return (
    <Card>
      <CardHeader
        title="Settlement reports"
        description="What the payment gateway paid out, line by line. Owletly books the fees, including fees kept on refunds, and matches each sale to its order."
        actions={
          <Button size="sm" variant="secondary" icon={<FileUp />} disabled={!canManage || c.status === 'disconnected'} title={canManage ? undefined : NO_PERMISSION} onClick={() => setImporting(true)}>
            Import a report
          </Button>
        }
      />
      <CardBody className="flex flex-col gap-3">
        {queued > 0 ? (
          <p className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-degraded/30 bg-degraded/6 px-3 py-2 text-sm text-fg">
            <span>
              {queued} {queued === 1 ? 'line waits' : 'lines wait'} for you: Owletly could not match {queued === 1 ? 'it' : 'them'} to an order.
            </span>
            <Link to={`/apps/reconciliation?connection=${c.id}`} className="font-medium underline underline-offset-4">
              Open the queue
            </Link>
          </p>
        ) : null}
        {q.isPending ? (
          <Skeleton className="h-16 rounded-lg" />
        ) : q.isError ? (
          <ProblemNotice error={q.error} title="Settlement reports could not be loaded" compact onRetry={() => void q.refetch()} />
        ) : rows.length === 0 ? (
          <p className="text-sm text-fg-muted">No settlement report yet. Import the gateway’s CSV, or wait for the next one Owletly reads.</p>
        ) : (
          <ul className="flex flex-col divide-y divide-line">
            {rows.map((s) => {
              const st = SETTLEMENT_STATUS[s.status]
              return (
                <li key={s.id} className="flex flex-wrap items-center justify-between gap-3 py-2.5 text-sm">
                  <div className="min-w-0">
                    <p className="font-medium text-fg">
                      <span className="font-mono text-xs">{s.external_id}</span> · <DateTime value={s.settled_at} format="date" />
                    </p>
                    <p className="text-fg-muted">
                      {s.lines} lines · net <Money minor={s.net_minor} currency={s.currency} fraction="auto" /> · fees <Money minor={s.fees_minor} currency={s.currency} fraction="auto" />
                      {s.refunds_minor ? (
                        <>
                          {' '}
                          · refunds <Money minor={s.refunds_minor} currency={s.currency} fraction="auto" />
                        </>
                      ) : null}{' '}
                      · {s.source === 'csv' ? 'imported CSV' : 'read from the gateway'}
                    </p>
                  </div>
                  <span className="flex items-center gap-2">
                    <Badge tone={st.tone}>{s.queued ? `${s.matched} matched, ${s.queued} waiting` : st.label}</Badge>
                    {s.queued ? (
                      <Button size="sm" variant="ghost" icon={<RotateCw />} loading={rerun.isPending && rerun.variables?.id === s.id} disabled={!canManage} onClick={() => rerun.mutate(s)}>
                        Match again
                      </Button>
                    ) : null}
                  </span>
                </li>
              )
            })}
          </ul>
        )}
      </CardBody>
      {importing ? <ImportDialog connection={c} onClose={() => setImporting(false)} /> : null}
    </Card>
  )
}

function ImportDialog({ connection: c, onClose }: { connection: Connection; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [csv, setCsv] = useState('')
  const [touched, setTouched] = useState(false)
  const problem = touched ? settlementCsvProblem(csv) : null
  const m = useOwletlyMutation((cl) => connect.importSettlementCsv(cl, c.id, csv), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: connectKeys.settlements(c.id) })
      void qc.invalidateQueries({ queryKey: ['connect', 'reconciliation'] })
      const queued = r.data.reduce((n, s) => n + s.queued, 0)
      toast({
        tone: queued ? 'neutral' : 'ok',
        title: `${r.data.length} ${r.data.length === 1 ? 'report' : 'reports'} imported`,
        description: queued ? `${queued} ${queued === 1 ? 'line waits' : 'lines wait'} for you in the reconciliation queue.` : 'Every line matched its order and is booked.',
      })
      onClose()
    },
  })
  const onFile = async (e: ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0]
    if (f) setCsv(await f.text())
  }
  return (
    <Dialog
      open
      size="lg"
      onClose={() => !m.isPending && onClose()}
      title="Import a settlement report"
      description="A CSV from the payment gateway. Importing the same report again changes nothing."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={m.isPending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={m.isPending}
            onClick={() => {
              setTouched(true)
              if (!settlementCsvProblem(csv)) m.mutate()
            }}
          >
            Import
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 pb-2">
        <Field label="CSV file">
          <input type="file" accept=".csv,text/csv" onChange={(e) => void onFile(e)} className="text-sm text-fg file:mr-3 file:rounded-md file:border file:border-line file:bg-surface-2 file:px-3 file:py-1.5 file:text-sm file:text-fg" />
        </Field>
        <Field label="Or paste it" help={`First row: ${SETTLEMENT_CSV_HEADER}. Type is sale, refund, fee or adjustment; amounts in taka or dollars, not cents.`} error={problem ?? undefined}>
          <Textarea value={csv} onChange={(e) => setCsv(e.target.value)} rows={8} spellCheck={false} className="font-mono text-xs" />
        </Field>
        {m.error ? <ProblemNotice error={m.error} compact /> : null}
      </div>
    </Dialog>
  )
}
