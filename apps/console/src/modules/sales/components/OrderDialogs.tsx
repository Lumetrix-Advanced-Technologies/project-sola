import { useState } from 'react'
import { sales, type Order, type OrderDeliveryMethod } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Field, FormDialog, Money, Select, SelectField, TextField, TextareaField, useToast } from '@owletly/ui'
import { AddressFields, cleanAddress, type AddressValue } from '../../crm/shared/AddressFields'
import { ProblemNotice, fieldError } from '../../crm/shared/problem'
import { COURIERS } from '../lib/labels'
import { IntlAddressFields, isInternational } from './IntlAddressFields'
import { useOrderWritten, useSalesMeta } from '../lib/queries'
import { amountExample, amountText, currencyMark, parseAmount } from '../../../lib/money'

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
  const submit = () => {
    if (tracking.trim()) save.mutate()
  }
  return (
    <FormDialog
      onClose={() => !save.isPending && onClose()}
      title={order.tracking_id ? 'Change tracking' : 'Add tracking'}
      description="The customer gets this number when the parcel ships. It stays in Latin digits so it can be pasted into the courier's app."
      onCancel={onClose}
      bodyClassName="grid gap-4 sm:grid-cols-2"
      submitLabel="Save tracking"
      pending={save.isPending}
      submitDisabled={!tracking.trim()}
      onSubmit={submit}
    >
      <SelectField label="Courier" error={fieldError(save.error, 'courier')} value={courier} onChange={(e) => setCourier(e.target.value)} options={COURIERS} />
      <TextField label="Tracking ID" required error={fieldError(save.error, 'tracking_id')} value={tracking} onChange={(e) => setTracking(e.target.value)} placeholder="SF-48213" className="font-mono" autoComplete="off" autoFocus />
      {save.error ? <ProblemNotice error={save.error} compact className="sm:col-span-2" /> : null}
    </FormDialog>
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
  // typed in the order's currency (BUG-1024: always taka before)
  const [charge, setCharge] = useState(amountText(order.delivery_charge_override_minor ?? order.delivery_charge_minor, order.currency))
  const [reason, setReason] = useState('')
  const chargeMinor = parseAmount(charge, order.currency)
  const s = meta.data?.settings
  // outside Bangladesh: the international address, an optional phone, shipping or pickup (BUG-0490)
  const intl = isInternational(s)
  const [delivery, setDelivery] = useState<OrderDeliveryMethod>(order.delivery_zone === 'pickup' ? 'pickup' : 'ship')
  const pickup = intl && delivery === 'pickup'

  const save = useOwletlyMutation(
    (c) =>
      sales.updateOrder(c, order.id, {
        customer: { name: name.trim(), phone: phone.trim(), ...(order.customer.email ? { email: order.customer.email } : {}) },
        ...(pickup ? {} : { shipping_address: cleanAddress(address) }),
        ...(intl && delivery !== (order.delivery_zone === 'pickup' ? 'pickup' : 'ship') ? { delivery_method: delivery } : {}),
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
    <FormDialog
      size="lg"
      onClose={() => !save.isPending && onClose()}
      title="Edit customer and delivery"
      description={
        intl
          ? 'Changes before dispatch are saved to the order history. Shipping or pickup re-prices the delivery charge.'
          : 'Changes before dispatch are saved to the order history. A new district re-prices the delivery charge.'
      }
      onCancel={onClose}
      bodyClassName="flex flex-col gap-5"
      submitLabel="Save changes"
      pending={save.isPending}
      submitDisabled={override && chargeMinor === null}
      onSubmit={() => save.mutate()}
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <TextField label="Customer name" error={fieldError(save.error, 'customer.name')} value={name} onChange={(e) => setName(e.target.value)} lang="bn" autoComplete="name" />
        <TextField label={intl ? 'Phone (optional)' : 'Mobile number'} error={fieldError(save.error, 'customer.phone')} value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" className="tabular-nums" autoComplete="tel" />
      </div>
      {intl && (s?.pickup_enabled || order.delivery_zone === 'pickup') ? (
        <Field label="How it reaches the customer" error={fieldError(save.error, 'delivery_method')} className="max-w-sm">
          <Select
            value={delivery}
            onChange={(e) => setDelivery(e.target.value as OrderDeliveryMethod)}
            options={[
              { value: 'ship', label: 'Ship to the address' },
              { value: 'pickup', label: 'Customer picks it up (free)' },
            ]}
          />
        </Field>
      ) : null}
      {pickup ? null : intl ? (
        <IntlAddressFields value={address} onChange={setAddress} settings={s} error={save.error} errorPrefix="shipping_address" />
      ) : (
        <AddressFields
          value={address}
          onChange={setAddress}
          error={save.error}
          errorPrefix="shipping_address"
          rates={s ? { insideDistricts: s.inside_dhaka_districts, insideMinor: s.delivery_charge_inside_dhaka_minor, outsideMinor: s.delivery_charge_outside_dhaka_minor, currency: order.currency } : undefined}
        />
      )}
      <div className="flex flex-col gap-2">
        <Checkbox
          checked={override}
          onChange={(e) => setOverride(e.target.checked)}
          label="Set the delivery charge by hand"
          description={
            <span>
              Otherwise {intl ? 'your shipping rate' : 'the zone charge'} applies (now <Money fraction="auto" minor={order.delivery_charge_minor} currency={order.currency} />).
            </span>
          }
        />
        {override ? (
          <TextField
            label={`Delivery charge (${currencyMark(order.currency)})`}
            error={fieldError(save.error, 'delivery_charge_override_minor') ?? (chargeMinor === null ? `Enter an amount, ${amountExample(order.currency, 70)}` : undefined)}
            fieldClassName="max-w-48"
            value={charge}
            onChange={(e) => setCharge(e.target.value)}
            inputMode="decimal"
            className="tabular-nums"
          />
        ) : null}
      </div>
      <TextareaField label="Order note" help="Visible to your team, printed on the packing slip." error={fieldError(save.error, 'notes')} rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} lang="bn" />
      <TextField label="Why the change (optional)" help="Saved in the order history." value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Customer corrected the address on call" />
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
    </FormDialog>
  )
}
