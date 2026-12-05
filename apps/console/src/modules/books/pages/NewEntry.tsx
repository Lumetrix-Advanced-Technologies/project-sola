import { useMemo, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { ArrowLeft, Plus, Scale, Trash2 } from 'lucide-react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { books, type ManualEntryInput } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, EmptyState, Field, IconButton, Input, Money, Select, cn, useToast, useToastClearance } from '@owletly/ui'
import { AccountSelect } from '../components/controls'
import { BackLink, BooksPage, CheckMark, Panel } from '../components/ui'
import { amountToMinor, balanceOf, minorToInput, type DraftLine } from '../lib/amounts'
import { addDays, formatBizDate, todayDhaka } from '../lib/dates'
import { JOURNAL_TYPE } from '../lib/labels'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccounts, useBooksWritten, useCompany, useJournals } from '../lib/queries'

let seq = 0
const blank = (): DraftLine => ({
  key: `l${++seq}`,
  account_id: '',
  debit: '',
  credit: '',
  description: '',
  partner_name: '',
})

const ISSUE: Record<string, string> = {
  both: 'A line is either a debit or a credit, not both.',
  amount: 'Enter a debit or a credit amount.',
  account: 'Choose an account.',
  invalid: 'Amounts are in taka with at most two decimals (1,450 or 1450.50).',
}

/** Manual journal entry with a live debit/credit check; it only posts once it balances. */
export function Component() {
  const navigate = useNavigate()
  const toast = useToast()
  const perms = usePermissions()
  const written = useBooksWritten()
  const accounts = useAccounts()
  const journals = useJournals()
  const company = useCompany()
  const lock = company.data?.lock_date ?? null
  const softLock = company.data?.soft_lock_date ?? null
  const closedThrough = [lock, softLock].filter(Boolean).sort().pop() ?? null

  const [journal, setJournal] = useState('MISC')
  const [date, setDate] = useState(todayDhaka())
  const [ref, setRef] = useState('')
  const [memo, setMemo] = useState('')
  const [lines, setLines] = useState<DraftLine[]>(() => [blank(), blank()])
  const [touched, setTouched] = useState(false)
  // One key per intent: a retry after a network error cannot post the entry twice.
  const [idemKey, setIdemKey] = useState(newIdempotencyKey)

  const bal = useMemo(() => balanceOf(lines), [lines])
  const checkBar = useToastClearance()
  const dateLocked = Boolean(closedThrough && date && date <= closedThrough)
  const canPost = bal.balanced && bal.usable >= 2 && bal.issues.size === 0 && Boolean(date) && !dateLocked

  const post = useOwletlyMutation((c, input: ManualEntryInput) => books.postEntry(c, input, { idempotencyKey: idemKey }), {
    onSuccess: (e) => {
      written()
      toast.toast({
        tone: 'ok',
        title: `Posted ${e.number}`,
        description: 'The entry is in the ledger.',
      })
      navigate(`/books/entries/${e.id}`)
    },
    onError: (err) => {
      // A validation answer means the request was seen and refused: the next attempt is a new intent.
      if (err instanceof ProblemError && err.status >= 400 && err.status < 500) setIdemKey(newIdempotencyKey())
    },
  })

  const update = (i: number, patch: Partial<DraftLine>) =>
    setLines((ls) =>
      ls.map((l, j) => {
        if (j !== i) return l
        const next = { ...l, ...patch }
        // Typing on one side clears the other: a line is a debit or a credit.
        if (patch.debit !== undefined && patch.debit.trim()) next.credit = ''
        if (patch.credit !== undefined && patch.credit.trim()) next.debit = ''
        return next
      }),
    )

  /** Put the difference on an empty line (or a new one) on the short side. */
  const balanceIt = () => {
    if (bal.diff === 0) return
    const amount = minorToInput(Math.abs(bal.diff))
    const side = bal.diff > 0 ? 'credit' : 'debit'
    setLines((ls) => {
      const i = ls.findIndex((l) => !l.debit.trim() && !l.credit.trim())
      if (i >= 0) return ls.map((l, j) => (j === i ? { ...l, [side]: amount } : l))
      return [...ls, { ...blank(), [side]: amount }]
    })
  }

  const submit = (ev: FormEvent) => {
    ev.preventDefault()
    setTouched(true)
    if (!canPost || post.isPending) return
    const input: ManualEntryInput = {
      journal_code: journal,
      date,
      ref: ref.trim() || undefined,
      memo: memo.trim() || undefined,
      lines: lines
        .filter((l) => l.account_id && (l.debit.trim() || l.credit.trim()))
        .map((l) => ({
          account_id: l.account_id,
          debit_minor: l.debit.trim() ? (amountToMinor(l.debit) ?? 0) : 0,
          credit_minor: l.credit.trim() ? (amountToMinor(l.credit) ?? 0) : 0,
          description: l.description.trim() || undefined,
          partner_name: l.partner_name.trim() || undefined,
        })),
    }
    post.mutate(input)
  }

  // Server field errors come as lines[i].field for the lines we sent (empty rows are dropped first).
  const sentIndex = new Map<number, number>()
  {
    let n = 0
    lines.forEach((l, i) => {
      if (l.account_id && (l.debit.trim() || l.credit.trim())) sentIndex.set(i, n++)
    })
  }
  const lineServerError = (i: number) => {
    const n = sentIndex.get(i)
    return n === undefined ? undefined : fieldError(post.error, `lines[${n}]`, `lines.${n}`)
  }

  if (!perms.loading && !perms.can(PERM.journal)) {
    return (
      <BooksPage title="New journal entry" crumbs={<BackLink to="/books/entries">Journal</BackLink>}>
        <EmptyState title="Your role cannot post journal entries" description={NO_PERMISSION} />
      </BooksPage>
    )
  }

  return (
    <BooksPage
      width="default"
      title="New journal entry"
      description="For corrections, accruals, depreciation and opening balances. Orders, payments and courier payouts post themselves; you rarely need this for day-to-day sales."
      crumbs={
        <BackLink to="/books/entries">
          <span className="inline-flex items-center gap-1">
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            Journal
          </span>
        </BackLink>
      }
    >
      <form onSubmit={submit} noValidate className="flex flex-col gap-6">
        {post.error ? <ProblemNotice error={post.error} title="The entry was not posted" /> : null}
        <Panel className="grid gap-4 px-5 py-4 sm:grid-cols-2 xl:grid-cols-4">
          <Field label="Journal" error={fieldError(post.error, 'journal_code')}>
            <Select value={journal} onChange={(e) => setJournal(e.target.value)}>
              {(
                journals.data ?? [
                  {
                    id: 'misc',
                    code: 'MISC',
                    name: 'Miscellaneous operations',
                    type: 'general' as const,
                    default_account_id: null,
                    archived_at: null,
                  },
                ]
              ).map((j) => (
                <option key={j.code} value={j.code}>
                  {JOURNAL_TYPE[j.type] ?? j.name} ({j.code})
                </option>
              ))}
            </Select>
          </Field>
          <Field
            label="Date"
            required
            error={dateLocked ? `Books are closed through ${formatBizDate(closedThrough)}. Pick a later date.` : fieldError(post.error, 'date')}
            help={closedThrough && !dateLocked ? `Open from ${formatBizDate(addDays(closedThrough, 1))}` : undefined}
          >
            <Input type="date" value={date} min={closedThrough ? addDays(closedThrough, 1) : undefined} onChange={(e) => setDate(e.target.value)} />
          </Field>
          <Field label="Reference" help="Voucher or document number" error={fieldError(post.error, 'ref')}>
            <Input value={ref} onChange={(e) => setRef(e.target.value)} autoComplete="off" placeholder="JV-2026-014" />
          </Field>
          <Field label="Memo" error={fieldError(post.error, 'memo')}>
            <Input value={memo} onChange={(e) => setMemo(e.target.value)} autoComplete="off" placeholder="Depreciation, November" />
          </Field>
        </Panel>

        <Panel aria-labelledby="entry-lines-title">
          <div className="flex items-center justify-between gap-3 border-b border-line px-5 py-3">
            <h2 id="entry-lines-title" className="font-display text-md font-medium text-fg">
              Lines
            </h2>
            <span className="text-xs text-fg-subtle">Each line is a debit or a credit</span>
          </div>
          <div className="hidden grid-cols-[minmax(220px,2.2fr)_minmax(160px,1.6fr)_minmax(120px,1fr)_140px_140px_36px] gap-3 border-b border-line bg-surface-2/60 px-5 py-2 text-xs font-medium text-fg-subtle xl:grid">
            <span>Account</span>
            <span>Description</span>
            <span>Customer or supplier</span>
            <span className="text-right">Debit</span>
            <span className="text-right">Credit</span>
            <span className="sr-only">Remove</span>
          </div>
          <ol className="flex flex-col">
            {lines.map((l, i) => {
              const issue = bal.issues.get(i)
              const shown = touched || issue === 'both' || issue === 'invalid' ? issue : undefined
              const server = lineServerError(i)
              const n = i + 1
              return (
                <li key={l.key} className="border-b border-line px-5 py-3 last:border-0">
                  <div className="grid grid-cols-2 gap-x-3 gap-y-2 md:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)_36px] xl:grid-cols-[minmax(220px,2.2fr)_minmax(160px,1.6fr)_minmax(120px,1fr)_140px_140px_36px] md:items-start">
                    <div className="col-span-2 xl:col-span-1">
                      <AccountSelect
                        aria-label={`Line ${n} account`}
                        accounts={accounts.data}
                        value={l.account_id}
                        onValueChange={(v) => update(i, { account_id: v })}
                        aria-invalid={shown === 'account' || undefined}
                      />
                    </div>
                    <Input
                      aria-label={`Line ${n} description`}
                      className="col-span-2 xl:col-span-1"
                      value={l.description}
                      onChange={(e) => update(i, { description: e.target.value })}
                      placeholder="Description"
                    />
                    <Input
                      aria-label={`Line ${n} customer or supplier`}
                      className="col-span-2 md:col-span-1"
                      value={l.partner_name}
                      onChange={(e) => update(i, { partner_name: e.target.value })}
                      placeholder="Customer or supplier"
                    />
                    <Input
                      aria-label={`Line ${n} debit`}
                      inputMode="decimal"
                      className="text-right tabular-nums"
                      value={l.debit}
                      onChange={(e) => update(i, { debit: e.target.value })}
                      placeholder="Debit"
                      aria-invalid={shown === 'both' || shown === 'invalid' || shown === 'amount' || undefined}
                    />
                    <Input
                      aria-label={`Line ${n} credit`}
                      inputMode="decimal"
                      className="text-right tabular-nums"
                      value={l.credit}
                      onChange={(e) => update(i, { credit: e.target.value })}
                      placeholder="Credit"
                      aria-invalid={shown === 'both' || shown === 'invalid' || shown === 'amount' || undefined}
                    />
                    <div className="col-span-2 flex justify-end md:col-span-1">
                      <IconButton aria-label={`Remove line ${n}`} disabled={lines.length <= 2} onClick={() => setLines((ls) => ls.filter((_, j) => j !== i))}>
                        <Trash2 />
                      </IconButton>
                    </div>
                  </div>
                  {shown || server ? (
                    <p role="alert" className="mt-1.5 text-xs font-medium text-down">
                      Line {n}: {server ?? ISSUE[shown!]}
                    </p>
                  ) : null}
                </li>
              )
            })}
          </ol>
          <div className="flex flex-wrap gap-2 border-t border-line px-5 py-3">
            <Button variant="ghost" icon={<Plus />} onClick={() => setLines((ls) => [...ls, blank()])} disabled={lines.length >= 200}>
              Add line
            </Button>
            {bal.diff !== 0 && (bal.debit > 0 || bal.credit > 0) ? (
              <Button variant="ghost" icon={<Scale />} onClick={balanceIt}>
                Put the difference on a {bal.diff > 0 ? 'credit' : 'debit'} line
              </Button>
            ) : null}
          </div>
        </Panel>

        {/* The live check: stays in view while the lines scroll. */}
        <div ref={checkBar} className="sticky bottom-0 z-10 -mx-4 border-t border-line bg-bg/95 px-4 py-3 backdrop-blur sm:-mx-6 sm:px-6 lg:-mx-8 lg:px-8" aria-live="polite">
          <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
            <dl className="flex flex-wrap items-baseline gap-x-6 gap-y-1 text-sm">
              <div className="flex items-baseline gap-2">
                <dt className="text-fg-muted">Debits</dt>
                <dd>
                  <Money minor={bal.debit} className="text-md font-semibold text-fg" />
                </dd>
              </div>
              <div className="flex items-baseline gap-2">
                <dt className="text-fg-muted">Credits</dt>
                <dd>
                  <Money minor={bal.credit} className="text-md font-semibold text-fg" />
                </dd>
              </div>
              <div className="flex items-baseline gap-2">
                <dt className="sr-only">Check</dt>
                <dd>
                  {bal.debit === 0 && bal.credit === 0 ? (
                    <span className="text-sm text-fg-subtle">Enter the amounts</span>
                  ) : (
                    <CheckMark ok={bal.balanced} offBy={bal.diff} />
                  )}
                </dd>
              </div>
            </dl>
            <div className="flex items-center gap-2">
              <Button variant="ghost" onClick={() => navigate('/books/entries')} disabled={post.isPending}>
                Cancel
              </Button>
              <Button type="submit" variant="primary" loading={post.isPending} aria-disabled={!canPost || undefined} className={cn(!canPost && 'opacity-60')}>
                Post entry
              </Button>
            </div>
          </div>
          {!canPost && (touched || bal.debit + bal.credit > 0) ? (
            <p className="mt-1 text-xs text-fg-subtle">
              {dateLocked
                ? 'The date is in a closed period.'
                : !bal.balanced
                  ? 'Debits and credits must be equal before the entry can post.'
                  : bal.usable < 2
                    ? 'An entry needs at least two lines with an account and an amount.'
                    : 'Fix the lines marked above.'}
            </p>
          ) : null}
        </div>
      </form>
    </BooksPage>
  )
}
