import { useState, type FormEvent } from 'react'
import { sales, type Order } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Dialog, Field, Input, Money, Select, Textarea, useToast } from '@owletly/ui'
import { AddressFields, cleanAddress, type AddressValue } from '../../crm/shared/AddressFields'
import { minorToTaka, takaToMinor } from '../../crm/shared/format'
import { ProblemNotice, fieldError } from '../../crm/shared/problem'
import { COURIERS } from '../lib/labels'
import { useOrderWritten, useSalesMeta } from '../lib/queries'

/** Courier + tracking id for a ready or dispatched order (POST /tracking). */
export function TrackingDialog({ order, open, onClose }: { order: Order; open: boolean; onClose: () => void }) {
  if (!open) return null
  return <TrackingBody order={order} onClose={onClose} />
}

function TrackingBody({ order, onClose }: { order: Order; onClose: () => void }) {
  const { toast } = useToast()
  const written = useOrderWritten()
  const [courier, setCourier] = useState(order.courier || 'steadfast')
  const [tracking, setTracking] = useState(order.tracking_id)
  const save = useOwletlyMutation((c) => sales.attachTracking(c, order.id, courier, tracking.trim()), {
    onSuccess: (o) => {
      written(o)
      toast({ title: `Tracking saved for ${o.number}`, tone: 'ok' })
      onClose()
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (tracking.trim()) save.mutate()
  }
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={order.tracking_id ? 'Change tracking' : 'Add tracking'}
      description="The customer gets this number when the parcel ships. It stays in Latin digits so it can be pasted into the courier's app."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="tracking-form" variant="primary" loading={save.isPending} disabled={!tracking.trim()}>
            Save tracking
          </Button>
        </>
      }
    >
      <form id="tracking-form" onSubmit={submit} className="grid gap-4 sm:grid-cols-2">
        <Field label="Courier" error={fieldError(save.error, 'courier')}>
          <Select value={courier} onChange={(e) => setCourier(e.target.value)} options={COURIERS} />
        </Field>
        <Field label="Tracking ID" required error={fieldError(save.error, 'tracking_id')}>
          <Input value={tracking} onChange={(e) => setTracking(e.target.value)} placeholder="SF-48213" className="font-mono" autoComplete="off" autoFocus />
        </Field>
        {save.error ? <ProblemNotice error={save.error} compact className="sm:col-span-2" /> : null}
      </form>
    </Dialog>
  )
}

/**
 * Pre-dispatch edits that come up on the phone: the address (re-prices the delivery zone), the
 * delivery charge override and the order note. Sends `version` so a stale screen gets 409.
 */
export function EditDeliveryDialog({ order, open, onClose, onConflict }: { order: Order; open: boolean; onClose: () => void; onConflict?: () => void }) {
  if (!open) return null
  return <EditDeliveryBody order={order} onClose={onClose} onConflict={onConflict} />
}

function EditDeliveryBody({ order, onClose, onConflict }: { order: Order; onClose: () => void; onConflict?: () => void }) {
  const { toast } = useToast()
  const written = useOrderWritten()
  const meta = useSalesMeta()
  const [name, setName] = useState(order.customer.name)
  const [phone, setPhone] = useState(order.customer.phone)
  const [address, setAddress] = useState<AddressValue>({ ...order.shipping_address })
  const [notes, setNotes] = useState(order.notes)
  const [override, setOverride] = useState(order.delivery_charge_override_minor !== null)
  const [charge, setCharge] = useState(minorToTaka(order.delivery_charge_override_minor ?? order.delivery_charge_minor))
  const [reason, setReason] = useState('')
  const chargeMinor = takaToMinor(charge)
  const s = meta.data?.settings

  const save = useOwletlyMutation(
    (c) =>
      sales.updateOrder(c, order.id, {
        customer: { name: name.trim(), phone: phone.trim(), ...(order.customer.email ? { email: order.customer.email } : {}) },
        shipping_address: cleanAddress(address),
        notes: notes.trim(),
        ...(override && chargeMinor !== null ? { delivery_charge_override_minor: chargeMinor } : {}),
        ...(!override && order.delivery_charge_override_minor !== null ? { clear_delivery_override: true } : {}),
        reason: reason.trim() || undefined,
        version: order.version,
      }),
    {
      onSuccess: (o) => {
        written(o)
        toast({ title: `${o.number} updated`, description: o.total_minor !== order.total_minor ? 'The total changed with the delivery charge.' : undefined, tone: 'ok' })
        onClose()
      },
    },
  )

  return (
    <Dialog
      open
      size="lg"
      onClose={() => !save.isPending && onClose()}
      title="Edit customer and delivery"
      description="Changes before dispatch are saved to the order history. A new district re-prices the delivery charge."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="edit-delivery" variant="primary" loading={save.isPending} disabled={override && chargeMinor === null}>
            Save changes
          </Button>
        </>
      }
    >
      <form
        id="edit-delivery"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate()
        }}
        className="flex flex-col gap-5"
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Customer name" error={fieldError(save.error, 'customer.name')}>
            <Input value={name} onChange={(e) => setName(e.target.value)} lang="bn" autoComplete="name" />
          </Field>
          <Field label="Mobile number" error={fieldError(save.error, 'customer.phone')}>
            <Input value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" className="tabular-nums" autoComplete="tel" />
          </Field>
        </div>
        <AddressFields
          value={address}
          onChange={setAddress}
          error={save.error}
          errorPrefix="shipping_address"
          rates={s ? { insideDistricts: s.inside_dhaka_districts, insideMinor: s.delivery_charge_inside_dhaka_minor, outsideMinor: s.delivery_charge_outside_dhaka_minor, currency: order.currency } : undefined}
        />
        <div className="flex flex-col gap-2">
          <Checkbox
            checked={override}
            onChange={(e) => setOverride(e.target.checked)}
            label="Set the delivery charge by hand"
            description={
              <span>
                Otherwise the zone charge applies (now <Money fraction="auto" minor={order.delivery_charge_minor} currency={order.currency} />).
              </span>
            }
          />
          {override ? (
            <Field label="Delivery charge (৳)" error={fieldError(save.error, 'delivery_charge_override_minor') ?? (chargeMinor === null ? 'Enter an amount in taka, e.g. 70' : undefined)} className="max-w-48">
              <Input value={charge} onChange={(e) => setCharge(e.target.value)} inputMode="decimal" className="tabular-nums" />
            </Field>
          ) : null}
        </div>
        <Field label="Order note" help="Visible to your team, printed on the packing slip." error={fieldError(save.error, 'notes')}>
          <Textarea rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} lang="bn" />
        </Field>
        <Field label="Why the change (optional)" help="Saved in the order history.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Customer corrected the address on call" />
        </Field>
        {save.error ? (
          <div className="flex flex-col gap-2">
            <ProblemNotice error={save.error} compact />
            {save.error.code === 'version_conflict' && onConflict ? (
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
