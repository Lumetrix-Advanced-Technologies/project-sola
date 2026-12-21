import { useState, type FormEvent } from 'react'
import type { OrderStatus } from '@owletly/sdk'
import { sales, type Order } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Dialog, Field, Input, Money, OrderStatusPill, Select, Textarea, useToast } from '@owletly/ui'
import { ProblemNotice, fieldError } from '../../crm/shared/problem'
import { COURIERS, REASON_PRESETS, REASON_REQUIRED, TRANSITION_VERB, statusLabel } from '../lib/labels'
import { useOrderWritten } from '../lib/queries'

export interface TransitionDialogProps {
  order: Order
  to: OrderStatus | null
  onClose: () => void
  /** Cancel through /cancel (sales.order.manage) instead of /transition. */
  cancelViaManage?: boolean
  onConflict?: () => void
  /** After the move succeeded, with the status it came from (the page celebrates a confirmation). */
  onDone?: (order: Order, from: OrderStatus) => void
}

/**
 * Moves an order to one allowed status with a reason (required for stops and refusals). Dispatch also
 * takes the courier and tracking id. Sends `version`, so a stale screen gets 409 instead of a silent overwrite.
 */
export function TransitionDialog({ order, to, onClose, cancelViaManage, onConflict, onDone }: TransitionDialogProps) {
  if (!to) return null
  return <TransitionBody order={order} to={to} onClose={onClose} cancelViaManage={cancelViaManage} onConflict={onConflict} onDone={onDone} />
}

function TransitionBody({ order, to, onClose, cancelViaManage, onConflict, onDone }: Omit<TransitionDialogProps, 'to'> & { to: OrderStatus }) {
  const { toast } = useToast()
  const written = useOrderWritten()
  const presets = REASON_PRESETS[to] ?? []
  const [preset, setPreset] = useState('')
  const [reason, setReason] = useState('')
  const [courier, setCourier] = useState(order.courier || 'steadfast')
  const [tracking, setTracking] = useState(order.tracking_id)
  const required = REASON_REQUIRED.includes(to)
  const finalReason = (preset === 'other' || !preset ? reason : preset).trim()

  const run = useOwletlyMutation(
    (c) => {
      const base = { reason: finalReason || undefined, version: order.version }
      if (to === 'pending_verification' && order.status === 'draft') return sales.confirmOrder(c, order.id, base)
      if (to === 'cancelled' && cancelViaManage) return sales.cancelOrder(c, order.id, base)
      return sales.transition(c, order.id, {
        to,
        ...base,
        ...(to === 'dispatched' ? { courier: courier || undefined, tracking_id: tracking.trim() || undefined } : {}),
      })
    },
    {
      onSuccess: (o) => {
        written(o)
        toast({ title: `${order.number}: ${statusLabel(o.status)}`, tone: o.status === 'cancelled' || o.status === 'refused' ? 'neutral' : 'ok' })
        onDone?.(o, order.status)
        onClose()
      },
    },
  )

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (required && !finalReason) return
    run.mutate()
  }

  const conflict = run.error?.code === 'version_conflict' || run.error?.code === 'invalid_transition'
  const danger = to === 'cancelled' || to === 'refused'

  return (
    <Dialog
      open
      onClose={() => !run.isPending && onClose()}
      title={TRANSITION_VERB[to]}
      description={
        <span className="flex flex-wrap items-center gap-1.5">
          {order.number} moves from <OrderStatusPill status={order.status} /> to <OrderStatusPill status={to} />
        </span>
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={run.isPending}>
            Keep as is
          </Button>
          <Button type="submit" form="transition-form" variant={danger ? 'danger' : 'primary'} loading={run.isPending} disabled={required && !finalReason}>
            {TRANSITION_VERB[to]}
          </Button>
        </>
      }
    >
      <form id="transition-form" onSubmit={submit} className="flex flex-col gap-4">
        {to === 'pending_verification' && order.status === 'draft' ? (
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            Prices are checked against the catalog again{order.voucher_applied ? ', the voucher is redeemed' : ''} and stock is reserved. The
            total today is <Money fraction="auto" minor={order.total_minor} currency={order.currency} className="font-medium text-fg" />.
          </p>
        ) : null}
        {to === 'cancelled' && order.reservation_status === 'active' ? (
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">Reserved stock goes back on the shelf{order.voucher_redeemed ? ' and the voucher can be used again' : ''}.</p>
        ) : null}
        {to === 'dispatched' ? (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Courier" error={fieldError(run.error, 'courier')}>
              <Select value={courier} onChange={(e) => setCourier(e.target.value)} options={COURIERS} />
            </Field>
            <Field label="Tracking ID" help="You can add it later." error={fieldError(run.error, 'tracking_id')}>
              <Input value={tracking} onChange={(e) => setTracking(e.target.value)} placeholder="SF-48213" className="font-mono" autoComplete="off" />
            </Field>
          </div>
        ) : null}
        {presets.length ? (
          <Field label={required ? 'Reason' : 'Reason (optional)'} required={required}>
            <Select value={preset} onChange={(e) => setPreset(e.target.value)} placeholder="Choose a reason">
              {presets.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
              <option value="other">Something else</option>
            </Select>
          </Field>
        ) : null}
        {!presets.length || preset === 'other' || (!preset && !required) ? (
          <Field label={presets.length ? 'In your words' : required ? 'Reason' : 'Note (optional)'} required={required && (!presets.length || preset === 'other')} error={fieldError(run.error, 'reason')}>
            <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Saved in the order history" />
          </Field>
        ) : null}
        {run.error ? (
          <div className="flex flex-col gap-2">
            <ProblemNotice
              error={run.error}
              compact
              title={run.error.code === 'channel_fulfilled' ? 'The marketplace ships this order, not your courier. Mark it packed in the order’s “From …” card instead.' : undefined}
            />
            {conflict && onConflict ? (
              <Button size="sm" variant="secondary" className="self-start" onClick={onConflict}>
                Reload the order
              </Button>
            ) : null}
          </div>
        ) : null}
      </form>
    </Dialog>
  )
}
