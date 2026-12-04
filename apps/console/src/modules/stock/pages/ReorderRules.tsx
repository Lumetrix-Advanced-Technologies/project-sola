import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BellRing, CircleCheck, MoreHorizontal, Pencil, Plus, Play, Trash2 } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type ReorderResult, type ReorderRule, type ReorderRuleInput, type ReorderRulePatch } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, ConfirmDialog, DataTable, DateTime, Dialog, EmptyState, Field, IconButton, Input, Menu, Select, Switch, formatDateTime, useToast, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate, ProductThumb } from '../components/bits'
import { ProductPicker } from '../components/ProductPicker'
import { VendorPicker, type VendorValue } from '../components/VendorPicker'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useCatalogIndex, useWarehouses } from '../lib/queries'
import { totalsOf } from '../lib/hooks'
import { formatQty, parseQtyInput, qtyNumber } from '../lib/qty'

function RuleDialog({ rule, onClose }: { rule?: ReorderRule; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const warehouses = useWarehouses()
  const [productId, setProductId] = useState<string | null>(rule?.product_id ?? null)
  const [warehouseId, setWarehouseId] = useState(rule?.warehouse_id ?? '')
  const [min, setMin] = useState(rule ? qtyNumber(rule.min_qty).toString() : '5')
  const [max, setMax] = useState(rule ? qtyNumber(rule.max_qty).toString() : '20')
  const [multiple, setMultiple] = useState(rule ? qtyNumber(rule.multiple_qty).toString() : '1')
  const [vendor, setVendor] = useState<VendorValue>({ contact_id: rule?.vendor_contact_id ?? null, name: rule?.vendor_name ?? '' })
  const [local, setLocal] = useState<Record<string, string>>({})

  const save = useOwletlyMutation<ReorderRule, ReorderRuleInput | ReorderRulePatch>(
    (c, body) => (rule ? stock.updateReorderRule(c, rule.id, body as ReorderRulePatch) : stock.createReorderRule(c, body as ReorderRuleInput)),
    {
      onSuccess: () => {
        toast.toast({ title: rule ? 'Rule saved' : 'Reorder rule created', tone: 'ok' })
        void qc.invalidateQueries({ queryKey: stockKeys.reorderRules() })
        onClose()
      },
    },
  )

  function submit() {
    const errs: Record<string, string> = {}
    if (!rule && !productId) errs.product_id = 'Pick the product to restock.'
    const mi = parseQtyInput(min, { allowZero: true })
    const ma = parseQtyInput(max)
    const mu = parseQtyInput(multiple)
    if (mi === null) errs.min_qty = 'Enter the reorder point.'
    if (ma === null) errs.max_qty = 'Enter the quantity to restock up to.'
    if (mi !== null && ma !== null && Number(ma) < Number(mi)) errs.max_qty = 'Restock up to at least the reorder point.'
    if (mu === null) errs.multiple_qty = 'Order in packs of at least 1.'
    setLocal(errs)
    if (Object.keys(errs).length) return
    const common = { min_qty: mi!, max_qty: ma!, multiple_qty: mu!, vendor_contact_id: vendor.contact_id ?? undefined, vendor_name: vendor.name.trim() || undefined }
    save.mutate(rule ? common : { ...common, product_id: productId!, warehouse_id: warehouseId || undefined })
  }
  const err = (f: string) => local[f] ?? fieldError(save.error, f)

  return (
    <Dialog
      open
      onClose={onClose}
      title={rule ? 'Edit reorder rule' : 'New reorder rule'}
      description="When the forecast (available plus incoming) drops below the reorder point, a line is added to the supplier's draft purchase order, up to the restock level."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            {rule ? 'Save rule' : 'Create rule'}
          </Button>
        </>
      }
    >
      <form
        noValidate
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['product_id', 'min_qty', 'max_qty', 'multiple_qty', 'vendor_name']} /> : null}
        <div className="grid gap-4 sm:grid-cols-[1fr_10rem]">
          <Field label="Product" required error={err('product_id')}>
            <ProductPicker value={productId} onChange={setProductId} disabled={Boolean(rule)} filter={(p) => p.type === 'stockable' && p.variant_count === 0} />
          </Field>
          <Field label="Warehouse" error={err('warehouse_id')}>
            <Select
              value={warehouseId}
              disabled={Boolean(rule)}
              onChange={(e) => setWarehouseId(e.target.value)}
              options={[{ value: '', label: 'Default warehouse' }, ...warehouses.list.filter((w) => !w.archived_at).map((w) => ({ value: w.id, label: w.code }))]}
            />
          </Field>
        </div>
        <div className="grid grid-cols-3 gap-4">
          <Field label="Reorder point" error={err('min_qty')} help="Below this, reorder.">
            <Input inputMode="decimal" value={min} onChange={(e) => setMin(e.target.value)} className="tabular-nums" />
          </Field>
          <Field label="Restock up to" error={err('max_qty')}>
            <Input inputMode="decimal" value={max} onChange={(e) => setMax(e.target.value)} className="tabular-nums" />
          </Field>
          <Field label="Pack size" error={err('multiple_qty')} help="Order in multiples.">
            <Input inputMode="decimal" value={multiple} onChange={(e) => setMultiple(e.target.value)} className="tabular-nums" />
          </Field>
        </div>
        <Field label="Supplier" error={err('vendor_name') ?? err('vendor_contact_id')}>
          <VendorPicker value={vendor} onChange={setVendor} />
        </Field>
      </form>
    </Dialog>
  )
}

function RunResult({ result, onClose }: { result: ReorderResult; onClose: () => void }) {
  return (
    <Card className="flex flex-col gap-2 p-4 sm:flex-row sm:items-center sm:justify-between" role="status">
      <div className="flex items-start gap-3">
        {result.triggered > 0 ? <BellRing className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" /> : <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />}
        <div className="text-sm">
          {/* `checked` counts product × warehouse stock levels (rules and the low-stock threshold), not rules */}
          <p className="font-medium text-fg">
            Checked {formatQty(result.checked)} stock {result.checked === 1 ? 'level' : 'levels'}.{' '}
            {result.triggered ? `${result.triggered} ${result.triggered === 1 ? 'rule' : 'rules'} fired` : 'No rule fired'}
            {result.low_stock ? `, ${result.low_stock} newly low without a rule` : ''}.
          </p>
          <p className="mt-0.5 text-fg-muted">
            Each alert fires once per dip, so items already flagged stay under{' '}
            <Link to="/stock/inventory?status=low" className="underline decoration-line-strong underline-offset-4 hover:text-fg">
              Inventory, Low
            </Link>
            .
          </p>
          {result.triggered_skus.length ? <p className="mt-0.5 font-mono text-xs text-fg-muted">{result.triggered_skus.join(', ')}</p> : null}
          {result.purchase_orders_disabled ? <p className="mt-0.5 text-fg-muted">Purchase orders are turned off for the workspace, so no draft was opened.</p> : null}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {result.purchase_order_ids.length ? (
          <Link to="/stock/purchase-orders?state=draft" className="text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            {result.purchase_order_ids.length} draft {result.purchase_order_ids.length === 1 ? 'PO' : 'POs'}
          </Link>
        ) : null}
        <Button size="sm" variant="ghost" onClick={onClose}>
          Dismiss
        </Button>
      </div>
    </Card>
  )
}

export function Component() {
  const perms = usePermissions()
  const canBuy = perms.can(PERM.purchase)
  const qc = useQueryClient()
  const toast = useToast()
  const [editing, setEditing] = useState<ReorderRule | 'new' | null>(null)
  const [deleting, setDeleting] = useState<ReorderRule | null>(null)
  const [result, setResult] = useState<ReorderResult | null>(null)
  const warehouses = useWarehouses()
  const { index } = useCatalogIndex()
  const rules = useOwletlyQuery(stockKeys.reorderRules(), (c, { signal }) => stock.listReorderRules(c, undefined, { signal }))
  const list = useMemo(() => rules.data?.data ?? [], [rules.data])
  const ids = useMemo(() => [...new Set(list.map((r) => r.product_id))].sort(), [list])
  const levels = useOwletlyQuery(stockKeys.stockLevels(ids), (c, { signal }) => stock.stockLevels(c, ids, { signal }), { enabled: ids.length > 0 })

  function forecast(r: ReorderRule): number | null {
    if (!levels.data) return null
    const lv = (levels.data.data[r.product_id] ?? []).filter((l) => l.warehouse_id === r.warehouse_id)
    const t = totalsOf(lv)
    return t.available + t.incoming
  }

  const run = useOwletlyMutation((c) => stock.runReorder(c), {
    onSuccess: (res) => {
      setResult(res)
      void qc.invalidateQueries({ queryKey: stockKeys.reorderRules() })
      void qc.invalidateQueries({ queryKey: ['stock', 'purchase-orders'] })
    },
  })
  const toggle = useOwletlyMutation((c, v: { id: string; active: boolean }) => stock.updateReorderRule(c, v.id, { active: v.active }), {
    onSuccess: (r) => {
      toast.toast({ title: r.active ? 'Rule turned on' : 'Rule paused', tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: stockKeys.reorderRules() })
    },
  })
  const del = useOwletlyMutation((c, id: string) => stock.deleteReorderRule(c, id), {
    onSuccess: () => {
      toast.toast({ title: 'Rule deleted', tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: stockKeys.reorderRules() })
    },
  })

  const columns: Column<ReorderRule>[] = [
    {
      id: 'product',
      header: 'Product',
      accessor: (r) => index.byId.get(r.product_id)?.name ?? '',
      sortable: true,
      cell: (r) => {
        const p = index.byId.get(r.product_id)
        return (
          <div className="flex min-w-[200px] items-center gap-2.5">
            {p ? <ProductThumb product={p} size={32} /> : null}
            <div className="min-w-0">
              <Link to={`/stock/products/${p?.parent_id ?? r.product_id}`} className="block truncate font-medium text-fg hover:underline">
                {p?.name ?? 'Product'}
              </Link>
              <span className="block font-mono text-2xs text-fg-subtle">{p?.sku}</span>
            </div>
          </div>
        )
      },
    },
    { id: 'wh', header: 'Warehouse', accessor: (r) => warehouses.byId.get(r.warehouse_id)?.code ?? '', sortable: true, cell: (r) => <span className="font-mono text-xs">{warehouses.byId.get(r.warehouse_id)?.code ?? '—'}</span> },
    {
      id: 'forecast',
      header: 'Forecast',
      align: 'right',
      accessor: (r) => forecast(r),
      sortable: true,
      cell: (r) => {
        const f = forecast(r)
        if (f === null) return <span className="text-fg-faint">…</span>
        const below = f < qtyNumber(r.min_qty)
        return <span className={below ? 'font-semibold tabular-nums text-degraded' : 'tabular-nums'}>{formatQty(f)}</span>
      },
    },
    {
      id: 'levels',
      header: 'Reorder point, up to',
      align: 'right',
      cell: (r) => (
        <span className="whitespace-nowrap tabular-nums">
          {formatQty(r.min_qty)} <span className="text-fg-subtle">to</span> {formatQty(r.max_qty)}
          {qtyNumber(r.multiple_qty) > 1 ? <span className="text-xs text-fg-subtle"> in {formatQty(r.multiple_qty)}s</span> : null}
        </span>
      ),
    },
    { id: 'vendor', header: 'Supplier', accessor: (r) => r.vendor_name, sortable: true, hideOnMobile: true, cell: (r) => (r.vendor_name ? <span className="block min-w-[120px]">{r.vendor_name}</span> : <span className="text-fg-faint">Not set</span>) },
    {
      // when the rule last fired rides under its status, so the switch and actions stay on screen on a laptop
      id: 'status',
      header: 'Status',
      accessor: (r) => r.last_triggered_at ?? '',
      sortable: true,
      cell: (r) => (
        <span className="flex flex-col items-start gap-1">
          {!r.active ? (
            <Badge>Paused</Badge>
          ) : r.triggered ? (
            <Badge tone="degraded" icon={<BellRing aria-hidden="true" />}>
              Reorder open
            </Badge>
          ) : (
            <Badge tone="ok" icon={<CircleCheck aria-hidden="true" />}>
              Watching
            </Badge>
          )}
          {r.last_triggered_at ? (
            <span className="whitespace-nowrap text-2xs text-fg-subtle" title={`${formatDateTime(r.last_triggered_at)} (Dhaka)`}>
              Fired <DateTime value={r.last_triggered_at} format="relative" />
            </span>
          ) : (
            <span className="whitespace-nowrap text-2xs text-fg-faint">Never fired</span>
          )}
        </span>
      ),
    },
    {
      id: 'active',
      header: 'On',
      align: 'center',
      cell: (r) => (
        <span onClick={(e) => e.stopPropagation()} className="inline-flex">
          <Switch
            checked={r.active}
            onCheckedChange={(v) => toggle.mutate({ id: r.id, active: v })}
            disabled={!canBuy || (toggle.isPending && toggle.variables?.id === r.id)}
            aria-label={`${r.active ? 'Pause' : 'Turn on'} the rule for ${index.byId.get(r.product_id)?.name ?? 'this product'}`}
            tone="product"
            size="sm"
          />
        </span>
      ),
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (r) =>
        canBuy ? (
          <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
            <Menu
              align="end"
              width={160}
              items={[
                { id: 'edit', label: 'Edit', icon: <Pencil />, onSelect: () => setEditing(r) },
                { id: 'delete', label: 'Delete', icon: <Trash2 />, danger: true, onSelect: () => setDeleting(r) },
              ]}
              trigger={(p) => (
                <IconButton {...p} aria-label={`Actions for the ${index.byId.get(r.product_id)?.name ?? 'product'} rule`} size="sm">
                  <MoreHorizontal />
                </IconButton>
              )}
            />
          </span>
        ) : null,
    },
  ]

  return (
    <StockPage
      title="Reorder rules"
      description="Restock before you sell out. Each rule watches one product in one warehouse and drafts a purchase order for its supplier."
      actions={
        <>
          <Gate allowed={canBuy} loading={perms.loading}>
            <Button icon={<Play />} loading={run.isPending} onClick={() => run.mutate()}>
              Check now
            </Button>
          </Gate>
          <Gate allowed={canBuy} loading={perms.loading}>
            <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
              New rule
            </Button>
          </Gate>
        </>
      }
    >
      {result ? <RunResult result={result} onClose={() => setResult(null)} /> : null}
      {run.error ? <ProblemNotice error={run.error} /> : null}
      {toggle.error ? <ProblemNotice error={toggle.error} compact /> : null}
      {rules.error ? <ProblemNotice error={rules.error} onRetry={() => void rules.refetch()} /> : null}
      <DataTable
        columns={columns}
        rows={rules.isPending ? undefined : list}
        loading={rules.isPending}
        getRowId={(r) => r.id}
        onRowClick={canBuy ? (r) => setEditing(r) : undefined}
        density="compact"
        caption="Reorder rules"
        empty={
          <EmptyState
            size="sm"
            title="No reorder rules yet"
            description="Add one for your best sellers: Stock drafts the purchase order when they run low. Products without a rule still warn below 5."
            action={
              <Gate allowed={canBuy} loading={perms.loading}>
                <Button icon={<Plus />} onClick={() => setEditing('new')}>
                  New rule
                </Button>
              </Gate>
            }
          />
        }
      />
      <p className="text-xs text-fg-subtle">Forecast = available + incoming on open purchase orders, in the rule's warehouse. Rules are also checked every hour and soon after stock goes down.</p>
      {editing ? <RuleDialog key={editing === 'new' ? 'new' : editing.id} rule={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)} /> : null}
      <ConfirmDialog
        open={Boolean(deleting)}
        onClose={() => setDeleting(null)}
        title="Delete this reorder rule?"
        description="Open purchase orders stay as they are. The product falls back to the low-stock warning."
        confirmLabel="Delete rule"
        tone="danger"
        onConfirm={async () => {
          if (deleting) await del.mutateAsync(deleting.id)
        }}
      />
    </StockPage>
  )
}
