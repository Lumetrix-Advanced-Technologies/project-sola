import { books, booksKeys, type VatRow, type VatSummary } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Money, SkeletonText, cn } from '@owletly/ui'
import { minorToCsv } from '../../lib/csv'
import { formatRate, mushakNote } from '../../lib/labels'
import { ProblemNotice } from '../../lib/problem'
import { CsvButton, DateRange, rangeLabel, validRange } from '../controls'
import { CheckMark, Panel, TOTAL_ROW } from '../ui'
import { ReportToolbar, useRangeParams } from './shared'

/** Mushak-9.1 style VAT summary: output VAT on supplies, input VAT on purchases, the net to pay. */
export function VatReport() {
  const r = useRangeParams('month')
  const range = validRange(r.from, r.to)
  const q = useOwletlyQuery(booksKeys.reports('vat-summary', range ?? undefined), (c, { signal }) => books.vatSummary(c, range ?? undefined, { signal }), {
    enabled: Boolean(range),
  })
  const v = q.data
  return (
    <>
      <ReportToolbar
        aside={
          <CsvButton
            report="vat-summary"
            parts={[r.from, r.to]}
            disabled={!v}
            rows={() =>
              v
                ? [
                    ['VAT summary (Mushak-9.1 style)', rangeLabel(v.from, v.to)],
                    [],
                    ['Part', 'Note', 'Code', 'Tax', 'Rate', 'Value (base)', 'VAT'],
                    ...v.output.map((x) => [
                      'Supply (output)',
                      mushakNote(x.mushak_code),
                      x.code,
                      x.name,
                      formatRate(x.rate_bps),
                      minorToCsv(x.base_minor),
                      minorToCsv(x.tax_minor),
                    ]),
                    ['Supply (output)', '', '', 'Total', '', minorToCsv(v.sales_base_minor), minorToCsv(v.output_vat_minor)],
                    ...v.input.map((x) => [
                      'Purchase (input)',
                      mushakNote(x.mushak_code),
                      x.code,
                      x.name,
                      formatRate(x.rate_bps),
                      minorToCsv(x.base_minor),
                      minorToCsv(x.tax_minor),
                    ]),
                    ['Purchase (input)', '', '', 'Total', '', minorToCsv(v.purchase_base_minor), minorToCsv(v.input_vat_minor)],
                    [],
                    ['', '', '', 'Net VAT payable', '', '', minorToCsv(v.net_vat_payable_minor)],
                    ['', '', '', 'Matches the ledger', '', '', v.reconciled_to_ledger ? 'yes' : 'no'],
                  ]
                : []
            }
          />
        }
      >
        <DateRange idPrefix="vat" from={r.from} to={r.to} onChange={r.set} />
      </ReportToolbar>
      {q.isError ? (
        <ProblemNotice error={q.error} title="The VAT summary could not be built" onRetry={() => void q.refetch()} />
      ) : !v ? (
        <Panel className="p-5">
          <SkeletonText lines={10} />
        </Panel>
      ) : (
        <VatBody v={v} />
      )}
    </>
  )
}

function VatBody({ v }: { v: VatSummary }) {
  const payable = v.net_vat_payable_minor
  return (
    <div className="flex flex-col gap-6">
      <Panel className="px-5 py-4">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <dl className="flex flex-wrap items-end gap-x-6 gap-y-2">
            <div>
              <dt className="text-xs text-fg-muted">Output VAT</dt>
              <dd>
                <Money minor={v.output_vat_minor} className="font-display text-lg font-semibold" />
              </dd>
            </div>
            <span className="pb-1 text-fg-subtle" aria-hidden="true">
              −
            </span>
            <div>
              <dt className="text-xs text-fg-muted">Input VAT credit</dt>
              <dd>
                <Money minor={v.input_vat_minor} className="font-display text-lg font-semibold" />
              </dd>
            </div>
            <span className="pb-1 text-fg-subtle" aria-hidden="true">
              =
            </span>
            <div>
              <dt className="text-xs text-fg-muted">{payable >= 0 ? 'Net VAT to pay' : 'Carried forward'}</dt>
              <dd>
                <Money minor={Math.abs(payable)} className="border-b-[3px] border-double border-fg/70 font-display text-xl font-semibold" />
              </dd>
            </div>
          </dl>
          <CheckMark
            ok={v.reconciled_to_ledger}
            okLabel="Matches the VAT accounts in the ledger"
            offBy={v.output_vat_minor - v.input_vat_minor - (v.ledger_output_vat_minor - v.ledger_input_vat_minor)}
          />
        </div>
        <p className="mt-2 text-xs text-fg-subtle">
          {rangeLabel(v.from, v.to)}. A summary to prepare the Mushak-9.1 return from; file the return itself on the NBR VAT portal.
          {!v.reconciled_to_ledger ? ' The ledger has VAT posted outside invoices and bills (for example a manual entry); check those before filing.' : ''}
        </p>
      </Panel>
      <VatTable title="Part 3: supplies (output VAT)" rows={v.output} base={v.sales_base_minor} tax={v.output_vat_minor} ledger={v.ledger_output_vat_minor} />
      <VatTable title="Part 4: purchases (input VAT)" rows={v.input} base={v.purchase_base_minor} tax={v.input_vat_minor} ledger={v.ledger_input_vat_minor} />
    </div>
  )
}

function VatTable({ title, rows, base, tax, ledger }: { title: string; rows: VatRow[]; base: number; tax: number; ledger: number }) {
  const sorted = [...rows].sort((a, b) => noteNo(a.mushak_code) - noteNo(b.mushak_code))
  return (
    <Panel className="overflow-hidden">
      <h3 className="border-b border-line px-4 py-2.5 font-display text-md font-medium text-fg">{title}</h3>
      <div className="owletly-scroll relative overflow-x-auto">
        <table className="w-full min-w-[600px] table-fixed border-collapse text-sm">
          <caption className="sr-only">{title}</caption>
          {/* Same column widths in Part 3 and Part 4, so the two tables read as one return. */}
          <colgroup>
            <col className="w-[14%]" />
            <col />
            <col className="w-[10%]" />
            <col className="w-[18%]" />
            <col className="w-[16%]" />
          </colgroup>
          <thead>
            <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
              <th scope="col" className="h-9 px-4 text-left font-medium">
                Note
              </th>
              <th scope="col" className="h-9 px-3 text-left font-medium">
                Tax
              </th>
              <th scope="col" className="h-9 px-3 text-right font-medium">
                Rate
              </th>
              <th scope="col" className="h-9 px-3 text-right font-medium">
                Value
              </th>
              <th scope="col" className="h-9 px-4 text-right font-medium">
                VAT
              </th>
            </tr>
          </thead>
          <tbody>
            {sorted.map((x) => (
              <tr key={x.tax_id} className={cn('border-b border-line', x.base_minor === 0 && x.tax_minor === 0 && 'text-fg-subtle')}>
                <td className="whitespace-nowrap px-4 py-2">{mushakNote(x.mushak_code)}</td>
                <td className="px-3 py-2">
                  <span className="mr-2 font-mono text-xs text-fg-subtle">{x.code}</span>
                  {x.name}
                </td>
                <td className="px-3 py-2 text-right tabular-nums">{formatRate(x.rate_bps)}</td>
                <td className="px-3 py-2 text-right">
                  <Money minor={x.base_minor} className={x.base_minor === 0 ? 'text-fg-faint' : ''} />
                </td>
                <td className="px-4 py-2 text-right">
                  <Money minor={x.tax_minor} className={x.tax_minor === 0 ? 'text-fg-faint' : ''} />
                </td>
              </tr>
            ))}
          </tbody>
          <tfoot>
            <tr className={TOTAL_ROW}>
              <th scope="row" colSpan={3} className="px-4 py-2.5 text-left">
                Total
              </th>
              <td className="px-3 py-2.5 text-right">
                <Money minor={base} />
              </td>
              <td className="px-4 py-2.5 text-right">
                <Money minor={tax} />
              </td>
            </tr>
          </tfoot>
        </table>
      </div>
      {ledger !== tax ? (
        <p className="border-t border-line px-4 py-2 text-xs text-fg-subtle">
          The VAT account in the ledger shows <Money minor={ledger} /> for the period.
        </p>
      ) : null}
    </Panel>
  )
}

function noteNo(code: string): number {
  const m = /note-(\d+)/i.exec(code)
  return m ? Number(m[1]) : 999
}
