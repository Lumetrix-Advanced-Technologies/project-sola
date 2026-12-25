import { useState } from 'react'
import { Pencil, X } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { stock, type BranchPrice, type ProductDetail } from '@owletly/sdk/modules/stock'
import { Button, Card, CardBody, CardHeader, IconButton, Money, useToast } from '@owletly/ui'
import { ProblemNotice } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useBranchPrices, useBranches, useInvalidateStock } from '../lib/queries'
import { branchLabel } from './BranchSelect'
import { Gate } from './bits'
import { MoneyInput } from '../../../lib/MoneyInput'
import { amountExample, amountText, parseAmount } from '../../../lib/money'
import { useBranchScope } from '../../../shell/branch'

/**
 * The product's price at each branch (stock B7, flag `stock.branch_pricing`): the branch column of the price editor. A
 * branch price replaces the list price at that branch's counter and branch orders (season and events apply on top);
 * online channels keep the list price. Rendered only while branch pricing is on, the workspace has two branches and the
 * product is sellable (not a template with variants).
 */
export function BranchPricesCard({ product }: { product: ProductDetail }) {
  const branches = useBranches()
  const prices = useBranchPrices({ product_id: product.id })
  const perms = usePermissions()
  const scope = useBranchScope()
  const toast = useToast()
  const invalidate = useInvalidateStock()
  const [editing, setEditing] = useState<string | null>(null)
  const [value, setValue] = useState('')
  const [local, setLocal] = useState<string | null>(null)
  const save = useOwletlyMutation<BranchPrice, { branch: string; price: number }>((c, v) => stock.setBranchPrice(c, v.branch, product.id, { price_minor: v.price }), {
    onSuccess: () => {
      setEditing(null)
      toast.toast({ title: 'Branch price saved', tone: 'ok' })
      void invalidate()
    },
  })
  const remove = useOwletlyMutation<void, string>((c, branch) => stock.deleteBranchPrice(c, branch, product.id), {
    onSuccess: () => {
      toast.toast({ title: 'Branch price removed', description: 'The list price applies there again.', tone: 'neutral' })
      void invalidate()
    },
  })
  if (!prices.on || !branches.multi || product.variant_count > 0) return null
  const byBranch = new Map(prices.list.map((p) => [p.branch_id, p]))
  const canEdit = (id: string) => perms.can(PERM.branchPrice) && (!scope.scoped || (scope.ids ?? []).includes(id)) && !product.archived_at
  const currency = product.currency

  function submit(branch: string) {
    const v = parseAmount(value, currency)
    if (v === null || v < 0) {
      setLocal(`Enter the price, ${amountExample(currency)}.`)
      return
    }
    setLocal(null)
    save.mutate({ branch, price: v })
  }

  return (
    <Card>
      <CardHeader title="Branch prices" description="The price at each branch's counter and branch orders. Online shoppers pay the list price." />
      <CardBody className="flex flex-col gap-3">
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        {remove.error ? <ProblemNotice error={remove.error} compact /> : null}
        <ul className="flex flex-col divide-y divide-line/60">
          {branches.live.map((b) => {
            const bp = byBranch.get(b.id)
            return (
              <li key={b.id} className="flex flex-col gap-2 py-2.5 first:pt-0 last:pb-0">
                <div className="flex items-center justify-between gap-2">
                  <span className="min-w-0 truncate text-sm font-medium text-fg">{branchLabel(b)}</span>
                  <span className="flex items-center gap-1">
                    {bp ? (
                      <Money minor={bp.price_minor} currency={bp.currency} fraction="auto" className="font-medium tabular-nums" />
                    ) : (
                      <span className="text-sm text-fg-muted">
                        List price <Money minor={product.list_price_minor} currency={currency} fraction="auto" />
                      </span>
                    )}
                    <Gate allowed={canEdit(b.id)} loading={perms.loading}>
                      <IconButton
                        aria-label={`Set the price at ${b.name}`}
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          setEditing(b.id)
                          setLocal(null)
                          setValue(amountText(bp?.price_minor ?? product.list_price_minor, currency))
                        }}
                      >
                        <Pencil />
                      </IconButton>
                    </Gate>
                    {bp && canEdit(b.id) ? (
                      <IconButton aria-label={`Remove the price at ${b.name}`} size="sm" variant="ghost" onClick={() => remove.mutate(b.id)}>
                        <X />
                      </IconButton>
                    ) : null}
                  </span>
                </div>
                {editing === b.id ? (
                  <form
                    noValidate
                    className="flex items-start gap-2"
                    onSubmit={(e) => {
                      e.preventDefault()
                      submit(b.id)
                    }}
                  >
                    <div className="flex flex-1 flex-col gap-1">
                      <MoneyInput aria-label={`Price at ${b.name}`} currency={currency} value={value} onChange={(e) => setValue(e.target.value)} autoFocus />
                      {local ? <p className="text-xs text-down">{local}</p> : null}
                    </div>
                    <Button type="submit" size="sm" variant="primary" loading={save.isPending}>
                      Save
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setEditing(null)}>
                      Cancel
                    </Button>
                  </form>
                ) : null}
              </li>
            )
          })}
        </ul>
      </CardBody>
    </Card>
  )
}
