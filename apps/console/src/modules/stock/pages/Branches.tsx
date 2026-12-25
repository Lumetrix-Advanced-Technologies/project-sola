import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ArchiveRestore, Clock, MapPin, MoreHorizontal, Pencil, Phone, Plus, Star, Store, Warehouse as WarehouseIcon } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { stock, stockKeys, type Address, type Branch, type BranchInput, type BranchPatch, type Warehouse } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, ConfirmDialog, Dialog, EmptyState, Field, IconButton, Input, Menu, Select, Skeleton, useToast } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate } from '../components/bits'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useBranches, useWarehouses } from '../lib/queries'

/**
 * Branches (public beta, track B1): the shops, outlets and offices of the workspace. Orders, stock moves and the
 * ledger are reported by branch; every branch ships from its own default warehouse. The default branch is the
 * workspace's implicit main outlet: it cannot be archived, and a single-outlet workspace never needs this page.
 */

const DAYS: { key: string; label: string }[] = [
  { key: 'sat', label: 'Saturday' },
  { key: 'sun', label: 'Sunday' },
  { key: 'mon', label: 'Monday' },
  { key: 'tue', label: 'Tuesday' },
  { key: 'wed', label: 'Wednesday' },
  { key: 'thu', label: 'Thursday' },
  { key: 'fri', label: 'Friday' },
]

const TIMEZONES = ['Asia/Dhaka', 'Asia/Kolkata', 'Asia/Dubai', 'Asia/Singapore', 'Asia/Kuala_Lumpur', 'Australia/Sydney', 'Europe/London', 'America/New_York']

function addressLine(a: Address | undefined): string {
  if (!a) return ''
  return [a.line1, a.area, a.district, a.post_code].filter(Boolean).join(', ')
}

/** "10:00-21:00" → "10:00 to 21:00"; "closed" stays; a day without hours is not listed. */
export function hoursLabel(hours: Record<string, string>): string {
  const set = DAYS.filter((d) => hours[d.key])
  if (set.length === 0) return 'Hours not set'
  const open = set.filter((d) => hours[d.key] !== 'closed')
  const closed = set.filter((d) => hours[d.key] === 'closed')
  const span = open.length ? [...new Set(open.map((d) => hours[d.key]!.replace('-', ' to ')))].join(', ') : 'Closed'
  return closed.length ? `${span}; closed ${closed.map((d) => d.label.slice(0, 3)).join(', ')}` : span
}

function BranchDialog({ branch, warehouses, onClose }: { branch?: Branch; warehouses: Warehouse[]; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const [code, setCode] = useState(branch?.code ?? '')
  const [name, setName] = useState(branch?.name ?? '')
  const [addr, setAddr] = useState<Address>(branch?.address ?? { line1: '', country: 'BD' })
  const [licence, setLicence] = useState(branch?.trade_licence ?? '')
  const [bin, setBin] = useState(branch?.bin ?? '')
  const [phone, setPhone] = useState(branch?.phone ?? '')
  const [timezone, setTimezone] = useState(branch?.timezone ?? 'Asia/Dhaka')
  const [hours, setHours] = useState<Record<string, string>>(branch?.opening_hours ?? {})
  const [isDefault, setIsDefault] = useState(branch?.is_default ?? false)
  const [warehouseId, setWarehouseId] = useState('')
  const [local, setLocal] = useState<Record<string, string>>({})
  const save = useOwletlyMutation<Branch, BranchInput | BranchPatch>(
    (c, body) => (branch ? stock.updateBranch(c, branch.id, body as BranchPatch) : stock.createBranch(c, body as BranchInput)),
    {
      onSuccess: (b) => {
        toast.toast({ title: branch ? 'Branch saved' : 'Branch created', description: `${b.code}, ${b.name}`, tone: 'ok' })
        void qc.invalidateQueries({ queryKey: stockKeys.branches() })
        void qc.invalidateQueries({ queryKey: stockKeys.warehouses() })
        onClose()
      },
    },
  )
  function submit() {
    const errs: Record<string, string> = {}
    if (!branch && !/^[A-Z0-9][A-Z0-9_-]{0,31}$/.test(code)) errs.code = '1 to 32 capital letters, digits, _ or -, like CTG or UTTARA-2.'
    if (!name.trim()) errs.name = 'Name the branch.'
    for (const d of DAYS) {
      const v = hours[d.key]?.trim()
      if (v && v !== 'closed' && !/^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$/.test(v)) errs[`opening_hours.${d.key}`] = 'HH:MM-HH:MM, like 10:00-21:00, or closed.'
    }
    setLocal(errs)
    if (Object.keys(errs).length) return
    const address = { ...addr, line1: addr.line1.trim() }
    const opening_hours = Object.fromEntries(DAYS.filter((d) => hours[d.key]?.trim()).map((d) => [d.key, hours[d.key]!.trim()]))
    const common = { name: name.trim(), address, trade_licence: licence.trim(), bin: bin.trim(), phone: phone.trim(), opening_hours, timezone }
    save.mutate(
      branch
        ? { ...common, ...(isDefault && !branch.is_default ? { is_default: true } : {}) }
        : { code, ...common, ...(isDefault ? { is_default: true } : {}), ...(warehouseId ? { warehouse_id: warehouseId } : {}) },
    )
  }
  const err = (f: string) => local[f] ?? fieldError(save.error, f)
  const set = (k: keyof Address, v: string) => setAddr((a) => ({ ...a, [k]: v }))
  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={branch ? `Edit ${branch.code}` : 'New branch'}
      description={branch ? undefined : 'A shop, outlet or office. It gets its own warehouse (or adopts one of yours); its orders ship from there.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            {branch ? 'Save branch' : 'Create branch'}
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
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['code', 'name', 'address', 'trade_licence', 'bin', 'phone', 'timezone', 'opening_hours']} /> : null}
        <div className="grid gap-4 sm:grid-cols-[9rem_1fr]">
          <Field label="Code" required={!branch} error={err('code')} help={branch ? 'Fixed.' : undefined}>
            <Input value={code} disabled={Boolean(branch)} onChange={(e) => setCode(e.target.value.toUpperCase().replace(/\s/g, ''))} className="font-mono" placeholder="CTG" />
          </Field>
          <Field label="Name" required error={err('name')}>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Chattogram Agrabad" />
          </Field>
        </div>
        <Field label="Address" error={err('address.line1') ?? err('address')}>
          <Input value={addr.line1} onChange={(e) => set('line1', e.target.value)} placeholder="Shop, building, road" />
        </Field>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="Area" error={err('address.area')}>
            <Input value={addr.area ?? ''} onChange={(e) => set('area', e.target.value)} placeholder="Agrabad" />
          </Field>
          <Field label="District" error={err('address.district')}>
            <Input value={addr.district ?? ''} onChange={(e) => set('district', e.target.value)} placeholder="Chattogram" />
          </Field>
          <Field label="Post code" error={err('address.post_code')}>
            <Input value={addr.post_code ?? ''} onChange={(e) => set('post_code', e.target.value)} inputMode="numeric" />
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="Trade licence" error={err('trade_licence')} help="The outlet's own, if it has one.">
            <Input value={licence} onChange={(e) => setLicence(e.target.value)} placeholder="TRAD/CCC/118204/2026" />
          </Field>
          <Field label="BIN" error={err('bin')} help="VAT registration, when the outlet is registered.">
            <Input value={bin} onChange={(e) => setBin(e.target.value)} placeholder="004512789-0101" />
          </Field>
          <Field label="Phone" error={err('phone')}>
            <Input value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" placeholder="+8801811000002" />
          </Field>
        </div>
        <Field label="Time zone" error={err('timezone')}>
          <Select value={timezone} onChange={(e) => setTimezone(e.target.value)} options={[...new Set([timezone, ...TIMEZONES])].map((z) => ({ value: z, label: z }))} />
        </Field>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-fg">Opening hours</legend>
          <div className="grid gap-2 sm:grid-cols-2">
            {DAYS.map((d) => (
              <Field key={d.key} label={d.label} error={err(`opening_hours.${d.key}`)}>
                <Input value={hours[d.key] ?? ''} onChange={(e) => setHours((h) => ({ ...h, [d.key]: e.target.value }))} placeholder="10:00-21:00 or closed" className="tabular-nums" />
              </Field>
            ))}
          </div>
        </fieldset>
        {!branch ? (
          <Field label="Warehouse" help="Leave empty to create a warehouse with the branch's code. A warehouse that is another branch's default cannot be adopted.">
            <Select
              value={warehouseId}
              onChange={(e) => setWarehouseId(e.target.value)}
              options={[{ value: '', label: 'Create a new warehouse' }, ...warehouses.filter((w) => !w.archived_at).map((w) => ({ value: w.id, label: `${w.code}, ${w.name}` }))]}
            />
          </Field>
        ) : null}
        <Checkbox
          checked={isDefault}
          disabled={branch?.is_default}
          onChange={(e) => setIsDefault(e.target.checked)}
          label="Default branch"
          description="Orders, moves and entries that name no branch belong here. The default branch cannot be archived; make another one the default instead."
        />
      </form>
    </Dialog>
  )
}

function BranchCard({ b, warehouse, canEdit, onEdit, onArchive, onRestore }: { b: Branch; warehouse?: Warehouse; canEdit: boolean; onEdit: () => void; onArchive: () => void; onRestore: () => void }) {
  return (
    <Card className={b.archived_at ? 'opacity-70' : undefined}>
      <CardHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-sm text-fg-muted">{b.code}</span>
            {b.name}
          </span>
        }
        description={
          addressLine(b.address) ? (
            <span className="flex items-start gap-1">
              <MapPin className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
              {addressLine(b.address)}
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
                { type: 'separator', id: 's' },
                b.archived_at
                  ? { id: 'restore', label: 'Restore', icon: <ArchiveRestore />, onSelect: onRestore }
                  : { id: 'archive', label: 'Archive', icon: <Archive />, danger: true, onSelect: onArchive, disabled: b.is_default },
              ]}
              trigger={(p) => (
                <IconButton {...p} aria-label={`Actions for ${b.name}`} size="sm">
                  <MoreHorizontal />
                </IconButton>
              )}
            />
          ) : null
        }
      />
      <CardBody className="flex flex-col gap-3 text-sm">
        <div className="flex flex-wrap items-center gap-2">
          {b.is_default ? (
            <Badge tone="product" icon={<Star aria-hidden="true" />}>
              Default
            </Badge>
          ) : null}
          {b.archived_at ? <Badge icon={<Archive aria-hidden="true" />}>Archived</Badge> : null}
          {b.bin ? <Badge tone="neutral">BIN {b.bin}</Badge> : <Badge tone="neutral">No BIN</Badge>}
        </div>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-fg-muted">
          <dt className="flex items-center gap-1.5 text-fg-subtle">
            <WarehouseIcon className="size-3.5" aria-hidden="true" /> Ships from
          </dt>
          <dd className="text-fg">
            {warehouse ? (
              <Link to={`/stock/inventory?warehouse=${warehouse.id}`} className="hover:underline">
                {warehouse.code}, {warehouse.name}
              </Link>
            ) : (
              <span className="text-fg-faint">No warehouse yet</span>
            )}
          </dd>
          <dt className="flex items-center gap-1.5 text-fg-subtle">
            <Clock className="size-3.5" aria-hidden="true" /> Hours
          </dt>
          <dd className="text-fg">
            {hoursLabel(b.opening_hours)} <span className="text-fg-subtle">({b.timezone})</span>
          </dd>
          <dt className="flex items-center gap-1.5 text-fg-subtle">
            <Phone className="size-3.5" aria-hidden="true" /> Phone
          </dt>
          <dd className="text-fg">{b.phone || <span className="text-fg-faint">—</span>}</dd>
          <dt className="text-fg-subtle">Trade licence</dt>
          <dd className="font-mono text-xs text-fg">{b.trade_licence || <span className="font-sans text-sm text-fg-faint">—</span>}</dd>
        </dl>
        <div className="flex flex-wrap gap-3 text-xs">
          <Link to={`/sales/orders?branch=${b.id}`} className="text-fg-muted hover:underline">
            Orders
          </Link>
          <Link to={`/stock/moves?branch=${b.id}`} className="text-fg-muted hover:underline">
            Stock moves
          </Link>
          <Link to={`/books/reports/profit-and-loss?branch=${b.id}`} className="text-fg-muted hover:underline">
            Profit and loss
          </Link>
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
  const [editing, setEditing] = useState<Branch | 'new' | null>(null)
  const [archiving, setArchiving] = useState<Branch | null>(null)
  const branches = useBranches({ includeArchived: showArchived })
  const warehouses = useWarehouses({ includeArchived: true })
  const archive = useOwletlyMutation((c, v: { id: string; archived: boolean }) => stock.updateBranch(c, v.id, { archived: v.archived }), {
    onSuccess: (b) => {
      toast.toast({ title: b.archived_at ? 'Branch archived' : 'Branch restored', description: b.name, tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: stockKeys.branches() })
    },
  })
  const list = branches.list
  return (
    <StockPage
      title="Branches"
      description="Your shops, outlets and offices. Orders, stock moves and the books are reported by branch; each branch ships from its own warehouse."
      actions={
        <>
          <Button size="sm" variant={showArchived ? 'secondary' : 'ghost'} aria-pressed={showArchived} icon={<Archive />} onClick={() => setShowArchived((v) => !v)}>
            Archived
          </Button>
          <Gate allowed={canEdit} loading={perms.loading}>
            <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
              New branch
            </Button>
          </Gate>
        </>
      }
    >
      {branches.error ? <ProblemNotice error={branches.error} onRetry={() => void branches.refetch()} /> : null}
      {archive.error ? <ProblemNotice error={archive.error} /> : null}
      {branches.isPending ? (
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
          <EmptyState icon={<Store />} title="No branches yet" description="Every workspace has a main branch; it appears here once stock is set up." />
        </Card>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {[...list]
            .sort((a, b) => Number(b.is_default) - Number(a.is_default) || Number(Boolean(a.archived_at)) - Number(Boolean(b.archived_at)) || a.code.localeCompare(b.code))
            .map((b) => (
              <BranchCard
                key={b.id}
                b={b}
                warehouse={b.default_warehouse_id ? warehouses.byId.get(b.default_warehouse_id) : undefined}
                canEdit={canEdit}
                onEdit={() => setEditing(b)}
                onArchive={() => setArchiving(b)}
                onRestore={() => archive.mutate({ id: b.id, archived: false })}
              />
            ))}
        </div>
      )}
      <p className="text-xs text-fg-subtle">
        A single shop needs nothing here: everything belongs to the main branch. Add a branch when a second outlet opens; its sales ship from its own warehouse and
        its figures can be read apart.
      </p>
      {editing ? <BranchDialog key={editing === 'new' ? 'new' : editing.id} branch={editing === 'new' ? undefined : editing} warehouses={warehouses.list} onClose={() => setEditing(null)} /> : null}
      <ConfirmDialog
        open={Boolean(archiving)}
        onClose={() => setArchiving(null)}
        title={`Archive ${archiving?.name ?? 'this branch'}?`}
        description="It stops taking orders, moves and entries; its history stays. A branch whose warehouses still hold stock cannot be archived: transfer the stock out first."
        confirmLabel="Archive branch"
        tone="danger"
        onConfirm={async () => {
          if (archiving) await archive.mutateAsync({ id: archiving.id, archived: true })
        }}
      />
    </StockPage>
  )
}
