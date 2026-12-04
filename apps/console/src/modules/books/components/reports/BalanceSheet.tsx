import type { ReactNode } from 'react'
import { books, booksKeys, type BalanceSheet, type ReportSection } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Money, SkeletonText, cn } from '@owletly/ui'
import { minorToCsv, type CsvRow } from '../../lib/csv'
import { formatBizDate } from '../../lib/dates'
import { subtypeLabel } from '../../lib/labels'
import { ProblemNotice } from '../../lib/problem'
import { AsOfDate, CsvButton } from '../controls'
import { AccountName, CheckMark, Panel, TOTAL_ROW } from '../ui'
import { ReportToolbar, useAsOfParam } from './shared'

export function BalanceSheetReport() {
  const [asOf, setAsOf] = useAsOfParam()
  const params = { as_of: asOf }
  const q = useOwletlyQuery(booksKeys.reports('balance-sheet', params), (c, { signal }) => books.balanceSheet(c, params, { signal }))
  const bs = q.data
  return (
    <>
      <ReportToolbar aside={<CsvButton report="balance-sheet" parts={[asOf]} disabled={!bs} rows={() => (bs ? bsCsv(bs) : [])} />}>
        <AsOfDate value={asOf} onChange={setAsOf} id="bs-as-of" />
      </ReportToolbar>
      {q.isError ? (
        <ProblemNotice error={q.error} title="The balance sheet could not be built" onRetry={() => void q.refetch()} />
      ) : !bs ? (
        <Panel className="p-5">
          <SkeletonText lines={12} />
        </Panel>
      ) : (
        <BsBody bs={bs} />
      )}
    </>
  )
}

function BsBody({ bs }: { bs: BalanceSheet }) {
  const diff = bs.total_assets_minor - bs.total_liabilities_and_equity_minor
  return (
    <div className="flex flex-col gap-6">
      {/* The accounting identity, written out: the one figure every balance sheet must prove. */}
      <Panel className="px-5 py-4" aria-label="Accounting equation">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <p className="flex flex-wrap items-baseline gap-x-3 gap-y-2 font-display text-lg text-fg">
            <Term label="Assets" minor={bs.total_assets_minor} />
            <span className="text-fg-subtle" aria-label="equals">
              =
            </span>
            <Term label="Liabilities" minor={bs.total_liabilities_minor} />
            <span className="text-fg-subtle" aria-label="plus">
              +
            </span>
            <Term label="Equity" minor={bs.total_equity_minor} />
          </p>
          <CheckMark ok={bs.balanced && diff === 0} okLabel="It balances" offBy={diff} />
        </div>
        <p className="mt-2 text-xs text-fg-subtle">
          As of the end of {formatBizDate(bs.as_of)}, in {bs.currency}. Equity includes this year’s profit so far until the year is closed.
        </p>
      </Panel>
      <div className="grid gap-6 lg:grid-cols-2">
        <Side section={bs.assets} total={bs.total_assets_minor} totalLabel="Total assets" asOf={bs.as_of} />
        <div className="flex flex-col gap-6">
          <Side section={bs.liabilities} total={bs.total_liabilities_minor} totalLabel="Total liabilities" asOf={bs.as_of} />
          <Side
            section={bs.equity}
            total={bs.total_equity_minor}
            totalLabel="Total equity"
            asOf={bs.as_of}
            extraNote={
              bs.unclosed_prior_earnings_minor ? (
                <>
                  Includes <Money minor={bs.unclosed_prior_earnings_minor} /> of earlier years not yet closed to retained earnings.
                </>
              ) : null
            }
          />
          <Panel className="flex items-baseline justify-between gap-3 px-4 py-3">
            <span className="font-semibold text-fg">Liabilities and equity</span>
            <Money minor={bs.total_liabilities_and_equity_minor} className="border-b-[3px] border-double border-fg/70 font-semibold" />
          </Panel>
        </div>
      </div>
    </div>
  )
}

function Term({ label, minor }: { label: string; minor: number }) {
  return (
    <span className="inline-flex flex-col">
      <span className="font-sans text-xs text-fg-muted">{label}</span>
      <Money minor={minor} className="font-semibold" />
    </span>
  )
}

function Side({
  section: s,
  total,
  totalLabel,
  asOf,
  extraNote,
}: {
  section: ReportSection
  total: number
  totalLabel: string
  asOf: string
  extraNote?: ReactNode
}) {
  // Group lines by kind (cash, bank, receivables…) so a long chart still reads in blocks.
  const groups: { kind: string; lines: ReportSection['lines'] }[] = []
  for (const l of s.lines) {
    const k = l.subtype || ''
    const g = groups.find((x) => x.kind === k)
    if (g) g.lines.push(l)
    else groups.push({ kind: k, lines: [l] })
  }
  return (
    <Panel className="w-full self-start overflow-hidden">
      <h3 className="border-b border-line px-4 py-2.5 font-display text-md font-medium text-fg">{s.title}</h3>
      <table className="w-full border-collapse text-sm">
        <caption className="sr-only">{s.title}</caption>
        <tbody>
          {groups.map((g) =>
            g.lines.map((l, i) => (
              <tr key={`${l.account_id}${l.code}${i}`} className={cn('border-b border-line', i === 0 && g.lines.length > 1 && 'border-t border-t-line')}>
                <td className="px-4 py-2">
                  {l.code ? (
                    <AccountName code={l.code} name={l.name} to={`/books/reports/general-ledger?account=${encodeURIComponent(l.code)}&to=${asOf}`} />
                  ) : (
                    <span className="text-fg">{l.name || (l.subtype ? subtypeLabel(l.subtype) : 'Profit for the year so far')}</span>
                  )}
                </td>
                <td className="px-4 py-2 text-right">
                  <Money minor={l.amount_minor} className={l.amount_minor < 0 ? 'text-fg-muted' : ''} />
                </td>
              </tr>
            )),
          )}
          {s.lines.length === 0 ? (
            <tr>
              <td colSpan={2} className="px-4 py-3 text-fg-faint">
                Nothing
              </td>
            </tr>
          ) : null}
        </tbody>
        <tfoot>
          <tr className={TOTAL_ROW}>
            <th scope="row" className="px-4 py-2.5 text-left">
              {totalLabel}
            </th>
            <td className="px-4 py-2.5 text-right">
              <Money minor={total} />
            </td>
          </tr>
        </tfoot>
      </table>
      {extraNote ? <p className="px-4 py-2 text-xs text-fg-subtle">{extraNote}</p> : null}
    </Panel>
  )
}

function bsCsv(bs: BalanceSheet): CsvRow[] {
  const out: CsvRow[] = [['Balance sheet as of', bs.as_of], [], ['Section', 'Code', 'Account', 'Amount']]
  for (const s of [bs.assets, bs.liabilities, bs.equity]) {
    for (const l of s.lines) out.push([s.title, l.code, l.name || 'Profit for the year so far', minorToCsv(l.amount_minor)])
    out.push([s.title, '', `Total ${s.title.toLowerCase()}`, minorToCsv(s.total_minor)])
  }
  out.push(
    [],
    ['', '', 'Total assets', minorToCsv(bs.total_assets_minor)],
    ['', '', 'Total liabilities and equity', minorToCsv(bs.total_liabilities_and_equity_minor)],
    ['', '', 'Balanced', bs.balanced ? 'yes' : 'no'],
  )
  return out
}
