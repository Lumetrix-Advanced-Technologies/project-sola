import { useMemo, useState, type ChangeEvent } from 'react'
import { useNavigate } from 'react-router'
import { FileUp } from 'lucide-react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { books, type StatementImportInput } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Dialog, Field, Input, Money, Textarea, cn, useToast } from '@owletly/ui'
import { signedAmountToMinor } from '../lib/amounts'
import { formatBizDate, todayDhaka } from '../lib/dates'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccounts, useBooksWritten } from '../lib/queries'
import { parseJsonl, parseStatementCsv } from '../lib/statementCsv'
import { AccountSelect } from './controls'
import { CheckMark } from './ui'

const SAMPLE = `Date,Description,Reference,Debit,Credit
26/11/2026,Interest credited,INT/CR,,312.40
27/11/2026,bKash merchant sweep,BKASH-SWEEP-27,,25000.00
28/11/2026,Courier payout Steadfast,STF-PAY-1128,,18450.00`

/** Statement import: pick the account, paste or upload the CSV, check the preview, then import. */
export function ImportStatementDialog({ onClose, defaultAccount = '' }: { onClose: () => void; defaultAccount?: string }) {
  const navigate = useNavigate()
  const toast = useToast()
  const written = useBooksWritten()
  const accounts = useAccounts()
  const [account, setAccount] = useState(defaultAccount)
  const [name, setName] = useState('')
  const [statementDate, setStatementDate] = useState(todayDhaka())
  const [starting, setStarting] = useState('')
  const [ending, setEnding] = useState('')
  const [format, setFormat] = useState<'csv' | 'jsonl'>('csv')
  const [text, setText] = useState('')
  const [autoMatch, setAutoMatch] = useState(true)
  const [idemKey, setIdemKey] = useState(newIdempotencyKey)

  const parsed = useMemo(() => (text.trim() ? (format === 'csv' ? parseStatementCsv(text) : parseJsonl(text)) : null), [text, format])
  const reconcilable = (accounts.data ?? []).filter((a) => a.reconcilable && a.type === 'asset')
  const acc = reconcilable.find((a) => a.code === account)
  const startMinor = starting.trim() ? signedAmountToMinor(starting) : null
  const endMinor = ending.trim() ? signedAmountToMinor(ending) : null
  const sum = parsed?.lines.reduce((s, l) => s + l.amount_minor, 0) ?? 0
  const expectedEnd = (startMinor ?? 0) + sum
  const checks = endMinor !== null && parsed && parsed.lines.length > 0
  const future = parsed?.lines.some((l) => l.date > todayDhaka()) ?? false
  const ready = Boolean(
    acc &&
    parsed &&
    parsed.lines.length > 0 &&
    parsed.errors.length === 0 &&
    !future &&
    (starting.trim() === '' || startMinor !== null) &&
    (ending.trim() === '' || endMinor !== null),
  )

  const run = useOwletlyMutation(
    (c) => {
      const input: StatementImportInput = {
        account_code: account,
        name: name.trim() || undefined,
        statement_date: statementDate || undefined,
        starting_balance_minor: startMinor ?? undefined,
        ending_balance_minor: endMinor ?? undefined,
        lines: parsed?.lines ?? [],
        auto_match: autoMatch,
      }
      return books.importStatement(c, input, { idempotencyKey: idemKey })
    },
    {
      onSuccess: (r) => {
        written()
        const m = r.auto_match
        toast.toast({
          tone: 'ok',
          title: `Imported ${r.imported} ${r.imported === 1 ? 'line' : 'lines'}`,
          description: [
            r.skipped_duplicates ? `${r.skipped_duplicates} already imported before, skipped.` : '',
            m ? `${m.matched} matched automatically, ${m.considered - m.matched} to review.` : '',
          ]
            .filter(Boolean)
            .join(' '),
        })
        onClose()
        navigate(`/books/bank/${r.statement.id}`)
      },
      onError: (err) => {
        if (err instanceof ProblemError && err.status >= 400 && err.status < 500) setIdemKey(newIdempotencyKey())
      },
    },
  )

  const onFile = async (e: ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0]
    if (!f) return
    const t = await f.text()
    setFormat(/\.jsonl?$/i.test(f.name) ? 'jsonl' : 'csv')
    setText(t)
    if (!name) setName(f.name.replace(/\.[^.]+$/, ''))
    e.target.value = ''
  }

  return (
    <Dialog
      open
      onClose={() => !run.isPending && onClose()}
      size="xl"
      title="Import a statement"
      description="A bank statement or a bKash/Nagad merchant export. Lines already imported for the account (same transaction id) are skipped, so importing an overlapping file is safe."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={run.isPending}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => run.mutate()} loading={run.isPending} disabled={!ready}>
            Import {parsed?.lines.length ? `${parsed.lines.length} ${parsed.lines.length === 1 ? 'line' : 'lines'}` : 'statement'}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-5">
        {run.error ? <ProblemNotice error={run.error} compact /> : null}
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <Field label="Account" required className="lg:col-span-2" error={fieldError(run.error, 'account_code')}>
            <AccountSelect accounts={reconcilable} by="code" value={account} onValueChange={(v) => setAccount(v)} placeholder="Bank or wallet account" />
          </Field>
          <Field label="Statement date" error={fieldError(run.error, 'statement_date')}>
            <Input type="date" value={statementDate} max={todayDhaka()} onChange={(e) => setStatementDate(e.target.value)} />
          </Field>
          <Field label="Name" error={fieldError(run.error, 'name')}>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Dhaka Bank, November" />
          </Field>
          <Field
            label="Opening balance"
            help="From the statement"
            error={starting.trim() && startMinor === null ? 'Not an amount.' : fieldError(run.error, 'starting_balance_minor')}
          >
            <Input inputMode="decimal" value={starting} onChange={(e) => setStarting(e.target.value)} className="text-right tabular-nums" placeholder="0.00" />
          </Field>
          <Field
            label="Closing balance"
            help="Optional. When given, it must add up."
            error={ending.trim() && endMinor === null ? 'Not an amount.' : fieldError(run.error, 'ending_balance_minor')}
          >
            <Input inputMode="decimal" value={ending} onChange={(e) => setEnding(e.target.value)} className="text-right tabular-nums" placeholder="Optional" />
          </Field>
          <div className="flex items-end sm:col-span-2">
            <Checkbox
              checked={autoMatch}
              onChange={(e) => setAutoMatch(e.target.checked)}
              label="Match automatically after import"
              description="Confident matches are reconciled; the rest wait for you."
            />
          </div>
        </div>

        <div>
          <div className="flex flex-wrap items-end justify-between gap-2">
            <div role="group" aria-label="File format" className="inline-flex rounded-md border border-line-strong p-0.5">
              {(['csv', 'jsonl'] as const).map((f) => (
                <button
                  key={f}
                  type="button"
                  aria-pressed={format === f}
                  onClick={() => setFormat(f)}
                  className={cn(
                    'h-7 rounded-[5px] px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
                    format === f ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
                  )}
                >
                  {f === 'csv' ? 'CSV' : 'JSON lines'}
                </button>
              ))}
            </div>
            <label className="inline-flex h-8 cursor-pointer items-center gap-2 rounded-md border border-line-strong bg-surface px-3 text-sm text-fg shadow-xs focus-within:ring-2 focus-within:ring-focus hover:bg-surface-2">
              <FileUp className="size-4" aria-hidden="true" />
              Choose file
              <input type="file" accept=".csv,.txt,.jsonl,.json,text/csv" className="sr-only" onChange={onFile} />
            </label>
          </div>
          <Textarea
            aria-label={format === 'csv' ? 'Statement CSV' : 'Statement JSON lines'}
            rows={6}
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={format === 'csv' ? SAMPLE : '{"date":"2026-11-26","amount_minor":31240,"ref":"INT/CR","description":"Interest credited"}'}
            className="mt-3 font-mono text-xs"
            spellCheck={false}
          />
          <p className="mt-1 text-xs text-fg-subtle">
            {format === 'csv'
              ? 'Columns are found by their header: Date, Amount (or Debit and Credit), Reference, Description, Name, Transaction id. Dates are read day first (26/11/2026).'
              : 'One object per line with date, amount_minor (paisa, negative for money out), ref, description, partner_name, external_id.'}
          </p>
        </div>

        {parsed ? (
          <div className="flex flex-col gap-3">
            {parsed.errors.length ? (
              <div role="alert" className="rounded-md border border-down/25 bg-down/6 px-3 py-2 text-sm">
                <p className="font-medium text-fg">
                  {parsed.errors.length} {parsed.errors.length === 1 ? 'row needs' : 'rows need'} a fix before importing
                </p>
                <ul className="mt-1 list-disc pl-5 text-fg-muted">
                  {parsed.errors.slice(0, 6).map((e) => (
                    <li key={`${e.row}${e.message}`}>
                      Row {e.row}: {e.message}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
            {future ? <p className="text-sm font-medium text-down">Some lines are dated in the future; statements only take past transactions.</p> : null}
            {parsed.lines.length ? (
              <div className="overflow-hidden rounded-md border border-line">
                <div className="owletly-scroll relative max-h-64 overflow-auto">
                  <table className="w-full border-collapse text-sm">
                    <caption className="sr-only">Preview of the lines to import</caption>
                    <thead className="sticky top-0 bg-surface-2">
                      <tr className="text-xs text-fg-subtle">
                        <th scope="col" className="px-3 py-2 text-left font-medium">
                          Date
                        </th>
                        <th scope="col" className="px-3 py-2 text-left font-medium">
                          Description
                        </th>
                        <th scope="col" className="hidden px-3 py-2 text-left font-medium sm:table-cell">
                          Reference
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Amount
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {parsed.lines.map((l, i) => (
                        <tr key={i} className="border-t border-line">
                          <td className="whitespace-nowrap px-3 py-1.5">{formatBizDate(l.date)}</td>
                          <td className="px-3 py-1.5 text-fg-muted">{l.description || l.partner_name || '—'}</td>
                          <td className="hidden px-3 py-1.5 font-mono text-xs text-fg-subtle sm:table-cell">{l.ref || ''}</td>
                          <td className={cn('px-3 py-1.5 text-right', l.amount_minor < 0 ? 'text-fg' : 'text-ok')}>
                            <Money minor={l.amount_minor} signDisplay="always" />
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            ) : null}
            {parsed.lines.length ? (
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-md bg-surface-2 px-3 py-2 text-sm">
                <p className="text-fg-muted">
                  Opening <Money minor={startMinor ?? 0} className="text-fg" /> + lines <Money minor={sum} signDisplay="always" className="text-fg" /> ={' '}
                  <Money minor={expectedEnd} className="font-medium text-fg" />
                </p>
                {checks ? (
                  <CheckMark ok={expectedEnd === endMinor} okLabel="Matches the closing balance" offBy={expectedEnd - (endMinor ?? 0)} />
                ) : (
                  <span className="text-xs text-fg-subtle">Add the closing balance to check the total</span>
                )}
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
    </Dialog>
  )
}
