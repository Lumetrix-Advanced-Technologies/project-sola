import { Link, useNavigate } from 'react-router'
import { OctagonAlert, Plus, Search, X } from 'lucide-react'
import { books, booksKeys, type EntryListParams, type EntryState, type JournalEntry } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Button, DataTable, DateTime, EmptyState, Input, Money, Select, buttonClass, type Column } from '@owletly/ui'
import { AccountSelect, DateRange } from '../components/controls'
import { BooksPage, DocNumber, EntryStateBadge, FillCell, Panel, SectionTitle } from '../components/ui'
import { formatBizDate, isDateString } from '../lib/dates'
import { useFilterParams, useSearchBox } from '../lib/hooks'
import { JOURNAL_TYPE, SOURCE_TYPE_FILTERS, createdByLabel, sourceTypeLabel, words } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useAccounts, useCursorList, useJournals } from '../lib/queries'

/** Journal entries, newest first, with the filters an accountant uses to find one. */
export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const journals = useJournals()
  const accounts = useAccounts({ archived: true })
  const [params, setParams] = useFilterParams()
  const search = useSearchBox('q')
  const journal = params.get('journal') ?? ''
  const state = (['posted', 'reversed'].includes(params.get('state') ?? '') ? params.get('state') : '') as EntryState | ''
  const source = params.get('source') ?? ''
  const account = params.get('account') ?? ''
  const from = params.get('from') ?? ''
  const to = params.get('to') ?? ''

  const query: EntryListParams = {
    limit: 50,
    ...(journal ? { journal } : {}),
    ...(state ? { state } : {}),
    ...(source ? { source_type: source } : {}),
    ...(account ? { account_id: account } : {}),
    ...(isDateString(from) ? { from } : {}),
    ...(isDateString(to) ? { to } : {}),
    ...(search.committed ? { q: search.committed } : {}),
  }
  const list = useCursorList(booksKeys.entries(query), (c, cursor, signal) => books.listEntries(c, { ...query, cursor }, { signal }))
  const filtered = Boolean(journal || state || source || account || from || to || search.committed)
  const jName = (code: string) => {
    const j = journals.data?.find((x) => x.code === code)
    return j ? (JOURNAL_TYPE[j.type] ?? j.name) : code
  }

  const columns: Column<JournalEntry>[] = [
    {
      id: 'date',
      header: 'Date',
      cell: (e) => <span className="whitespace-nowrap">{formatBizDate(e.date)}</span>,
      width: 116,
    },
    {
      id: 'number',
      header: 'Entry',
      cell: (e) => <DocNumber value={e.number} />,
      width: 168,
    },
    {
      id: 'memo',
      header: 'Description',
      cell: (e) => (
        <FillCell>
          <span className="block truncate text-fg" title={e.memo || undefined}>
            {e.memo || e.ref || sourceTypeLabel(e.source_type)}
          </span>
          <span className="block truncate text-xs text-fg-subtle">
            {sourceTypeLabel(e.source_type)}
            {e.ref && e.memo ? `, ref ${e.ref}` : ''}, {createdByLabel(e.created_by)}
          </span>
        </FillCell>
      ),
    },
    {
      id: 'journal',
      header: 'Journal',
      cell: (e) => <span className="whitespace-nowrap text-fg-muted">{jName(e.journal_code)}</span>,
      hideOnMobile: true,
      width: 130,
    },
    {
      id: 'state',
      header: 'State',
      cell: (e) =>
        e.state === 'reversed' ? <EntryStateBadge state="reversed" /> : e.reversal_of ? <span className="text-xs text-fg-subtle">Reversal</span> : null,
      hideOnMobile: true,
      width: 110,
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
    <BooksPage
      title="Journal"
      description="Every posting in the ledger, newest first. Most are made by owletly itself from orders, payments and courier payouts; corrections are reversals, never edits."
      actions={
        perms.can(PERM.journal) ? (
          <Link to="/books/entries/new" className={buttonClass({ variant: 'primary' })}>
            <Plus aria-hidden="true" />
            New entry
          </Link>
        ) : null
      }
    >
      <Rejections />
      <div className="mb-4 flex flex-col gap-3">
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-[16rem] flex-1 basis-64">
            <label htmlFor="entries-q" className="mb-1 block text-xs font-medium text-fg-muted">
              Search
            </label>
            <Input
              id="entries-q"
              type="search"
              value={search.value}
              onChange={(e) => search.setValue(e.target.value)}
              placeholder="Number, reference or description"
              leading={<Search />}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          <div className="w-full min-[480px]:w-auto">
            <label htmlFor="entries-journal" className="mb-1 block text-xs font-medium text-fg-muted">
              Journal
            </label>
            <Select
              id="entries-journal"
              value={journal}
              onChange={(e) => setParams({ journal: e.target.value })}
              className="min-[480px]:w-44"
              options={[
                { value: '', label: 'All journals' },
                ...(journals.data ?? []).map((j) => ({
                  value: j.code,
                  label: `${JOURNAL_TYPE[j.type] ?? j.name} (${j.code})`,
                })),
              ]}
            />
          </div>
          <div className="w-full min-[480px]:w-auto">
            <label htmlFor="entries-source" className="mb-1 block text-xs font-medium text-fg-muted">
              Source
            </label>
            <Select
              id="entries-source"
              value={source}
              onChange={(e) => setParams({ source: e.target.value })}
              className="min-[480px]:w-44"
              options={[
                { value: '', label: 'Any source' },
                ...SOURCE_TYPE_FILTERS.map((s) => ({
                  value: s,
                  label: sourceTypeLabel(s),
                })),
              ]}
            />
          </div>
          <div className="w-full min-[480px]:w-auto">
            <label htmlFor="entries-state" className="mb-1 block text-xs font-medium text-fg-muted">
              State
            </label>
            <Select
              id="entries-state"
              value={state}
              onChange={(e) => setParams({ state: e.target.value })}
              className="min-[480px]:w-36"
              options={[
                { value: '', label: 'Any state' },
                { value: 'posted', label: 'Posted' },
                { value: 'reversed', label: 'Reversed' },
              ]}
            />
          </div>
        </div>
        <div className="flex flex-wrap items-end gap-2">
          <DateRange idPrefix="entries" allowEmpty from={from} to={to} onChange={(f, t) => setParams({ from: f, to: t })} />
          <div className="w-full min-w-0 sm:w-72">
            <label htmlFor="entries-account" className="mb-1 block text-xs font-medium text-fg-muted">
              Account
            </label>
            <AccountSelect
              id="entries-account"
              accounts={accounts.data}
              value={account}
              onValueChange={(v) => setParams({ account: v })}
              placeholder="Any account"
            />
          </div>
          {filtered ? (
            <Button
              variant="ghost"
              icon={<X />}
              onClick={() => {
                search.setValue('')
                setParams({
                  journal: '',
                  state: '',
                  source: '',
                  account: '',
                  from: '',
                  to: '',
                  q: '',
                })
              }}
            >
              Clear filters
            </Button>
          ) : null}
        </div>
      </div>

      <p className="mb-2 text-sm text-fg-muted" aria-live="polite">
        {list.isPending
          ? 'Loading entries…'
          : list.rows
            ? `${list.rows.length.toLocaleString('en-IN')}${list.hasMore ? '+' : ''} ${list.rows.length === 1 ? 'entry' : 'entries'}`
            : ''}
      </p>
      {list.isError ? (
        <ProblemNotice error={list.error} title="Entries could not be loaded" onRetry={list.refetch} />
      ) : (
        <DataTable
          columns={columns}
          rows={list.rows}
          loading={list.isPending}
          getRowId={(e) => e.id}
          onRowClick={(e) => navigate(`/books/entries/${e.id}`)}
          hasMore={list.hasMore}
          onLoadMore={list.loadMore}
          loadingMore={list.loadingMore}
          caption="Journal entries"
          empty={
            filtered ? (
              <EmptyState size="sm" title="No entries match these filters" description="Widen the dates or clear a filter." />
            ) : (
              <EmptyState size="sm" title="No entries yet" description="They appear as soon as the first order is dispatched or a payment arrives." />
            )
          }
        />
      )}
    </BooksPage>
  )
}

/** Automated postings books refused (locked period, missing account): ops replays them once fixed. */
function Rejections() {
  const q = useOwletlyQuery(['books', 'posting-rejections'], (c, { signal }) => books.listPostingRejections(c, { limit: 50 }, { signal }).then((r) => r.data), {
    staleTime: 60_000,
  })
  if (!q.data?.length) return null
  return (
    <Panel id="rejections" className="mb-6 border-degraded/30 px-5 py-4">
      <SectionTitle
        aside={
          <span className="inline-flex items-center gap-1.5 text-sm font-medium text-degraded">
            <OctagonAlert className="size-4" aria-hidden="true" />
            {q.data.length} not posted
          </span>
        }
      >
        Automatic postings that were rejected
      </SectionTitle>
      <p className="mt-1 text-sm text-fg-muted">
        Fix the cause (reopen the period or restore the account), then ask your owletly operator to replay them. Nothing is lost.
      </p>
      <ul className="mt-3 flex flex-col divide-y divide-line">
        {q.data.slice(0, 8).map((r) => (
          <li key={r.id} className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-2 text-sm">
            <span className="min-w-0">
              <span className="font-medium text-fg">{words(r.reason)}</span>
              <span className="text-fg-muted">: {r.detail}</span>
              <span className="block font-mono text-xs text-fg-subtle">
                {r.source_module} {r.source_ref}
              </span>
            </span>
            <DateTime value={r.created_at} className="text-xs text-fg-subtle" />
          </li>
        ))}
      </ul>
    </Panel>
  )
}
