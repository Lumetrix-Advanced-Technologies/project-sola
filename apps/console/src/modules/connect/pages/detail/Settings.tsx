import { useState, type FormEvent } from 'react'
import { MapPin, Trash2 } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { can, connect, type CatalogSource, type ChannelLocation, type Connection, type SettingsPatch, type SyncToggles } from '@owletly/sdk/modules/connect'
import { stock } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, Field, IconButton, Input, Select, Skeleton, Switch, cn, useToast, useToastClearance } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf } from '../../lib/platforms'
import { fieldError, ProblemNotice } from '../../lib/problem'
import { usePutConnection } from '../../lib/queries'
import { settingError } from '../../components/ConnectDialog'
import type { DetailProps } from './types'

const SYNC_ROWS: { key: keyof SyncToggles; label: string; help: string; cap: string[] }[] = [
  { key: 'orders', label: 'Import orders', help: 'New and changed orders come into Sales, with the channel’s prices and tax.', cap: ['orders.read'] },
  { key: 'inventory', label: 'Push stock', help: 'Owletly sets the quantity on every linked listing: available minus the buffer.', cap: ['inventory.write'] },
  { key: 'catalog', label: 'Sync the catalog', help: 'Read listings to link them, and publish your products.', cap: ['catalog.read', 'catalog.write'] },
  { key: 'payouts', label: 'Read payouts', help: 'Payouts are recorded and booked to your bank once the channel marks them paid.', cap: ['payouts.read'] },
  { key: 'fulfillment', label: 'Send tracking back', help: 'When your courier ships an order, its carrier and tracking number go to the channel.', cap: ['fulfillment.write'] },
]

interface FormState {
  version: number
  display_name: string
  catalog_source: CatalogSource
  create_missing_products: boolean
  sync: SyncToggles
  default_buffer: string
  auto_pause: 'default' | 'on' | 'off'
  warehouse_id: string
  /** Channel location id → owletly warehouse id ("" or absent = not mapped). */
  location_map: Record<string, string>
  /** NEW-37: the one unmapped location that gets the stock no mapped location shows ("" = none). */
  default_location_id: string
  /** NEW-20: book the default courier for merchant-shipped, already-paid orders (off by default). */
  auto_courier_booking: boolean
  /** NEW-10: withhold products' safety buffers from this channel ("default" = marketplaces on, own stores off). */
  withhold: 'default' | 'on' | 'off'
  /** NEW-32 (sourcing): suppliers whose orders are placed automatically on the owner's own account. */
  auto_order_suppliers: string[]
  platform: Record<string, string>
}

function fromConnection(c: Connection): FormState {
  const s = c.settings
  return {
    version: c.version,
    display_name: c.display_name,
    catalog_source: s.catalog_source,
    create_missing_products: s.create_missing_products,
    sync: { ...s.sync },
    default_buffer: String(s.default_buffer ?? 0),
    auto_pause: s.auto_pause_on_oversell === undefined ? 'default' : s.auto_pause_on_oversell ? 'on' : 'off',
    warehouse_id: s.warehouse_id ?? '',
    location_map: { ...(s.location_map ?? {}) },
    default_location_id: s.default_location_id ?? '',
    auto_courier_booking: Boolean(s.auto_courier_booking),
    withhold: s.withhold_safety_buffer === undefined ? 'default' : s.withhold_safety_buffer ? 'on' : 'off',
    auto_order_suppliers: [...(s.auto_order_suppliers ?? [])],
    platform: { ...(s.platform ?? {}) },
  }
}

/** Marketplaces (Daraz, Amazon) withhold safety buffers by default: they are slower and cancelling there costs ratings. */
export const WITHHOLD_DEFAULT_PLATFORMS = new Set(['daraz', 'amazon'])

/** The location map the API takes: trimmed ids, mapped rows only (it replaces the whole map). */
export function cleanLocationMap(m: Record<string, string>): Record<string, string> {
  return Object.fromEntries(
    Object.entries(m)
      .map(([k, v]) => [k.trim(), v] as const)
      .filter(([k, v]) => k && v),
  )
}

/** Same mapping, whatever the key order. */
export function sameMap(a: Record<string, string>, b: Record<string, string>): boolean {
  const ka = Object.keys(a)
  return ka.length === Object.keys(b).length && ka.every((k) => a[k] === b[k])
}

/**
 * What owletly does with one channel location (connect sync.go): with no location mapped, it sets stock only at the
 * shop's primary location, from "Stock from"; once any location is mapped, it sets stock only at mapped locations,
 * each from its own warehouse, and leaves the others as they are on the channel. Exported for tests.
 */
export function locationNote(loc: Pick<ChannelLocation, 'external_id' | 'primary' | 'active'>, map: Record<string, string>, stockFrom: string, channel: string): string {
  const mapped = Boolean(map[loc.external_id])
  const anyMapped = Object.values(map).some(Boolean)
  if (mapped) return loc.active ? 'Owletly sets its stock from this warehouse.' : `Owletly sets its stock from this warehouse, but the location is inactive on ${channel}.`
  if (!anyMapped && loc.primary) return `Owletly sets its stock from ${stockFrom} while no location is mapped.`
  return `Owletly leaves its stock as it is on ${channel}.`
}

/** The PATCH body: only what changed (exported for tests). */
export function settingsPatch(c: Connection, f: FormState, specs: { key: string; list?: boolean }[] = []): SettingsPatch {
  const s = c.settings
  const p: SettingsPatch = { version: c.version }
  if (f.display_name.trim() !== c.display_name) p.display_name = f.display_name.trim()
  if (f.catalog_source !== s.catalog_source) p.catalog_source = f.catalog_source
  if (f.create_missing_products !== s.create_missing_products) p.create_missing_products = f.create_missing_products
  if ((Object.keys(f.sync) as (keyof SyncToggles)[]).some((k) => f.sync[k] !== s.sync[k])) p.sync = f.sync
  const buf = Number(f.default_buffer)
  if (buf !== s.default_buffer) p.default_buffer = buf
  const was = s.auto_pause_on_oversell === undefined ? 'default' : s.auto_pause_on_oversell ? 'on' : 'off'
  if (f.auto_pause !== was) {
    if (f.auto_pause === 'default') p.clear_auto_pause_on_oversell = true
    else p.auto_pause_on_oversell = f.auto_pause === 'on'
  }
  if (f.warehouse_id !== (s.warehouse_id ?? '')) {
    if (f.warehouse_id) p.warehouse_id = f.warehouse_id
    else p.clear_warehouse = true
  }
  const map = cleanLocationMap(f.location_map)
  if (!sameMap(map, s.location_map ?? {})) p.location_map = map
  if (f.default_location_id !== (s.default_location_id ?? '')) p.default_location_id = f.default_location_id // "" clears it
  if (f.auto_courier_booking !== Boolean(s.auto_courier_booking)) p.auto_courier_booking = f.auto_courier_booking
  const withheld = s.withhold_safety_buffer === undefined ? 'default' : s.withhold_safety_buffer ? 'on' : 'off'
  if (f.withhold !== withheld) {
    if (f.withhold === 'default') p.clear_withhold_safety_buffer = true
    else p.withhold_safety_buffer = f.withhold === 'on'
  }
  const suppliers = [...new Set(f.auto_order_suppliers.map((x) => x.trim()).filter(Boolean))]
  const before = s.auto_order_suppliers ?? []
  if (suppliers.length !== before.length || suppliers.some((x, i) => x !== before[i])) p.auto_order_suppliers = suppliers
  const plat: Record<string, string> = {}
  for (const spec of specs) {
    const before = s.platform?.[spec.key] ?? ''
    let after = (f.platform[spec.key] ?? '').trim()
    if (spec.list) after = after.split(',').map((x) => x.trim()).filter(Boolean).join(',')
    if (after !== before) plat[spec.key] = after // "" removes it
  }
  if (Object.keys(plat).length) p.platform = plat
  return p
}

/** Connection settings (kb/architecture/modules/connect.md §3.1), saved with optimistic locking. */
export default function SettingsTab({ connection: c, platform, canManage }: DetailProps) {
  const [form, setForm] = useState<FormState>(() => fromConnection(c))
  // the connection changed on the server (another tab, a save): start again from it
  if (form.version !== c.version) setForm(fromConnection(c))
  const put = usePutConnection()
  const { toast } = useToast()
  const name = infoOf(c.platform).short
  const specs = platform?.settings ?? []
  const warehouses = useOwletlyQuery(['connect', 'warehouses'], (cl, { signal }) => stock.listWarehouses(cl, undefined, { signal }), { staleTime: 5 * 60_000 })
  const save = useOwletlyMutation((cl, patch: SettingsPatch) => connect.updateConnection(cl, c.id, patch), {
    onSuccess: (conn) => {
      put(conn)
      toast({ tone: 'ok', title: 'Settings saved', description: 'They apply from the next sync.' })
    },
  })

  const patch = settingsPatch(c, form, specs)
  const dirty = Object.keys(patch).length > 1
  // the "Settings saved" toast stays above this bar (sticky while dirty), so it never covers a second save (BUG-0734)
  const saveBar = useToastClearance()
  const bufErr = !/^\d+$/.test(form.default_buffer.trim()) ? 'A whole number of units, 0 or more.' : null
  const specErrs = Object.fromEntries(specs.map((s) => [s.key, settingError(s, form.platform[s.key] ?? '')]))
  const invalid = Boolean(bufErr) || Object.values(specErrs).some(Boolean) || !form.display_name.trim()
  const ro = !canManage
  const set = <K extends keyof FormState>(k: K, v: FormState[K]) => setForm((f) => ({ ...f, [k]: v }))
  const catalogCaps = can(c, 'catalog.read') || can(c, 'catalog.write')
  const syncRows = SYNC_ROWS.filter((r) => r.cap.some((cap) => c.capabilities.includes(cap as never)))
  const whOptions = (warehouses.data?.data ?? []).filter((w) => !w.archived_at).map((w) => ({ value: w.id, label: `${w.name} (${w.code})` }))
  const stockFrom = form.warehouse_id ? (whOptions.find((w) => w.value === form.warehouse_id)?.label ?? 'the chosen warehouse') : 'every warehouse'

  function submit(e: FormEvent) {
    e.preventDefault()
    if (invalid || !dirty || ro) return
    save.mutate(patch)
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-6">
      <fieldset disabled={ro} className="contents">
        <Card>
          <CardHeader title="Name" />
          <CardBody>
            <Field label="Name in Owletly" required error={!form.display_name.trim() ? 'Give the channel a name.' : fieldError(save.error, 'display_name')} className="max-w-md">
              <Input value={form.display_name} onChange={(e) => set('display_name', e.target.value)} maxLength={80} />
            </Field>
          </CardBody>
        </Card>

        {syncRows.length ? (
          <Card>
            <CardHeader title="What syncs" description="Switch a stream off to stop it without disconnecting. Only what this platform can do is listed." />
            <CardBody className="flex flex-col divide-y divide-line">
              {syncRows.map((r) => (
                <div key={r.key} className="flex items-start justify-between gap-4 py-3 first:pt-0 last:pb-0">
                  <div className="min-w-0">
                    <p id={`sync-${r.key}`} className="text-sm font-medium text-fg">
                      {r.label}
                    </p>
                    <p id={`sync-${r.key}-h`} className="text-sm text-fg-muted">
                      {r.help}
                    </p>
                  </div>
                  <Switch
                    checked={form.sync[r.key]}
                    onCheckedChange={(v) => set('sync', { ...form.sync, [r.key]: v })}
                    aria-label={r.label}
                    aria-describedby={`sync-${r.key}-h`}
                    disabled={ro}
                  />
                </div>
              ))}
            </CardBody>
          </Card>
        ) : null}

        {can(c, 'orders.read') ? (
          <Card>
            <CardHeader title="Orders" />
            <CardBody>
              <div className="flex items-start justify-between gap-4">
                <div className="min-w-0">
                  <p className="text-sm font-medium text-fg">Book the courier automatically</p>
                  <p id="auto-courier-h" className="text-sm text-fg-muted">
                    When a paid {name} order that you ship yourself arrives, Owletly books your default courier for it. Off by default, so no courier is booked, or
                    charged, without you. Orders {name} ships itself are never booked.
                  </p>
                </div>
                <Switch
                  checked={form.auto_courier_booking}
                  onCheckedChange={(v) => set('auto_courier_booking', v)}
                  aria-label="Book the courier automatically"
                  aria-describedby="auto-courier-h"
                  disabled={ro}
                />
              </div>
            </CardBody>
          </Card>
        ) : null}

        {can(c, 'sourcing') ? (
          <TrustedSuppliers value={form.auto_order_suppliers} onChange={(v) => set('auto_order_suppliers', v)} readOnly={ro} error={fieldError(save.error, 'auto_order_suppliers')} />
        ) : null}

        {catalogCaps ? (
          <Card>
            <CardHeader title="Catalog" description="Who decides what is listed, at what price and with which photos." />
            <CardBody className="flex flex-col gap-3">
              <fieldset className="grid gap-2 sm:grid-cols-2">
                <legend className="sr-only">Catalog led by</legend>
                {(
                  [
                    { id: 'owletly', title: 'Owletly leads (recommended)', text: `You publish products from Owletly; edits in Owletly update ${name}.` },
                    { id: 'channel', title: `${name} leads`, text: `Owletly reads ${name}’s listings and links them to your products. Publishing from Owletly is off.` },
                  ] as const
                ).map((o) => (
                  <label
                    key={o.id}
                    className={cn(
                      'flex cursor-pointer gap-2.5 rounded-lg border p-3 text-sm has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-focus',
                      form.catalog_source === o.id ? 'border-accent bg-accent-soft' : 'border-line hover:border-line-strong',
                      ro && 'cursor-not-allowed opacity-70',
                    )}
                  >
                    <input type="radio" name="catalog_source" checked={form.catalog_source === o.id} onChange={() => set('catalog_source', o.id)} className="mt-1 accent-[var(--color-accent-fill)]" />
                    <span>
                      <span className="block font-medium text-fg">{o.title}</span>
                      <span className="text-fg-muted">{o.text}</span>
                    </span>
                  </label>
                ))}
              </fieldset>
              {form.catalog_source === 'channel' ? (
                <Checkbox
                  label={`Create Owletly products for ${name} listings that match nothing`}
                  description="Otherwise unmatched listings wait for you under Listings."
                  checked={form.create_missing_products}
                  onChange={(e) => set('create_missing_products', e.target.checked)}
                />
              ) : null}
              <p className="text-xs text-fg-subtle">Stock is always led by Owletly: one pool, pushed to every channel.</p>
            </CardBody>
          </Card>
        ) : null}

        {can(c, 'inventory.write') ? (
          <Card>
            <CardHeader title="Stock" description="What Owletly shows on this channel: available stock minus the buffer, never below zero." />
            <CardBody className="grid gap-4 md:grid-cols-2">
              <Field label="Units held back from every listing" help="A listing’s own buffer overrides this." error={bufErr ?? fieldError(save.error, 'default_buffer')}>
                <Input value={form.default_buffer} onChange={(e) => set('default_buffer', e.target.value)} inputMode="numeric" className="max-w-32" />
              </Field>
              <Field label="When a channel order oversells" help="Pausing sets every listing of that product to 0 on every channel until you resume it." error={fieldError(save.error, 'auto_pause_on_oversell')}>
                <Select
                  value={form.auto_pause}
                  onChange={(e) => set('auto_pause', e.target.value as FormState['auto_pause'])}
                  options={[
                    { value: 'default', label: 'Workspace default (pause everywhere)' },
                    { value: 'on', label: 'Pause the product everywhere' },
                    { value: 'off', label: 'Only alert me' },
                  ]}
                />
              </Field>
              <Field label="Stock from" help="The warehouse whose stock this channel sells." error={fieldError(save.error, 'warehouse_id')}>
                <Select value={form.warehouse_id} onChange={(e) => set('warehouse_id', e.target.value)} options={[{ value: '', label: 'Every warehouse' }, ...whOptions]} />
              </Field>
              <Field
                label="Last units"
                help="A product’s safety buffer holds its last units back from slower channels, so two channels never sell the same last unit. Set the buffer on each product’s Channels panel."
                error={fieldError(save.error, 'withhold_safety_buffer')}
              >
                <Select
                  value={form.withhold}
                  onChange={(e) => set('withhold', e.target.value as FormState['withhold'])}
                  options={[
                    { value: 'default', label: `Default (${WITHHOLD_DEFAULT_PLATFORMS.has(c.platform) ? 'held back on marketplaces' : 'shown on your own store'})` },
                    { value: 'on', label: 'Hold the last units back here' },
                    { value: 'off', label: 'Show the last units here' },
                  ]}
                />
              </Field>
            </CardBody>
            <LocationMapping
              connection={c}
              map={form.location_map}
              onChange={(m) => set('location_map', m)}
              warehouses={whOptions}
              stockFrom={stockFrom}
              readOnly={ro}
              error={fieldError(save.error, 'location_map')}
              defaultLocation={form.default_location_id}
              onDefaultLocation={(v) => set('default_location_id', v)}
              defaultError={fieldError(save.error, 'default_location_id')}
            />
          </Card>
        ) : null}

        {specs.length ? (
          <Card>
            <CardHeader title={`${name} settings`} description={`Passed to ${name} on every call. Leave one empty to use ${name}’s default.`} />
            <CardBody className="grid gap-4 md:grid-cols-2">
              {specs.map((s) => (
                <Field key={s.key} label={s.label} help={s.description} error={specErrs[s.key] ?? fieldError(save.error, `platform.${s.key}`, `settings.platform.${s.key}`)}>
                  {s.enum ? (
                    <Select
                      value={form.platform[s.key] ?? ''}
                      onChange={(e) => set('platform', { ...form.platform, [s.key]: e.target.value })}
                      options={[{ value: '', label: 'Default' }, ...s.enum.map((x) => ({ value: x, label: x }))]}
                    />
                  ) : (
                    <Input value={form.platform[s.key] ?? ''} onChange={(e) => set('platform', { ...form.platform, [s.key]: e.target.value })} placeholder={s.list ? 'Comma-separated' : undefined} spellCheck={false} />
                  )}
                </Field>
              ))}
            </CardBody>
          </Card>
        ) : null}
      </fieldset>

      {save.isError ? <ProblemNotice error={save.error} title="Settings were not saved" /> : null}
      <div ref={saveBar} className={cn('z-10 -mx-1 flex flex-wrap items-center justify-end gap-2 px-1 py-3', dirty && 'sticky bottom-0 border-t border-line bg-bg/90 backdrop-blur')}>
        {dirty ? <span className="mr-auto text-sm text-fg-muted" aria-live="polite">Unsaved changes</span> : null}
        <Button variant="ghost" disabled={!dirty || save.isPending} onClick={() => setForm(fromConnection(c))}>
          Discard
        </Button>
        <Button type="submit" variant="primary" disabled={ro || !dirty || invalid} loading={save.isPending} title={ro ? NO_PERMISSION : undefined}>
          Save changes
        </Button>
      </div>
    </form>
  )
}

/**
 * Which owletly warehouse each of the channel's stock locations sells from, picked from the locations the channel
 * itself reports (`GET /connections/{id}/locations`: Shopify; other platforms keep no stock per location). Saved
 * mappings for locations the channel no longer lists can be removed.
 */
function LocationMapping({
  connection: c,
  map,
  onChange,
  warehouses,
  stockFrom,
  readOnly,
  error,
  defaultLocation,
  onDefaultLocation,
  defaultError,
}: {
  connection: Connection
  map: Record<string, string>
  onChange: (m: Record<string, string>) => void
  warehouses: { value: string; label: string }[]
  stockFrom: string
  readOnly: boolean
  error?: string
  defaultLocation: string
  onDefaultLocation: (id: string) => void
  defaultError?: string
}) {
  const name = infoOf(c.platform).short
  const q = useOwletlyQuery(['connect', 'locations', c.id], (cl, { signal }) => connect.locations(cl, c.id, { signal }), {
    staleTime: 60_000,
    retry: false,
    enabled: c.status !== 'disconnected',
  })
  const saved = Object.keys(map).filter((k) => map[k])
  const listed = new Set((q.data?.data ?? []).map((l) => l.external_id))
  const orphans = q.isSuccess ? saved.filter((k) => !listed.has(k)) : q.isError ? saved : []
  // nothing to show for platforms without locations, unless old mappings are left to clean up
  if (q.isSuccess && !q.data.supported && orphans.length === 0) return null
  const set = (id: string, warehouse: string) => {
    const next = { ...map }
    if (warehouse) next[id] = warehouse
    else delete next[id]
    onChange(next)
  }
  const optionsFor = (value: string) => [
    { value: '', label: 'Not mapped' },
    ...warehouses,
    ...(value && !warehouses.some((w) => w.value === value) ? [{ value, label: 'An archived or deleted warehouse' }] : []),
  ]
  const anyMapped = saved.length > 0

  return (
    <CardBody className="flex flex-col gap-3 border-t border-line">
      <div>
        <p className="text-sm font-medium text-fg">{name} locations</p>
        <p className="text-sm text-fg-muted">
          {q.data && !q.data.supported
            ? `${name} keeps no stock per location, so these saved mappings are not used. Remove them.`
            : anyMapped
              ? `Owletly sets stock at the locations you map, each from its own warehouse.${defaultLocation ? '' : ` Unmapped locations are left as they are on ${name}.`}`
              : `Right now Owletly sets stock only at ${name}’s primary location, from ${stockFrom}. Map a location to a warehouse to sell each location’s own stock.`}
          {anyMapped && defaultLocation ? ' One unmapped location sells the rest (below).' : ''}
        </p>
      </div>
      {q.isPending ? (
        <div className="flex flex-col gap-2" aria-busy="true" aria-label={`Loading ${name} locations`}>
          <Skeleton className="h-14 rounded-lg" />
          <Skeleton className="h-14 rounded-lg" />
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} title={`${name}’s locations could not be read`} compact onRetry={() => void q.refetch()} />
      ) : q.data.supported && q.data.data.length === 0 ? (
        <p className="text-sm text-fg-subtle">{name} reported no locations.</p>
      ) : q.data.supported ? (
        <ul className="flex flex-col divide-y divide-line rounded-lg border border-line">
          {q.data.data.map((l) => {
            const value = map[l.external_id] ?? ''
            const selectId = `loc-${l.external_id}`
            return (
              <li key={l.external_id} className="flex flex-col gap-2 px-3 py-2.5 sm:flex-row sm:items-center sm:gap-4">
                <div className="min-w-0 flex-1">
                  <p className="flex flex-wrap items-center gap-1.5 text-sm font-medium text-fg">
                    <MapPin className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
                    <label htmlFor={selectId}>{l.name}</label>
                    {l.primary ? <Badge tone="info">Primary</Badge> : null}
                    {!l.active ? <Badge>Inactive</Badge> : null}
                    {l.active && !l.fulfills_online_orders ? <Badge>Not for online orders</Badge> : null}
                  </p>
                  <p className="text-xs text-fg-subtle">
                    {[l.city, l.country].filter(Boolean).join(', ')}
                    {l.city || l.country ? ' · ' : ''}
                    {locationNote(l, map, stockFrom, name)}
                  </p>
                </div>
                <Select id={selectId} value={value} onChange={(e) => set(l.external_id, e.target.value)} options={optionsFor(value)} disabled={readOnly} className="sm:w-64" />
              </li>
            )
          })}
        </ul>
      ) : null}
      {q.data?.supported && anyMapped && q.data.data.some((l) => !map[l.external_id]) ? (
        <Field
          label="Unmapped locations"
          help={`One unmapped location can sell the stock no mapped location shows. Owletly never puts the same quantity at two locations, because ${name} would add them up and oversell.`}
          error={defaultError}
          className="max-w-md"
        >
          <Select
            value={defaultLocation}
            onChange={(e) => onDefaultLocation(e.target.value)}
            disabled={readOnly}
            options={[
              { value: '', label: `Leave them as they are on ${name}` },
              ...q.data.data.filter((l) => !map[l.external_id]).map((l) => ({ value: l.external_id, label: `${l.name} gets the rest` })),
              ...(defaultLocation && map[defaultLocation] ? [{ value: defaultLocation, label: 'A location that is now mapped' }] : []),
            ]}
          />
        </Field>
      ) : null}
      {orphans.length ? (
        <div className="flex flex-col gap-1.5">
          <p className="text-xs text-fg-subtle">
            {q.isError ? 'Saved mappings:' : `Saved mappings for locations ${name} no longer lists:`}
          </p>
          <ul className="flex flex-col gap-1.5">
            {orphans.map((k) => (
              <li key={k} className="flex items-center gap-2 text-sm">
                <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted" title={k}>
                  {k}
                </span>
                <span className="truncate text-fg-muted">{warehouses.find((w) => w.value === map[k])?.label ?? 'An archived or deleted warehouse'}</span>
                <IconButton aria-label={`Remove the mapping of ${k}`} size="sm" variant="ghost" disabled={readOnly} onClick={() => set(k, '')}>
                  <Trash2 />
                </IconButton>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {error ? (
        <p role="alert" className="text-sm text-down">
          {error}
        </p>
      ) : null}
    </CardBody>
  )
}

/**
 * NEW-32 (P2m): suppliers the owner trusts enough to order from automatically. The order is placed on the owner's own
 * AliExpress account and paid there by the owner: Owletly never pays a supplier (D-587).
 */
function TrustedSuppliers({ value, onChange, readOnly, error }: { value: string[]; onChange: (v: string[]) => void; readOnly: boolean; error?: string }) {
  const [draft, setDraft] = useState('')
  const add = () => {
    const v = draft.trim()
    if (!v || value.includes(v)) return setDraft('')
    onChange([...value, v])
    setDraft('')
  }
  return (
    <Card>
      <CardHeader
        title="Trusted suppliers"
        description="Orders for these suppliers are placed without asking you first, on your own AliExpress account. You still pay them there yourself: Owletly never pays a supplier for you."
      />
      <CardBody className="flex flex-col gap-3">
        {value.length ? (
          <ul className="flex flex-wrap gap-2" aria-label="Trusted suppliers">
            {value.map((s) => (
              <li key={s} className="flex items-center gap-1 rounded-full border border-line bg-surface-2 py-0.5 pl-3 pr-1 text-sm text-fg">
                {s}
                <IconButton aria-label={`Stop ordering from ${s} automatically`} size="sm" variant="ghost" disabled={readOnly} onClick={() => onChange(value.filter((x) => x !== s))}>
                  <Trash2 />
                </IconButton>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-fg-muted">None yet: every supplier order waits for your go under Supplier orders.</p>
        )}
        <div className="flex max-w-md items-end gap-2">
          <Field label="Add a supplier" help="As it appears on the product’s supplier attribute." error={error} className="flex-1">
            <Input
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  add()
                }
              }}
              maxLength={120}
              disabled={readOnly}
            />
          </Field>
          <Button variant="secondary" onClick={add} disabled={readOnly || !draft.trim()}>
            Add
          </Button>
        </div>
      </CardBody>
    </Card>
  )
}
