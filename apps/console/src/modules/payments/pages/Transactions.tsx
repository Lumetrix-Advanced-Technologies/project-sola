import { useMemo } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { X } from 'lucide-react'
import { payments, paymentsKeys, type PaymentAttempt } from '@owletly/sdk/modules/payments'
import { Button, DataTable, EmptyState, Field, Input, Money, Select, type Column } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { PaymentStatusPill } from '../components/bits'
import { useWorkspace } from '../lib/access'
import { EMPTY_FILTERS, activeFilterCount, rangeError, readFilters, toAttemptFilter, writeFilters, type TxFilters } from '../lib/filters'
import { PURPOSE_LABEL, STATUS_GROUPS, providerLabel, purposeLabel } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { availableProviders, useCursorList, useProviders } from '../lib/queries'
import { When } from '../lib/time'

/** Every payment attempt, filterable by status, provider, purpose and date (filters live in the URL). */
export function Component() {
  const ws = useWorkspace()
  const navigate = useNavigate()
  const [search, setSearch] = useSearchParams()
  const filters = readFilters(search)
  const badRange = rangeError(filters)
  const apiFilter = useMemo(() => toAttemptFilter(filters, ws.timeZone), [filters.status, filters.provider, filters.purpose, filters.from, filters.to, ws.timeZone]) // eslint-disable-line react-hooks/exhaustive-deps
  const providers = useProviders()
  const offered = availableProviders(providers.data?.data)

  const list = useCursorList<PaymentAttempt>(
    paymentsKeys.attempts(apiFilter),
    (c, cursor, signal) => payments.listAttempts(c, { ...apiFilter, cursor: cursor ?? undefined }, { signal }),
    { enabled: !badRange && !ws.loading },
  )

  const set = (patch: Partial<TxFilters>) => setSearch(writeFilters({ ...filters, ...patch }), { replace: true })
  const count = activeFilterCount(filters)

  const columns: Column<PaymentAttempt>[] = [
    {
      id: 'created',
      header: 'Started',
      width: 150,
      hideOnMobile: true,
      cell: (r) => <When value={r.created_at} timeZone={ws.timeZone} className="whitespace-nowrap text-fg-muted" />,
    },
    {
      id: 'what',
      header: 'Payment',
      cell: (r) => (
        <div className="min-w-0">
          <Link
            to={`/payments/transactions/${r.id}`}
            onClick={(e) => e.stopPropagation()}
            className="block max-w-[28ch] truncate font-medium text-fg outline-none hover:underline focus-visible:underline sm:max-w-[40ch]"
          >
            {r.description || purposeLabel(r.purpose)}
          </Link>
          <span className="block text-xs text-fg-subtle">
            {purposeLabel(r.purpose)}
            <span className="md:hidden">
              , <When value={r.created_at} timeZone={ws.timeZone} format="date" />
            </span>
            {r.ref_type === 'sales.order' ? (
              <>
                {', '}
                <Link
                  to={`/sales/orders/${r.ref_id}`}
                  onClick={(e) => e.stopPropagation()}
                  className="whitespace-nowrap text-fg-muted underline decoration-line-strong underline-offset-2 hover:text-fg hover:decoration-fg"
                >
                  view order
                </Link>
              </>
            ) : null}
          </span>
          {/* phones hide the status column: keep the status with the payment */}
          <PaymentStatusPill status={r.status} className="mt-1 md:hidden" />
        </div>
      ),
    },
    { id: 'provider', header: 'Provider', hideOnMobile: true, cell: (r) => providerLabel(r.provider) },
    { id: 'status', header: 'Status', hideOnMobile: true, cell: (r) => <PaymentStatusPill status={r.status} /> },
    {
      id: 'amount',
      header: 'Amount',
      align: 'right',
      cell: (r) => (
        <div className="flex flex-col items-end">
          <Money minor={r.amount.minor} currency={r.amount.currency} fraction="auto" className="font-medium text-fg" />
          {r.amount_refunded.minor > 0 ? (
            <span className="text-xs text-fg-subtle">
              <Money minor={-r.amount_refunded.minor} currency={r.amount_refunded.currency} fraction="auto" /> refunded
            </span>
          ) : null}
        </div>
      ),
    },
  ]

  return (
    <PaymentsPage title="Transactions" description="Every online payment a shopper started, with its refunds and disputes.">
      <form
        className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-[repeat(5,minmax(0,1fr))_auto] xl:items-end"
        aria-label="Filter transactions"
        onSubmit={(e) => e.preventDefault()}
      >
        <Field label="Status">
          <Select value={filters.status} onChange={(e) => set({ status: e.target.value })} options={[{ value: '', label: 'Any status' }, ...STATUS_GROUPS]} />
        </Field>
        <Field label="Provider">
          <Select
            value={filters.provider}
            onChange={(e) => set({ provider: e.target.value })}
            options={[{ value: '', label: 'Any provider' }, ...offered.map((p) => ({ value: p.name, label: providerLabel(p.name) }))]}
          />
        </Field>
        <Field label="Purpose">
          <Select
            value={filters.purpose}
            onChange={(e) => set({ purpose: e.target.value })}
            options={[{ value: '', label: 'Any purpose' }, ...Object.entries(PURPOSE_LABEL).map(([value, label]) => ({ value, label }))]}
          />
        </Field>
        <Field label="From" error={badRange}>
          <Input type="date" value={filters.from} max={filters.to || undefined} onChange={(e) => set({ from: e.target.value })} />
        </Field>
        <Field label="To">
          <Input type="date" value={filters.to} min={filters.from || undefined} onChange={(e) => set({ to: e.target.value })} />
        </Field>
        <div className="col-span-2 flex items-end sm:col-span-1">
          <Button type="button" variant="ghost" icon={<X />} disabled={count === 0} onClick={() => setSearch(writeFilters(EMPTY_FILTERS), { replace: true })}>
            Clear{count ? ` (${count})` : ''}
          </Button>
        </div>
      </form>

      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}

      <DataTable<PaymentAttempt>
        columns={columns}
        rows={list.rows}
        loading={list.isPending && !badRange}
        getRowId={(r) => r.id}
        onRowClick={(r) => navigate(`/payments/transactions/${r.id}`)}
        caption="Payment transactions"
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          count ? (
            <EmptyState size="sm" title="No payments match these filters" description="Widen the dates or clear a filter." />
          ) : (
            <EmptyState
              size="sm"
              title="No online payments yet"
              description="Payments show up here as soon as a shopper opens a payment page at checkout or from a payment link."
            />
          )
        }
      />
    </PaymentsPage>
  )
}
