import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ArchiveRestore, MapPin, MoreHorizontal, Pencil, Plus, Star, Warehouse as WarehouseIcon } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Address, type Location, type LocationInput, type LocationKind, type Warehouse, type WarehouseInput, type WarehousePatch } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, ConfirmDialog, Dialog, EmptyState, Field, IconButton, Input, Menu, Select, Skeleton, useToast } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate } from '../components/bits'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useLocations, useWarehouses } from '../lib/queries'
import { LOCATION_KIND } from '../lib/labels'
import { formatQty, sumQty } from '../lib/qty'

const DIVISIONS = ['Dhaka', 'Chattogram', 'Khulna', 'Rajshahi', 'Barishal', 'Sylhet', 'Rangpur', 'Mymensingh']

function addressLine(a: Address | undefined): string {
  if (!a) return ''
  return [a.line1, a.area, a.district, a.post_code].filter(Boolean).join(', ')
}

function WarehouseDialog({ warehouse, onClose }: { warehouse?: Warehouse; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const [code, setCode] = useState(warehouse?.code ?? '')
  const [name, setName] = useState(warehouse?.name ?? '')
  const [addr, setAddr] = useState<Address>(warehouse?.address ?? { line1: '', country: 'BD' })
  const [isDefault, setIsDefault] = useState(warehouse?.is_default ?? false)
  const [local, setLocal] = useState<Record<string, string>>({})
  const save = useOwletlyMutation<Warehouse, WarehouseInput | WarehousePatch>(
    (c, body) => (warehouse ? stock.updateWarehouse(c, warehouse.id, body as WarehousePatch) : stock.createWarehouse(c, body as WarehouseInput)),
    {
      onSuccess: (w) => {
        toast.toast({ title: warehouse ? 'Warehouse saved' : 'Warehouse created', description: `${w.code}, ${w.name}`, tone: 'ok' })
        void qc.invalidateQueries({ queryKey: stockKeys.warehouses() })
        void qc.invalidateQueries({ queryKey: ['stock', 'locations'] })
        onClose()
      },
    },
  )
  function submit() {
    const errs: Record<string, string> = {}
    if (!warehouse && !/^[A-Z0-9_-]{2,16}$/.test(code)) errs.code = '2 to 16 capital letters or digits, like MAIN or CTG.'
    if (!name.trim()) errs.name = 'Name the warehouse.'
    setLocal(errs)
    if (Object.keys(errs).length) return
    const address = { ...addr, line1: addr.line1.trim() }
    save.mutate(warehouse ? { name: name.trim(), address, is_default: isDefault } : { code, name: name.trim(), address: address.line1 ? address : undefined, is_default: isDefault })
  }
  const err = (f: string) => local[f] ?? fieldError(save.error, f)
  const set = (k: keyof Address, v: string) => setAddr((a) => ({ ...a, [k]: v }))
  return (
    <Dialog
      open
      onClose={onClose}
      title={warehouse ? `Edit ${warehouse.code}` : 'New warehouse'}
      description={warehouse ? undefined : 'A godown, shop back room or hub. It gets a main stock shelf; add more locations after.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            {warehouse ? 'Save warehouse' : 'Create warehouse'}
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
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['code', 'name', 'address']} /> : null}
        <div className="grid gap-4 sm:grid-cols-[8rem_1fr]">
          <Field label="Code" required={!warehouse} error={err('code')} help={warehouse ? 'Fixed.' : undefined}>
            <Input value={code} disabled={Boolean(warehouse)} onChange={(e) => setCode(e.target.value.toUpperCase().replace(/\s/g, ''))} className="font-mono" placeholder="SYL" />
          </Field>
          <Field label="Name" required error={err('name')}>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Sylhet Zindabazar store" />
          </Field>
        </div>
        <Field label="Address" error={err('address.line1') ?? err('address')}>
          <Input value={addr.line1} onChange={(e) => set('line1', e.target.value)} placeholder="House, road, block" />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Area" error={err('address.area')}>
            <Input value={addr.area ?? ''} onChange={(e) => set('area', e.target.value)} placeholder="Zindabazar" />
          </Field>
          <Field label="Upazila or thana" error={err('address.upazila')}>
            <Input value={addr.upazila ?? ''} onChange={(e) => set('upazila', e.target.value)} />
          </Field>
          <Field label="District" error={err('address.district')}>
            <Input value={addr.district ?? ''} onChange={(e) => set('district', e.target.value)} placeholder="Sylhet" />
          </Field>
          <Field label="Division" error={err('address.division')}>
            <Select value={addr.division ?? ''} onChange={(e) => set('division', e.target.value)} placeholder="Pick a division" options={DIVISIONS.map((d) => ({ value: d, label: d }))} />
          </Field>
          <Field label="Post code" error={err('address.post_code')}>
            <Input value={addr.post_code ?? ''} onChange={(e) => set('post_code', e.target.value)} inputMode="numeric" />
          </Field>
        </div>
        <Checkbox
          checked={isDefault}
          onChange={(e) => setIsDefault(e.target.checked)}
          label="Default warehouse"
          description="Used for holds, purchase orders and reorder rules that do not name one. The stock setting default_warehouse_code still wins while that warehouse exists."
        />
      </form>
    </Dialog>
  )
}

function LocationDialog({ warehouse, onClose }: { warehouse: Warehouse; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const [code, setCode] = useState(`${warehouse.code}/`)
  const [name, setName] = useState('')
  const [kind, setKind] = useState<LocationKind>('internal')
  const save = useOwletlyMutation((c, body: LocationInput) => stock.createLocation(c, body), {
    onSuccess: (l) => {
      toast.toast({ title: 'Location added', description: l.code, tone: 'ok' })
      void qc.invalidateQueries({ queryKey: ['stock', 'locations'] })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={onClose}
      size="sm"
      title={`Add a location to ${warehouse.code}`}
      description="A shelf, rack or zone that holds stock, or a transit area for goods on the way."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={() => save.mutate({ warehouse_id: warehouse.id, code: code.trim(), name: name.trim() || code.trim(), kind })}>
            Add location
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate({ warehouse_id: warehouse.id, code: code.trim(), name: name.trim() || code.trim(), kind })
        }}
      >
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['code', 'name', 'kind']} /> : null}
        <Field label="Code" required error={fieldError(save.error, 'code')}>
          <Input value={code} onChange={(e) => setCode(e.target.value.toUpperCase())} className="font-mono" placeholder={`${warehouse.code}/RACK-A`} />
        </Field>
        <Field label="Name" error={fieldError(save.error, 'name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Rack A, winter stock" />
        </Field>
        <Field label="Kind" error={fieldError(save.error, 'kind')}>
          <Select
            value={kind}
            onChange={(e) => setKind(e.target.value as LocationKind)}
            options={[
              { value: 'internal', label: 'Stock (holds sellable units)' },
              { value: 'transit', label: 'In transit' },
            ]}
          />
        </Field>
      </form>
    </Dialog>
  )
}

function WarehouseCard({
  w,
  locations,
  units,
  products,
  stockLoading,
  canEdit,
  onEdit,
  onAddLocation,
  onArchive,
  onRestore,
}: {
  w: Warehouse
  locations: Location[]
  units: number
  products: number
  stockLoading: boolean
  canEdit: boolean
  onEdit: () => void
  onAddLocation: () => void
  onArchive: () => void
  onRestore: () => void
}) {
  return (
    <Card className={w.archived_at ? 'opacity-70' : undefined}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-sm text-fg-muted">{w.code}</span>
            {w.name}
          </span>
        }
        description={
          addressLine(w.address) ? (
            <span className="flex items-start gap-1">
              <MapPin className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
              {addressLine(w.address)}
            </span>
          ) : (
            'No address yet'
          )
        }
        actions={
          canEdit ? (
            <Menu
              align="end"
              width={200}
              items={[
                { id: 'edit', label: 'Edit details', icon: <Pencil />, onSelect: onEdit },
                { id: 'loc', label: 'Add a location', icon: <Plus />, onSelect: onAddLocation, disabled: Boolean(w.archived_at) },
                { type: 'separator', id: 's' },
                w.archived_at
                  ? { id: 'restore', label: 'Restore', icon: <ArchiveRestore />, onSelect: onRestore }
                  : { id: 'archive', label: 'Archive', icon: <Archive />, danger: true, onSelect: onArchive, disabled: w.is_default },
              ]}
              trigger={(p) => (
                <IconButton {...p} aria-label={`Actions for ${w.name}`} size="sm">
                  <MoreHorizontal />
                </IconButton>
              )}
            />
          ) : null
        }
      />
      <CardBody className="flex flex-col gap-4">
        <div className="flex flex-wrap items-center gap-2">
          {w.is_default ? (
            <Badge tone="product" icon={<Star aria-hidden="true" />}>
              Default
            </Badge>
          ) : null}
          {w.archived_at ? <Badge icon={<Archive aria-hidden="true" />}>Archived</Badge> : null}
        </div>
        <div className="grid grid-cols-2 gap-2">
          <Link to={`/stock/inventory?warehouse=${w.id}`} className="rounded-md bg-surface-2/60 px-3 py-2 outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]">
            {stockLoading ? <Skeleton className="h-6 w-12" /> : <span className="block text-lg font-semibold tabular-nums text-fg">{formatQty(units)}</span>}
            <span className="block text-2xs text-fg-subtle">units on hand</span>
          </Link>
          <Link to={`/stock/inventory?warehouse=${w.id}`} className="rounded-md bg-surface-2/60 px-3 py-2 outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]">
            {stockLoading ? <Skeleton className="h-6 w-12" /> : <span className="block text-lg font-semibold tabular-nums text-fg">{formatQty(products)}</span>}
            <span className="block text-2xs text-fg-subtle">products in stock</span>
          </Link>
        </div>
        <div>
          <h3 className="mb-1.5 text-xs font-medium text-fg-subtle">Locations</h3>
          <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
            {locations.length === 0 ? <li className="px-3 py-2 text-sm text-fg-subtle">No locations</li> : null}
            {locations.map((l) => (
              <li key={l.id} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                <span className="min-w-0">
                  <span className="block truncate font-mono text-xs text-fg">{l.code}</span>
                  <span className="block truncate text-xs text-fg-subtle">{l.name}</span>
                </span>
                <span className="flex shrink-0 items-center gap-1.5">
                  {l.is_primary ? <Badge tone="neutral">Main shelf</Badge> : null}
                  <span className="text-xs text-fg-muted">{LOCATION_KIND[l.kind]}</span>
                </span>
              </li>
            ))}
          </ul>
          {canEdit && !w.archived_at ? (
            <Button size="sm" variant="ghost" icon={<Plus />} className="mt-2" onClick={onAddLocation}>
              Add a location
            </Button>
          ) : null}
        </div>
      </CardBody>
    </Card>
  )
}

export function Component() {
  const perms = usePermissions()
  const canEdit = perms.can(PERM.move)
  const qc = useQueryClient()
  const toast = useToast()
  const [showArchived, setShowArchived] = useState(false)
  const [editing, setEditing] = useState<Warehouse | 'new' | null>(null)
  const [adding, setAdding] = useState<Warehouse | null>(null)
  const [archiving, setArchiving] = useState<Warehouse | null>(null)
  const warehouses = useWarehouses({ includeArchived: showArchived })
  const locations = useLocations()
  const quants = useOwletlyQuery(stockKeys.quants({ limit: 1000 }), (c, { signal }) => stock.listQuants(c, { limit: 1000 }, { signal }), { staleTime: 30_000 })

  const stats = useMemo(() => {
    const m = new Map<string, { units: number; products: Set<string> }>()
    for (const q of quants.data?.data ?? []) {
      const k = q.warehouse_id ?? ''
      const cur = m.get(k) ?? { units: 0, products: new Set<string>() }
      cur.units = sumQty([cur.units, q.qty])
      if (Number(q.qty) > 0) cur.products.add(q.product_id)
      m.set(k, cur)
    }
    return m
  }, [quants.data])

  const archive = useOwletlyMutation((c, v: { id: string; archived: boolean }) => stock.updateWarehouse(c, v.id, { archived: v.archived }), {
    onSuccess: (w) => {
      toast.toast({ title: w.archived_at ? 'Warehouse archived' : 'Warehouse restored', description: w.name, tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: stockKeys.warehouses() })
    },
  })

  const list = warehouses.list
  return (
    <StockPage
      title="Warehouses"
      description="Where stock lives: godowns, shop back rooms and courier hubs, each with its own shelves and locations."
      actions={
        <>
          <Button size="sm" variant={showArchived ? 'secondary' : 'ghost'} aria-pressed={showArchived} icon={<Archive />} onClick={() => setShowArchived((v) => !v)}>
            Archived
          </Button>
          <Gate allowed={canEdit} loading={perms.loading}>
            <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
              New warehouse
            </Button>
          </Gate>
        </>
      }
    >
      {warehouses.error ? <ProblemNotice error={warehouses.error} onRetry={() => void warehouses.refetch()} /> : null}
      {archive.error ? <ProblemNotice error={archive.error} /> : null}
      {warehouses.isPending ? (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[0, 1].map((i) => (
            <Card key={i} className="p-5">
              <Skeleton className="mb-3 h-5 w-48" />
              <Skeleton className="mb-5 h-4 w-64" />
              <Skeleton className="h-24 w-full" />
            </Card>
          ))}
        </div>
      ) : list.length === 0 ? (
        <Card>
          <EmptyState
            icon={<WarehouseIcon />}
            title="No warehouses yet"
            description="Create the place your stock lives. Every workspace normally starts with MAIN."
            action={
              <Gate allowed={canEdit} loading={perms.loading}>
                <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
                  New warehouse
                </Button>
              </Gate>
            }
          />
        </Card>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[...list]
            .sort((a, b) => Number(b.is_default) - Number(a.is_default) || Number(Boolean(a.archived_at)) - Number(Boolean(b.archived_at)) || a.code.localeCompare(b.code))
            .map((w) => (
              <WarehouseCard
                key={w.id}
                w={w}
                locations={locations.list.filter((l) => l.warehouse_id === w.id && !l.archived_at).sort((a, b) => Number(b.is_primary) - Number(a.is_primary) || a.code.localeCompare(b.code))}
                units={stats.get(w.id)?.units ?? 0}
                products={stats.get(w.id)?.products.size ?? 0}
                stockLoading={quants.isPending}
                canEdit={canEdit}
                onEdit={() => setEditing(w)}
                onAddLocation={() => setAdding(w)}
                onArchive={() => setArchiving(w)}
                onRestore={() => archive.mutate({ id: w.id, archived: false })}
              />
            ))}
        </div>
      )}
      {locations.data ? (
        <p className="text-xs text-fg-subtle">
          Customers, suppliers, scrap and adjustments are virtual locations every warehouse shares; they show up as the other side of moves.
        </p>
      ) : null}
      {editing ? <WarehouseDialog key={editing === 'new' ? 'new' : editing.id} warehouse={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)} /> : null}
      {adding ? <LocationDialog warehouse={adding} onClose={() => setAdding(null)} /> : null}
      <ConfirmDialog
        open={Boolean(archiving)}
        onClose={() => setArchiving(null)}
        title={`Archive ${archiving?.name ?? 'this warehouse'}?`}
        description="It stops taking new stock, holds and purchase orders. A warehouse that still holds stock cannot be archived: transfer it out first."
        confirmLabel="Archive warehouse"
        tone="danger"
        onConfirm={async () => {
          if (archiving) await archive.mutateAsync({ id: archiving.id, archived: true })
        }}
      />
    </StockPage>
  )
}
