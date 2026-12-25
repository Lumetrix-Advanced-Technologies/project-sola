import { useEffect, useMemo, useState } from 'react'
import { Link, useBlocker, useNavigate, useParams, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ArchiveRestore, ChevronRight, Plus, Save, TriangleAlert, Undo2 } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Product, type ProductDetail } from '@owletly/sdk/modules/stock'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  Checkbox,
  ConfirmDialog,
  DataTable,
  DateTime,
  Dialog,
  Field,
  Input,
  KeyValue,
  Money,
  Skeleton,
  SkeletonText,
  TabList,
  TabPanel,
  Tabs,
  TagInput,
  useToast,
  useToastClearance,
  type Column,
} from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { ProductChannels } from '../components/channels/ProductChannels'
import { CONNECT_STYLE } from '../../connect/components/bits'
import { Bn, CodeChips, Gate, ProductThumb } from '../components/bits'
import { AttributeRows, ProductForm } from '../components/ProductForm'
import { PricePreview, eventsForProduct } from '../components/PricePreview'
import { BranchPricesCard } from '../components/BranchPricesCard'
import { StockBar, StockLegend } from '../components/meters'
import { ProblemNotice, fieldError, isNotFound } from '../lib/problem'
import { PERM, useCatalogPricing, usePermissions } from '../lib/permissions'
import { useCategories, attributeText } from '../lib/queries'
import { LOW_STOCK_DEFAULT, totalsOf, useWorkspaceCountry } from '../lib/hooks'
import { PRODUCT_TYPE } from '../lib/labels'
import { formatQty } from '../lib/qty'
import { dhakaDate, monthStart } from '../lib/dates'
import { draftFromProduct, draftToInput, draftToPatch, emptyDraft, normalizeCode, patchHasChanges, propagatingChange, validateDraft, type ProductDraft } from '../lib/productDraft'
import { MoneyInput } from '../../../lib/MoneyInput'
import { amountExample, parseAmount } from '../../../lib/money'
import { useMoneyCurrency } from '../../../lib/useCurrency'

const SERVER_FIELDS = [
  'name',
  'name_bn',
  'description',
  'sku',
  'category_id',
  'type',
  'uom',
  'barcode',
  'tracking',
  'list_price_minor',
  'cost_minor',
  'tax_rate_bp',
  'codes',
  'images',
  'active_months',
  'off_season_price_minor',
  'off_season_behavior',
  'attributes',
]

function serverErrors(err: unknown): Record<string, string | undefined> {
  const out: Record<string, string | undefined> = {}
  for (const f of SERVER_FIELDS) out[f] = fieldError(err, f)
  if (err instanceof ProblemError) {
    if (err.is('sku_taken')) out.sku = 'Another product already uses this SKU.'
    if (err.is('code_taken')) out.codes = 'Another product already uses one of these codes.'
    if (err.is('barcode_taken')) out.barcode = 'Another product already uses this barcode.'
  }
  return out
}

/** Leave-page guard while the form has unsaved edits. */
function useUnsavedGuard(dirty: boolean) {
  const blocker = useBlocker(({ currentLocation, nextLocation }) => dirty && currentLocation.pathname !== nextLocation.pathname)
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
    }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])
  return blocker
}

function StockCard({ product }: { product: ProductDetail }) {
  const t = totalsOf(product.stock)
  const levels = product.stock ?? []
  const max = Math.max(1, ...levels.map((l) => Number(l.on_hand)))
  if (product.type === 'service')
    return (
      <Card>
        <CardHeader title="Stock" />
        <CardBody>
          <p className="text-sm text-fg-muted">Services hold no stock.</p>
        </CardBody>
      </Card>
    )
  return (
    <Card>
      <CardHeader
        title="Stock"
        description={product.variant_count ? `Summed over ${product.variant_count} variants.` : undefined}
        actions={
          <Link to={`/stock/inventory?q=${encodeURIComponent(product.sku)}`} className="text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
            Inventory
          </Link>
        }
      />
      <CardBody className="flex flex-col gap-4">
        <div className="grid grid-cols-3 gap-2 text-center">
          {[
            ['Available', t.available],
            ['Reserved', t.reserved],
            ['Incoming', t.incoming],
          ].map(([label, v]) => (
            <div key={label as string} className="rounded-md bg-surface-2/60 px-2 py-2">
              <div className="text-lg font-semibold tabular-nums text-fg">{formatQty(v as number)}</div>
              <div className="text-2xs text-fg-subtle">{label}</div>
            </div>
          ))}
        </div>
        {levels.length === 0 ? (
          <p className="text-sm text-fg-muted">No stock yet. Receive a purchase order or add a receipt on Moves.</p>
        ) : (
          <ul className="flex flex-col gap-3">
            {levels.map((l) => {
              const low = Number(l.available) < LOW_STOCK_DEFAULT
              return (
                <li key={l.warehouse_id} className="flex flex-col gap-1.5">
                  <div className="flex items-baseline justify-between gap-2 text-sm">
                    <span className="font-medium text-fg">{l.warehouse_code}</span>
                    <span className="tabular-nums text-fg-muted">
                      <span className={low ? 'font-medium text-degraded' : 'text-fg'}>{formatQty(l.available)}</span> of {formatQty(l.on_hand)}
                      {Number(l.incoming) > 0 ? <span className="text-fg-subtle"> (+{formatQty(l.incoming)} coming)</span> : null}
                    </span>
                  </div>
                  <StockBar available={Number(l.available)} reserved={Number(l.reserved)} max={max} />
                </li>
              )
            })}
          </ul>
        )}
        {levels.length ? <StockLegend /> : null}
      </CardBody>
    </Card>
  )
}

function AddVariantDialog({ product, open, onClose }: { product: ProductDetail; open: boolean; onClose: () => void }) {
  const pricing = useCatalogPricing() // without it the variant takes the product's price (B7 review fix)
  const toast = useToast()
  const qc = useQueryClient()
  const [attrs, setAttrs] = useState<Array<[string, string]>>([
    ['size', ''],
    ['color', ''],
  ])
  const [sku, setSku] = useState('')
  const [codes, setCodes] = useState<string[]>([])
  const [price, setPrice] = useState('')
  // a variant is priced in its product's currency (BUG-1024: typed as taka whatever the product's)
  const priceMinor = parseAmount(price, product.currency)
  const priceInvalid = price.trim() !== '' && priceMinor === null
  const add = useOwletlyMutation(
    (c) => {
      const attributes: Record<string, string> = {}
      for (const [k, v] of attrs) if (k.trim() && v.trim()) attributes[k.trim().toLowerCase()] = v.trim()
      return stock.addVariant(c, product.id, {
        attributes,
        sku: sku.trim() || undefined,
        codes: codes.length ? codes : undefined,
        list_price_minor: pricing.allowed ? (priceMinor ?? undefined) : undefined,
      })
    },
    {
      onSuccess: (v) => {
        toast.toast({ title: 'Variant added', description: `${v.name} (${v.sku})`, tone: 'ok' })
        void qc.invalidateQueries({ queryKey: stockKeys.all })
        onClose()
      },
    },
  )
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Add a variant"
      description={`A new size or colour of ${product.name}. Anything you leave empty comes from the product.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={add.isPending} disabled={priceInvalid} onClick={() => add.mutate()}>
            Add variant
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (!priceInvalid) add.mutate()
        }}
      >
        {add.error ? <ProblemNotice error={add.error} compact handledFields={['attributes', 'sku', 'codes', 'list_price_minor']} /> : null}
        <Field label="Attributes" error={fieldError(add.error, 'attributes')}>
          <AttributeRows value={attrs} onChange={setAttrs} />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="SKU" help="Empty: derived from the product." error={fieldError(add.error, 'sku')}>
            <Input value={sku} onChange={(e) => setSku(e.target.value.toUpperCase())} className="font-mono" placeholder={`${product.sku}-…`} />
          </Field>
          <Field
            label="List price"
            help={pricing.allowed ? 'Empty: same as the product.' : 'Same as the product. An owner or admin sets catalogue prices.'}
            error={(priceInvalid ? `Enter an amount, ${amountExample(product.currency)}.` : undefined) ?? fieldError(add.error, 'list_price_minor')}
          >
            <MoneyInput currency={product.currency} value={pricing.allowed ? price : ''} onChange={(e) => setPrice(e.target.value)} disabled={!pricing.allowed} />
          </Field>
        </div>
        <Field label="Live codes" error={fieldError(add.error, 'codes')}>
          <TagInput value={codes} onChange={(n) => setCodes([...new Set(n.map((x) => normalizeCode(String(x))).filter(Boolean))])} placeholder={`${product.codes[0] ?? 'A12'}-M`} />
        </Field>
      </form>
    </Dialog>
  )
}

function VariantsCard({ product, canEdit, permsLoading }: { product: ProductDetail; canEdit: boolean; permsLoading: boolean }) {
  const navigate = useNavigate()
  const [adding, setAdding] = useState(false)
  if (product.parent_id) return null
  const columns: Column<Product>[] = [
    {
      id: 'variant',
      header: 'Variant',
      accessor: (v) => attributeText(v.attributes) || v.name,
      sortable: true,
      cell: (v) => (
        <Link to={`/stock/products/${v.id}`} onClick={(e) => e.stopPropagation()} className="font-medium text-fg hover:underline">
          {attributeText(v.attributes) || v.name}
        </Link>
      ),
    },
    { id: 'sku', header: 'SKU', accessor: (v) => v.sku, cell: (v) => <span className="font-mono text-xs text-fg-muted">{v.sku}</span>, hideOnMobile: true },
    { id: 'codes', header: 'Codes', cell: (v) => <CodeChips codes={v.codes} max={2} /> },
    { id: 'price', header: 'Price', align: 'right', accessor: (v) => v.list_price_minor, cell: (v) => <Money minor={v.list_price_minor} currency={v.currency} fraction="auto" /> },
    {
      id: 'available',
      header: 'Available',
      align: 'right',
      accessor: (v) => totalsOf(product.variant_stock?.[v.id]).available,
      sortable: true,
      cell: (v) => {
        const t = totalsOf(product.variant_stock?.[v.id])
        const low = t.available < LOW_STOCK_DEFAULT && v.type !== 'service'
        return (
          <span className={low ? 'inline-flex items-center gap-1 font-medium tabular-nums text-degraded' : 'tabular-nums'}>
            {low ? <TriangleAlert className="size-3.5" aria-label="Low stock" /> : null}
            {formatQty(t.available)}
          </span>
        )
      },
    },
  ]
  return (
    <Card>
      <CardHeader
        title="Variants"
        description={product.variants.length ? 'Sizes and colours hold their own stock and live codes.' : 'Add sizes or colours when this product comes in more than one.'}
        actions={
          <Gate allowed={canEdit} loading={permsLoading}>
            <Button size="sm" icon={<Plus />} onClick={() => setAdding(true)} disabled={Boolean(product.archived_at)}>
              Add variant
            </Button>
          </Gate>
        }
      />
      {product.variants.length ? (
        <div className="px-5 pb-5">
          <DataTable columns={columns} rows={product.variants} getRowId={(v) => v.id} onRowClick={(v) => navigate(`/stock/products/${v.id}`)} density="compact" caption="Variants" />
        </div>
      ) : null}
      {adding ? <AddVariantDialog product={product} open onClose={() => setAdding(false)} /> : null}
    </Card>
  )
}

function Editor({ product, mode }: { product?: ProductDetail; mode: 'create' | 'edit' }) {
  const navigate = useNavigate()
  const toast = useToast()
  const qc = useQueryClient()
  const perms = usePermissions()
  const canEdit = perms.can(PERM.product)
  // the list price, category and season are every branch's and online's (B7 review fix): a branch manager edits the rest
  const pricing = useCatalogPricing()
  const canCreate = canEdit && pricing.allowed // a new product's list price is required
  const categories = useCategories()
  // the product's currency; a new product's is the workspace's, the one the server gives it (BUG-0490, BUG-1024)
  const currency = useMoneyCurrency(product?.currency)
  const country = useWorkspaceCountry() // names the tax field (BUG-1067)
  const initial = useMemo(() => (product ? draftFromProduct(product) : emptyDraft()), [product])
  const [draft, setDraft] = useState<ProductDraft>(initial)
  const [showErrors, setShowErrors] = useState(false)
  const [applyToVariants, setApplyToVariants] = useState(true)
  const [confirmArchive, setConfirmArchive] = useState(false)
  const today = dhakaDate(new Date())
  const [previewDate, setPreviewDate] = useState(today)
  const [params, setParams] = useSearchParams()
  const tab = mode === 'edit' && params.get('tab') === 'channels' ? 'channels' : 'details'
  const setTab = (v: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (v === 'channels') n.set('tab', 'channels')
        else n.delete('tab')
        return n
      },
      { replace: true },
    )

  const patch = product ? draftToPatch(draft, product, applyToVariants) : null
  const dirty = mode === 'create' ? JSON.stringify(draft) !== JSON.stringify(initial) : Boolean(patch && patchHasChanges(patch))
  const clientErrors = validateDraft(draft, currency)
  const saveBarShown = canEdit && (dirty || mode === 'create') && !product?.archived_at
  const saveBar = useToastClearance(saveBarShown)

  const save = useOwletlyMutation<ProductDetail, void>(
    (c) => {
      if (mode === 'create') return stock.createProduct(c, draftToInput(draft, currency))
      return stock.updateProduct(c, product!.id, draftToPatch(draft, product!, applyToVariants))
    },
    {
      onSuccess: (saved) => {
        qc.setQueryData(stockKeys.product(saved.id), saved)
        void qc.invalidateQueries({ queryKey: ['stock', 'products'] })
        void qc.invalidateQueries({ queryKey: ['stock', 'catalog-index'] })
        void qc.invalidateQueries({ queryKey: ['stock', 'quote', saved.id] })
        if (mode === 'create') {
          toast.toast({ title: 'Product created', description: saved.variants.length ? `${saved.name} with ${saved.variants.length} variants` : saved.name, tone: 'ok' })
          navigate(`/stock/products/${saved.id}`, { replace: true })
        } else {
          toast.toast({ title: 'Changes saved', description: saved.name, tone: 'ok' })
        }
      },
    },
  )

  const archive = useOwletlyMutation((c) => stock.archiveProduct(c, product!.id), {
    onSuccess: () => {
      toast.toast({ title: 'Product archived', description: 'Its live codes are free to reuse. Restore it any time.', tone: 'neutral' })
      void qc.invalidateQueries({ queryKey: stockKeys.all })
    },
  })
  const restore = useOwletlyMutation((c) => stock.restoreProduct(c, product!.id), {
    onSuccess: () => {
      toast.toast({ title: 'Product restored', tone: 'ok' })
      void qc.invalidateQueries({ queryKey: stockKeys.all })
    },
  })

  // events touching this product over the coming year (for the overlay)
  const from = monthStart(new Date())
  const to = monthStart(new Date(), 12)
  const events = useOwletlyQuery(stockKeys.priceEvents({ from, to }), (c, { signal }) => stock.listPriceEvents(c, { from, to }, { signal }), {
    enabled: Boolean(product),
    staleTime: 60_000,
  })
  const applicable = useMemo(
    () => (product && events.data ? eventsForProduct(events.data.data, product, categories.byId).sort((a, b) => a.starts_at.localeCompare(b.starts_at)) : []),
    [product, events.data, categories.byId],
  )

  const blocker = useUnsavedGuard(dirty && !save.isPending && !save.isSuccess)

  const errs: Record<string, string | undefined> = { ...serverErrors(save.error), ...(showErrors ? clientErrors : {}) }
  const conflict = save.error instanceof ProblemError && save.error.is('version_conflict')

  function submit() {
    if (Object.keys(clientErrors).length) {
      setShowErrors(true)
      requestAnimationFrame(() => document.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus())
      return
    }
    save.mutate()
  }

  const template = product?.parent_id ? undefined : product
  const title = mode === 'create' ? 'New product' : (product?.name ?? '')

  return (
    <StockPage
      title={
        mode === 'create' ? (
          title
        ) : (
          <span className="flex items-center gap-3">
            <ProductThumb product={product!} size={44} />
            <span className="min-w-0">
              <span className="block truncate">{title}</span>
              {product?.name_bn ? <Bn className="block truncate font-sans text-base font-normal text-fg-muted">{product.name_bn}</Bn> : null}
            </span>
          </span>
        )
      }
      crumbs={
        <>
          <Link to="/stock/products" className="hover:text-fg">
            Products
          </Link>
          {product?.parent_id ? (
            <>
              <ChevronRight className="size-3.5" aria-hidden="true" />
              <Link to={`/stock/products/${product.parent_id}`} className="hover:text-fg">
                Product
              </Link>
            </>
          ) : null}
          <ChevronRight className="size-3.5" aria-hidden="true" />
          <span className="truncate text-fg-muted">{mode === 'create' ? 'New' : (product?.sku ?? '')}</span>
        </>
      }
      meta={
        product ? (
          <>
            <code className="rounded-xs bg-fg/6 px-1.5 py-0.5 font-mono text-xs text-fg-muted">{product.sku}</code>
            <CodeChips codes={product.codes} max={4} />
            <Badge>{PRODUCT_TYPE[product.type].label}</Badge>
            {product.parent_id ? <Badge tone="product">Variant</Badge> : product.variant_count ? <Badge>{product.variant_count} variants</Badge> : null}
            {product.archived_at ? (
              <Badge icon={<Archive aria-hidden="true" />}>
                Archived <DateTime value={product.archived_at} format="date" />
              </Badge>
            ) : null}
          </>
        ) : undefined
      }
      actions={
        product ? (
          product.archived_at ? (
            <Gate allowed={canEdit} loading={perms.loading}>
              <Button icon={<ArchiveRestore />} loading={restore.isPending} onClick={() => restore.mutate()}>
                Restore
              </Button>
            </Gate>
          ) : (
            <Gate allowed={canEdit} loading={perms.loading}>
              <Button variant="ghost" icon={<Archive />} onClick={() => setConfirmArchive(true)}>
                Archive
              </Button>
            </Gate>
          )
        ) : undefined
      }
    >
      {!canEdit && !perms.loading ? (
        <p className="rounded-lg border border-line bg-surface-2/60 px-4 py-2.5 text-sm text-fg-muted">You can view this product. Editing needs the product manager permission.</p>
      ) : mode === 'create' && !canCreate && !pricing.loading ? (
        <p className="rounded-lg border border-line bg-surface-2/60 px-4 py-2.5 text-sm text-fg-muted">A new product sets a price for every branch and the online shop, so an owner or admin adds it.</p>
      ) : null}
      {archive.error ? <ProblemNotice error={archive.error} /> : null}
      {restore.error ? <ProblemNotice error={restore.error} /> : null}

      <Tabs value={tab} onValueChange={setTab} className="flex flex-col gap-6">
        {product ? <TabList aria-label="Product" items={[{ value: 'details', label: 'Details' }, { value: 'channels', label: 'Channels' }]} className="-mt-2" /> : null}
        <TabPanel value="details" className="flex flex-col gap-6 outline-none">
          {product ? (
            <PricePreview product={product} events={applicable} eventsLoading={events.isPending} date={previewDate} onDateChange={setPreviewDate} dirty={dirty} />
          ) : null}

          <form
            noValidate
            onSubmit={(e) => {
              e.preventDefault()
              submit()
            }}
            className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_360px] xl:items-start"
          >
            <div className="flex min-w-0 flex-col gap-5">
              {save.error && !conflict ? <ProblemNotice error={save.error} handledFields={SERVER_FIELDS} /> : null}
              {conflict ? (
                <ProblemNotice
                  error={save.error}
                  title="Someone else saved this product while you were editing"
                  onRetry={() => {
                    void qc.invalidateQueries({ queryKey: stockKeys.product(product!.id) })
                  }}
                />
              ) : null}
              <ProductForm
                draft={draft}
                onChange={(p) => setDraft((d) => ({ ...d, ...p }))}
                errors={errs}
                mode={mode}
                product={product}
                categories={categories.list}
                currency={currency}
                country={country}
                disabled={!(mode === 'create' ? canCreate : canEdit) || Boolean(product?.archived_at)}
                pricesLocked={!pricing.allowed}
              />
              {template ? <VariantsCard product={template} canEdit={canEdit} permsLoading={perms.loading} /> : null}
            </div>
            <aside className="flex flex-col gap-5 xl:sticky xl:top-[calc(var(--topbar-h)+16px)]">
              {product ? <StockCard product={product} /> : null}
              {product ? <BranchPricesCard product={product} /> : null}
              {product ? (
                <Card>
                  <CardHeader title="Record" />
                  <CardBody>
                    <KeyValue
                      items={[
                        { label: 'Created', value: <DateTime value={product.created_at} /> },
                        { label: 'Last change', value: <DateTime value={product.updated_at} format="relative" /> },
                        { label: 'Version', value: product.version },
                        { label: 'Barcode', value: product.barcode, mono: true, copy: product.barcode ?? undefined },
                        { label: 'Product id', value: product.id.slice(0, 8), mono: true, copy: product.id },
                      ]}
                    />
                  </CardBody>
                </Card>
              ) : (
                <Card>
                  <CardHeader title="Before you save" />
                  <CardBody>
                    <ul className="list-disc space-y-1.5 pl-4 text-sm text-fg-muted">
                      <li>The SKU and live codes must be unique in the workspace.</li>
                      <li>Stock starts at zero. Receive a purchase order or record a receipt on Moves.</li>
                      <li>After saving you can preview the price on any day of the year.</li>
                    </ul>
                  </CardBody>
                </Card>
              )}
            </aside>

            {/* save bar: visible while there is something to save */}
            {saveBarShown ? (
              <div ref={saveBar} className="sticky bottom-0 z-20 -mx-4 border-t border-line bg-surface/95 px-4 py-3 backdrop-blur sm:-mx-6 sm:px-6 lg:-mx-8 lg:px-8 xl:col-span-2">
                <div className="flex flex-wrap items-center justify-end gap-3">
                  {patch && propagatingChange(patch) && product && product.variant_count > 0 ? (
                    <Checkbox
                      checked={applyToVariants}
                      onChange={(e) => setApplyToVariants(e.target.checked)}
                      label={`Apply to the ${product.variant_count} variants`}
                      description="Season, category and type changes, and the price for variants still on the old price."
                      className="mr-auto"
                    />
                  ) : (
                    <span className="mr-auto text-sm text-fg-muted">{mode === 'create' ? 'New product, not saved yet.' : 'Unsaved changes'}</span>
                  )}
                  {mode === 'edit' ? (
                    <Button variant="ghost" icon={<Undo2 />} onClick={() => setDraft(initial)} disabled={save.isPending}>
                      Discard
                    </Button>
                  ) : (
                    <Button variant="ghost" onClick={() => navigate('/stock/products')} disabled={save.isPending}>
                      Cancel
                    </Button>
                  )}
                  <Button type="submit" variant="primary" icon={<Save />} loading={save.isPending}>
                    {mode === 'create' ? 'Create product' : 'Save changes'}
                  </Button>
                </div>
              </div>
            ) : null}
          </form>
        </TabPanel>
        {product ? (
          <TabPanel value="channels" className="outline-none">
            {dirty ? (
              <p role="status" className="mb-4 rounded-lg border border-degraded/30 bg-degraded/8 px-4 py-2.5 text-sm text-fg-muted">
                You have unsaved changes in Details. Save them there first: channels and the listing writer use the saved product.
              </p>
            ) : null}
            <div style={CONNECT_STYLE}>
              <ProductChannels product={product} />
            </div>
          </TabPanel>
        ) : null}
      </Tabs>

      <ConfirmDialog
        open={confirmArchive}
        onClose={() => setConfirmArchive(false)}
        title={`Archive ${product?.name ?? 'this product'}?`}
        description={`It stops selling everywhere and frees its live codes${product?.codes.length ? ` (${product.codes.join(', ')})` : ''}. Stock and history stay. You can restore it later.`}
        confirmLabel="Archive product"
        tone="danger"
        onConfirm={async () => {
          await archive.mutateAsync()
        }}
      />
      <ConfirmDialog
        open={blocker.state === 'blocked'}
        onClose={() => blocker.reset?.()}
        title="Leave without saving?"
        description="Your changes to this product will be lost."
        confirmLabel="Leave page"
        cancelLabel="Keep editing"
        tone="danger"
        onConfirm={() => blocker.proceed?.()}
      />
    </StockPage>
  )
}

export function Component() {
  const { productId } = useParams()
  const product = useOwletlyQuery(stockKeys.product(productId ?? ''), (c, { signal }) => stock.getProduct(c, productId!, { signal }), { enabled: Boolean(productId) })

  if (!productId) return <Editor mode="create" />
  if (product.error)
    return (
      <StockPage title="Product" crumbs={<Link to="/stock/products">Products</Link>}>
        <ProblemNotice error={product.error} onRetry={isNotFound(product.error) ? undefined : () => void product.refetch()} />
        <Link to="/stock/products" className="self-start text-sm text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
          Back to products
        </Link>
      </StockPage>
    )
  if (product.isPending || !product.data)
    return (
      <StockPage title={<Skeleton className="h-8 w-64" />} crumbs={<Link to="/stock/products">Products</Link>}>
        <Card className="p-5">
          <SkeletonText lines={4} />
        </Card>
        <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_360px]">
          <Card className="p-5">
            <SkeletonText lines={8} />
          </Card>
          <Card className="p-5">
            <SkeletonText lines={5} />
          </Card>
        </div>
      </StockPage>
    )
  // remount the editor when the saved version changes, so the draft starts from the server copy
  return <Editor key={`${product.data.id}:${product.data.version}:${product.data.archived_at ?? ''}`} product={product.data} mode="edit" />
}
