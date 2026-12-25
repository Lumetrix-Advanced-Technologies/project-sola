import { useState, type ReactNode } from 'react'
import { Store } from 'lucide-react'
import { ops, opsKeys, type TenantDetail } from '@owletly/sdk/modules/ops'
import type { PosDay, PosDayFigures } from '@owletly/sdk/modules/pos'
import { Badge, Button, Card, CardBody, CardHeader, Field, Input, Money, Skeleton } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { useAuditedQuery } from '../../lib/audited'
import { useAccessReason } from '../../lib/access'
import { count } from '../../lib/format'
import { branchRows, posDayVerdict, posMethodLabel, varianceText } from '../../lib/posDay'

/**
 * The workspace's POS day (owlERP POS, public beta B5): the sessions opened on a date of the workspace's time zone, per
 * branch, whether the till's cash plus the recorded wallet and card receipts equal the sales, and the receipts still
 * awaiting the merchant's own statement in books. Counter payments are record-only (D-587, D-1679): Owletly takes no
 * money at the counter. Reading the figures is a read of the workspace's data, recorded in its audit log with the
 * operator's access reason, so it runs only when the operator asks (D-932: opening the tenant reads nothing more).
 */
export function PosDayCard({ t }: { t: TenantDetail }) {
  const { reason } = useAccessReason()
  const [date, setDate] = useState('')
  const [asked, setAsked] = useState<string | null>(null) // the date read ('' = today); null = not read yet
  const q = useAuditedQuery(
    [...opsKeys.tenantPOSDay(t.id, asked || undefined), reason],
    (c) => ops.tenantPOSDay(c, t.id, asked ? { date: asked } : undefined, { reason: reason || undefined }),
    { staleTime: 30_000, enabled: asked !== null && t.modules.pos !== false },
  )
  if (t.modules.pos === undefined) return null // owlERP POS is not in this build

  return (
    <section aria-labelledby="tenant-pos-h">
      <Card>
        <CardHeader
          title={
            <span id="tenant-pos-h" className="inline-flex items-center gap-2">
              <Store className="size-4 text-fg-subtle" aria-hidden="true" />
              POS day
            </span>
          }
          description="Counter sales of one day. Cashiers record wallet and card payments taken on the merchant’s own QR or terminal; Owletly takes no money at the counter."
        />
        <CardBody className="flex flex-col gap-4">
          {t.modules.pos === false ? (
            <p className="text-sm text-fg-muted">owlERP POS is off for this tenant.</p>
          ) : (
            <form
              className="flex flex-wrap items-end gap-3"
              onSubmit={(e) => {
                e.preventDefault()
                setAsked(date)
              }}
            >
              <Field label="Day" help="Empty: today in the workspace’s time zone.">
                <Input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
              </Field>
              <Button type="submit" size="sm" variant="secondary">
                Read the day
              </Button>
              <span className="basis-full text-xs text-fg-subtle">Reads this workspace’s counter figures: recorded in its audit log with your access reason.</span>
            </form>
          )}
          {asked !== null && q.isPending ? <Skeleton className="h-32 w-full" /> : null}
          {q.isError ? <ProblemNotice error={q.error} compact onRetry={() => void q.refetch()} /> : null}
          {q.data ? <DayView d={q.data} /> : null}
        </CardBody>
      </Card>
    </section>
  )
}

function DayView({ d }: { d: PosDay }) {
  const branches = branchRows(d)
  return (
    <div className="flex flex-col gap-4">
      <Figures f={d.total} currency={d.currency} title={`${d.date} (${d.timezone})`} />
      {!d.statements_available ? (
        <p className="text-xs text-fg-muted">owlERP Books does not answer which receipts a statement confirmed: every wallet and card receipt shows as awaiting.</p>
      ) : null}
      {branches.length ? (
        <ul className="flex flex-col gap-3" aria-label="By branch">
          {branches.map((b) => (
            <li key={b.branch_id ?? b.branch_name} className="rounded-md border border-line px-3 py-3">
              <Figures f={b} currency={d.currency} title={b.branch_name || 'Branch'} compact />
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

function Figures({ f, currency, title, compact }: { f: PosDayFigures; currency: string; title: string; compact?: boolean }) {
  const v = posDayVerdict(f, currency)
  const m = (n: number) => <Money minor={n} currency={currency} fraction="auto" />
  return (
    <div className="flex flex-col gap-2" aria-label={title}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-sm font-medium text-fg">{title}</p>
        <Badge tone={v.tone}>{v.label}</Badge>
      </div>
      <p className="text-xs text-fg-muted">{v.detail}</p>
      {f.sessions > 0 ? (
        <>
          <dl className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-4">
            <Fig label={`Sales less refunds (${count(f.sales_count)} sales, ${count(f.returns_count)} returns)`}>{m(f.net_minor)}</Fig>
            <Fig label="Till cash">{m(f.till_cash_minor)}</Fig>
            <Fig label="Recorded wallet and card">{m(f.recorded_receipts_minor)}</Fig>
            <Fig label={`Awaiting a statement (${count(f.awaiting_count)})`}>{m(f.awaiting_minor)}</Fig>
          </dl>
          {!compact ? (
            <ul className="flex flex-col divide-y divide-line text-xs" aria-label="By method">
              {f.methods.map((x) => (
                <li key={x.method} className="flex flex-wrap items-baseline justify-between gap-2 py-1.5">
                  <span className="text-fg">{posMethodLabel(x.method)}</span>
                  <span className="text-fg-muted">
                    {count(x.count)} taken, net {m(x.net_minor)}
                    {x.method !== 'cash' ? <>, {count(x.confirmed_count)} on a statement, {count(x.awaiting_count)} awaiting</> : null}
                  </span>
                </li>
              ))}
            </ul>
          ) : null}
          <p className="text-xs text-fg-muted">
            {count(f.sessions)} {f.sessions === 1 ? 'session' : 'sessions'}
            {f.open_sessions ? `, ${count(f.open_sessions)} still open` : ''}; cash counted {m(f.counted_cash_minor)}, variance{' '}
            {varianceText(f.variance_minor, currency)}
            {f.oversold_sales ? `; ${count(f.oversold_sales)} sold past the stock` : ''}
            {f.late_sales ? `; ${count(f.late_sales)} synced late` : ''}
          </p>
        </>
      ) : null}
    </div>
  )
}

function Fig({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="rounded-md border border-line px-2 py-1.5">
      <dt className="text-fg-subtle">{label}</dt>
      <dd className="font-medium text-fg">{children}</dd>
    </div>
  )
}
