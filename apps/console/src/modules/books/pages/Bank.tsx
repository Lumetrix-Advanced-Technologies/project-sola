import { useState } from 'react'
import { useNavigate } from 'react-router'
import { Landmark, Upload } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { books, booksKeys, type BankStatement } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Button, DataTable, EmptyState, Money, Select, type Column } from '@owletly/ui'
import { ImportStatementDialog } from '../components/ImportStatementDialog'
import { BooksPage, Panel, SectionTitle } from '../components/ui'
import { formatBizDate } from '../lib/dates'
import { useParamState } from '../../../lib/hooks'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useAccounts } from '../lib/queries'

/** Imported bank and wallet statements, and how far each is reconciled. */
export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const accounts = useAccounts()
  const [account, setAccount] = useParamState('account')
  const [importing, setImporting] = useState(false)
  const q = useOwletlyQuery(
    booksKeys.statements(account || undefined),
    (c, { signal }) => books.listStatements(c, { account_code: account || undefined, limit: 100 }, { signal }).then((r) => r.data),
    {
      staleTime: 30_000,
      retry: (n, e) => !(e instanceof ProblemError && e.status < 500) && n < 1,
    },
  )
  const disabled = q.error instanceof ProblemError && q.error.code === 'bank_reconciliation_disabled'
  const reconcilable = (accounts.data ?? []).filter(
    (a) => a.reconcilable && a.type === 'asset' && ['bank', 'wallet', 'cash', 'gateway_clearing', 'courier_clearing'].includes(a.subtype),
  )
  const byCode = new Map((accounts.data ?? []).map((a) => [a.code, a]))

  const columns: Column<BankStatement>[] = [
    {
      id: 'name',
      header: 'Statement',
      cell: (s) => (
        <span className="block min-w-0">
          <span className="line-clamp-1 text-fg">{s.name || `Statement of ${formatBizDate(s.statement_date)}`}</span>
          <span className="block text-xs text-fg-subtle">
            <span className="font-mono">{s.account_code}</span> {byCode.get(s.account_code)?.name ?? ''}
          </span>
        </span>
      ),
    },
    {
      id: 'date',
      header: 'Date',
      cell: (s) => <span className="whitespace-nowrap">{formatBizDate(s.statement_date)}</span>,
      hideOnMobile: true,
      width: 120,
    },
    {
      id: 'progress',
      header: 'Reconciled',
      width: 200,
      cell: (s) => {
        const pct = s.line_count ? (s.reconciled_count / s.line_count) * 100 : 0
        const left = s.line_count - s.reconciled_count
        return (
          <span className="flex items-center gap-2">
            <span className="relative h-2 w-20 shrink-0 overflow-hidden rounded-full bg-sunken" aria-hidden="true">
              <span className="absolute inset-y-0 left-0 rounded-full bg-product" style={{ width: `${pct}%` }} />
            </span>
            <span className="whitespace-nowrap text-xs text-fg-muted">{left === 0 ? 'All done' : `${left} of ${s.line_count} to go`}</span>
          </span>
        )
      },
    },
    {
      id: 'end',
      header: 'Closing balance',
      align: 'right',
      width: 150,
      cell: (s) => <Money minor={s.ending_balance_minor} currency={s.currency} />,
    },
  ]

  return (
    <BooksPage
      title="Bank and wallets"
      description="Import statements from your bank, bKash and Nagad, then match each line to the ledger. Matched lines prove the books agree with the money that really moved."
      actions={
        perms.can(PERM.payment) && !disabled ? (
          <Button variant="primary" icon={<Upload />} onClick={() => setImporting(true)}>
            Import statement
          </Button>
        ) : null
      }
    >
      {disabled ? (
        <EmptyState
          icon={<Landmark />}
          title="Bank reconciliation is turned off"
          description="It is switched off for this workspace (feature flag books.bank_reconciliation). Ask your Owletly operator to turn it on; balances and reports work without it."
        />
      ) : (
        <>
          <div className="mb-4 flex flex-wrap items-end gap-2">
            <div className="w-full sm:w-80">
              <label htmlFor="bank-account" className="mb-1 block text-xs font-medium text-fg-muted">
                Account
              </label>
              <Select id="bank-account" value={account} onChange={(e) => setAccount(e.target.value)}>
                <option value="">All accounts</option>
                {reconcilable.map((a) => (
                  <option key={a.id} value={a.code}>
                    {a.code} {a.name}
                  </option>
                ))}
              </Select>
            </div>
          </div>
          {q.isError ? (
            <ProblemNotice error={q.error} title="Statements could not be loaded" onRetry={() => void q.refetch()} />
          ) : (
            <DataTable
              columns={columns}
              rows={q.data}
              loading={q.isPending}
              getRowId={(s) => s.id}
              onRowClick={(s) => navigate(`/books/bank/${s.id}`)}
              caption="Imported statements"
              empty={
                <EmptyState
                  size="sm"
                  title="No statements imported yet"
                  description="Download a CSV from your bank or the bKash/Nagad merchant portal and import it here."
                  action={
                    perms.can(PERM.payment) ? (
                      <Button variant="secondary" icon={<Upload />} onClick={() => setImporting(true)}>
                        Import statement
                      </Button>
                    ) : undefined
                  }
                />
              }
            />
          )}
          <BalancesHint accounts={reconcilable} />
        </>
      )}
      {importing ? <ImportStatementDialog onClose={() => setImporting(false)} defaultAccount={account} /> : null}
    </BooksPage>
  )
}

function BalancesHint({ accounts }: { accounts: { id: string; code: string; name: string; balance_minor: number }[] }) {
  if (!accounts.length) return null
  return (
    <Panel className="mt-8 px-5 py-4">
      <SectionTitle className="mb-2">Ledger balances of these accounts</SectionTitle>
      <p className="mb-3 text-sm text-fg-muted">
        Compare each with the closing balance on your latest statement. A difference means lines still to import or to reconcile.
      </p>
      <dl className="grid gap-x-8 gap-y-2 sm:grid-cols-2 lg:grid-cols-3">
        {accounts.map((a) => (
          <div key={a.id} className="flex items-baseline justify-between gap-3 border-b border-line pb-1.5 text-sm">
            <dt className="min-w-0 truncate">
              <span className="mr-2 font-mono text-xs text-fg-subtle">{a.code}</span>
              {a.name}
            </dt>
            <dd>
              <Money minor={a.balance_minor} className={a.balance_minor < 0 ? 'text-down' : 'text-fg'} />
            </dd>
          </div>
        ))}
      </dl>
    </Panel>
  )
}
