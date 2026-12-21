import { Link, useNavigate } from 'react-router'
import { FilePlus, Search, X } from 'lucide-react'
import { books, booksKeys, type Invoice, type InvoiceKind, type InvoiceListParams, type InvoiceState } from '@owletly/sdk/modules/books'
import { Button, DataTable, EmptyState, Input, Money, Select, Switch, buttonClass, cn, type Column } from '@owletly/ui'
import { DateRange } from '../components/controls'
import { BooksPage, DocNumber, InvoiceStateBadge } from '../components/ui'
import { daysBetween, formatBizDate, isDateString, todayDhaka } from '../lib/dates'
import { useFilterParams, useSearchBox } from '../lib/hooks'
import { INVOICE_KIND, INVOICE_STATE, INVOICE_STATES } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useCursorList } from '../lib/queries'

const KINDS: { value: InvoiceKind | ''; label: string }[] = [
  { value: 'out_invoice', label: 'Customer invoices' },
  { value: 'out_refund', label: 'Credit notes' },
  { value: 'in_invoice', label: 'Vendor bills' },
  { value: 'in_refund', label: 'Bill refunds' },
  { value: '', label: 'All documents' },
]

/** Invoices, credit notes and vendor bills by state. */
export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const [params, setParams] = useFilterParams()
  const search = useSearchBox('q')
  const kindParam = params.get('kind')
  const kind = (kindParam === null ? 'out_invoice' : kindParam === 'all' ? '' : kindParam) as InvoiceKind | ''
  const state = (INVOICE_STATES as string[]).includes(params.get('state') ?? '') ? (params.get('state') as InvoiceState) : ''
  const openOnly = params.get('open') === '1'
  const from = params.get('from') ?? ''
  const to = params.get('to') ?? ''

  const query: InvoiceListParams = {
    limit: 50,
    ...(kind ? { kind } : {}),
    ...(state ? { state } : {}),
    ...(openOnly ? { open: true } : {}),
    ...(isDateString(from) ? { from } : {}),
    ...(isDateString(to) ? { to } : {}),
    ...(search.committed ? { q: search.committed } : {}),
  }
  const list = useCursorList(booksKeys.invoices(query), (c, cursor, signal) => books.listInvoices(c, { ...query, cursor }, { signal }))
  const filtered = Boolean(state || openOnly || from || to || search.committed)
  const today = todayDhaka()
  const vendor = kind === 'in_invoice' || kind === 'in_refund'

  const columns: Column<Invoice>[] = [
    {
      id: 'number',
      header: 'Number',
      cell: (i) => (
        <span className="block">
          <DocNumber value={i.number} />
          {!kind ? <span className="block text-xs text-fg-subtle">{INVOICE_KIND[i.kind].short}</span> : null}
        </span>
      ),
      width: 168,
    },
    {
      id: 'partner',
      header: vendor ? 'Supplier' : 'Customer',
      cell: (i) => (
        <span className="block min-w-0">
          <span className="line-clamp-1 text-fg">{i.partner_name || <span className="text-fg-faint">No name</span>}</span>
          {i.order_number || i.ref ? <span className="block truncate text-xs text-fg-subtle">{i.order_number ? `Order ${i.order_number}` : i.ref}</span> : null}
        </span>
      ),
    },
    {
      id: 'issue',
      header: 'Issued',
      cell: (i) => <span className="whitespace-nowrap">{formatBizDate(i.issue_date)}</span>,
      hideOnMobile: true,
      width: 116,
    },
    {
      id: 'due',
      header: 'Due',
      hideOnMobile: true,
      width: 130,
      cell: (i) => {
        const late = i.amount_due_minor > 0 && ['posted', 'partial'].includes(i.state) && i.due_date < today
        return (
          <span className="block whitespace-nowrap">
            {formatBizDate(i.due_date)}
            {late ? <span className="block text-xs font-medium text-down">{daysBetween(i.due_date, today)} days late</span> : null}
          </span>
        )
      },
    },
    {
      id: 'state',
      header: 'State',
      cell: (i) => <InvoiceStateBadge state={i.state} kind={i.kind} />,
      width: 130,
    },
    {
      id: 'total',
      header: 'Total',
      align: 'right',
      cell: (i) => <Money minor={i.total_minor} currency={i.currency} />,
      width: 130,
    },
    {
      id: 'amount_due',
      header: 'Still due',
      align: 'right',
      width: 130,
      cell: (i) =>
        i.state === 'draft' || i.state === 'cancelled' ? (
          <span className="text-fg-faint">—</span>
        ) : (
          <Money minor={i.amount_due_minor} currency={i.currency} className={cn(i.amount_due_minor === 0 && 'text-fg-faint')} />
        ),
    },
  ]

  const kindLabel = KINDS.find((k) => k.value === kind)?.label.toLowerCase() ?? 'documents'
  return (
    <BooksPage
      title="Invoices"
      description="Customer invoices post themselves when an order is dispatched; credit notes when it is refused or returned. Wholesale invoices and vendor bills are made here."
      actions={
        perms.can(PERM.invoice) ? (
          <Link to={`/books/invoices/new${kind && kind !== 'out_invoice' ? `?kind=${kind}` : ''}`} className={buttonClass({ variant: 'primary' })}>
            <FilePlus aria-hidden="true" />
            {kind ? `New ${INVOICE_KIND[kind].short.toLowerCase()}` : 'New invoice'}
          </Link>
        ) : null
      }
    >
      <div className="mb-4 flex flex-col gap-3">
        <div role="group" aria-label="Document kind" className="owletly-scroll -mx-1 flex gap-1 overflow-x-auto px-1 pb-1">
          {KINDS.map((k) => {
            const active = kind === k.value
            return (
              <button
                key={k.value || 'all'}
                type="button"
                aria-pressed={active}
                onClick={() =>
                  setParams({
                    kind: k.value === 'out_invoice' ? '' : k.value || 'all',
                    state: '',
                  })
                }
                className={cn(
                  'h-8 shrink-0 rounded-full border px-3 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
                  active ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
                )}
              >
                {k.label}
              </button>
            )
          })}
        </div>
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-[16rem] flex-1 basis-60">
            <label htmlFor="inv-q" className="mb-1 block text-xs font-medium text-fg-muted">
              Search
            </label>
            <Input
              id="inv-q"
              type="search"
              value={search.value}
              onChange={(e) => search.setValue(e.target.value)}
              placeholder="Number, name, order or reference"
              leading={<Search />}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          <div className="w-full min-[480px]:w-auto">
            <label htmlFor="inv-state" className="mb-1 block text-xs font-medium text-fg-muted">
              State
            </label>
            <Select
              id="inv-state"
              value={state}
              onChange={(e) => setParams({ state: e.target.value })}
              className="min-[480px]:w-40"
              options={[
                { value: '', label: 'Any state' },
                ...INVOICE_STATES.map((s) => ({
                  value: s,
                  label: INVOICE_STATE[s].label,
                })),
              ]}
            />
          </div>
          <DateRange idPrefix="inv" allowEmpty from={from} to={to} onChange={(f, t) => setParams({ from: f, to: t })} />
          <label className="flex h-8.5 items-center gap-2 px-1 text-sm text-fg-muted">
            <Switch checked={openOnly} onCheckedChange={(v) => setParams({ open: v ? '1' : '' })} tone="product" size="sm" />
            Only with money due
          </label>
          {filtered ? (
            <Button
              variant="ghost"
              icon={<X />}
              onClick={() => {
                search.setValue('')
                setParams({ state: '', open: '', from: '', to: '', q: '' })
              }}
            >
              Clear filters
            </Button>
          ) : null}
        </div>
      </div>

      <p className="mb-2 text-sm text-fg-muted" aria-live="polite">
        {list.isPending
          ? 'Loading…'
          : list.rows
            ? `${list.rows.length.toLocaleString('en-IN')}${list.hasMore ? '+' : ''} ${kindLabel}${state ? `, ${INVOICE_STATE[state].label.toLowerCase()}` : ''}`
            : ''}
      </p>
      {list.isError ? (
        <ProblemNotice error={list.error} title="Documents could not be loaded" onRetry={list.refetch} />
      ) : (
        <DataTable
          columns={columns}
          rows={list.rows}
          loading={list.isPending}
          getRowId={(i) => i.id}
          onRowClick={(i) => navigate(`/books/invoices/${i.id}`)}
          hasMore={list.hasMore}
          onLoadMore={list.loadMore}
          loadingMore={list.loadingMore}
          caption={KINDS.find((k) => k.value === kind)?.label ?? 'Documents'}
          empty={
            filtered ? (
              <EmptyState size="sm" title="Nothing matches these filters" description="Clear a filter or widen the dates." />
            ) : (
              <EmptyState
                size="sm"
                title={`No ${kindLabel} yet`}
                description={kind === 'out_invoice' ? 'Customer invoices appear here as soon as an order is dispatched.' : undefined}
              />
            )
          }
        />
      )}
    </BooksPage>
  )
}
