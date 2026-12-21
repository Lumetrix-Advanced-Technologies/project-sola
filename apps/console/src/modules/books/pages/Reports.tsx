import { Link, useParams } from 'react-router'
import { ChevronRight } from 'lucide-react'
import { EmptyState } from '@owletly/ui'
import { AgedReportView } from '../components/reports/Aged'
import { BalanceSheetReport } from '../components/reports/BalanceSheet'
import { GeneralLedgerReport } from '../components/reports/GeneralLedger'
import { ProfitLossReport } from '../components/reports/ProfitLoss'
import { REPORTS, ReportTabs } from '../components/reports/shared'
import { TrialBalanceReport } from '../components/reports/TrialBalance'
import { VatReport } from '../components/reports/Vat'
import { BackLink, BooksPage, Panel } from '../components/ui'

/** /books/reports lists the reports; /books/reports/:report shows one. */
export function Component() {
  const { report } = useParams()
  if (!report) {
    return (
      <BooksPage
        title="Reports"
        description="Financial statements built from the ledger as it stands right now, in taka. Every report exports to CSV for your accountant or the NBR."
      >
        <Panel className="divide-y divide-line">
          {REPORTS.map((r) => (
            <Link
              key={r.id}
              to={`/books/reports/${r.id}`}
              className="group flex items-center gap-4 px-5 py-4 outline-none hover:bg-surface-2/60 focus-visible:bg-surface-2 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
            >
              <span className="min-w-0 flex-1">
                <span className="block font-medium text-fg">{r.title}</span>
                <span className="block text-sm text-fg-muted">{r.blurb}</span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-fg-faint group-hover:text-fg" aria-hidden="true" />
            </Link>
          ))}
        </Panel>
      </BooksPage>
    )
  }
  const def = REPORTS.find((r) => r.id === report)
  return (
    <BooksPage title={def?.title ?? 'Report'} description={def?.blurb} crumbs={<BackLink to="/books/reports">Reports</BackLink>}>
      <ReportTabs current={report} />
      {report === 'trial-balance' ? (
        <TrialBalanceReport />
      ) : report === 'profit-and-loss' ? (
        <ProfitLossReport />
      ) : report === 'balance-sheet' ? (
        <BalanceSheetReport />
      ) : report === 'general-ledger' ? (
        <GeneralLedgerReport />
      ) : report === 'aged-receivables' ? (
        <AgedReportView key="r" kind="receivable" />
      ) : report === 'aged-payables' ? (
        <AgedReportView key="p" kind="payable" />
      ) : report === 'vat-summary' ? (
        <VatReport />
      ) : (
        <EmptyState title="There is no such report" description="Pick one of the reports above." />
      )}
    </BooksPage>
  )
}
