import type { ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import type { Invoice } from '@owletly/sdk/modules/billing'
import { DataTable, Money, type Column } from '@owletly/ui'
import { InvoiceStatusPill } from './bits'
import { INVOICE_KIND } from '../lib/labels'
import { invoiceTax } from '../lib/tax'
import { formatWhen, When } from '../../payments/lib/time'

/** "Tax Invoice (Mushak-6.3), " before the kind when the regime issues a tax invoice. */
function docTitle(r: Invoice): string {
  const t = invoiceTax(r)
  if (t.legacy || t.title === 'Invoice') return ''
  return `${t.title}${t.form ? ` (${t.form})` : ''}, `
}

/** Invoices, newest first. A row opens the invoice; the number is a real link (middle-click, copy link). */
export function InvoiceTable({
  rows,
  loading,
  timeZone,
  hasMore,
  onLoadMore,
  loadingMore,
  className,
  empty,
}: {
  rows: Invoice[] | undefined
  loading: boolean
  timeZone: string
  hasMore?: boolean
  onLoadMore?: () => void
  loadingMore?: boolean
  className?: string
  empty?: ReactNode
}) {
  const navigate = useNavigate()
  const columns: Column<Invoice>[] = [
    {
      id: 'number',
      header: 'Invoice',
      cell: (r) => (
        <div className="min-w-0">
          <Link
            to={`/billing/invoices/${r.id}`}
            onClick={(e) => e.stopPropagation()}
            className="whitespace-nowrap font-mono text-xs font-medium text-fg outline-none hover:underline focus-visible:underline"
          >
            {r.number}
          </Link>
          <span className="block text-xs text-fg-subtle">
            {docTitle(r)}
            {INVOICE_KIND[r.kind] ?? r.kind}
          </span>
        </div>
      ),
    },
    {
      id: 'period',
      header: 'Period',
      hideOnMobile: true,
      cell: (r) => (
        <span className="whitespace-nowrap text-fg-muted">
          {formatWhen(r.period_start, 'date', timeZone)} to {formatWhen(r.period_end, 'date', timeZone)}
        </span>
      ),
    },
    {
      id: 'due',
      header: 'Due',
      hideOnMobile: true,
      cell: (r) => (r.status === 'paid' && r.paid_at ? <span className="whitespace-nowrap text-fg-subtle">Paid <When value={r.paid_at} timeZone={timeZone} format="date" /></span> : <When value={r.due_at} timeZone={timeZone} format="date" />),
    },
    { id: 'status', header: 'Status', cell: (r) => <InvoiceStatusPill status={r.status} /> },
    {
      id: 'tax',
      header: 'Tax',
      align: 'right',
      hideOnMobile: true,
      cell: (r) => {
        const t = invoiceTax(r)
        if (t.legacy || !t.taxName) return <span className="text-fg-subtle">None</span>
        return (
          <span className="whitespace-nowrap text-fg-muted">
            <Money minor={t.tax} currency={r.currency} fraction="auto" />
            <span className="block text-xs text-fg-subtle">{t.rateText || t.taxName}</span>
          </span>
        )
      },
    },
    { id: 'amount', header: 'Amount', align: 'right', cell: (r) => <Money minor={r.amount_minor} currency={r.currency} fraction="auto" className="font-medium text-fg" /> },
  ]
  return (
    <DataTable<Invoice>
      className={className}
      columns={columns}
      rows={rows}
      loading={loading}
      getRowId={(r) => r.id}
      onRowClick={(r) => navigate(`/billing/invoices/${r.id}`)}
      caption="owletly invoices"
      hasMore={hasMore}
      onLoadMore={onLoadMore}
      loadingMore={loadingMore}
      empty={empty ?? <p className="px-4 py-8 text-center text-sm text-fg-muted">No invoices yet.</p>}
    />
  )
}
