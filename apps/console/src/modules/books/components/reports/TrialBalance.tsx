import { useState } from 'react'
import { books, booksKeys, type AccountType, type TrialBalanceRow } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Money, SkeletonText, Switch } from '@owletly/ui'
import { minorToCsv } from '../../lib/csv'
import { ACCOUNT_TYPE, ACCOUNT_TYPES } from '../../lib/labels'
import { ProblemNotice } from '../../lib/problem'
import { CsvButton, DateRange, rangeLabel, validRange } from '../controls'
import { AccountName, CheckMark, Panel, SideAmount, TOTAL_ROW } from '../ui'
import { ReportToolbar, useRangeParams } from './shared'

export function TrialBalanceReport() {
  const r = useRangeParams()
  const [zero, setZero] = useState(false)
  const range = validRange(r.from, r.to)
  const params = range ? { ...range, include_zero: zero || undefined } : undefined
  const q = useOwletlyQuery(booksKeys.reports('trial-balance', params), (c, { signal }) => books.trialBalance(c, params, { signal }), {
    enabled: Boolean(range) && r.ready,
  })
  const tb = q.data
  const rows = tb?.rows ?? []
  const byType = ACCOUNT_TYPES.map((t) => ({
    type: t,
    rows: rows.filter((x) => x.type === t),
  })).filter((g) => g.rows.length)

  return (
    <>
      <ReportToolbar
        aside={
          <CsvButton
            report="trial-balance"
            parts={[r.from, r.to]}
            disabled={!tb}
            rows={() => [
              ['Trial balance', rangeLabel(r.from, r.to)],
              [],
              ['Code', 'Account', 'Type', 'Opening debit', 'Opening credit', 'Debit', 'Credit', 'Closing debit', 'Closing credit'],
              ...rows.map((x) => [
                x.code,
                x.name,
                x.type,
                minorToCsv(x.opening_debit_minor),
                minorToCsv(x.opening_credit_minor),
                minorToCsv(x.debit_minor),
                minorToCsv(x.credit_minor),
                minorToCsv(x.closing_debit_minor),
                minorToCsv(x.closing_credit_minor),
              ]),
              tb
                ? [
                    '',
                    'Total',
                    '',
                    minorToCsv(tb.totals.opening_debit_minor),
                    minorToCsv(tb.totals.opening_credit_minor),
                    minorToCsv(tb.totals.debit_minor),
                    minorToCsv(tb.totals.credit_minor),
                    minorToCsv(tb.totals.closing_debit_minor),
                    minorToCsv(tb.totals.closing_credit_minor),
                  ]
                : [],
            ]}
          />
        }
      >
        <DateRange idPrefix="tb" from={r.from} to={r.to} onChange={r.set} />
        <label className="flex h-8.5 items-center gap-2 text-sm text-fg-muted">
          <Switch checked={zero} onCheckedChange={setZero} tone="product" size="sm" />
          Include accounts with no activity
        </label>
      </ReportToolbar>

      {q.isError ? (
        <ProblemNotice error={q.error} title="The trial balance could not be built" onRetry={() => void q.refetch()} />
      ) : !tb ? (
        <Panel className="p-5">
          <SkeletonText lines={10} />
        </Panel>
      ) : (
        <Panel className="overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line px-4 py-3">
            <p className="text-sm text-fg-muted">
              {rangeLabel(tb.from, tb.to)}, in {tb.currency}
            </p>
            <CheckMark ok={tb.balanced} okLabel="Debits equal credits" offBy={tb.totals.closing_debit_minor - tb.totals.closing_credit_minor} />
          </div>
          <div className="owletly-scroll relative overflow-x-auto">
            <table className="w-full min-w-[720px] border-collapse text-sm">
              <caption className="sr-only">Trial balance</caption>
              <thead>
                <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                  <th scope="col" rowSpan={2} className="px-4 py-2 text-left align-bottom font-medium">
                    Account
                  </th>
                  <th scope="colgroup" colSpan={2} className="border-l border-line px-3 pt-2 text-center font-medium">
                    Opening
                  </th>
                  <th scope="colgroup" colSpan={2} className="border-l border-line px-3 pt-2 text-center font-medium">
                    This period
                  </th>
                  <th scope="colgroup" colSpan={2} className="border-l border-line px-3 pt-2 text-center font-medium">
                    Closing
                  </th>
                </tr>
                <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                  {['Debit', 'Credit', 'Debit', 'Credit', 'Debit', 'Credit'].map((h, i) => (
                    <th key={i} scope="col" className={`px-3 pb-2 text-right font-medium ${i % 2 === 0 ? 'border-l border-line' : ''}`}>
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              {byType.map((g) => (
                <tbody key={g.type}>
                  <tr className="border-b border-line bg-sunken/50">
                    <th scope="rowgroup" colSpan={7} className="px-4 py-1.5 text-left font-display text-xs font-medium text-fg-muted">
                      {ACCOUNT_TYPE[g.type as AccountType].plural}
                    </th>
                  </tr>
                  {g.rows.map((x) => (
                    <Row key={x.account_id} row={x} />
                  ))}
                </tbody>
              ))}
              <tfoot>
                <tr className={TOTAL_ROW}>
                  <th scope="row" className="px-4 py-2.5 text-left">
                    Total
                  </th>
                  {[
                    tb.totals.opening_debit_minor,
                    tb.totals.opening_credit_minor,
                    tb.totals.debit_minor,
                    tb.totals.credit_minor,
                    tb.totals.closing_debit_minor,
                    tb.totals.closing_credit_minor,
                  ].map((v, i) => (
                    <td key={i} className={`px-3 py-2.5 text-right ${i % 2 === 0 ? 'border-l border-line' : ''}`}>
                      <Money minor={v} />
                    </td>
                  ))}
                </tr>
              </tfoot>
            </table>
          </div>
          {rows.length === 0 ? <p className="px-4 py-8 text-center text-sm text-fg-muted">Nothing was posted in this period.</p> : null}
        </Panel>
      )}
    </>
  )
}

function Row({ row: x }: { row: TrialBalanceRow }) {
  return (
    <tr className="border-b border-line hover:bg-surface-2/50">
      <td className="px-4 py-2">
        <AccountName code={x.code} name={x.name} to={`/books/reports/general-ledger?account=${encodeURIComponent(x.code)}`} />
      </td>
      {[x.opening_debit_minor, x.opening_credit_minor, x.debit_minor, x.credit_minor, x.closing_debit_minor, x.closing_credit_minor].map((v, i) => (
        <td key={i} className={`px-3 py-2 text-right ${i % 2 === 0 ? 'border-l border-line' : ''} ${i >= 4 ? 'font-medium' : ''}`}>
          <SideAmount minor={v} />
        </td>
      ))}
    </tr>
  )
}
