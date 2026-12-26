import { useNavigate } from 'react-router'
import { X } from 'lucide-react'
import { books, booksKeys, type AgeBucket, type AgedReport } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Money, SkeletonText, cn } from '@owletly/ui'
import { minorToCsv } from '../../lib/csv'
import { formatBizDate } from '../../lib/dates'
import { useFilterParams } from '../../../../lib/hooks'
import { AGE_BUCKET, AGE_BUCKETS, INVOICE_KIND } from '../../lib/labels'
import { ProblemNotice } from '../../lib/problem'
import { AgeBars } from '../AgeBars'
import { AsOfDate, CsvButton } from '../controls'
import { DocNumber, Panel, SectionTitle, TOTAL_ROW } from '../ui'
import { ReportToolbar, useAsOfParam } from './shared'

export function AgedReportView({ kind }: { kind: 'receivable' | 'payable' }) {
  const navigate = useNavigate()
  const [asOf, setAsOf] = useAsOfParam()
  const [params, setParams] = useFilterParams()
  const bucket = (AGE_BUCKETS as string[]).includes(params.get('bucket') ?? '') ? (params.get('bucket') as AgeBucket) : null
  const p = { as_of: asOf }
  const q = useOwletlyQuery(booksKeys.reports(kind === 'receivable' ? 'aged-receivables' : 'aged-payables', p), (c, { signal }) =>
    kind === 'receivable' ? books.agedReceivables(c, p, { signal }) : books.agedPayables(c, p, { signal }),
  )
  const r = q.data
  const name = kind === 'receivable' ? 'aged-receivables' : 'aged-payables'
  const items = (r?.items ?? [])
    .filter((i) => !bucket || i.bucket === bucket)
    .sort((a, b) => b.days_overdue - a.days_overdue || b.amount_due_minor - a.amount_due_minor)
  return (
    <>
      <ReportToolbar aside={<CsvButton report={name} parts={[asOf]} disabled={!r} rows={() => (r ? agedCsv(r) : [])} />}>
        <AsOfDate value={asOf} onChange={setAsOf} id="aged-as-of" />
      </ReportToolbar>
      {q.isError ? (
        <ProblemNotice error={q.error} title="The ageing could not be built" onRetry={() => void q.refetch()} />
      ) : !r ? (
        <Panel className="p-5">
          <SkeletonText lines={10} />
        </Panel>
      ) : (
        <div className="flex flex-col gap-6">
          <div className="grid gap-6 2xl:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)]">
            <Panel className="px-5 py-4">
              <SectionTitle className="mb-1" aside={<Money minor={r.total_minor} currency={r.currency} className="font-display text-lg font-semibold" />}>
                {kind === 'receivable' ? 'Owed to you' : 'You owe'}
              </SectionTitle>
              <p className="mb-3 text-xs text-fg-subtle">
                Open documents on {formatBizDate(r.as_of)}, by days past their due date. Pick a row to list its documents.
              </p>
              <AgeBars
                totals={r.totals}
                total={r.total_minor}
                currency={r.currency}
                linkTo={(b) => `?${new URLSearchParams({ ...(params.get('as_of') ? { as_of: params.get('as_of')! } : {}), bucket: b }).toString()}`}
              />
            </Panel>
            <Panel className="overflow-hidden">
              <h3 className="border-b border-line px-4 py-2.5 font-display text-md font-medium text-fg">
                {kind === 'receivable' ? 'By customer' : 'By supplier'}
              </h3>
              <div className="owletly-scroll relative max-h-[420px] overflow-auto">
                <table className="w-full min-w-[640px] border-collapse text-sm">
                  <caption className="sr-only">Balances by partner and age</caption>
                  <thead className="sticky top-0 bg-surface-2">
                    <tr className="text-xs text-fg-subtle">
                      <th scope="col" className="px-4 py-2 text-left font-medium">
                        Name
                      </th>
                      {AGE_BUCKETS.map((b) => (
                        <th key={b} scope="col" className="px-3 py-2 text-right font-medium">
                          {AGE_BUCKET[b]}
                        </th>
                      ))}
                      <th scope="col" className="px-4 py-2 text-right font-medium">
                        Total
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {r.partners.map((pt) => (
                      <tr key={`${pt.contact_id ?? ''}${pt.partner_name}`} className="border-t border-line">
                        <td className="min-w-[11rem] px-4 py-2 text-fg">{pt.partner_name || 'No name'}</td>
                        {AGE_BUCKETS.map((b) => (
                          <td key={b} className="px-3 py-2 text-right">
                            {pt.buckets[b] ? (
                              <Money minor={pt.buckets[b]} currency={r.currency} className={b === '90_plus' || b === '61_90' ? 'font-medium' : ''} />
                            ) : (
                              <span className="text-fg-faint">—</span>
                            )}
                          </td>
                        ))}
                        <td className="px-4 py-2 text-right font-medium">
                          <Money minor={pt.total_minor} currency={r.currency} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                  <tfoot className="sticky bottom-0 bg-surface">
                    <tr className={TOTAL_ROW}>
                      <th scope="row" className="px-4 py-2 text-left">
                        Total
                      </th>
                      {AGE_BUCKETS.map((b) => (
                        <td key={b} className="px-3 py-2 text-right">
                          <Money minor={r.totals[b] ?? 0} currency={r.currency} />
                        </td>
                      ))}
                      <td className="px-4 py-2 text-right">
                        <Money minor={r.total_minor} currency={r.currency} />
                      </td>
                    </tr>
                  </tfoot>
                </table>
              </div>
              {r.partners.length === 0 ? <p className="px-4 py-6 text-center text-sm text-fg-muted">Nothing open on this date.</p> : null}
            </Panel>
          </div>

          <section aria-labelledby="aged-items">
            <SectionTitle
              id="aged-items"
              className="mb-3"
              aside={
                bucket ? (
                  <Button size="sm" variant="ghost" icon={<X />} onClick={() => setParams({ bucket: '' })}>
                    Show every age
                  </Button>
                ) : null
              }
            >
              {bucket ? `Documents ${AGE_BUCKET[bucket].toLowerCase()}` : 'Open documents'}
            </SectionTitle>
            <Panel className="overflow-hidden">
              <div className="owletly-scroll relative overflow-x-auto">
                <table className="w-full min-w-[640px] border-collapse text-sm">
                  <caption className="sr-only">Open documents</caption>
                  <thead>
                    <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                      <th scope="col" className="h-9 px-4 text-left font-medium">
                        Document
                      </th>
                      <th scope="col" className="h-9 px-3 text-left font-medium">
                        Name
                      </th>
                      <th scope="col" className="h-9 px-3 text-left font-medium">
                        Due
                      </th>
                      <th scope="col" className="h-9 px-3 text-right font-medium">
                        Days late
                      </th>
                      <th scope="col" className="h-9 px-4 text-right font-medium">
                        Due amount
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((i) => (
                      <tr
                        key={i.invoice_id}
                        className="cursor-pointer border-b border-line last:border-0 hover:bg-surface-2/60"
                        onClick={() => navigate(`/books/invoices/${i.invoice_id}`)}
                      >
                        <td className="px-4 py-2">
                          <DocNumber value={i.number} to={`/books/invoices/${i.invoice_id}`} />
                          <span className="block text-xs text-fg-subtle">
                            {INVOICE_KIND[i.kind].short}
                            {i.order_number ? `, order ${i.order_number}` : ''}
                          </span>
                        </td>
                        <td className="px-3 py-2 text-fg">{i.partner_name || '—'}</td>
                        <td className="whitespace-nowrap px-3 py-2">{formatBizDate(i.due_date)}</td>
                        <td
                          className={cn(
                            'px-3 py-2 text-right tabular-nums',
                            i.days_overdue > 60 ? 'font-medium text-down' : i.days_overdue > 0 ? 'text-fg' : 'text-fg-subtle',
                          )}
                        >
                          {i.days_overdue > 0 ? i.days_overdue : 'Not due'}
                        </td>
                        <td className="px-4 py-2 text-right">
                          <Money minor={i.amount_due_minor} currency={r.currency} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {items.length === 0 ? <p className="px-4 py-6 text-center text-sm text-fg-muted">No open documents{bucket ? ' in this age band' : ''}.</p> : null}
            </Panel>
          </section>
        </div>
      )}
    </>
  )
}

function agedCsv(r: AgedReport) {
  return [
    [r.kind === 'receivable' ? 'Aged receivables as of' : 'Aged payables as of', r.as_of],
    [],
    ['Name', ...AGE_BUCKETS.map((b) => AGE_BUCKET[b]), 'Total'],
    ...r.partners.map((p) => [p.partner_name, ...AGE_BUCKETS.map((b) => minorToCsv(p.buckets[b] ?? 0)), minorToCsv(p.total_minor)]),
    ['Total', ...AGE_BUCKETS.map((b) => minorToCsv(r.totals[b] ?? 0)), minorToCsv(r.total_minor)],
    [],
    ['Document', 'Kind', 'Name', 'Order', 'Issued', 'Due', 'Days late', 'Age', 'Due amount'],
    ...r.items.map((i) => [
      i.number,
      INVOICE_KIND[i.kind].short,
      i.partner_name,
      i.order_number,
      i.issue_date,
      i.due_date,
      i.days_overdue,
      AGE_BUCKET[i.bucket],
      minorToCsv(i.amount_due_minor),
    ]),
  ]
}
