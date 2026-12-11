import { Link } from 'react-router'
import { ArrowLeft } from 'lucide-react'
import { billing, billingKeys, type Invoice } from '@owletly/sdk/modules/billing'
import { EmptyState } from '@owletly/ui'
import { BillingPage } from '../components/bits'
import { InvoiceTable } from '../components/InvoiceTable'
import { canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { useCursorList } from '../../payments/lib/queries'

/** Every owletly invoice of the workspace, newest first (renewals, plan purchases, mirrored card invoices). */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const list = useCursorList<Invoice>(
    billingKeys.invoices({ limit: 50 }),
    (c, cursor, signal) => billing.listInvoices(c, { limit: 50, cursor: cursor ?? undefined }, { signal }),
    { enabled: allowed },
  )
  return (
    <BillingPage
      crumbs={
        <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
          <ArrowLeft className="size-3.5" aria-hidden="true" />
          Plan &amp; billing
        </Link>
      }
      title="Invoices"
      description="Invoices for your Owletly subscription. Open one to see its lines or pay it."
    >
      {!ws.loading && !allowed ? <EmptyState title="Billing is for the owner, admins and accountants" description="Ask the workspace owner for the invoices you need." /> : null}
      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
      {allowed || ws.loading ? (
        <InvoiceTable
          rows={list.rows}
          loading={list.isPending}
          timeZone={ws.timeZone}
          hasMore={list.hasNextPage}
          onLoadMore={() => void list.fetchNextPage()}
          loadingMore={list.isFetchingNextPage}
          empty={<EmptyState size="sm" title="No invoices yet" description="Your first invoice appears when the trial ends or when you choose a paid plan." />}
        />
      ) : null}
    </BillingPage>
  )
}
