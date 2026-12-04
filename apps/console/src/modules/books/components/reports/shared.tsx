import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { cn } from '@owletly/ui'
import { useCompany } from '../../lib/queries'
import { isDateString, todayDhaka, type DateString } from '../../lib/dates'
import { useFilterParams } from '../../lib/hooks'

export interface ReportDef {
  id: string
  title: string
  short: string
  blurb: string
}

export const REPORTS: ReportDef[] = [
  {
    id: 'profit-and-loss',
    title: 'Profit and loss',
    short: 'P&L',
    blurb: 'Revenue, cost of goods, running costs and what is left, for any period.',
  },
  {
    id: 'balance-sheet',
    title: 'Balance sheet',
    short: 'Balance sheet',
    blurb: 'What the business owns, owes and is worth on a date, with the A = L + E check.',
  },
  {
    id: 'trial-balance',
    title: 'Trial balance',
    short: 'Trial balance',
    blurb: 'Every account’s debits and credits for a period; the totals must agree.',
  },
  {
    id: 'general-ledger',
    title: 'General ledger',
    short: 'Ledger',
    blurb: 'Every line posted to one account, with the running balance.',
  },
  {
    id: 'aged-receivables',
    title: 'Aged receivables',
    short: 'Receivables',
    blurb: 'Who owes you, and for how long: not yet due, 1–30, 31–60, 61–90 and 90+ days.',
  },
  {
    id: 'aged-payables',
    title: 'Aged payables',
    short: 'Payables',
    blurb: 'What you owe suppliers, by how long it has been due.',
  },
  {
    id: 'vat-summary',
    title: 'VAT summary',
    short: 'VAT',
    blurb: 'Output and input VAT by Mushak-9.1 note, and the net amount to pay.',
  },
]

/** The row of report links above every report. */
export function ReportTabs({ current }: { current: string }) {
  return (
    <nav aria-label="Reports" className="owletly-scroll -mx-1 mb-6 flex gap-1 overflow-x-auto px-1 pb-1">
      {REPORTS.map((r) => (
        <Link
          key={r.id}
          to={`/books/reports/${r.id}`}
          aria-current={r.id === current ? 'page' : undefined}
          className={cn(
            'flex h-8 shrink-0 items-center rounded-full border px-3 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
            r.id === current ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
          )}
        >
          {r.short}
        </Link>
      ))}
    </nav>
  )
}

/** Toolbar row: date controls on the left, export on the right. */
export function ReportToolbar({ children, aside }: { children: ReactNode; aside?: ReactNode }) {
  return (
    <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
      <div className="flex min-w-0 flex-wrap items-end gap-3">{children}</div>
      {aside ? <div className="flex items-center gap-2">{aside}</div> : null}
    </div>
  )
}

/** A report's date range in the URL; defaults to the fiscal year to date. */
export function useRangeParams(defaultKind: 'fy' | 'month' = 'fy'): {
  from: DateString
  to: DateString
  set: (from: DateString, to: DateString) => void
  ready: boolean
} {
  const [params, setParams] = useFilterParams()
  const company = useCompany()
  const today = todayDhaka()
  const fyStart = company.data?.fiscal_year_start
  const defFrom = defaultKind === 'month' ? `${today.slice(0, 8)}01` : (fyStart ?? '')
  const from = params.get('from') ?? defFrom
  const to = params.get('to') ?? today
  return {
    from,
    to,
    set: (f, t) => setParams({ from: f, to: t }),
    ready: defaultKind === 'month' || Boolean(params.get('from')) || company.isSuccess || company.isError,
  }
}

export function useAsOfParam(): [DateString, (v: DateString) => void] {
  const [params, setParams] = useFilterParams()
  const v = params.get('as_of')
  return [v && isDateString(v) ? v : todayDhaka(), (x) => setParams({ as_of: x === todayDhaka() ? '' : x })]
}

/** Report section heading with its total on the right. */
export function SectionHead({ title, total, children }: { title: ReactNode; total?: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3 border-b border-line px-4 py-2.5">
      <h3 className="font-display text-sm font-medium text-fg">{title}</h3>
      {children}
      {total}
    </div>
  )
}
