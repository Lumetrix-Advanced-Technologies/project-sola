import type { ReactNode } from 'react'
import { books, booksKeys, type ProfitAndLoss, type ReportSection } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Money, SkeletonText, cn } from '@owletly/ui'
import { minorToCsv, type CsvRow } from '../../lib/csv'
import { ProblemNotice } from '../../lib/problem'
import { BranchSelect } from '../../../stock/components/BranchSelect'
import { useFilterParams } from '../../lib/hooks'
import { CsvButton, DateRange, rangeLabel, validRange } from '../controls'
import { AccountName, Panel, TOTAL_ROW } from '../ui'
import { ReportToolbar, useRangeParams } from './shared'

const pct = (part: number, whole: number) => (whole ? `${((part / whole) * 100).toFixed(1)}%` : '')

export function ProfitLossReport() {
  const r = useRangeParams()
  const [filters, setFilters] = useFilterParams()
  // one branch's statement (public beta, track B1): the lines reported under it, from the same ledger
  const branch = filters.get('branch') ?? ''
  const range = validRange(r.from, r.to)
  const params = range ? { ...range, ...(branch ? { branch_id: branch } : {}) } : undefined
  const q = useOwletlyQuery(booksKeys.reports('profit-and-loss', params), (c, { signal }) => books.profitAndLoss(c, params, { signal }), {
    enabled: Boolean(range) && r.ready,
  })
  const pl = q.data
  return (
    <>
      <ReportToolbar aside={<CsvButton report="profit-and-loss" parts={[r.from, r.to, ...(branch ? [branch.slice(0, 8)] : [])]} disabled={!pl} rows={() => (pl ? plCsv(pl) : [])} />}>
        <DateRange idPrefix="pl" from={r.from} to={r.to} onChange={r.set} />
        <BranchSelect value={branch} onChange={(id) => setFilters({ branch: id || null })} allLabel="Whole company" className="w-52" />
      </ReportToolbar>
      {q.isError ? (
        <ProblemNotice error={q.error} title="The profit and loss could not be built" onRetry={() => void q.refetch()} />
      ) : !pl ? (
        <Panel className="p-5">
          <SkeletonText lines={12} />
        </Panel>
      ) : (
        <PlBody pl={pl} />
      )}
    </>
  )
}

function PlBody({ pl }: { pl: ProfitAndLoss }) {
  const sec = (key: string) => pl.sections.find((s) => s.key === key)
  const revenue = sec('revenue')?.total_minor ?? pl.income_minor
  const rows: ReactNode[] = []
  const add = (s: ReportSection | undefined, sign: 1 | -1) => {
    if (!s) return
    rows.push(
      <tr key={`${s.key}-h`} className="border-b border-line bg-sunken/50">
        <th scope="rowgroup" colSpan={3} className="px-4 py-1.5 text-left font-display text-xs font-medium text-fg-muted">
          {s.title}
        </th>
      </tr>,
    )
    for (const l of s.lines) {
      rows.push(
        <tr key={`${s.key}-${l.account_id}`} className="border-b border-line hover:bg-surface-2/50">
          <td className="px-4 py-2 pl-7">
            <AccountName code={l.code} name={l.name} to={`/books/reports/general-ledger?account=${encodeURIComponent(l.code)}&from=${pl.from}&to=${pl.to}`} />
          </td>
          <td className="hidden px-4 py-2 text-right text-xs text-fg-subtle sm:table-cell">{pct(l.amount_minor, revenue)}</td>
          <td className="px-4 py-2 text-right">
            <Money minor={sign * l.amount_minor} />
          </td>
        </tr>,
      )
    }
    if (s.lines.length === 0) {
      rows.push(
        <tr key={`${s.key}-empty`} className="border-b border-line">
          <td colSpan={3} className="px-4 py-2 pl-7 text-sm text-fg-faint">
            Nothing in this period
          </td>
        </tr>,
      )
    }
    rows.push(<Subtotal key={`${s.key}-t`} label={`Total ${s.title.toLowerCase()}`} minor={sign * s.total_minor} share={pct(s.total_minor, revenue)} />)
  }
  add(sec('revenue'), 1)
  add(sec('cost_of_sales'), -1)
  rows.push(
    <Result
      key="gp"
      label="Gross profit"
      minor={pl.gross_profit_minor}
      share={pl.gross_margin_bps ? `${(pl.gross_margin_bps / 100).toFixed(1)}%` : pct(pl.gross_profit_minor, revenue)}
    />,
  )
  add(sec('operating_expenses'), -1)
  rows.push(<Result key="op" label="Operating profit" minor={pl.operating_profit_minor} share={pct(pl.operating_profit_minor, revenue)} />)
  const other = [sec('other_income'), sec('other_expenses')]
  if (other.some((s) => s && (s.lines.length || s.total_minor))) {
    add(sec('other_income'), 1)
    add(sec('other_expenses'), -1)
  }
  // Sections the server may add later still show, after the known ones.
  for (const s of pl.sections) if (!['revenue', 'cost_of_sales', 'operating_expenses', 'other_income', 'other_expenses'].includes(s.key)) add(s, 1)

  return (
    <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_280px]">
      <Panel className="overflow-hidden">
        <p className="border-b border-line px-4 py-3 text-sm text-fg-muted">
          {rangeLabel(pl.from, pl.to)}, in {pl.currency}. Revenue is invoiced revenue net of VAT and credit notes.
        </p>
        <div className="owletly-scroll relative overflow-x-auto">
          <table className="w-full border-collapse text-sm">
            <caption className="sr-only">Profit and loss</caption>
            <thead>
              <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                <th scope="col" className="h-9 px-4 text-left font-medium">
                  Account
                </th>
                <th scope="col" className="hidden h-9 px-4 text-right font-medium sm:table-cell">
                  Of revenue
                </th>
                <th scope="col" className="h-9 px-4 text-right font-medium">
                  Amount
                </th>
              </tr>
            </thead>
            <tbody>{rows}</tbody>
            <tfoot>
              <tr className={cn(TOTAL_ROW, 'text-md')}>
                <th scope="row" className="px-4 py-3 text-left">
                  Net profit
                </th>
                <td className="hidden px-4 py-3 text-right text-xs font-normal text-fg-subtle sm:table-cell">{pct(pl.net_profit_minor, revenue)}</td>
                <td className="px-4 py-3 text-right">
                  <Money minor={pl.net_profit_minor} className={pl.net_profit_minor < 0 ? 'text-down' : ''} />
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
      </Panel>
      <aside className="flex flex-col gap-3 self-start">
        {[
          { label: 'Revenue', v: revenue },
          {
            label: 'Gross profit',
            v: pl.gross_profit_minor,
            note: pl.gross_margin_bps ? `${(pl.gross_margin_bps / 100).toFixed(1)}% gross margin` : undefined,
          },
          {
            label: 'Net profit',
            v: pl.net_profit_minor,
            note: revenue ? `${pct(pl.net_profit_minor, revenue)} of revenue` : undefined,
          },
        ].map((k) => (
          <Panel key={k.label} className="px-4 py-3">
            <p className="text-sm text-fg-muted">{k.label}</p>
            <Money minor={k.v} className={cn('font-display text-xl font-semibold', k.v < 0 && 'text-down')} />
            {k.note ? <p className="text-xs text-fg-subtle">{k.note}</p> : null}
          </Panel>
        ))}
      </aside>
    </div>
  )
}

function Subtotal({ label, minor, share }: { label: string; minor: number; share: string }) {
  return (
    <tr className="border-b border-line">
      <th scope="row" className="px-4 py-2 text-left font-medium text-fg">
        {label}
      </th>
      <td className="hidden px-4 py-2 text-right text-xs text-fg-subtle sm:table-cell">{share}</td>
      <td className="border-t border-fg/40 px-4 py-2 text-right font-medium">
        <Money minor={minor} />
      </td>
    </tr>
  )
}

function Result({ label, minor, share }: { label: string; minor: number; share: string }) {
  return (
    <tr className="border-b border-line bg-surface-2/60">
      <th scope="row" className="px-4 py-2.5 text-left font-semibold text-fg">
        {label}
      </th>
      <td className="hidden px-4 py-2.5 text-right text-xs text-fg-subtle sm:table-cell">{share}</td>
      <td className="px-4 py-2.5 text-right font-semibold">
        <Money minor={minor} className={minor < 0 ? 'text-down' : ''} />
      </td>
    </tr>
  )
}

function plCsv(pl: ProfitAndLoss): CsvRow[] {
  const out: CsvRow[] = [['Profit and loss', rangeLabel(pl.from, pl.to)], [], ['Section', 'Code', 'Account', 'Amount']]
  for (const s of pl.sections) {
    for (const l of s.lines) out.push([s.title, l.code, l.name, minorToCsv(l.amount_minor)])
    out.push([s.title, '', `Total ${s.title.toLowerCase()}`, minorToCsv(s.total_minor)])
  }
  out.push(
    [],
    ['', '', 'Gross profit', minorToCsv(pl.gross_profit_minor)],
    ['', '', 'Operating profit', minorToCsv(pl.operating_profit_minor)],
    ['', '', 'Net profit', minorToCsv(pl.net_profit_minor)],
  )
  return out
}
