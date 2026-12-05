import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { ArrowLeft, CircleSlash, Link2, Plus, Sparkles, Unlink } from 'lucide-react'
import { books, booksKeys, type BankStatement, type MatchCandidate, type StatementLine, type StatementLineState } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Drawer, Field, Input, KeyValue, Money, Skeleton, SkeletonText, cn, useToast } from '@owletly/ui'
import { AccountSelect } from '../components/controls'
import { BackLink, BooksPage, CheckMark, DocNumber, GatedButton, LineStateBadge, Note, Panel, SectionTitle } from '../components/ui'
import { formatBizDate } from '../lib/dates'
import { LINE_STATE, words } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccountIndex, useAccounts, useBooksWritten } from '../lib/queries'

const FILTERS: (StatementLineState | 'all')[] = ['unmatched', 'reconciled', 'ignored', 'all']

/** One statement: every line, its match, and the tools to reconcile what is left. */
export function Component() {
  const { id = '' } = useParams()
  const perms = usePermissions()
  const toast = useToast()
  const written = useBooksWritten()
  const q = useOwletlyQuery(booksKeys.statement(id), (c, { signal }) => books.getStatement(c, id, { signal }), { enabled: Boolean(id) })
  const [filter, setFilter] = useState<StatementLineState | 'all'>('unmatched')
  const [openLine, setOpenLine] = useState<string | null>(null)
  const auto = useOwletlyMutation((c) => books.autoMatch(c, id), {
    onSuccess: (r) => {
      written()
      toast.toast({
        tone: r.matched ? 'ok' : 'neutral',
        title: r.matched ? `Matched ${r.matched} ${r.matched === 1 ? 'line' : 'lines'}` : 'No confident matches',
        description:
          [r.ambiguous ? `${r.ambiguous} with more than one candidate.` : '', r.no_match ? `${r.no_match} with nothing in the ledger yet.` : '']
            .filter(Boolean)
            .join(' ') || undefined,
      })
    },
  })
  const s = q.data
  const lines = s?.lines ?? []
  const counts = Object.fromEntries(FILTERS.map((f) => [f, f === 'all' ? lines.length : lines.filter((l) => l.state === f).length])) as Record<string, number>
  const shown = filter === 'all' ? lines : lines.filter((l) => l.state === filter)
  const line = lines.find((l) => l.id === openLine) ?? null
  const can = perms.can(PERM.payment)
  const accountIndex = useAccountIndex()
  const account = s ? accountIndex.byCode.get(s.account_code) : undefined

  return (
    <BooksPage
      title={s ? s.name || `Statement of ${formatBizDate(s.statement_date)}` : q.isError ? 'Statement' : <Skeleton className="h-8 w-72" />}
      crumbs={
        <BackLink to="/books/bank">
          <span className="inline-flex items-center gap-1">
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            Bank and wallets
          </span>
        </BackLink>
      }
      meta={
        s ? (
          <span className="text-sm text-fg-muted">
            <span className="font-mono text-xs">{s.account_code}</span>
            {account ? ` ${account.name}` : ''} as of {formatBizDate(s.statement_date)}, {s.reconciled_count} of {s.line_count} lines reconciled
          </span>
        ) : null
      }
      actions={
        s && counts.unmatched ? (
          <GatedButton allowed={can} variant="secondary" icon={<Sparkles />} loading={auto.isPending} onClick={() => auto.mutate()}>
            Match automatically
          </GatedButton>
        ) : null
      }
    >
      {auto.error ? <ProblemNotice error={auto.error} className="mb-4" compact /> : null}
      {q.isError ? (
        <ProblemNotice error={q.error} title="This statement could not be loaded" onRetry={() => void q.refetch()} />
      ) : !s ? (
        <Panel className="p-5">
          <SkeletonText lines={8} />
        </Panel>
      ) : (
        <>
          <BalanceCheck statement={s} />
          <div role="group" aria-label="Show lines" className="owletly-scroll -mx-1 mb-3 mt-6 flex gap-1 overflow-x-auto px-1 pb-1">
            {FILTERS.map((f) => (
              <button
                key={f}
                type="button"
                aria-pressed={filter === f}
                onClick={() => setFilter(f)}
                className={cn(
                  'h-8 shrink-0 rounded-full border px-3 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
                  filter === f ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
                )}
              >
                {f === 'all' ? 'All lines' : LINE_STATE[f].label} <span className="tabular-nums opacity-70">{counts[f]}</span>
              </button>
            ))}
          </div>
          <div className="overflow-hidden rounded-lg border border-line bg-surface">
            <div className="owletly-scroll relative overflow-x-auto">
              <table className="w-full border-collapse text-sm">
                <caption className="sr-only">Statement lines</caption>
                <thead>
                  <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                    <th scope="col" className="h-9 px-4 text-left font-medium">
                      Date
                    </th>
                    <th scope="col" className="h-9 px-4 text-left font-medium">
                      Description
                    </th>
                    <th scope="col" className="h-9 px-4 text-right font-medium">
                      Amount
                    </th>
                    <th scope="col" className="hidden h-9 px-4 text-left font-medium sm:table-cell">
                      State
                    </th>
                    <th scope="col" className="h-9 px-4 text-right font-medium">
                      <span className="sr-only">Action</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {shown.map((l) => (
                    <tr
                      key={l.id}
                      data-selected={openLine === l.id || undefined}
                      className="border-b border-line align-top last:border-0 data-[selected]:bg-product-soft"
                    >
                      <td className="whitespace-nowrap px-4 py-2.5">{formatBizDate(l.date)}</td>
                      <td className="px-4 py-2.5">
                        <span className="block text-fg">{l.description || l.partner_name || 'No description'}</span>
                        <span className="block font-mono text-xs text-fg-subtle">
                          {[l.ref, l.partner_name && l.description ? l.partner_name : ''].filter(Boolean).join('  ')}
                        </span>
                        <span className="mt-1 block sm:hidden">
                          <LineStateBadge state={l.state} />
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-right">
                        <Money minor={l.amount_minor} currency={s.currency} signDisplay="always" className={l.amount_minor > 0 ? 'text-ok' : 'text-fg'} />
                      </td>
                      <td className="hidden px-4 py-2.5 sm:table-cell">
                        <LineStateBadge state={l.state} />
                      </td>
                      <td className="px-4 py-2 text-right">
                        <Button size="sm" variant={l.state === 'unmatched' ? 'secondary' : 'ghost'} onClick={() => setOpenLine(l.id)}>
                          {l.state === 'unmatched' ? 'Reconcile' : 'Details'}
                        </Button>
                      </td>
                    </tr>
                  ))}
                  {shown.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="px-4 py-8 text-center text-sm text-fg-muted">
                        {filter === 'unmatched' ? 'Every line is reconciled or ignored. This statement is done.' : 'No lines here.'}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
      {line && s ? <LineDrawer line={line} statement={s} canEdit={can} onClose={() => setOpenLine(null)} /> : null}
    </BooksPage>
  )
}

function BalanceCheck({ statement: s }: { statement: BankStatement }) {
  const sum = (s.lines ?? []).reduce((t, l) => t + l.amount_minor, 0)
  const expected = s.starting_balance_minor + sum
  return (
    <Panel className="flex flex-wrap items-center justify-between gap-4 px-5 py-4">
      <dl className="flex flex-wrap items-baseline gap-x-8 gap-y-2 text-sm">
        <div>
          <dt className="text-fg-subtle">Opening</dt>
          <dd>
            <Money minor={s.starting_balance_minor} currency={s.currency} className="text-md font-medium" />
          </dd>
        </div>
        <div>
          <dt className="text-fg-subtle">Lines</dt>
          <dd>
            <Money minor={sum} currency={s.currency} signDisplay="always" className="text-md font-medium" />
          </dd>
        </div>
        <div>
          <dt className="text-fg-subtle">Closing</dt>
          <dd>
            <Money minor={s.ending_balance_minor} currency={s.currency} className="text-md font-semibold" />
          </dd>
        </div>
      </dl>
      <CheckMark ok={expected === s.ending_balance_minor} okLabel="Opening + lines = closing" offBy={expected - s.ending_balance_minor} currency={s.currency} />
    </Panel>
  )
}

function LineDrawer({ line: l, statement: s, canEdit, onClose }: { line: StatementLine; statement: BankStatement; canEdit: boolean; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const accounts = useAccounts()
  const unmatched = l.state === 'unmatched'
  const sugg = useOwletlyQuery(['books', 'suggestions', l.id], (c, { signal }) => books.suggestions(c, l.id, { signal }).then((r) => r.data), {
    enabled: unmatched,
    staleTime: 15_000,
  })
  const [counterpart, setCounterpart] = useState('')
  const [desc, setDesc] = useState(l.description)
  const done =
    (title: string, close = true) =>
    () => {
      written()
      toast.toast({ tone: 'ok', title })
      if (close) onClose()
    }
  const match = useOwletlyMutation((c, cand: MatchCandidate) => books.reconcile(c, l.id, { journal_line_id: cand.journal_line_id }), {
    onSuccess: done('Line reconciled'),
  })
  const create = useOwletlyMutation(
    (c) =>
      books.reconcile(c, l.id, {
        counterpart_account_code: counterpart,
        description: desc.trim() || undefined,
      }),
    { onSuccess: done('Entry posted and line reconciled') },
  )
  const ignore = useOwletlyMutation((c) => books.ignoreLine(c, l.id), {
    onSuccess: done('Line ignored'),
  })
  const undo = useOwletlyMutation((c) => books.unreconcile(c, l.id, 'Unreconciled from the console'), {
    onSuccess: done(l.state === 'ignored' ? 'Line back to reconcile' : 'Line unreconciled', false),
  })
  const error = match.error ?? create.error ?? ignore.error ?? undo.error
  const inflow = l.amount_minor > 0
  return (
    <Drawer
      open
      onClose={onClose}
      width={560}
      title={l.description || 'Statement line'}
      description={
        <span className="flex flex-wrap items-center gap-2">
          <Money minor={l.amount_minor} currency={s.currency} signDisplay="always" className="font-medium text-fg" />
          <span>{formatBizDate(l.date)}</span>
          <LineStateBadge state={l.state} />
        </span>
      }
      footer={
        unmatched ? (
          <div className="flex w-full justify-between gap-2">
            <GatedButton allowed={canEdit} variant="ghost" icon={<CircleSlash />} loading={ignore.isPending} onClick={() => ignore.mutate()}>
              Ignore line
            </GatedButton>
          </div>
        ) : (
          <div className="flex w-full justify-end">
            <GatedButton allowed={canEdit} variant="secondary" icon={<Unlink />} loading={undo.isPending} onClick={() => undo.mutate()}>
              {l.state === 'ignored' ? 'Stop ignoring' : 'Unreconcile'}
            </GatedButton>
          </div>
        )
      }
    >
      <div className="flex flex-col gap-6 px-5 py-5">
        {error ? <ProblemNotice error={error} compact /> : null}
        <KeyValue
          items={[
            {
              label: 'Reference',
              value: l.ref ? <span className="font-mono text-xs">{l.ref}</span> : null,
            },
            { label: 'Name', value: l.partner_name || null },
            {
              label: 'Bank id',
              value: l.external_id ? <span className="break-all font-mono text-xs">{l.external_id}</span> : null,
            },
            {
              label: 'Matched to',
              value: l.counterpart_entry_id ? (
                <Link to={`/books/entries/${l.counterpart_entry_id}`} className="underline decoration-line-strong underline-offset-4">
                  The entry it created
                </Link>
              ) : l.journal_line_id ? (
                'An existing ledger line'
              ) : null,
            },
            {
              label: 'Reconciled by',
              value: l.reconciled_by ? words(l.reconciled_by.replace(/^system:/, '')) : null,
            },
          ].filter((x) => x.value)}
        />
        {l.state === 'reconciled' ? <Note>Unreconciling reverses any entry the reconciliation created, and the line waits to be matched again.</Note> : null}

        {unmatched ? (
          <>
            <section aria-labelledby="sugg-title">
              <SectionTitle id="sugg-title" className="mb-2">
                Suggested matches
              </SectionTitle>
              {sugg.isError ? (
                <ProblemNotice error={sugg.error} compact onRetry={() => void sugg.refetch()} />
              ) : sugg.isPending ? (
                <div className="flex flex-col gap-2">
                  <Skeleton className="h-14" />
                  <Skeleton className="h-14" />
                </div>
              ) : sugg.data?.length ? (
                <ul className="flex flex-col gap-2">
                  {sugg.data.map((c) => (
                    <li key={c.journal_line_id} className="rounded-md border border-line px-3 py-2.5">
                      <div className="flex items-start justify-between gap-3">
                        <div className="min-w-0">
                          <DocNumber value={c.entry_number} to={`/books/entries/${c.entry_id}`} />
                          <p className="text-sm text-fg">{c.memo || c.ref || c.partner_name}</p>
                          <p className="text-xs text-fg-subtle">
                            {formatBizDate(c.date)}
                            {c.partner_name ? `, ${c.partner_name}` : ''}
                          </p>
                        </div>
                        <div className="shrink-0 text-right">
                          <Money minor={c.amount_minor} currency={s.currency} signDisplay="always" className="block" />
                          <Badge tone={c.score >= 80 ? 'ok' : c.score >= 50 ? 'degraded' : 'neutral'} className="mt-1">
                            Score {c.score}
                          </Badge>
                        </div>
                      </div>
                      {c.reasons.length ? <p className="mt-1.5 text-xs text-fg-muted">{c.reasons.map(words).join('; ')}</p> : null}
                      <div className="mt-2 flex justify-end">
                        <GatedButton
                          allowed={canEdit}
                          size="sm"
                          variant="primary"
                          icon={<Link2 />}
                          loading={match.isPending && match.variables?.journal_line_id === c.journal_line_id}
                          onClick={() => match.mutate(c)}
                        >
                          Match
                        </GatedButton>
                      </div>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-sm text-fg-muted">
                  Nothing in the ledger has this amount around this date. If the money is real and not booked yet (bank interest, a charge, a transfer), post it
                  below.
                </p>
              )}
            </section>

            <section aria-labelledby="create-title" className="rounded-md border border-line bg-surface-2/50 px-4 py-3">
              <SectionTitle id="create-title" className="mb-1">
                Post it now
              </SectionTitle>
              <p className="mb-3 text-sm text-fg-muted">
                Books posts {inflow ? 'a debit to' : 'a credit to'} <span className="font-mono text-xs">{s.account_code}</span> against the account you choose,
                and reconciles the line.
              </p>
              <div className="flex flex-col gap-3">
                <Field label={inflow ? 'Where the money came from' : 'What the money was for'} error={fieldError(create.error, 'counterpart_account_code')}>
                  <AccountSelect
                    accounts={accounts.data}
                    by="code"
                    filter={(a) => a.code !== s.account_code}
                    value={counterpart}
                    onValueChange={(v) => setCounterpart(v)}
                    placeholder={inflow ? 'For example 4910 Other income' : 'For example 6320 Bank charges'}
                  />
                </Field>
                <Field label="Description" error={fieldError(create.error, 'description')}>
                  <Input value={desc} onChange={(e) => setDesc(e.target.value)} />
                </Field>
                <div className="flex justify-end">
                  <GatedButton
                    allowed={canEdit}
                    variant="secondary"
                    icon={<Plus />}
                    loading={create.isPending}
                    disabled={!counterpart}
                    onClick={() => create.mutate()}
                  >
                    Post and reconcile
                  </GatedButton>
                </div>
              </div>
            </section>
          </>
        ) : null}
      </div>
    </Drawer>
  )
}
