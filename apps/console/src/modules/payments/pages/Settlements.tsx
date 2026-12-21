import { Link, useNavigate, useParams } from 'react-router'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type Settlement, type SettlementLine } from '@owletly/sdk/modules/payments'
import { DataTable, Drawer, EmptyState, Money, Skeleton, type Column } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { Fact, Mono } from '../components/bits'
import { useWorkspace } from '../lib/access'
import { humanize, providerLabel } from '../lib/labels'
import { ProblemNotice } from '../lib/problem'
import { availableProviders, useCursorList, useProviders } from '../lib/queries'
import { When } from '../lib/time'

/** Payouts from the provider to the merchant's bank, with fees; a row opens its balance lines. */
export function Component() {
  const ws = useWorkspace()
  const navigate = useNavigate()
  const { settlementId } = useParams()
  const providers = useProviders()
  const offered = availableProviders(providers.data?.data)
  const withReports = offered.filter((p) => p.capabilities?.settlements)
  const withoutReports = offered.filter((p) => p.capabilities && !p.capabilities.settlements)

  const list = useCursorList<Settlement>(paymentsKeys.settlements({ limit: 50 }), (c, cursor, signal) =>
    payments.listSettlements(c, { limit: 50, cursor: cursor ?? undefined }, { signal }),
  )

  const columns: Column<Settlement>[] = [
    {
      id: 'arrival',
      header: 'Arrives',
      cell: (r) => (
        <Link to={`/payments/settlements/${r.id}`} onClick={(e) => e.stopPropagation()} className="font-medium text-fg outline-none hover:underline focus-visible:underline">
          <When value={r.arrival_date ?? r.provider_created_at ?? r.recorded_at} timeZone={ws.timeZone} format="date" />
        </Link>
      ),
    },
    { id: 'provider', header: 'Provider', hideOnMobile: true, cell: (r) => providerLabel(r.provider) },
    { id: 'status', header: 'Status', cell: (r) => <span className="text-fg-muted">{humanize(r.status)}</span> },
    { id: 'lines', header: 'Items', align: 'right', hideOnMobile: true, cell: (r) => <span className="tabular-nums">{r.line_count}</span> },
    { id: 'gross', header: 'Gross', align: 'right', hideOnMobile: true, cell: (r) => <Money minor={r.gross.minor} currency={r.gross.currency} fraction="auto" /> },
    { id: 'fees', header: 'Fees', align: 'right', hideOnMobile: true, cell: (r) => <Money minor={-r.fees.minor} currency={r.fees.currency} fraction="auto" /> },
    { id: 'net', header: 'To your bank', align: 'right', cell: (r) => <Money minor={r.net.minor} currency={r.net.currency} fraction="auto" className="font-medium text-fg" /> },
  ]

  return (
    <PaymentsPage title="Settlements" description="Money the provider paid out to your bank account, after its fees.">
      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
      <DataTable<Settlement>
        columns={columns}
        rows={list.rows}
        loading={list.isPending}
        getRowId={(r) => r.id}
        selectedId={settlementId}
        onRowClick={(r) => navigate(`/payments/settlements/${r.id}`)}
        caption="Settlements"
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title="No settlements yet"
            description={
              withReports.length
                ? `${withReports.map((p) => providerLabel(p.name)).join(' and ')} payouts appear here a few hours after they are sent to your bank.`
                : withoutReports.length
                  ? `${withoutReports.map((p) => providerLabel(p.name)).join(' and ')} does not send payout reports to owletly. Check settlements in your ${withoutReports.map((p) => providerLabel(p.name)).join(' and ')} merchant portal; every payment is still listed under Transactions.`
                  : 'Payouts appear here once a provider is connected.'
            }
          />
        }
      />
      <SettlementDrawer id={settlementId} onClose={() => navigate('/payments/settlements')} timeZone={ws.timeZone} />
    </PaymentsPage>
  )
}

function SettlementDrawer({ id, onClose, timeZone }: { id: string | undefined; onClose: () => void; timeZone: string }) {
  const q = useOwletlyQuery(paymentsKeys.settlement(id ?? ''), (c, { signal }) => payments.getSettlement(c, id!, { signal }), { enabled: Boolean(id) })
  const s = q.data
  const lineColumns: Column<SettlementLine>[] = [
    {
      id: 'type',
      header: 'Item',
      cell: (l) =>
        l.attempt_id ? (
          <Link to={`/payments/transactions/${l.attempt_id}`} className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            {humanize(l.type)}
          </Link>
        ) : (
          humanize(l.type)
        ),
    },
    { id: 'gross', header: 'Gross', align: 'right', cell: (l) => <Money minor={l.gross.minor} currency={l.gross.currency} fraction="auto" /> },
    { id: 'fee', header: 'Fee', align: 'right', cell: (l) => <Money minor={-l.fee.minor} currency={l.fee.currency} fraction="auto" /> },
    { id: 'net', header: 'Net', align: 'right', cell: (l) => <Money minor={l.net.minor} currency={l.net.currency} fraction="auto" /> },
  ]
  return (
    <Drawer open={Boolean(id)} onClose={onClose} title="Settlement" description={s ? <Mono>{s.provider_settlement_id}</Mono> : undefined} width={560}>
      {q.isPending ? (
        <Skeleton className="h-40 w-full" />
      ) : q.error || !s ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <div className="flex flex-col gap-5">
          <dl className="divide-y divide-line">
            <Fact label="Provider">{providerLabel(s.provider)}</Fact>
            <Fact label="Status">{humanize(s.status)}</Fact>
            <Fact label="Arrives">
              <When value={s.arrival_date} timeZone={timeZone} format="date" />
            </Fact>
            <Fact label="Gross">
              <Money minor={s.gross.minor} currency={s.gross.currency} fraction="auto" />
            </Fact>
            <Fact label="Fees">
              <Money minor={-s.fees.minor} currency={s.fees.currency} fraction="auto" />
            </Fact>
            <Fact label={<span className="font-medium text-fg">To your bank</span>}>
              <Money minor={s.net.minor} currency={s.net.currency} fraction="auto" className="font-display text-md font-semibold" />
            </Fact>
          </dl>
          <DataTable<SettlementLine>
            columns={lineColumns}
            rows={s.lines ?? []}
            getRowId={(l) => String(l.line_no)}
            density="compact"
            caption="Settlement lines"
            empty={<p className="px-4 py-6 text-center text-sm text-fg-muted">No line items were reported.</p>}
          />
        </div>
      )}
    </Drawer>
  )
}
