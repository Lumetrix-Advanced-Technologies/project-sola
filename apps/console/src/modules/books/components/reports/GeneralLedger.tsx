import { useNavigate } from 'react-router'
import { books, booksKeys } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { EmptyState, Money, SkeletonText } from '@owletly/ui'
import { minorToCsv } from '../../lib/csv'
import { formatBizDate } from '../../lib/dates'
import { useParamState } from '../../../../lib/hooks'
import { ACCOUNT_TYPE, sourceTypeLabel } from '../../lib/labels'
import { ProblemNotice } from '../../lib/problem'
import { useAccounts } from '../../lib/queries'
import { AccountSelect, CsvButton, DateRange, rangeLabel, validRange } from '../controls'
import { Bn, DocNumber, FillCell, Panel, SideAmount, TOTAL_ROW } from '../ui'
import { ReportToolbar, useRangeParams } from './shared'

const LIMIT = 2000

export function GeneralLedgerReport() {
  const navigate = useNavigate()
  const accounts = useAccounts({ archived: true })
  const [code, setCode] = useParamState('account')
  const r = useRangeParams()
  const range = validRange(r.from, r.to)
  const params = range && code ? { ...range, account_code: code, limit: LIMIT } : undefined
  const q = useOwletlyQuery(booksKeys.reports('general-ledger', params), (c, { signal }) => books.generalLedger(c, params!, { signal }), {
    enabled: Boolean(params) && r.ready,
  })
  const gl = q.data
  const acc = (accounts.data ?? []).find((a) => a.code === code)

  return (
    <>
      <ReportToolbar
        aside={
          <CsvButton
            report="general-ledger"
            parts={[code, r.from, r.to]}
            disabled={!gl}
            rows={() =>
              gl
                ? [
                    ['General ledger', `${gl.account.code} ${gl.account.name}`, rangeLabel(gl.from, gl.to)],
                    [],
                    ['Date', 'Entry', 'Journal', 'Reference', 'Description', 'Partner', 'Debit', 'Credit', 'Balance'],
                    [gl.from, '', '', '', 'Opening balance', '', '', '', minorToCsv(gl.opening_balance_minor)],
                    ...gl.lines.map((l) => [
                      l.date,
                      l.entry_number,
                      l.journal,
                      l.ref,
                      l.description || l.memo,
                      l.partner_name,
                      minorToCsv(l.debit_minor),
                      minorToCsv(l.credit_minor),
                      minorToCsv(l.balance_minor),
                    ]),
                    [gl.to, '', '', '', 'Closing balance', '', minorToCsv(gl.debit_minor), minorToCsv(gl.credit_minor), minorToCsv(gl.closing_balance_minor)],
                  ]
                : []
            }
          />
        }
      >
        <div className="w-full min-w-0 sm:w-80">
          <label htmlFor="gl-account" className="mb-1 block text-xs font-medium text-fg-muted">
            Account
          </label>
          <AccountSelect id="gl-account" accounts={accounts.data} by="code" value={code} onValueChange={(v) => setCode(v)} />
        </div>
        <DateRange idPrefix="gl" from={r.from} to={r.to} onChange={r.set} />
      </ReportToolbar>

      {!code ? (
        <EmptyState size="sm" title="Choose an account" description="The ledger lists every posting to one account with its running balance." />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="The ledger could not be loaded" onRetry={() => void q.refetch()} />
      ) : !gl ? (
        <Panel className="p-5">
          <SkeletonText lines={10} />
        </Panel>
      ) : (
        <Panel className="overflow-hidden">
          <div className="flex flex-wrap items-baseline justify-between gap-3 border-b border-line px-4 py-3">
            <div>
              <p className="font-medium text-fg">
                <span className="mr-2 font-mono text-xs text-fg-subtle">{gl.account.code}</span>
                {gl.account.name}
              </p>
              {acc?.name_bn ? <Bn className="text-fg-muted">{acc.name_bn}</Bn> : null}
            </div>
            <p className="text-sm text-fg-muted">
              {rangeLabel(gl.from, gl.to)}, {ACCOUNT_TYPE[gl.account.type].label.toLowerCase()} account, {ACCOUNT_TYPE[gl.account.type].normal} balance
            </p>
          </div>
          <div className="owletly-scroll relative overflow-x-auto">
            <table className="w-full min-w-[760px] border-collapse text-sm">
              <caption className="sr-only">General ledger lines</caption>
              <thead>
                <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                  <th scope="col" className="h-9 px-4 text-left font-medium">
                    Date
                  </th>
                  <th scope="col" className="h-9 px-3 text-left font-medium">
                    Entry
                  </th>
                  <th scope="col" className="h-9 px-3 text-left font-medium">
                    Description
                  </th>
                  <th scope="col" className="h-9 px-3 text-right font-medium">
                    Debit
                  </th>
                  <th scope="col" className="h-9 px-3 text-right font-medium">
                    Credit
                  </th>
                  <th scope="col" className="h-9 px-4 text-right font-medium">
                    Balance
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr className="border-b border-line bg-sunken/50">
                  <td className="px-4 py-2 text-fg-muted">{formatBizDate(gl.from)}</td>
                  <td colSpan={4} className="px-3 py-2 font-medium text-fg-muted">
                    Opening balance
                  </td>
                  <td className="px-4 py-2 text-right font-medium">
                    <Money minor={gl.opening_balance_minor} />
                  </td>
                </tr>
                {gl.lines.map((l) => (
                  <tr
                    key={l.line_id}
                    className="cursor-pointer border-b border-line hover:bg-surface-2/60"
                    onClick={() => navigate(`/books/entries/${l.entry_id}`)}
                  >
                    <td className="whitespace-nowrap px-4 py-2">{formatBizDate(l.date)}</td>
                    <td className="px-3 py-2">
                      <DocNumber value={l.entry_number} to={`/books/entries/${l.entry_id}`} />
                      {l.state === 'reversed' ? <span className="block text-xs text-fg-subtle">Reversed</span> : null}
                    </td>
                    <td className="px-3 py-2">
                      <FillCell>
                        <span className="block truncate text-fg" title={l.description || l.memo || undefined}>
                          {l.description || l.memo || sourceTypeLabel(l.source_type)}
                        </span>
                        <span className="block truncate text-xs text-fg-subtle">
                          {[l.partner_name, l.ref].filter(Boolean).join(', ') || sourceTypeLabel(l.source_type)}
                        </span>
                      </FillCell>
                    </td>
                    <td className="px-3 py-2 text-right">
                      <SideAmount minor={l.debit_minor} />
                    </td>
                    <td className="px-3 py-2 text-right">
                      <SideAmount minor={l.credit_minor} />
                    </td>
                    <td className="px-4 py-2 text-right">
                      <Money minor={l.balance_minor} className={l.balance_minor < 0 ? 'text-fg-muted' : ''} />
                    </td>
                  </tr>
                ))}
              </tbody>
              <tfoot>
                <tr className={TOTAL_ROW}>
                  <th scope="row" colSpan={3} className="px-4 py-2.5 text-left">
                    Closing balance, {formatBizDate(gl.to)}
                  </th>
                  <td className="px-3 py-2.5 text-right">
                    <Money minor={gl.debit_minor} />
                  </td>
                  <td className="px-3 py-2.5 text-right">
                    <Money minor={gl.credit_minor} />
                  </td>
                  <td className="px-4 py-2.5 text-right">
                    <Money minor={gl.closing_balance_minor} />
                  </td>
                </tr>
              </tfoot>
            </table>
          </div>
          {gl.lines.length === 0 ? <p className="px-4 py-6 text-center text-sm text-fg-muted">No postings to this account in the period.</p> : null}
          {gl.truncated ? (
            <p className="border-t border-line px-4 py-2 text-sm text-degraded">
              Showing the first {gl.lines.length.toLocaleString('en-IN')} lines. Narrow the dates to see the rest; the closing balance above is complete.
            </p>
          ) : null}
        </Panel>
      )}
    </>
  )
}
