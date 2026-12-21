import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { CircleCheck, CircleDashed, CircleX, PackageCheck, Undo2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { sales, salesKeys, type Order, type ReturnState, type SalesReturn } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, DateTime, Dialog, Drawer, Field, Input, KeyValue, Money, Select, Skeleton, Textarea, useToast } from '@owletly/ui'
import { formatQty } from '../../crm/shared/format'
import { NO_PERMISSION, PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice, fieldError } from '../../crm/shared/problem'
import { Bn } from '../../crm/shared/ui'
import { RETURN_STATE } from '../lib/labels'
import { amountExample, amountText, currencyMark, parseAmount } from '../../../lib/money'

const STATE_ICON: Record<ReturnState, typeof CircleCheck> = { requested: CircleDashed, received: PackageCheck, refunded: CircleCheck, rejected: CircleX }

export function ReturnStatePill({ state }: { state: ReturnState }) {
  const s = RETURN_STATE[state]
  const Icon = STATE_ICON[state]
  return (
    <Badge tone={s?.tone ?? 'neutral'} icon={<Icon aria-hidden="true" />} className="whitespace-nowrap">
      {s?.label ?? state}
    </Badge>
  )
}

export const RETURN_REASONS = ['Size does not fit', 'Colour differs from the photo', 'Damaged on arrival', 'Wrong item sent', 'Changed their mind']

function useReturnWritten() {
  const qc = useQueryClient()
  return (r: SalesReturn) => {
    qc.setQueryData(salesKeys.return(r.id), r)
    void qc.invalidateQueries({ queryKey: ['sales', 'returns'] })
    void qc.invalidateQueries({ queryKey: salesKeys.order(r.order_id) })
  }
}

/** Units of each line already on a (non-rejected) return. */
function returnedQty(returns: SalesReturn[] | undefined): Map<string, number> {
  const m = new Map<string, number>()
  for (const r of returns ?? []) {
    if (r.state === 'rejected') continue
    for (const l of r.lines) m.set(l.order_line_id, (m.get(l.order_line_id) ?? 0) + Number(l.qty))
  }
  return m
}

/**
 * Start a customer return on a delivered order: pick units per line (capped at what is still returnable),
 * a reason, restock, and optionally a refund other than what the customer paid for those units.
 */
export function CreateReturnDialog({ order, returns, open, onClose, onCreated }: { order: Order; returns: SalesReturn[] | undefined; open: boolean; onClose: () => void; onCreated?: (r: SalesReturn) => void }) {
  if (!open) return null
  return <CreateReturnBody order={order} returns={returns} onClose={onClose} onCreated={onCreated} />
}

function CreateReturnBody({ order, returns, onClose, onCreated }: { order: Order; returns: SalesReturn[] | undefined; onClose: () => void; onCreated?: (r: SalesReturn) => void }) {
  const { toast } = useToast()
  const written = useReturnWritten()
  const done = returnedQty(returns)
  const lines = order.lines.filter((l) => l.price_rule !== 'voucher_gift' || l.unit_price_minor > 0)
  const left = (id: string, qty: string) => Math.max(0, Number(qty) - (done.get(id) ?? 0))
  const [qty, setQty] = useState<Record<string, string>>(() => Object.fromEntries(lines.map((l) => [l.id, String(left(l.id, l.qty))])))
  const [preset, setPreset] = useState(RETURN_REASONS[0]!)
  const [reason, setReason] = useState('')
  const [restock, setRestock] = useState(true)
  const [customRefund, setCustomRefund] = useState(false)
  const [refund, setRefund] = useState('')
  // typed in the order's currency (BUG-1024: always taka before)
  const refundMinor = parseAmount(refund, order.currency)
  const picked = lines.filter((l) => Number(qty[l.id] || 0) > 0)
  const finalReason = (preset === 'other' ? reason : preset).trim()

  const create = useOwletlyMutation(
    (c) =>
      sales.createReturn(c, {
        order_id: order.id,
        lines: picked.map((l) => ({ order_line_id: l.id, qty: qty[l.id]! })),
        reason: finalReason || undefined,
        restock,
        ...(customRefund && refundMinor !== null ? { refund_minor: refundMinor } : {}),
      }),
    {
      onSuccess: (r) => {
        written(r)
        toast({ title: `Return ${r.number} started`, description: 'Mark it received when the parcel is back.', tone: 'ok' })
        onCreated?.(r)
        onClose()
      },
    },
  )

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (picked.length && (!customRefund || refundMinor !== null)) create.mutate()
  }

  return (
    <Dialog
      open
      size="lg"
      onClose={() => !create.isPending && onClose()}
      title={`Start a return for ${order.number}`}
      description="Only delivered orders can be returned. Stock goes back on the shelf when you mark the parcel received."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={create.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="create-return" variant="primary" icon={<Undo2 />} loading={create.isPending} disabled={!picked.length || (customRefund && refundMinor === null)}>
            Start return
          </Button>
        </>
      }
    >
      <form id="create-return" onSubmit={submit} className="flex flex-col gap-5">
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-fg">Units coming back</legend>
          <ul className="divide-y divide-line rounded-md border border-line">
            {lines.map((l) => {
              const max = left(l.id, l.qty)
              return (
                <li key={l.id} className="flex items-center gap-3 px-3 py-2">
                  <div className="min-w-0 flex-1">
                    <Bn className="block truncate text-sm text-fg">{l.name}</Bn>
                    <span className="text-xs text-fg-subtle">
                      <span className="font-mono">{l.sku}</span>, ordered {formatQty(l.qty)}
                      {max < Number(l.qty) ? `, ${formatQty(Number(l.qty) - max)} already on a return` : ''}
                    </span>
                  </div>
                  <label className="sr-only" htmlFor={`rq-${l.id}`}>
                    Units of {l.name} to return
                  </label>
                  <Input
                    id={`rq-${l.id}`}
                    type="number"
                    min={0}
                    max={max}
                    step={1}
                    value={qty[l.id] ?? '0'}
                    disabled={max === 0}
                    onChange={(e) => {
                      const v = Math.max(0, Math.min(max, Math.floor(Number(e.target.value) || 0)))
                      setQty((q) => ({ ...q, [l.id]: String(v) }))
                    }}
                    className="w-20 text-right tabular-nums"
                  />
                  <span className="w-10 text-xs text-fg-subtle">of {formatQty(max)}</span>
                </li>
              )
            })}
          </ul>
          {fieldError(create.error, 'lines') ? <p className="text-xs font-medium text-down">{fieldError(create.error, 'lines')}</p> : null}
        </fieldset>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Reason">
            <Select value={preset} onChange={(e) => setPreset(e.target.value)}>
              {RETURN_REASONS.map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
              <option value="other">Something else</option>
            </Select>
          </Field>
          {preset === 'other' ? (
            <Field label="In your words" error={fieldError(create.error, 'reason')}>
              <Input value={reason} onChange={(e) => setReason(e.target.value)} lang="bn" />
            </Field>
          ) : null}
        </div>
        <Checkbox checked={restock} onChange={(e) => setRestock(e.target.checked)} label="Put the units back in stock" description="Untick for damaged goods." />
        <div className="flex flex-col gap-2">
          <Checkbox
            checked={customRefund}
            onChange={(e) => setCustomRefund(e.target.checked)}
            label="Refund a different amount"
            description="By default the customer gets back what they paid for these units, never more than the order total."
          />
          {customRefund ? (
            <Field
              label={`Refund (${currencyMark(order.currency)})`}
              error={fieldError(create.error, 'refund_minor') ?? (refund && refundMinor === null ? `Enter an amount, ${amountExample(order.currency, 450)}` : undefined)}
              className="max-w-48"
            >
              <Input value={refund} onChange={(e) => setRefund(e.target.value)} inputMode="decimal" className="tabular-nums" placeholder="0" />
            </Field>
          ) : null}
        </div>
        {create.error ? <ProblemNotice error={create.error} compact /> : null}
      </form>
    </Dialog>
  )
}

type ReturnAction = 'receive' | 'refund' | 'reject' | null

/** A return with its lines, timestamps and the next steps of its state machine. */
export function ReturnDrawer({ returnId, onClose }: { returnId: string | null; onClose: () => void }) {
  const perms = usePermissions()
  const q = useOwletlyQuery(salesKeys.return(returnId ?? ''), (c, { signal }) => sales.getReturn(c, returnId!, { signal }), { enabled: Boolean(returnId) })
  const [action, setAction] = useState<ReturnAction>(null)
  const r = q.data
  const canManage = perms.can(PERM.returnManage)

  return (
    <Drawer
      open={Boolean(returnId)}
      onClose={onClose}
      width={520}
      title={r ? `Return ${r.number}` : 'Return'}
      description={
        r ? (
          <span className="flex flex-wrap items-center gap-2">
            <ReturnStatePill state={r.state} />
            <span>
              for{' '}
              <Link to={`/sales/orders/${r.order_id}`} className="font-medium text-fg underline underline-offset-4">
                {r.order_number}
              </Link>
              , {r.origin === 'courier' ? 'sent back by the courier' : 'requested by the customer'}
            </span>
          </span>
        ) : undefined
      }
      footer={
        r && r.allowed_states.length ? (
          <div className="flex w-full flex-wrap justify-end gap-2">
            {r.allowed_states.includes('rejected') ? (
              <Button variant="ghost" onClick={() => setAction('reject')} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION}>
                Reject return
              </Button>
            ) : null}
            {r.allowed_states.includes('received') ? (
              <Button variant="primary" icon={<PackageCheck />} onClick={() => setAction('receive')} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION}>
                Mark received
              </Button>
            ) : null}
            {r.allowed_states.includes('refunded') ? (
              <Button variant="primary" onClick={() => setAction('refund')} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION}>
                Record refund
              </Button>
            ) : null}
          </div>
        ) : undefined
      }
    >
      {q.isError ? (
        <ProblemNotice error={q.error} title="This return could not be loaded" onRetry={() => void q.refetch()} />
      ) : !r ? (
        <div className="flex flex-col gap-3">
          <Skeleton className="h-5 w-1/2" />
          <Skeleton className="h-20" />
          <Skeleton className="h-32" />
        </div>
      ) : (
        <div className="flex flex-col gap-6">
          <section aria-label="Units">
            <ul className="divide-y divide-line rounded-md border border-line">
              {r.lines.map((l) => (
                <li key={l.id} className="flex items-center justify-between gap-3 px-3 py-2">
                  <div className="min-w-0">
                    <Bn className="block truncate text-sm text-fg">{l.name}</Bn>
                    <span className="font-mono text-xs text-fg-subtle">{l.sku}</span>
                  </div>
                  <span className="shrink-0 text-sm tabular-nums text-fg-muted">×{formatQty(l.qty)}</span>
                  <Money fraction="auto" minor={l.refund_minor} currency={r.currency} className="w-24 shrink-0 text-right text-sm" />
                </li>
              ))}
            </ul>
            <div className="mt-2 flex justify-between px-3 text-sm">
              <span className="text-fg-muted">Refund {r.state === 'refunded' ? 'paid' : 'due'}</span>
              <Money fraction="auto" minor={r.refund_minor} currency={r.currency} className="font-medium text-fg" />
            </div>
          </section>
          <KeyValue
            items={[
              { label: 'Reason', value: r.reason ? <Bn>{r.reason}</Bn> : '—' },
              { label: 'Stock', value: r.restock ? 'Goes back on the shelf' : 'Written off (not restocked)' },
              { label: 'Requested', value: <DateTime value={r.requested_at} /> },
              { label: 'Received', value: r.received_at ? <DateTime value={r.received_at} /> : 'Not yet' },
              ...(r.refunded_at ? [{ label: 'Refunded', value: <DateTime value={r.refunded_at} /> }] : []),
              ...(r.rejected_at ? [{ label: 'Rejected', value: <span><DateTime value={r.rejected_at} />{r.rejection_reason ? `: ${r.rejection_reason}` : ''}</span> }] : []),
              ...(r.notes ? [{ label: 'Notes', value: <Bn>{r.notes}</Bn> }] : []),
            ]}
          />
          {r.state === 'received' ? (
            <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
              Pay the customer back by bKash, Nagad or cash, then record the refund here. Books records it as an outbound payment.
            </p>
          ) : null}
        </div>
      )}
      {r && action ? <ReturnActionDialog ret={r} action={action} onClose={() => setAction(null)} /> : null}
    </Drawer>
  )
}

function ReturnActionDialog({ ret, action, onClose }: { ret: SalesReturn; action: Exclude<ReturnAction, null>; onClose: () => void }) {
  const { toast } = useToast()
  const written = useReturnWritten()
  const [restock, setRestock] = useState(ret.restock)
  const [amount, setAmount] = useState(amountText(ret.refund_minor, ret.currency))
  const [reason, setReason] = useState('')
  const amountMinor = parseAmount(amount, ret.currency)
  const run = useOwletlyMutation(
    (c) => {
      if (action === 'receive') return sales.receiveReturn(c, ret.id, { restock, version: ret.version })
      if (action === 'refund') return sales.refundReturn(c, ret.id, { refund_minor: amountMinor ?? undefined, version: ret.version })
      return sales.rejectReturn(c, ret.id, { reason: reason.trim() || undefined, version: ret.version })
    },
    {
      onSuccess: (r) => {
        written(r)
        toast({ title: `${r.number}: ${RETURN_STATE[r.state].label.toLowerCase()}`, tone: r.state === 'rejected' ? 'neutral' : 'ok' })
        onClose()
      },
    },
  )
  const title = action === 'receive' ? 'Mark the parcel received' : action === 'refund' ? 'Record the refund' : 'Reject this return'
  const verb = action === 'receive' ? 'Mark received' : action === 'refund' ? 'Record refund' : 'Reject return'
  const invalid = (action === 'refund' && amountMinor === null) || (action === 'reject' && !reason.trim())
  return (
    <Dialog
      open
      size="sm"
      onClose={() => !run.isPending && onClose()}
      title={title}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={run.isPending}>
            Keep as is
          </Button>
          <Button type="submit" form="return-action" variant={action === 'reject' ? 'danger' : 'primary'} loading={run.isPending} disabled={invalid}>
            {verb}
          </Button>
        </>
      }
    >
      <form
        id="return-action"
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (!invalid) run.mutate()
        }}
      >
        {action === 'receive' ? <Checkbox checked={restock} onChange={(e) => setRestock(e.target.checked)} label="Put the units back in stock" description="Untick if they arrived damaged." /> : null}
        {action === 'refund' ? (
          <Field
            label={`Amount refunded (${currencyMark(ret.currency)})`}
            help="What you paid back to the customer."
            error={fieldError(run.error, 'refund_minor') ?? (amountMinor === null ? `Enter an amount, ${amountExample(ret.currency, 450)}` : undefined)}
          >
            <Input value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="decimal" className="tabular-nums" autoFocus />
          </Field>
        ) : null}
        {action === 'reject' ? (
          <Field label="Reason" required help="Shown in the return's history." error={fieldError(run.error, 'reason')}>
            <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Item was used" autoFocus />
          </Field>
        ) : null}
        {run.error ? <ProblemNotice error={run.error} compact /> : null}
      </form>
    </Dialog>
  )
}
