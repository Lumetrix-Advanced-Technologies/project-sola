import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { ArrowLeft, ExternalLink, RotateCcw } from 'lucide-react'
import { books, booksKeys, type EntryLine, type JournalEntry } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, DateTime, Dialog, Field, Input, KeyValue, Money, Skeleton, SkeletonText, Textarea, useToast } from '@owletly/ui'
import { AccountName, BackLink, BooksPage, CheckMark, EntryStateBadge, GatedButton, Panel, SectionTitle, SideAmount, TOTAL_ROW } from '../components/ui'
import { formatBizDate, todayDhaka } from '../lib/dates'
import { DOCUMENT_SOURCE_TYPES, JOURNAL_TYPE, createdByLabel, sourceLink, sourceTypeLabel } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccountIndex, useBooksWritten, useCompany, useJournals } from '../lib/queries'

export function Component() {
  const { id = '' } = useParams()
  const q = useOwletlyQuery(booksKeys.entry(id), (c, { signal }) => books.getEntry(c, id, { signal }), { enabled: Boolean(id) })
  const e = q.data
  return (
    <BooksPage
      title={e ? <span className="font-mono text-xl">{e.number}</span> : q.isError ? 'Entry' : <Skeleton className="h-8 w-60" />}
      crumbs={
        <BackLink to="/books/entries">
          <span className="inline-flex items-center gap-1">
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            Journal
          </span>
        </BackLink>
      }
      description={e ? e.memo || sourceTypeLabel(e.source_type) : undefined}
      meta={e ? <EntryStateBadge state={e.state} /> : null}
      actions={e ? <ReverseAction entry={e} /> : null}
    >
      {q.isError ? (
        <ProblemNotice error={q.error} title="This entry could not be loaded" onRetry={() => void q.refetch()} />
      ) : !e ? (
        <Panel className="p-5">
          <SkeletonText lines={6} />
        </Panel>
      ) : (
        <EntryBody entry={e} />
      )}
    </BooksPage>
  )
}

function EntryBody({ entry: e }: { entry: JournalEntry }) {
  const journals = useJournals()
  const index = useAccountIndex()
  const j = journals.data?.find((x) => x.id === e.journal_id || x.code === e.journal_code)
  const lines = e.lines ?? []
  const debit = lines.reduce((s, l) => s + l.debit_minor, 0)
  const credit = lines.reduce((s, l) => s + l.credit_minor, 0)
  const src = sourceLink(e)
  const foreign = e.currency !== 'BDT'
  return (
    <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_340px]">
      <section aria-labelledby="lines-title" className="min-w-0">
        <SectionTitle id="lines-title" className="mb-3" aside={<CheckMark ok={debit === credit && debit > 0} offBy={debit - credit} />}>
          Lines
        </SectionTitle>
        <div className="overflow-hidden rounded-lg border border-line bg-surface">
          <div className="owletly-scroll relative overflow-x-auto">
            <table className="w-full border-collapse text-sm">
              <caption className="sr-only">Debit and credit lines of {e.number}</caption>
              <thead>
                <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                  <th scope="col" className="h-9 px-4 text-left font-medium">
                    Account
                  </th>
                  <th scope="col" className="hidden h-9 px-4 text-left font-medium md:table-cell">
                    Description
                  </th>
                  <th scope="col" className="h-9 px-4 text-right font-medium">
                    Debit
                  </th>
                  <th scope="col" className="h-9 px-4 text-right font-medium">
                    Credit
                  </th>
                </tr>
              </thead>
              <tbody>
                {lines.map((l) => (
                  <LineRow key={l.id} line={l} nameBn={index.byId.get(l.account_id)?.name_bn} foreign={foreign} />
                ))}
              </tbody>
              <tfoot>
                <tr className={TOTAL_ROW}>
                  <th scope="row" colSpan={1} className="px-4 py-2.5 text-left md:hidden">
                    Total
                  </th>
                  <th scope="row" colSpan={2} className="hidden px-4 py-2.5 text-left md:table-cell">
                    Total
                  </th>
                  <td className="px-4 py-2.5 text-right">
                    <Money minor={debit} />
                  </td>
                  <td className="px-4 py-2.5 text-right">
                    <Money minor={credit} />
                  </td>
                </tr>
              </tfoot>
            </table>
          </div>
        </div>
        {foreign ? (
          <p className="mt-2 text-xs text-fg-subtle">
            Entered in {e.currency} at {e.fx_rate} BDT per {e.currency}; amounts above are in BDT.
          </p>
        ) : null}
      </section>

      <aside className="flex flex-col gap-6">
        <Panel className="px-5 py-4">
          <SectionTitle className="mb-3">Details</SectionTitle>
          <KeyValue
            items={[
              { label: 'Date', value: formatBizDate(e.date) },
              {
                label: 'Journal',
                value: j ? `${JOURNAL_TYPE[j.type] ?? j.name} (${j.code})` : e.journal_code,
              },
              { label: 'Reference', value: e.ref || null },
              {
                label: 'Source',
                value: src ? (
                  <Link to={src} className="inline-flex items-center gap-1 underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                    {sourceTypeLabel(e.source_type)}
                    <ExternalLink className="size-3" aria-hidden="true" />
                  </Link>
                ) : (
                  sourceTypeLabel(e.source_type)
                ),
              },
              { label: 'Posted by', value: createdByLabel(e.created_by) },
              { label: 'Posted at', value: <DateTime value={e.posted_at} /> },
              { label: 'Total', value: <Money minor={e.total_minor} /> },
            ]}
          />
        </Panel>
        {e.reversal_of || e.reversed_by ? (
          <Panel className="px-5 py-4">
            <SectionTitle className="mb-2">Reversal</SectionTitle>
            {e.reversal_of ? (
              <p className="text-sm text-fg-muted">
                This entry reverses{' '}
                <Link to={`/books/entries/${e.reversal_of}`} className="font-medium text-fg underline decoration-line-strong underline-offset-4">
                  the original entry
                </Link>
                . A reversal cannot itself be reversed: post a new entry instead.
              </p>
            ) : null}
            {e.reversed_by ? (
              <p className="text-sm text-fg-muted">
                Reversed {e.reversed_at ? <DateTime value={e.reversed_at} format="date" /> : null} by{' '}
                <Link to={`/books/entries/${e.reversed_by}`} className="font-medium text-fg underline decoration-line-strong underline-offset-4">
                  its mirror entry
                </Link>
                . Both stay in the ledger and cancel out.
              </p>
            ) : null}
          </Panel>
        ) : null}
        {e.source_ref ? (
          <p className="break-all text-xs text-fg-subtle">
            Idempotency key{' '}
            <span className="font-mono">
              {e.source_module}:{e.source_ref}
            </span>
          </p>
        ) : null}
      </aside>
    </div>
  )
}

function LineRow({ line: l, nameBn, foreign }: { line: EntryLine; nameBn?: string; foreign: boolean }) {
  return (
    <tr className="border-b border-line align-top last:border-0">
      <td className="px-4 py-2.5">
        <AccountName
          code={l.account_code}
          name={l.account_name}
          nameBn={nameBn}
          showBn
          to={`/books/reports/general-ledger?account=${encodeURIComponent(l.account_code)}`}
        />
        {l.partner_name ? <span className="block text-xs text-fg-subtle">{l.partner_name}</span> : null}
        {l.description ? <span className="block text-xs text-fg-muted md:hidden">{l.description}</span> : null}
        {l.tax_role === 'tax' ? <span className="block text-xs text-fg-subtle">VAT line</span> : null}
      </td>
      <td className="hidden max-w-[40ch] px-4 py-2.5 text-fg-muted md:table-cell">{l.description || <span className="text-fg-faint">—</span>}</td>
      <td className="px-4 py-2.5 text-right">
        <SideAmount minor={l.debit_minor} />
        {foreign && l.debit_minor ? <Money minor={Math.abs(l.amount_currency_minor)} currency={l.currency} className="block text-xs text-fg-subtle" /> : null}
      </td>
      <td className="px-4 py-2.5 text-right">
        <SideAmount minor={l.credit_minor} />
        {foreign && l.credit_minor ? <Money minor={Math.abs(l.amount_currency_minor)} currency={l.currency} className="block text-xs text-fg-subtle" /> : null}
      </td>
    </tr>
  )
}

function ReverseAction({ entry: e }: { entry: JournalEntry }) {
  const perms = usePermissions()
  const [open, setOpen] = useState(false)
  const reason =
    e.state === 'reversed'
      ? 'This entry is already reversed.'
      : e.reversal_of
        ? 'A reversal cannot itself be reversed. Post a new entry instead.'
        : DOCUMENT_SOURCE_TYPES.has(e.source_type)
          ? `This entry belongs to a ${sourceTypeLabel(e.source_type).toLowerCase()}. Cancel or credit the document instead.`
          : undefined
  return (
    <>
      <GatedButton
        allowed={perms.can(PERM.journal) && !reason}
        reason={perms.can(PERM.journal) ? reason : undefined}
        variant="secondary"
        icon={<RotateCcw />}
        onClick={() => setOpen(true)}
      >
        Reverse entry
      </GatedButton>
      {open ? <ReverseDialog entry={e} onClose={() => setOpen(false)} /> : null}
    </>
  )
}

function ReverseDialog({ entry: e, onClose }: { entry: JournalEntry; onClose: () => void }) {
  const navigate = useNavigate()
  const toast = useToast()
  const written = useBooksWritten()
  const company = useCompany()
  const lock = company.data?.lock_date ?? null
  const [date, setDate] = useState(e.date)
  const [why, setWhy] = useState('')
  const reverse = useOwletlyMutation(
    (c) =>
      books.reverseEntry(c, e.id, {
        date: date && date !== e.date ? date : undefined,
        reason: why.trim() || undefined,
      }),
    {
      onSuccess: (r) => {
        written()
        toast.toast({
          tone: 'ok',
          title: `Reversed ${e.number}`,
          description: `Mirror entry ${r.number} posted.`,
        })
        onClose()
        navigate(`/books/entries/${r.id}`)
      },
    },
  )
  const locked = Boolean(lock && date && date <= lock)
  // Left at the original date, the server picks it (or the first open day when that is locked).
  const moved = locked && date === e.date
  const submit = (ev: FormEvent) => {
    ev.preventDefault()
    if (!reverse.isPending) reverse.mutate()
  }
  return (
    <Dialog
      open
      onClose={() => !reverse.isPending && onClose()}
      title={`Reverse ${e.number}?`}
      description="Owletly posts a mirror entry (every debit becomes a credit) and marks this one reversed. Nothing is deleted: both stay in the ledger."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={reverse.isPending}>
            Cancel
          </Button>
          <Button variant="danger" type="submit" form="reverse-form" loading={reverse.isPending} icon={<RotateCcw />}>
            Post reversal
          </Button>
        </>
      }
    >
      <form id="reverse-form" onSubmit={submit} className="flex flex-col gap-4">
        {reverse.error ? <ProblemNotice error={reverse.error} compact /> : null}
        <Field
          label="Reversal date"
          help={
            moved
              ? `The original date is locked (books are closed through ${formatBizDate(lock)}), so the reversal posts on the first open day.`
              : 'Usually the original date, or the first day of the next open period to correct a closed month.'
          }
          error={locked && !moved ? `Books are locked through ${formatBizDate(lock)}. Pick a later date.` : fieldError(reverse.error, 'date')}
        >
          <Input type="date" value={date} max={todayDhaka()} onChange={(ev) => setDate(ev.target.value)} />
        </Field>
        <Field label="Reason" help="Kept on the mirror entry and in the audit log." error={fieldError(reverse.error, 'reason')}>
          <Textarea rows={2} value={why} onChange={(ev) => setWhy(ev.target.value)} placeholder="Posted to the wrong account" />
        </Field>
      </form>
    </Dialog>
  )
}
