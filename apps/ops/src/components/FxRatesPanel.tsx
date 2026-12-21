import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Plus, RefreshCw } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, Field, IconButton, Input, Select, Tooltip, useToast } from '@owletly/ui'
import { NO_PERMISSION, useCan } from '../lib/access'
import { REPORTING_CURRENCIES, fxRowsFromResult, trimRate, validateFXRate, type FXRateInput, type FXTableRow } from '../lib/revenue'
import { ProblemNotice } from './QueryState'

export const fxTableKey = ['ops', 'billing', 'fx-rates'] as const

const todayUTC = () => new Date().toISOString().slice(0, 10)

/**
 * The platform FX table behind the reporting total (billing actions `billing.list_fx_rates` and
 * `billing.set_fx_rate`, both audited). Reading it runs an action, so the table loads when the operator opens
 * it; a missing pair from the report opens the form prefilled.
 */
export function FxRatesPanel({
  reportingCurrency,
  missing,
  open,
  onOpenChange,
  prefill,
}: {
  reportingCurrency: string
  /** Currencies the total had to leave out. */
  missing: string[]
  open: boolean
  onOpenChange: (open: boolean) => void
  /** A pair to start the form with (from a "Add rate" button on the total). */
  prefill?: { from: string; to: string } | null
}) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const list = useOwletlyQuery(
    fxTableKey,
    async (c, { signal }) => fxRowsFromResult((await ops.runAction(c, 'billing', 'billing.list_fx_rates', { input: { limit: 200 } }, { signal })).result),
    { enabled: open, staleTime: 5 * 60_000, retry: false },
  )

  return (
    <Card id="fx-rates">
      <CardHeader
        title="FX rates"
        description={
          <>
            1 unit of one currency in another, on a date. The total converts each currency at the latest rate dated on or before the
            period’s end. Every change is audited.
          </>
        }
        actions={
          open ? (
            <Tooltip content="Read the FX table again">
              <IconButton aria-label="Reload FX rates" size="sm" loading={list.isFetching} onClick={() => void list.refetch()}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
          ) : (
            <Button size="sm" variant="secondary" onClick={() => onOpenChange(true)}>
              Open FX table
            </Button>
          )
        }
      />
      {open ? (
        <CardBody className="flex flex-col gap-5">
          {canRun ? (
            <FxRateForm key={prefill ? `${prefill.from}-${prefill.to}` : 'blank'} reportingCurrency={reportingCurrency} missing={missing} prefill={prefill} />
          ) : (
            <p className="text-sm text-fg-muted">{NO_PERMISSION}</p>
          )}
          {list.isError ? (
            <ProblemNotice error={list.error} compact onRetry={() => void list.refetch()} retrying={list.isFetching} />
          ) : (
            <FxTable rows={list.data} loading={list.isPending} />
          )}
        </CardBody>
      ) : null}
    </Card>
  )
}

function FxTable({ rows, loading }: { rows: FXTableRow[] | undefined; loading: boolean }) {
  if (loading) return <p className="text-sm text-fg-subtle">Reading the FX table…</p>
  if (!rows?.length) return <p className="text-sm text-fg-subtle">No rates yet. Until a rate exists for a currency, the total leaves it out and names it.</p>
  return (
    <div className="owletly-scroll max-h-80 overflow-auto rounded-md border border-line">
      <table className="w-full text-sm">
        <caption className="sr-only">Platform FX rates, newest date first</caption>
        <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
          <tr>
            <th scope="col" className="px-3 py-1.5 text-left font-medium">
              Pair
            </th>
            <th scope="col" className="px-3 py-1.5 text-right font-medium">
              Rate
            </th>
            <th scope="col" className="px-3 py-1.5 text-left font-medium">
              As of
            </th>
            <th scope="col" className="px-3 py-1.5 text-left font-medium">
              Source
            </th>
            <th scope="col" className="hidden px-3 py-1.5 text-left font-medium md:table-cell">
              Entered
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={`${r.from_currency}-${r.to_currency}-${r.as_of}`} className="border-t border-line align-top">
              <th scope="row" className="whitespace-nowrap px-3 py-1.5 text-left font-medium text-fg">
                {r.from_currency} → {r.to_currency}
              </th>
              <td className="px-3 py-1.5 text-right font-mono text-xs tabular-nums">{trimRate(r.rate)}</td>
              <td className="whitespace-nowrap px-3 py-1.5 tabular-nums">{r.as_of}</td>
              <td className="px-3 py-1.5 text-fg-muted">
                {r.source}
                {r.note ? <span className="block text-xs text-fg-subtle">{r.note}</span> : null}
              </td>
              <td className="hidden px-3 py-1.5 text-xs text-fg-subtle md:table-cell">
                {r.created_by ? <span className="block">{r.created_by}</span> : null}
                {r.updated_at ? <DateTime value={r.updated_at} format="relative" /> : null}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

const CURRENCY_OPTIONS = (extra: string[]) => [...new Set([...REPORTING_CURRENCIES, ...extra])].sort().map((c) => ({ value: c, label: c }))

function FxRateForm({ reportingCurrency, missing, prefill }: { reportingCurrency: string; missing: string[]; prefill?: { from: string; to: string } | null }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const first = prefill?.from ?? missing.find((c) => c !== reportingCurrency) ?? 'BDT'
  const [v, setV] = useState<FXRateInput>({
    from_currency: first,
    to_currency: prefill?.to ?? reportingCurrency,
    rate: '',
    as_of: todayUTC(),
    source: '',
    note: '',
  })
  const [touched, setTouched] = useState(false)
  const errors = validateFXRate(v)
  const set = <K extends keyof FXRateInput>(k: K, val: FXRateInput[K]) => setV((x) => ({ ...x, [k]: val }))

  const save = useOwletlyMutation(
    (c, input: FXRateInput) =>
      ops.runAction(c, 'billing', 'billing.set_fx_rate', {
        input: { ...input, rate: input.rate.trim(), source: input.source.trim(), note: input.note?.trim() || undefined },
        reason: `FX rate ${input.from_currency}→${input.to_currency} ${input.as_of}`,
      }),
    {
      onSuccess: (_r, input) => {
        toast({ tone: 'ok', title: 'Rate saved', description: `1 ${input.from_currency} = ${trimRate(input.rate.trim())} ${input.to_currency} as of ${input.as_of}.` })
        setV((x) => ({ ...x, rate: '', source: x.source, note: '' }))
        setTouched(false)
        void qc.invalidateQueries({ queryKey: fxTableKey })
        void qc.invalidateQueries({ queryKey: ['ops', 'billing', 'revenue'] })
        void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
      },
    },
  )
  const fieldErr = (k: keyof FXRateInput) => {
    if (save.error instanceof ProblemError) {
      const e = save.error.errors.find((x) => x.field === k || x.field === `input.${k}` || x.field.endsWith(`/${k}`))
      if (e) return e.message
    }
    return touched ? errors[k] : undefined
  }
  const options = CURRENCY_OPTIONS([...missing, v.from_currency, v.to_currency])

  return (
    <form
      className="flex flex-col gap-3 rounded-lg border border-line bg-surface-2/50 p-4"
      onSubmit={(e) => {
        e.preventDefault()
        setTouched(true)
        if (Object.keys(errors).length) return
        save.mutate(v)
      }}
      noValidate
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-medium text-fg">Add or correct a rate</h3>
        {missing.length ? (
          <Badge tone="degraded">
            Missing: {missing.join(', ')} → {reportingCurrency}
          </Badge>
        ) : null}
      </div>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-[110px_110px_minmax(0,1fr)_150px]">
        <Field label="From" error={fieldErr('from_currency')}>
          <Select value={v.from_currency} onChange={(e) => set('from_currency', e.target.value)} options={options} />
        </Field>
        <Field label="To" error={fieldErr('to_currency')}>
          <Select value={v.to_currency} onChange={(e) => set('to_currency', e.target.value)} options={options} />
        </Field>
        <Field label={`1 ${v.from_currency} =`} help={`in ${v.to_currency}, up to 8 decimals`} error={fieldErr('rate')}>
          <Input inputMode="decimal" autoComplete="off" value={v.rate} onChange={(e) => set('rate', e.target.value)} placeholder={v.from_currency === 'BDT' ? '0.00817' : '0.65'} className="font-mono" />
        </Field>
        <Field label="As of" error={fieldErr('as_of')}>
          <Input type="date" value={v.as_of} max={todayUTC()} onChange={(e) => set('as_of', e.target.value)} />
        </Field>
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        <Field label="Source" help="Bangladesh Bank reference rate, RBA, the bank statement…" error={fieldErr('source')}>
          <Input value={v.source} maxLength={200} onChange={(e) => set('source', e.target.value)} />
        </Field>
        <Field label="Note" error={fieldErr('note')}>
          <Input value={v.note ?? ''} maxLength={500} onChange={(e) => set('note', e.target.value)} placeholder="Optional" />
        </Field>
      </div>
      {save.isError && !(save.error instanceof ProblemError && save.error.errors.length) ? <ProblemNotice error={save.error} compact /> : null}
      <div className="flex items-center justify-end gap-2">
        <Button type="submit" size="sm" icon={<Plus />} loading={save.isPending}>
          Save rate
        </Button>
      </div>
    </form>
  )
}

