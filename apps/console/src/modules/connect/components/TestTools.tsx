import { useState, type FormEvent } from 'react'
import { FlaskConical, Landmark, ShoppingBag } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { can, connect, connectKeys, type Connection, type SimulateInput } from '@owletly/sdk/modules/connect'
import { Button, Card, CardBody, CardHeader, Field, Input, Select, useToast } from '@owletly/ui'
import { infoOf } from '../lib/platforms'
import { problemMessage } from '../lib/problem'
import { useLinks } from '../lib/queries'

/** What the simulator answered, as a short reference ("#SH-4057"). */
export function simRef(r: Record<string, unknown>): string {
  const o = (r.order ?? r.payout) as Record<string, unknown> | undefined
  if (!o) return ''
  return String(o.number ?? o.external_number ?? o.external_id ?? o.id ?? '')
}

/**
 * Test mode only (the API answers 404 in live mode): make the simulated channel act, to see owletly react. A buyer
 * orders more than owletly has → the oversell guard pauses the product everywhere and opens an alert.
 */
export function TestTools({ connection: c }: { connection: Connection }) {
  const name = infoOf(c.platform).short
  const qc = useQueryClient()
  const { toast } = useToast()
  const links = useLinks(c.id, 'linked')
  const [variant, setVariant] = useState('')
  const [qty, setQty] = useState('1')
  const sim = useOwletlyMutation((cl, input: SimulateInput) => connect.simulate(cl, c.id, input), {
    onSuccess: (r, input) => {
      const ref = simRef(r)
      toast({
        tone: 'ok',
        title: input.action === 'payout' ? `TEST payout from ${name}` : `TEST order on ${name}`,
        description:
          input.action === 'payout'
            ? `${ref ? `${ref}: ` : ''}owletly reads it with the next payouts sync and books it once it is paid.`
            : `${ref ? `${ref}: ` : ''}it arrives with the next orders sync. Use “Sync now” to see it at once.`,
      })
      void qc.invalidateQueries({ queryKey: connectKeys.all })
    },
    onError: (e) => toast({ tone: 'down', title: 'The simulator said no', description: problemMessage(e) }),
  })
  const opts = (links.data?.data ?? []).map((l) => ({ value: l.external_variant_id, label: `${l.external_title}${l.external_sku ? ` (${l.external_sku})` : ''}` }))
  const q = Number(qty)
  const qtyErr = !Number.isInteger(q) || q < 1 || q > 999 ? 'A whole number from 1 to 999.' : null

  function order(e: FormEvent) {
    e.preventDefault()
    if (qtyErr) return
    sim.mutate({ action: 'order', order: variant ? { lines: [{ external_variant_id: variant, quantity: q }] } : undefined })
  }

  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <FlaskConical className="size-4 text-degraded" aria-hidden="true" />
            Test tools
          </span>
        }
        description={`Only in test mode: make the simulated ${name} act, and watch owletly react. Order more than you have in stock to see the oversell guard.`}
      />
      <CardBody className="flex flex-col gap-4">
        {can(c, 'orders.read') ? (
          <form onSubmit={order} noValidate className="flex flex-wrap items-end gap-2">
            <Field label="A buyer orders" className="min-w-56 flex-1">
              <Select value={variant} onChange={(e) => setVariant(e.target.value)} options={[{ value: '', label: 'Any listing (the simulator picks)' }, ...opts]} />
            </Field>
            <Field label="Quantity" error={qtyErr} className="w-24">
              <Input value={qty} onChange={(e) => setQty(e.target.value)} inputMode="numeric" disabled={!variant} />
            </Field>
            <Button type="submit" icon={<ShoppingBag />} loading={sim.isPending && sim.variables?.action === 'order'}>
              Place a TEST order
            </Button>
          </form>
        ) : null}
        {can(c, 'payouts.read') ? (
          <div>
            <Button variant="secondary" icon={<Landmark />} loading={sim.isPending && sim.variables?.action === 'payout'} onClick={() => sim.mutate({ action: 'payout' })}>
              Send a TEST payout
            </Button>
          </div>
        ) : null}
      </CardBody>
    </Card>
  )
}
