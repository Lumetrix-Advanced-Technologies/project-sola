import type { ReactNode } from 'react'
import { Link, useNavigate } from 'react-router'
import { ChevronRight, FilePen, FilePlus, Landmark, Lock, OctagonAlert, Plus, ReceiptText, TriangleAlert } from 'lucide-react'
import { books, booksKeys, type AccountView, type BooksSummary, type JournalEntry } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, DataTable, Money, Skeleton, buttonClass, cn, type Column } from '@owletly/ui'
import { AgeBars } from '../components/AgeBars'
import { BooksPage, DocNumber, Panel, SectionTitle } from '../components/ui'
import { formatBizDate, formatMonth, todayDhaka } from '../lib/dates'
import { JOURNAL_TYPE, sourceTypeLabel } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useAccounts, useCompany, useJournals } from '../lib/queries'

/** books landing: where the money sits today, what is owed, and what needs an accountant's eye. */
export function Component() {
  const perms = usePermissions()
  const company = useCompany()
  const summary = useOwletlyQuery(booksKeys.reports('summary'), (c, { signal }) => books.summary(c, { signal }), { staleTime: 30_000 })
  const accounts = useAccounts()

  const c = company.data
  return (
    <BooksPage
      title="Accounts"
      description="Where the money is today, what customers and couriers owe you, and what you owe. Every order, payment and courier payout posts here by itself."
      meta={
        c ? (
          <>
            <Badge tone="product">FY {c.fiscal_year_label}</Badge>
            {c.lock_date ? (
              <Badge tone="neutral" icon={<Lock />}>
                Locked through {formatBizDate(c.lock_date)}
              </Badge>
            ) : null}
            <span className="text-sm text-fg-subtle">
              {c.accounts} accounts, {c.entries.toLocaleString('en-IN')} entries
            </span>
          </>
        ) : null
      }
      actions={
        <>
          {perms.can(PERM.journal) ? (
            <Link to="/books/entries/new" className={buttonClass({ variant: 'secondary' })}>
              <Plus aria-hidden="true" />
              New entry
            </Link>
          ) : null}
          {perms.can(PERM.invoice) ? (
            <Link to="/books/invoices/new" className={buttonClass({ variant: 'primary' })}>
              <FilePlus aria-hidden="true" />
              New invoice
            </Link>
          ) : null}
        </>
      }
    >
      {summary.isError ? (
        <ProblemNotice error={summary.error} title="Balances could not be loaded" onRetry={() => void summary.refetch()} className="mb-6" />
      ) : (
        <BalanceStrip summary={summary.data} accounts={accounts.data} />
      )}

      <div className="mt-8 grid gap-8 xl:grid-cols-[minmax(0,1fr)_340px]">
        <div className="flex min-w-0 flex-col gap-8">
          <MonthPanel summary={summary.data} />
          <ReceivablesPanel />
        </div>
        <AttentionPanel summary={summary.data} />
      </div>

      <RecentEntries />
    </BooksPage>
  )
}

// ── balances ─────────────────────────────────────────────────────────────────────────────────

interface Figure {
  key: string
  label: string
  minor: number | undefined
  /** Accounts that make up the figure (shown as a breakdown). */
  parts: AccountView[]
  hint?: ReactNode
  /** A money account below zero is worth saying out loud. */
  warnNegative?: boolean
}

function BalanceStrip({ summary, accounts }: { summary: BooksSummary | undefined; accounts: AccountView[] | undefined }) {
  const bySub = (...subs: string[]) =>
    (accounts ?? [])
      .filter((a) => subs.includes(a.subtype) && a.type === 'asset' && (a.balance_minor !== 0 || a.is_system))
      .sort((a, b) => a.code.localeCompare(b.code))
  const courier = bySub('courier_receivable').filter((a) => a.parent_id !== null || a.balance_minor !== 0)
  const figures: Figure[] = [
    {
      key: 'cash',
      label: 'Cash',
      minor: summary?.cash_minor,
      parts: bySub('cash'),
      warnNegative: true,
    },
    {
      key: 'bank',
      label: 'Bank',
      minor: summary?.bank_minor,
      parts: bySub('bank'),
      warnNegative: true,
    },
    {
      key: 'wallets',
      label: 'bKash and Nagad',
      minor: summary?.wallets_minor,
      parts: bySub('wallet'),
      warnNegative: true,
    },
    {
      key: 'cod',
      label: 'Courier COD receivable',
      minor: summary?.courier_receivable_minor,
      parts: courier,
      hint: 'Collected by couriers, not yet paid out to you',
    },
    {
      key: 'ar',
      label: 'Customers owe you',
      minor: summary?.receivable_minor,
      parts: [],
      hint: summary ? (
        summary.overdue_receivables_minor > 0 ? (
          <span>
            <Money minor={summary.overdue_receivables_minor} /> overdue
          </span>
        ) : (
          'Nothing overdue'
        )
      ) : null,
    },
    {
      key: 'vat',
      label: 'VAT payable',
      minor: summary?.vat_payable_minor,
      parts: [],
      hint: 'Output VAT less input VAT, for the Mushak-9.1 return',
    },
  ]
  return (
    <Panel aria-labelledby="balances-title">
      <div className="flex flex-wrap items-baseline justify-between gap-2 border-b border-line px-5 py-3">
        <h2 id="balances-title" className="font-display text-md font-medium text-fg">
          Balances today
        </h2>
        <span className="text-xs text-fg-subtle">{summary ? `As of ${formatBizDate(summary.as_of)}, Asia/Dhaka` : ' '}</span>
      </div>
      <dl className="grid grid-cols-1 min-[480px]:grid-cols-2 md:grid-cols-3 2xl:grid-cols-6">
        {figures.map((f, i) => (
          <div
            key={f.key}
            className={cn(
              'flex min-w-0 flex-col gap-1 border-line px-5 py-4',
              // hairlines between cells, whatever the column count
              'border-b 2xl:border-b-0',
              i < figures.length - 1 && '2xl:border-r',
              'min-[480px]:max-md:odd:border-r md:max-2xl:[&:not(:nth-child(3n))]:border-r',
              // the last row has no rule under it (the panel border closes it)
              'last:border-b-0 min-[480px]:max-md:[&:nth-child(n+5)]:border-b-0 md:max-2xl:[&:nth-child(n+4)]:border-b-0',
            )}
          >
            <dt className="text-sm text-fg-muted">{f.label}</dt>
            <dd className="flex min-w-0 flex-col gap-2">
              {f.minor === undefined ? (
                <Skeleton className="mt-1 h-7 w-32" />
              ) : (
                <span className="flex flex-wrap items-center gap-x-2">
                  <Money minor={f.minor} className={cn('font-display text-xl font-semibold', f.minor < 0 ? 'text-down' : 'text-fg')} />
                  {f.warnNegative && f.minor < 0 ? (
                    <span className="inline-flex items-center gap-1 text-xs font-medium text-down">
                      <TriangleAlert className="size-3.5" aria-hidden="true" />
                      Below zero
                    </span>
                  ) : null}
                </span>
              )}
              {f.hint ? <span className="text-xs text-fg-subtle">{f.hint}</span> : null}
              {f.parts.length > 1 || (f.parts.length === 1 && f.key === 'cod') ? (
                <ul className="flex flex-col gap-0.5">
                  {f.parts.map((a) => (
                    <li key={a.id}>
                      <Link
                        to={`/books/reports/general-ledger?account=${encodeURIComponent(a.code)}`}
                        className="-mx-1 flex items-baseline justify-between gap-3 rounded-sm px-1 text-xs outline-none hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
                      >
                        <span className="min-w-0 truncate text-fg-muted">{shortName(a)}</span>
                        <Money minor={a.balance_minor} className={cn('shrink-0 whitespace-nowrap', a.balance_minor < 0 ? 'text-down' : 'text-fg')} />
                      </Link>
                    </li>
                  ))}
                </ul>
              ) : null}
            </dd>
          </div>
        ))}
      </dl>
    </Panel>
  )
}

/** "Courier COD receivable — Steadfast" → "Steadfast" inside its own figure. */
function shortName(a: AccountView): string {
  const i = a.name.lastIndexOf('—')
  const n = i > 0 ? a.name.slice(i + 1).trim() : a.name
  return n.replace(/\s+merchant wallet$/i, '')
}

function MonthPanel({ summary }: { summary: BooksSummary | undefined }) {
  const month = formatMonth(todayDhaka())
  const rows: {
    label: string
    minor: number | undefined
    note?: string
    signed?: boolean
  }[] = [
    {
      label: 'Revenue',
      minor: summary?.month_revenue_minor,
      note: 'Invoiced, net of VAT',
    },
    {
      label: 'Net profit',
      minor: summary?.month_net_profit_minor,
      signed: true,
      note: 'After cost of goods and running costs',
    },
    { label: 'You owe suppliers', minor: summary?.payable_minor },
    {
      label: 'Customer advances held',
      minor: summary?.customer_advances_minor,
      note: 'Paid before dispatch; owed back if the order fails',
    },
  ]
  return (
    <Panel className="px-5 py-4" aria-labelledby="month-title">
      <SectionTitle
        id="month-title"
        aside={
          <Link to="/books/reports/profit-and-loss" className="text-sm text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
            Profit and loss
          </Link>
        }
      >
        {month} so far
      </SectionTitle>
      <dl className="mt-3 grid gap-x-8 gap-y-3 sm:grid-cols-2">
        {rows.map((r) => (
          <div key={r.label} className="flex min-w-0 items-baseline justify-between gap-3 border-b border-line pb-2">
            <dt className="min-w-0 flex-1">
              <span className="block text-sm text-fg">{r.label}</span>
              {r.note ? <span className="block text-xs text-fg-subtle">{r.note}</span> : null}
            </dt>
            <dd className="shrink-0">
              {r.minor === undefined ? (
                <Skeleton className="h-4 w-24" />
              ) : (
                <Money minor={r.minor} className={cn('text-md font-medium', r.signed && r.minor < 0 ? 'text-down' : 'text-fg')} />
              )}
            </dd>
          </div>
        ))}
      </dl>
    </Panel>
  )
}

function ReceivablesPanel() {
  const aged = useOwletlyQuery(booksKeys.reports('aged-receivables', {}), (c, { signal }) => books.agedReceivables(c, undefined, { signal }), {
    staleTime: 60_000,
  })
  return (
    <Panel className="px-5 py-4" aria-labelledby="aged-title">
      <SectionTitle
        id="aged-title"
        aside={
          aged.data ? (
            <span className="text-sm text-fg-muted">
              Total <Money minor={aged.data.total_minor} className="font-medium text-fg" />
            </span>
          ) : null
        }
      >
        What customers owe, by age
      </SectionTitle>
      <div className="mt-3">
        {aged.isError ? (
          <ProblemNotice error={aged.error} compact onRetry={() => void aged.refetch()} />
        ) : aged.data ? (
          aged.data.total_minor === 0 ? (
            <p className="py-4 text-sm text-fg-muted">No open customer invoices. Everything invoiced has been collected.</p>
          ) : (
            <AgeBars totals={aged.data.totals} total={aged.data.total_minor} linkTo={(b) => `/books/reports/aged-receivables?bucket=${b}`} />
          )
        ) : (
          <div className="flex flex-col gap-3 py-1">
            {Array.from({ length: 5 }, (_, i) => (
              <Skeleton key={i} className="h-4 w-full" />
            ))}
          </div>
        )}
      </div>
    </Panel>
  )
}

function AttentionPanel({ summary }: { summary: BooksSummary | undefined }) {
  const drafts = useOwletlyQuery(
    booksKeys.invoices({ state: 'draft', limit: 50 }),
    (c, { signal }) => books.listInvoices(c, { state: 'draft', limit: 50 }, { signal }),
    {
      staleTime: 30_000,
    },
  )
  const statements = useOwletlyQuery(booksKeys.statements(), (c, { signal }) => books.listStatements(c, { limit: 50 }, { signal }).then((r) => r.data), {
    staleTime: 60_000,
    retry: false,
  })
  const rejections = useOwletlyQuery(
    ['books', 'posting-rejections'],
    (c, { signal }) => books.listPostingRejections(c, { limit: 50 }, { signal }).then((r) => r.data),
    {
      staleTime: 60_000,
    },
  )
  const unreconciled = statements.data?.reduce((s, st) => s + Math.max(0, st.line_count - st.reconciled_count), 0)
  const draftCount = drafts.data?.data.length
  const items: {
    key: string
    icon: ReactNode
    title: ReactNode
    detail: ReactNode
    to: string
    show: boolean
    loading: boolean
  }[] = [
    {
      key: 'overdue',
      icon: <ReceiptText />,
      title: summary ? (
        <>
          <Money minor={summary.overdue_receivables_minor} /> overdue
        </>
      ) : (
        'Overdue invoices'
      ),
      detail: summary ? `${summary.open_invoices} open ${summary.open_invoices === 1 ? 'invoice' : 'invoices'} in total` : '',
      to: '/books/reports/aged-receivables',
      show: !summary || summary.overdue_receivables_minor > 0,
      loading: !summary,
    },
    {
      key: 'drafts',
      icon: <FilePen />,
      title: `${draftCount ?? ''}${drafts.data?.next_cursor ? '+' : ''} draft ${draftCount === 1 ? 'document' : 'documents'}`,
      detail: 'Not posted yet: vendor bills from goods received, invoices someone started',
      to: '/books/invoices?state=draft',
      show: draftCount === undefined || draftCount > 0,
      loading: drafts.isPending,
    },
    {
      key: 'bank',
      icon: <Landmark />,
      title: `${unreconciled ?? ''} bank ${unreconciled === 1 ? 'line' : 'lines'} to reconcile`,
      detail: 'Statement lines not matched to the ledger yet',
      to: '/books/bank',
      show: unreconciled === undefined ? !statements.isError : unreconciled > 0,
      loading: statements.isPending,
    },
    {
      key: 'rejected',
      icon: <OctagonAlert />,
      title: `${rejections.data?.length ?? ''} automatic ${rejections.data?.length === 1 ? 'posting' : 'postings'} rejected`,
      detail: 'Events books could not post (a locked period or a missing account). Fix the cause, then ask ops to replay them.',
      to: '/books/entries#rejections',
      show: (rejections.data?.length ?? 0) > 0,
      loading: false,
    },
  ]
  const visible = items.filter((i) => i.show)
  return (
    <Panel className="self-start px-5 py-4" aria-labelledby="attention-title">
      <SectionTitle id="attention-title">Needs attention</SectionTitle>
      {visible.length === 0 ? (
        <p className="mt-3 text-sm text-fg-muted">Nothing waiting. Drafts are posted, the bank is reconciled and nothing is overdue.</p>
      ) : (
        <ul className="mt-2 flex flex-col">
          {visible.map((it) => (
            <li key={it.key} className="border-b border-line last:border-0">
              <Link
                to={it.to}
                className="group -mx-2 flex gap-3 rounded-md px-2 py-3 outline-none hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
              >
                <span className="mt-0.5 text-fg-subtle [&_svg]:size-4" aria-hidden="true">
                  {it.icon}
                </span>
                <span className="min-w-0 flex-1">
                  {it.loading ? (
                    <Skeleton className="h-4 w-40" />
                  ) : (
                    <>
                      <span className="block text-sm font-medium text-fg">{it.title}</span>
                      <span className="block text-xs text-fg-subtle">{it.detail}</span>
                    </>
                  )}
                </span>
                <ChevronRight className="mt-0.5 size-4 shrink-0 text-fg-faint group-hover:text-fg" aria-hidden="true" />
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Panel>
  )
}

function RecentEntries() {
  const navigate = useNavigate()
  const journals = useJournals()
  const q = useOwletlyQuery(booksKeys.entries({ limit: 8 }), (c, { signal }) => books.listEntries(c, { limit: 8 }, { signal }), { staleTime: 15_000 })
  const jName = (code: string) => {
    const j = journals.data?.find((x) => x.code === code)
    return j ? (JOURNAL_TYPE[j.type] ?? j.name) : code
  }
  const columns: Column<JournalEntry>[] = [
    {
      id: 'date',
      header: 'Date',
      cell: (e) => <span className="whitespace-nowrap">{formatBizDate(e.date)}</span>,
      width: 120,
    },
    {
      id: 'number',
      header: 'Entry',
      cell: (e) => <DocNumber value={e.number} />,
      width: 170,
    },
    {
      id: 'memo',
      header: 'Description',
      cell: (e) => (
        <span className="block min-w-0">
          <span className="line-clamp-1 text-fg">{e.memo || e.ref || sourceTypeLabel(e.source_type)}</span>
          <span className="block text-xs text-fg-subtle">
            {sourceTypeLabel(e.source_type)}, {jName(e.journal_code)}
            {e.state === 'reversed' ? ', reversed' : ''}
          </span>
        </span>
      ),
    },
    {
      id: 'total',
      header: 'Amount',
      align: 'right',
      cell: (e) => <Money minor={e.total_minor} />,
      width: 140,
    },
  ]
  return (
    <section className="mt-8" aria-labelledby="recent-title">
      <SectionTitle
        id="recent-title"
        className="mb-3"
        aside={
          <Link to="/books/entries" className="text-sm text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
            All entries
          </Link>
        }
      >
        Latest postings
      </SectionTitle>
      {q.isError ? (
        <ProblemNotice error={q.error} title="Entries could not be loaded" onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={q.data?.data}
          loading={q.isPending}
          getRowId={(e) => e.id}
          onRowClick={(e) => navigate(`/books/entries/${e.id}`)}
          density="compact"
          caption="Latest journal entries"
          empty={<p className="text-center text-sm text-fg-muted">No entries yet. They appear as soon as the first order is dispatched.</p>}
        />
      )}
    </section>
  )
}
