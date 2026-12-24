import { useMemo, useState } from 'react'
import { ChevronLeft, ChevronRight, CircleCheck, CircleDashed, Clock, MoreHorizontal, Pencil, Plus, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type PriceEvent, type PriceEventInput, type PriceEventKind, type PriceEventPatch, type PriceEventScope } from '@owletly/sdk/modules/stock'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  Checkbox,
  ConfirmDialog,
  DataTable,
  Dialog,
  EmptyState,
  Field,
  IconButton,
  Input,
  Menu,
  Select,
  Skeleton,
  cn,
  formatDateTime,
  formatMoney,
  formatRelative,
  useToast,
  type Column,
} from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Bn, Gate, Segmented } from '../components/bits'
import { YearTimeline, type TimelineBar } from '../components/YearTimeline'
import { ProductPicker } from '../components/ProductPicker'
import { eventDiscount } from '../components/PricePreview'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useBranchPrices, useBranches, useCatalogIndex, useCategories, categoryPath } from '../lib/queries'
import { branchLabel } from '../components/BranchSelect'
import { EVENT_KIND, EVENT_SCOPE } from '../lib/labels'
import { fromDhakaInput, monthStart, toDhakaInput, dhakaDayStart } from '../lib/dates'
import { MoneyInput } from '../../../lib/MoneyInput'
import { amountExample, amountText, parseAmount } from '../../../lib/money'
import { useMoneyCurrency } from '../../../lib/useCurrency'

function eventStatus(e: PriceEvent, now: number): { label: string; tone: 'ok' | 'info' | 'neutral'; icon: typeof Clock } {
  const s = new Date(e.starts_at).getTime()
  const t = new Date(e.ends_at).getTime()
  if (now >= s && now < t) return { label: 'Live now', tone: 'ok', icon: CircleCheck }
  if (now < s) return { label: `Starts ${formatRelative(e.starts_at)}`, tone: 'info', icon: Clock }
  return { label: 'Ended', tone: 'neutral', icon: CircleDashed }
}

function slugify(s: string): string {
  return s
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 48)
}

interface EventDraft {
  code: string
  codeTouched: boolean
  name: string
  name_bn: string
  kind: PriceEventKind
  scope: PriceEventScope
  product_id: string | null
  category_id: string
  starts: string
  ends: string
  mode: 'percent' | 'price'
  percent: string
  price: string
  priority: string
  /** B7: the branches the promotion is limited to; empty = every branch and channel. */
  branch_ids: string[]
}

/** Whether the workspace can limit events to branches: branch pricing is on (stock B7) and it has two branches. */
function useBranchEvents() {
  const branches = useBranches()
  const prices = useBranchPrices()
  return { branches, on: prices.on && branches.multi }
}

function sameIds(a: string[], b: string[]): boolean {
  return a.length === b.length && [...a].sort().join() === [...b].sort().join()
}

function draftFrom(e?: PriceEvent): EventDraft {
  if (!e) {
    const start = monthStart(new Date(), 1)
    return {
      code: '',
      codeTouched: false,
      name: '',
      name_bn: '',
      kind: 'festival',
      scope: 'category',
      product_id: null,
      category_id: '',
      starts: `${start}T00:00`,
      ends: `${start.slice(0, 8)}10T00:00`,
      mode: 'percent',
      percent: '10',
      price: '',
      priority: '10',
      branch_ids: [],
    }
  }
  return {
    code: e.code,
    codeTouched: true,
    name: e.name,
    name_bn: e.name_bn ?? '',
    kind: e.kind,
    scope: e.scope,
    product_id: e.product_id,
    category_id: e.category_id ?? '',
    starts: toDhakaInput(e.starts_at),
    ends: toDhakaInput(e.ends_at),
    mode: e.price_minor !== null ? 'price' : 'percent',
    percent: e.percent_off_bps !== null ? String(e.percent_off_bps / 100) : '',
    price: e.price_minor !== null ? amountText(e.price_minor, e.currency) : '',
    priority: String(e.priority),
    branch_ids: e.branch_ids ?? [],
  }
}

/**
 * `branchOnly`: the caller writes branch promotions only (a branch manager holds stock.branch_price.manage, not
 * stock.pricing.manage, B7), so the event must name at least one branch.
 */
function EventDialog({ event, branchOnly = false, onClose }: { event?: PriceEvent; branchOnly?: boolean; onClose: () => void }) {
  const toast = useToast()
  const qc = useQueryClient()
  const categories = useCategories()
  const { index } = useCatalogIndex()
  const branchEvents = useBranchEvents()
  const [d, setD] = useState<EventDraft>(() => draftFrom(event))
  const [local, setLocal] = useState<Record<string, string>>({})
  const set = (p: Partial<EventDraft>) => setD((x) => ({ ...x, ...p }))
  // the event's own currency; a new one takes its product's, else the workspace's, as the server sets it (BUG-0490),
  // so a fixed price is typed in that currency (BUG-1024: always taka before)
  const picked = d.scope === 'product' && d.product_id ? index.byId.get(d.product_id) : undefined
  const currency = useMoneyCurrency(event?.currency ?? picked?.currency)

  function build(): PriceEventInput | PriceEventPatch | null {
    const errs: Record<string, string> = {}
    const starts = fromDhakaInput(d.starts)
    const ends = fromDhakaInput(d.ends)
    if (!d.name.trim()) errs.name = 'Name the event, for example Eid ul-Fitr 2027.'
    if (!starts) errs.starts_at = 'Pick a start date and time.'
    if (!ends) errs.ends_at = 'Pick an end date and time.'
    if (starts && ends && new Date(ends) <= new Date(starts)) errs.ends_at = 'The end must be after the start.'
    let percent_off_bps: number | undefined
    let price_minor: number | undefined
    if (d.mode === 'percent') {
      const n = Number(d.percent)
      if (!Number.isFinite(n) || n <= 0 || n >= 100) errs.percent_off_bps = 'Enter a discount between 0 and 100%.'
      else percent_off_bps = Math.round(n * 100)
    } else {
      const v = parseAmount(d.price, currency)
      if (v === null || v <= 0) errs.price_minor = `Enter the event price, ${amountExample(currency)}.`
      else price_minor = v
    }
    if (!event) {
      if (!d.code.trim()) errs.code = 'Give the event a short code.'
      if (d.scope === 'product' && !d.product_id) errs.product_id = 'Pick the product.'
      if (d.scope === 'category' && !d.category_id) errs.category_id = 'Pick the category.'
    }
    const priority = Number(d.priority || '0')
    if (!Number.isInteger(priority)) errs.priority = 'Whole numbers only.'
    if (branchOnly && d.branch_ids.length === 0) errs.branch_ids = 'Tick at least one of your branches: a price for every branch is the workspace owner\'s to set.'
    setLocal(errs)
    if (Object.keys(errs).length) return null
    // the branches are sent only when they changed, so an edit of a branch promotion never needs branch pricing on
    const branchIds = event && sameIds(d.branch_ids, event.branch_ids ?? []) ? undefined : d.branch_ids
    if (event)
      return {
        version: event.version,
        name: d.name.trim(),
        name_bn: d.name_bn.trim(),
        kind: d.kind,
        starts_at: starts!,
        ends_at: ends!,
        percent_off_bps,
        price_minor,
        priority,
        branch_ids: branchIds,
      }
    return {
      code: d.code.trim(),
      name: d.name.trim(),
      name_bn: d.name_bn.trim() || undefined,
      kind: d.kind,
      starts_at: starts!,
      ends_at: ends!,
      percent_off_bps,
      price_minor,
      // no currency: the server uses the product's, else the workspace's (BUG-0490)
      scope: d.scope,
      product_id: d.scope === 'product' ? (d.product_id ?? undefined) : undefined,
      category_id: d.scope === 'category' ? d.category_id : undefined,
      priority,
      branch_ids: d.branch_ids.length ? d.branch_ids : undefined,
    }
  }

  const save = useOwletlyMutation<PriceEvent, PriceEventInput | PriceEventPatch>(
    (c, body) => (event ? stock.updatePriceEvent(c, event.id, body as PriceEventPatch) : stock.createPriceEvent(c, body as PriceEventInput)),
    {
      onSuccess: (e) => {
        toast.toast({ title: event ? 'Price event saved' : 'Price event created', description: e.name, tone: 'ok' })
        void qc.invalidateQueries({ queryKey: ['stock', 'price-events'] })
        void qc.invalidateQueries({ queryKey: ['stock', 'quote'] })
        void qc.invalidateQueries({ queryKey: ['stock', 'product'] })
        onClose()
      },
    },
  )
  const err = (f: string) => local[f] ?? fieldError(save.error, f)

  function submit() {
    const body = build()
    if (body) save.mutate(body)
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={event ? `Edit ${event.name}` : 'New price event'}
      description="Overlays the regular price for the dates you pick (Dhaka time). The highest priority wins when events overlap."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            {event ? 'Save event' : 'Create event'}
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
        {save.error ? (
          <ProblemNotice
            error={save.error}
            compact
            handledFields={['name', 'name_bn', 'code', 'starts_at', 'ends_at', 'percent_off_bps', 'price_minor', 'priority', 'product_id', 'category_id', 'branch_ids']}
          />
        ) : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" required error={err('name')}>
            <Input
              value={d.name}
              autoFocus
              onChange={(e) => set({ name: e.target.value, code: d.codeTouched ? d.code : slugify(e.target.value) })}
              placeholder="Eid ul-Fitr 2027"
            />
          </Field>
          <Field label="Bangla name" error={err('name_bn')} help="Shown to shoppers in chat.">
            <Input lang="bn" className="text-[14px]" value={d.name_bn} onChange={(e) => set({ name_bn: e.target.value })} placeholder="ঈদুল ফিতর অফার" />
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="Kind" error={err('kind')}>
            <Select value={d.kind} onChange={(e) => set({ kind: e.target.value as PriceEventKind })} options={(['festival', 'flash', 'season'] as const).map((k) => ({ value: k, label: EVENT_KIND[k].label }))} />
          </Field>
          <Field label="Code" required={!event} error={err('code')} help={event ? 'Fixed once created.' : 'Lower case, used in reports.'}>
            <Input
              value={d.code}
              disabled={Boolean(event)}
              onChange={(e) => set({ code: e.target.value.toLowerCase().replace(/[^a-z0-9_]/g, '_'), codeTouched: true })}
              className="font-mono"
              placeholder="eid_ul_fitr_2027"
            />
          </Field>
          <Field label="Priority" error={err('priority')} help="Higher wins on overlap.">
            <Input inputMode="numeric" value={d.priority} onChange={(e) => set({ priority: e.target.value })} />
          </Field>
        </div>
        <Field label="Applies to" error={err('scope')}>
          <Segmented<PriceEventScope>
            label="Applies to"
            value={d.scope}
            onChange={(v) => !event && set({ scope: v })}
            options={(['category', 'product', 'all'] as const).map((s) => ({ value: s, label: EVENT_SCOPE[s] }))}
          />
        </Field>
        {d.scope === 'product' ? (
          <Field label="Product" required error={err('product_id')} help="A product with variants covers every variant.">
            <ProductPicker value={d.product_id} onChange={(id) => set({ product_id: id })} filter={(p) => !p.parent_id} disabled={Boolean(event)} />
          </Field>
        ) : d.scope === 'category' ? (
          <Field label="Category" required error={err('category_id')}>
            <Select
              value={d.category_id}
              disabled={Boolean(event)}
              onChange={(e) => set({ category_id: e.target.value })}
              placeholder="Pick a category"
              options={categories.list.filter((c) => !c.archived_at).map((c) => ({ value: c.id, label: categoryPath(c, categories.byId) }))}
            />
          </Field>
        ) : (
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            Every product. Store-wide events never bring back a product hidden off season; product and category events do.
          </p>
        )}
        {branchEvents.on || branchOnly || d.branch_ids.length ? (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-sm font-medium text-fg">Branches</legend>
            <p className="text-sm text-fg-muted">
              {branchOnly
                ? 'Tick the branches that get it: their counters and branch orders only; online shoppers never see a branch promotion.'
                : 'Leave every box clear for a price on every branch and online. Ticked branches get it at their counters and branch orders only; online shoppers never see a branch promotion.'}
            </p>
            <div className="flex flex-wrap gap-x-5 gap-y-2">
              {branchEvents.branches.live.map((b) => (
                <Checkbox
                  key={b.id}
                  label={branchLabel(b)}
                  checked={d.branch_ids.includes(b.id)}
                  onChange={(e) => set({ branch_ids: e.target.checked ? [...d.branch_ids, b.id] : d.branch_ids.filter((x) => x !== b.id) })}
                />
              ))}
            </div>
            {err('branch_ids') ? <p className="text-sm text-down">{err('branch_ids')}</p> : null}
          </fieldset>
        ) : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Starts" required error={err('starts_at')} help="Dhaka time.">
            <Input type="datetime-local" value={d.starts} onChange={(e) => set({ starts: e.target.value })} />
          </Field>
          <Field label="Ends" required error={err('ends_at')} help="The price returns to normal at this moment.">
            <Input type="datetime-local" value={d.ends} onChange={(e) => set({ ends: e.target.value })} />
          </Field>
        </div>
        <div className="flex flex-col gap-2">
          <Segmented<'percent' | 'price'>
            label="Price change"
            value={d.mode}
            onChange={(v) => set({ mode: v })}
            options={[
              { value: 'percent', label: 'Percent off' },
              { value: 'price', label: 'Fixed price' },
            ]}
          />
          {d.mode === 'percent' ? (
            <Field label="Discount" error={err('percent_off_bps')} help={`Rounded to the nearest ${formatMoney(100, { currency, fraction: 'auto' })} by default (stock setting).`}>
              <Input inputMode="decimal" value={d.percent} onChange={(e) => set({ percent: e.target.value })} trailing="% off" className="max-w-40" />
            </Field>
          ) : (
            <Field label="Event price" error={err('price_minor')}>
              <MoneyInput currency={currency} value={d.price} onChange={(e) => set({ price: e.target.value })} className="max-w-48" />
            </Field>
          )}
        </div>
      </form>
    </Dialog>
  )
}

export function Component() {
  const perms = usePermissions()
  const qc = useQueryClient()
  const toast = useToast()
  // stock.pricing.manage writes every event; stock.branch_price.manage (a branch manager, B7) the promotions limited to
  // branches only, while branch pricing is on to create one
  const canAll = perms.can(PERM.pricing)
  const canBranch = perms.can(PERM.branchPrice)
  const [offset, setOffset] = useState(0)
  const [show, setShow] = useState<'window' | 'all'>('window')
  const [editing, setEditing] = useState<PriceEvent | 'new' | null>(null)
  const [deleting, setDeleting] = useState<PriceEvent | null>(null)
  const now = useMemo(() => new Date(), [])
  const from = monthStart(now, offset)
  const to = monthStart(now, offset + 12)
  const categories = useCategories()
  const { index } = useCatalogIndex()
  const branchEvents = useBranchEvents()
  const canCreate = canAll || (canBranch && branchEvents.on)
  const canEdit = (e: PriceEvent) => canAll || (canBranch && Boolean(e.branch_ids?.length))

  const windowed = useOwletlyQuery(stockKeys.priceEvents({ from, to }), (c, { signal }) => stock.listPriceEvents(c, { from, to }, { signal }), { staleTime: 30_000 })
  const everything = useOwletlyQuery(stockKeys.priceEvents({}), (c, { signal }) => stock.listPriceEvents(c, undefined, { signal }), { staleTime: 30_000, enabled: show === 'all' })
  const list = (show === 'all' ? everything.data?.data : windowed.data?.data) ?? []
  const rows = [...list].sort((a, b) => a.starts_at.localeCompare(b.starts_at))
  const loading = show === 'all' ? everything.isPending : windowed.isPending
  const error = show === 'all' ? everything.error : windowed.error

  const del = useOwletlyMutation((c, id: string) => stock.deletePriceEvent(c, id), {
    onSuccess: () => {
      toast.toast({ title: 'Price event deleted', tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: ['stock', 'price-events'] })
      void qc.invalidateQueries({ queryKey: ['stock', 'quote'] })
    },
  })

  function branchesText(e: PriceEvent): string {
    if (!e.branch_ids?.length) return 'Every branch and online'
    return e.branch_ids.map((id) => branchEvents.branches.byId.get(id)?.name ?? 'Archived branch').join(', ')
  }

  function target(e: PriceEvent): string {
    if (e.scope === 'all') return 'Whole store'
    if (e.scope === 'category') {
      const c = e.category_id ? categories.byId.get(e.category_id) : undefined
      return c ? categoryPath(c, categories.byId) : 'Category'
    }
    const p = e.product_id ? index.byId.get(e.product_id) : undefined
    return p ? p.name : 'One product'
  }

  const bars: TimelineBar[] = (windowed.data?.data ?? [])
    .filter((e) => !e.archived_at)
    .sort((a, b) => a.starts_at.localeCompare(b.starts_at))
    .map((e) => ({
      id: e.id,
      label: e.name,
      sub: `${eventDiscount(e)}, ${target(e)}`,
      kind: e.kind,
      start: e.starts_at,
      end: e.ends_at,
      detail: (
        <>
          <span>
            {eventDiscount(e)} on {target(e)}
          </span>
          {e.name_bn ? <span lang="bn">{e.name_bn}</span> : null}
        </>
      ),
      onSelect: canEdit(e) ? () => setEditing(e) : undefined,
    }))

  const nowMs = now.getTime()
  const columns: Column<PriceEvent>[] = [
    {
      id: 'name',
      header: 'Event',
      accessor: (e) => e.name,
      sortable: true,
      cell: (e) => (
        <div className="flex min-w-[200px] items-start gap-2.5">
          <span aria-hidden="true" className="mt-1.5 h-2.5 w-2.5 shrink-0 rounded-[3px]" style={{ background: EVENT_KIND[e.kind].series }} />
          <div className="min-w-0">
            <span className="block font-medium text-fg">{e.name}</span>
            {e.name_bn ? <Bn className="block text-fg-muted">{e.name_bn}</Bn> : null}
          </div>
        </div>
      ),
    },
    { id: 'target', header: 'Applies to', accessor: (e) => target(e), sortable: true, cell: (e) => <span className="block min-w-[120px] text-fg-muted">{target(e)}</span> },
    ...(branchEvents.on || rows.some((e) => e.branch_ids?.length)
      ? [
          {
            id: 'branches',
            header: 'Branches',
            accessor: (e: PriceEvent) => branchesText(e),
            sortable: true,
            cell: (e: PriceEvent) => <span className={cn('block min-w-[120px] text-sm', e.branch_ids?.length ? 'text-fg' : 'text-fg-muted')}>{branchesText(e)}</span>,
          } satisfies Column<PriceEvent>,
        ]
      : []),
    {
      // kind (in words, next to its colour) and priority ride under the price change, so the table fits a laptop
      id: 'change',
      header: 'Price change',
      cell: (e) => (
        <span className="flex flex-col gap-0.5">
          <span className="whitespace-nowrap font-medium">{eventDiscount(e)}</span>
          <span className="whitespace-nowrap text-2xs text-fg-subtle">
            {EVENT_KIND[e.kind].label}, priority {e.priority}
          </span>
        </span>
      ),
    },
    {
      id: 'dates',
      header: 'Dates (Dhaka)',
      accessor: (e) => e.starts_at,
      sortable: true,
      cell: (e) => {
        const s = eventStatus(e, nowMs)
        const Icon = s.icon
        return (
          <span className="flex flex-col items-start gap-1">
            <span className="whitespace-nowrap text-sm">
              {formatDateTime(e.starts_at, 'date')} to {formatDateTime(new Date(new Date(e.ends_at).getTime() - 1), 'date')}
            </span>
            <Badge tone={s.tone} icon={<Icon aria-hidden="true" />}>
              {s.label}
            </Badge>
          </span>
        )
      },
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (e) =>
        canEdit(e) ? (
          <span onClick={(ev) => ev.stopPropagation()} onKeyDown={(ev) => ev.stopPropagation()}>
            <Menu
              align="end"
              width={180}
              items={[
                { id: 'edit', label: 'Edit', icon: <Pencil />, onSelect: () => setEditing(e) },
                { id: 'delete', label: 'Delete', icon: <Trash2 />, danger: true, onSelect: () => setDeleting(e) },
              ]}
              trigger={(p) => (
                <IconButton {...p} aria-label={`Actions for ${e.name}`} size="sm">
                  <MoreHorizontal />
                </IconButton>
              )}
            />
          </span>
        ) : null,
    },
  ]

  const windowLabel = `${formatDateTime(dhakaDayStart(from), 'date').replace(/^1 /, '')} to ${formatDateTime(new Date(dhakaDayStart(to).getTime() - 1), 'date').replace(/^\d+ /, '')}`

  return (
    <StockPage
      title="Price events"
      description="Festival, flash and season prices that overlay the regular price for a date range: Eid, Durga Puja, Pohela Boishakh, the winter sale."
      actions={
        <Gate allowed={canCreate} loading={perms.loading}>
          <Button variant="primary" icon={<Plus />} onClick={() => setEditing('new')}>
            New price event
          </Button>
        </Gate>
      }
    >
      <Card>
        <CardHeader
          title="Calendar"
          description={windowLabel}
          actions={
            <div className="flex items-center gap-1">
              <IconButton aria-label="Earlier" size="sm" variant="secondary" onClick={() => setOffset((o) => o - 3)}>
                <ChevronLeft />
              </IconButton>
              <Button size="sm" variant="ghost" onClick={() => setOffset(0)} disabled={offset === 0}>
                This month
              </Button>
              <IconButton aria-label="Later" size="sm" variant="secondary" onClick={() => setOffset((o) => o + 3)}>
                <ChevronRight />
              </IconButton>
            </div>
          }
        />
        <CardBody>
          {windowed.error ? (
            <ProblemNotice error={windowed.error} onRetry={() => void windowed.refetch()} />
          ) : windowed.isPending ? (
            <div className="flex flex-col gap-2">
              <Skeleton className="h-6 w-full" />
              {Array.from({ length: 5 }, (_, i) => (
                <Skeleton key={i} className="h-8 w-full" />
              ))}
            </div>
          ) : (
            <YearTimeline bars={bars} from={from} now={now} emptyHint="No price events in these 12 months." />
          )}
        </CardBody>
      </Card>

      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="font-display text-md font-medium text-fg">Every event</h2>
          <Segmented<'window' | 'all'>
            label="Which events"
            value={show}
            onChange={setShow}
            options={[
              { value: 'window', label: 'In the calendar window' },
              { value: 'all', label: 'All, including past' },
            ]}
          />
        </div>
        {error ? <ProblemNotice error={error} /> : null}
        <DataTable
          columns={columns}
          rows={loading ? undefined : rows}
          loading={loading}
          getRowId={(e) => e.id}
          onRowClick={
            canAll || canBranch
              ? (e) => {
                  if (canEdit(e)) setEditing(e)
                }
              : undefined
          }
          caption="Price events"
          empty={
            <EmptyState
              size="sm"
              title="No price events here"
              description="Plan Eid, Puja or Pohela Boishakh prices ahead: they switch on and off by themselves, and owlKEEPER quotes them in chat."
              action={
                <Gate allowed={canCreate} loading={perms.loading}>
                  <Button icon={<Plus />} onClick={() => setEditing('new')}>
                    New price event
                  </Button>
                </Gate>
              }
            />
          }
        />
      </div>

      {editing ? (
        <EventDialog
          key={editing === 'new' ? 'new' : editing.id}
          event={editing === 'new' ? undefined : editing}
          branchOnly={!canAll}
          onClose={() => setEditing(null)}
        />
      ) : null}
      <ConfirmDialog
        open={Boolean(deleting)}
        onClose={() => setDeleting(null)}
        title={`Delete ${deleting?.name ?? 'this event'}?`}
        description={
          deleting && eventStatus(deleting, nowMs).label === 'Live now'
            ? 'It is live now: prices go back to normal immediately.'
            : 'Prices on its dates go back to the regular price or the next event.'
        }
        confirmLabel="Delete event"
        tone="danger"
        onConfirm={async () => {
          if (deleting) await del.mutateAsync(deleting.id)
        }}
      />
    </StockPage>
  )
}
