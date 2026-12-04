import { Link, useNavigate, useSearchParams } from 'react-router'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type DisputeStatus, type PaymentDispute } from '@owletly/sdk/modules/payments'
import { DataTable, EmptyState, Money, TabList, Tabs, type Column } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { DisputeStatusPill } from '../components/bits'
import { useWorkspace } from '../lib/access'
import { humanize, providerLabel } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { availableProviders, useProviders } from '../lib/queries'
import { When } from '../lib/time'

const TABS: { value: '' | DisputeStatus; label: string }[] = [
  { value: '', label: 'All' },
  { value: 'open', label: 'Open' },
  { value: 'won', label: 'Won' },
  { value: 'lost', label: 'Lost' },
  { value: 'closed', label: 'Closed' },
]

/** Chargebacks raised by a shopper's bank on card payments. owletly follows the provider; answers happen there. */
export function Component() {
  const ws = useWorkspace()
  const navigate = useNavigate()
  const [search, setSearch] = useSearchParams()
  const raw = search.get('status') ?? ''
  const status = (TABS.some((t) => t.value === raw) ? raw : '') as '' | DisputeStatus
  const providers = useProviders()
  const cardRail = availableProviders(providers.data?.data).some((p) => p.methods.includes('card'))

  const q = useOwletlyQuery(paymentsKeys.disputes(status || undefined), (c, { signal }) =>
    payments.listDisputes(c, { limit: 100, ...(status ? { status } : {}) }, { signal }),
  )

  const columns: Column<PaymentDispute>[] = [
    { id: 'opened', header: 'Opened', hideOnMobile: true, cell: (d) => <When value={d.opened_at} timeZone={ws.timeZone} format="date" /> },
    {
      id: 'payment',
      header: 'Payment',
      cell: (d) => (
        <div>
          <Link to={`/payments/transactions/${d.attempt_id}`} onClick={(e) => e.stopPropagation()} className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            View payment
          </Link>
          <span className="block text-xs text-fg-subtle md:hidden">
            Opened <When value={d.opened_at} timeZone={ws.timeZone} format="date" />
          </span>
        </div>
      ),
    },
    { id: 'reason', header: 'Reason', hideOnMobile: true, cell: (d) => (d.reason ? humanize(d.reason) : <span className="text-fg-faint">Not given</span>) },
    { id: 'provider', header: 'Provider', hideOnMobile: true, cell: (d) => providerLabel(d.provider) },
    { id: 'status', header: 'Status', cell: (d) => <DisputeStatusPill status={d.status} /> },
    { id: 'amount', header: 'Amount', align: 'right', cell: (d) => <Money minor={d.amount.minor} currency={d.amount.currency} fraction="auto" className="font-medium" /> },
  ]

  return (
    <PaymentsPage
      title="Disputes"
      description={
        cardRail
          ? "When a shopper's bank disputes a card payment, the money is held until the bank decides. Answer it in your Stripe dashboard; owletly follows the outcome."
          : 'Chargebacks raised by a shopper’s bank. They only happen on card payments, which are not offered in your country, so this list stays empty.'
      }
    >
      <Tabs
        value={status}
        onValueChange={(v) => {
          const next = new URLSearchParams(search)
          if (v) next.set('status', v)
          else next.delete('status')
          setSearch(next, { replace: true })
        }}
      >
        <TabList aria-label="Dispute status" items={TABS} />
      </Tabs>
      {q.error ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} /> : null}
      <DataTable<PaymentDispute>
        columns={columns}
        rows={q.data?.data}
        loading={q.isPending}
        getRowId={(d) => d.id}
        onRowClick={(d) => navigate(`/payments/transactions/${d.attempt_id}`)}
        caption="Disputes"
        empty={
          <EmptyState
            size="sm"
            title={status ? `No ${status} disputes` : 'No disputes'}
            description={
              cardRail || providers.isPending
                ? 'Nothing to answer. Disputes appear here as soon as Stripe reports one.'
                : 'bKash payments do not have chargebacks. Disputes only happen on card payments.'
            }
          />
        }
      />
    </PaymentsPage>
  )
}
