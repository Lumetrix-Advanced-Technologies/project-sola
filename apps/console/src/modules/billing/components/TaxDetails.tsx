import { useState } from 'react'
import { CircleAlert, CircleCheck, Pencil } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type BusinessStatus, type TaxProfileInput, type TaxProfileView } from '@owletly/sdk/modules/billing'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, Dialog, Field, Input, Select, Skeleton, Textarea, useToast } from '@owletly/ui'
import { OwnerGate } from './PayButton'
import { missingText } from '../lib/tax'
import { ProblemNotice } from '../../payments/lib/problem'

const STATUS_TEXT: Record<BusinessStatus, string> = { unknown: 'Not declared', business: 'A business', consumer: 'Not a business' }

/**
 * The workspace's buyer details and declarations, printed on every owletly tax invoice (Bangladesh: BIN, legal name and
 * address on the Mushak-6.3; Australia: ABN). What is asked follows the workspace's country (`asks`).
 */
export function TaxDetails({ owner }: { owner: boolean }) {
  const q = useOwletlyQuery(billingKeys.taxProfile(), (c, { signal }) => billing.getTaxProfile(c, { signal }), { staleTime: 60_000 })
  const [edit, setEdit] = useState(false)
  const p = q.data
  return (
    <Card id="tax-details">
      <CardHeader
        title="Tax details"
        description={p ? `What owletly prints about your business on its ${p.country === 'BD' ? 'Mushak-6.3 tax invoices' : 'tax invoices'}.` : undefined}
        actions={
          p ? (
            <OwnerGate owner={owner}>
              <Button size="sm" variant="secondary" icon={<Pencil />} disabled={!owner} onClick={() => setEdit(true)}>
                Edit
              </Button>
            </OwnerGate>
          ) : null
        }
      />
      <CardBody className="flex flex-col gap-4">
        {q.isPending ? <Skeleton className="h-28 w-full" /> : null}
        {q.error ? <ProblemNotice error={q.error} compact onRetry={() => void q.refetch()} /> : null}
        {p ? (
          <>
            {p.complete ? (
              <p className="flex items-center gap-2 text-sm text-fg-muted">
                <CircleCheck className="size-4 text-ok" aria-hidden="true" />
                Complete for {p.country === 'BD' ? 'Bangladeshi' : p.country === 'AU' ? 'Australian' : 'your'} tax invoices.
              </p>
            ) : (
              <p className="flex items-start gap-2 text-sm text-fg">
                <CircleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
                <span>Missing: {missingText(p.missing.map((m) => (m === 'tax_id' ? p.id_label : m)))}.</span>
              </p>
            )}
            <dl className="grid grid-cols-2 gap-3 text-sm">
              <Item label="Legal name" value={p.legal_name} />
              <Item label={p.id_label} value={p.tax_id} mono />
              <Item label="Address" value={p.address} wide />
              {p.asks.includes('business_status') ? <Item label="Buying as" value={STATUS_TEXT[p.business_status]} /> : null}
              {p.asks.includes('withholding_entity') ? <Item label="VAT deducted at source" value={p.withholding_entity ? 'Yes (Mushak-6.6)' : 'No'} /> : null}
              {p.asks.includes('australian_establishment') ? <Item label="Used in Australia" value={p.australian_establishment ? 'Yes' : 'No'} /> : null}
            </dl>
            {p.notes.length ? (
              <ul className="flex flex-col gap-1.5 text-xs leading-5 text-fg-subtle">
                {p.notes.map((n) => (
                  <li key={n}>{n}</li>
                ))}
              </ul>
            ) : null}
            {p.operator_reviewed_at ? <Badge tone="ok">Reviewed by owletly support</Badge> : null}
          </>
        ) : null}
      </CardBody>
      {edit && p ? <TaxDetailsDialog profile={p} onClose={() => setEdit(false)} /> : null}
    </Card>
  )
}

function Item({ label, value, mono, wide }: { label: string; value: string; mono?: boolean; wide?: boolean }) {
  return (
    <div className={wide ? 'col-span-2' : undefined}>
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className={value ? (mono ? 'font-mono text-[13px] text-fg' : 'text-fg') : 'text-fg-subtle'}>{value || 'Not given'}</dd>
    </div>
  )
}

function TaxDetailsDialog({ profile: p, onClose }: { profile: TaxProfileView; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [f, setF] = useState<Required<TaxProfileInput>>({
    legal_name: p.legal_name,
    address: p.address,
    tax_id: p.tax_id,
    business_status: p.business_status,
    withholding_entity: p.withholding_entity,
    australian_establishment: p.australian_establishment,
  })
  const set = <K extends keyof TaxProfileInput>(k: K, v: Required<TaxProfileInput>[K]) => setF((x) => ({ ...x, [k]: v }))
  const save = useOwletlyMutation(
    (c) => {
      const body: TaxProfileInput = { legal_name: f.legal_name.trim(), address: f.address.trim(), tax_id: f.tax_id.trim() }
      if (p.asks.includes('business_status')) body.business_status = f.business_status
      if (p.asks.includes('withholding_entity')) body.withholding_entity = f.withholding_entity
      if (p.asks.includes('australian_establishment')) body.australian_establishment = f.australian_establishment
      return billing.putTaxProfile(c, body)
    },
    {
      onSuccess: (v) => {
        qc.setQueryData(billingKeys.taxProfile(), v)
        void qc.invalidateQueries({ queryKey: billingKeys.subscription() })
        toast({ tone: 'ok', title: 'Tax details saved', description: 'They appear on invoices issued from now on.' })
        onClose()
      },
    },
  )
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="Tax details"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate()}>
            Save details
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4 text-sm">
        <Field label="Legal name" help="As registered with the tax authority.">
          <Input value={f.legal_name} onChange={(e) => set('legal_name', e.target.value)} maxLength={200} autoComplete="organization" />
        </Field>
        <Field label="Address">
          <Textarea value={f.address} onChange={(e) => set('address', e.target.value)} rows={2} maxLength={400} autoComplete="street-address" />
        </Field>
        <Field label={p.id_label} help={p.country === 'BD' ? 'Your 13-digit Business Identification Number.' : p.country === 'AU' ? 'Your 11-digit Australian Business Number.' : undefined}>
          <Input value={f.tax_id} onChange={(e) => set('tax_id', e.target.value)} maxLength={40} inputMode="numeric" className="font-mono" />
        </Field>
        {p.asks.includes('business_status') ? (
          <Field label="Buying as">
            <Select
              value={f.business_status}
              onChange={(e) => set('business_status', e.target.value as BusinessStatus)}
              options={[
                { value: 'unknown', label: 'Not declared' },
                { value: 'business', label: 'A business' },
                { value: 'consumer', label: 'Not a business' },
              ]}
            />
          </Field>
        ) : null}
        {p.asks.includes('withholding_entity') ? (
          <Checkbox
            checked={f.withholding_entity}
            onChange={(e) => set('withholding_entity', e.target.checked)}
            label="We deduct VAT at source (VDS)"
            description="Any limited company, or turnover of Tk 10 crore or more. You then pay invoices net of VAT and send the Mushak-6.6 certificate."
          />
        ) : null}
        {p.asks.includes('australian_establishment') ? (
          <Checkbox
            checked={f.australian_establishment}
            onChange={(e) => set('australian_establishment', e.target.checked)}
            label="owletly is used by an entity or branch in Australia"
            description="Decides whether Australian GST applies to your invoices."
          />
        ) : null}
        <p className="text-xs text-fg-subtle">Applies to invoices issued after you save. owletly does not give tax advice; ask your adviser if unsure.</p>
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
      </div>
    </Dialog>
  )
}
