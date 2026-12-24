import type { ReactNode } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { Card, CardBody, CardHeader, Field, IconButton, Input, Money, Select, Switch, TagInput, Textarea, Button, cn } from '@owletly/ui'
import type { Category, OffSeasonBehavior, Product, ProductType, Tracking } from '@owletly/sdk/modules/stock'
import { OFF_SEASON, PRODUCT_TYPE, TRACKING, taxField } from '../lib/labels'
import { SEASON_PRESETS, formatOffSeason, formatSeason, monthsUntilSeason, normalizeMonths, monthLong } from '../lib/season'
import { normalizeCode, variantMatrix, type ProductDraft } from '../lib/productDraft'
import { dhakaMonth } from '../lib/dates'
import { categoryPath } from '../lib/queries'
import { SeasonRing } from './SeasonRing'
import { MoneyInput } from '../../../lib/MoneyInput'
import { WORKSPACE_PRICES } from '../lib/permissions'

export interface ProductFormProps {
  draft: ProductDraft
  onChange: (patch: Partial<ProductDraft>) => void
  /** Field errors by API field name (client checks and problem+json `errors`). */
  errors: Record<string, string | undefined>
  mode: 'create' | 'edit'
  product?: Product
  categories: Category[]
  /** The product's currency, or the workspace's for a new product (BUG-1024: the inputs said ৳ for every workspace). */
  currency: string
  /** The workspace's country: its regime names the tax field (BUG-1067: every workspace read "VAT … Mushak 6.3"). */
  country?: string
  disabled?: boolean
  /**
   * The workspace's prices are not the caller's (B7 review fix: a branch manager, or a member narrowed to branches):
   * the list price, the category and the season are read-only, everything else stays editable.
   */
  pricesLocked?: boolean
}

function FormCard({ title, description, children, aside }: { title: ReactNode; description?: ReactNode; children: ReactNode; aside?: ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={aside} />
      <CardBody className="flex flex-col gap-4">{children}</CardBody>
    </Card>
  )
}

export function ProductForm({ draft, onChange, errors, mode, product, categories, currency, country, disabled, pricesLocked }: ProductFormProps) {
  const nowMonth = dhakaMonth(new Date())
  const tax = taxField(country)
  const catById = new Map(categories.map((c) => [c.id, c]))
  const months = normalizeMonths(draft.active_months)
  const inSeasonNow = months.includes(nowMonth)
  const until = monthsUntilSeason(months, nowMonth)
  const matrix = variantMatrix(draft.sizes, draft.colours)
  const isVariant = Boolean(product?.parent_id)
  const margin =
    product && product.list_price_minor > 0 && product.cost_minor > 0 ? Math.round(((product.list_price_minor - product.cost_minor) / product.list_price_minor) * 100) : null

  return (
    <fieldset disabled={disabled} className="flex min-w-0 flex-col gap-5">
      <legend className="sr-only">Product details</legend>
      <FormCard title="Basics" description="How the product appears to your team, to shoppers and to your AI agent in owlKEEPER.">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" required error={errors.name}>
            <Input value={draft.name} onChange={(e) => onChange({ name: e.target.value })} placeholder="Winter Hoodie" autoComplete="off" />
          </Field>
          <Field label="Bangla name" help="Shown to Bengali-speaking shoppers in chat and checkout." error={errors.name_bn}>
            <Input
              lang="bn"
              value={draft.name_bn}
              onChange={(e) => onChange({ name_bn: e.target.value })}
              placeholder="শীতের হুডি"
              className="text-[14px]"
              autoComplete="off"
            />
          </Field>
        </div>
        <Field label="Description" error={errors.description}>
          <Textarea rows={3} value={draft.description} onChange={(e) => onChange({ description: e.target.value })} placeholder="Fabric, fit, care. owlKEEPER uses this to answer questions." />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <Field label="SKU" required error={errors.sku} help={mode === 'create' ? 'Variants get SKUs derived from this.' : undefined}>
            <Input value={draft.sku} onChange={(e) => onChange({ sku: e.target.value.toUpperCase() })} className="font-mono" placeholder="DT-HOOD-001" autoComplete="off" spellCheck={false} />
          </Field>
          <Field label="Category" error={errors.category_id} help={pricesLocked ? 'Category promotions follow it, so it is set with the prices.' : undefined}>
            <Select
              disabled={pricesLocked}
              value={draft.category_id}
              onChange={(e) => onChange({ category_id: e.target.value })}
              options={[
                { value: '', label: 'No category' },
                ...categories.filter((c) => !c.archived_at || c.id === draft.category_id).map((c) => ({ value: c.id, label: categoryPath(c, catById) })),
              ]}
            />
          </Field>
          <Field label="Type" error={errors.type} help={PRODUCT_TYPE[draft.type].hint}>
            <Select
              value={draft.type}
              onChange={(e) => onChange({ type: e.target.value as ProductType })}
              options={(['stockable', 'consumable', 'service'] as const).map((t) => ({ value: t, label: PRODUCT_TYPE[t].label }))}
            />
          </Field>
          <Field label="Unit" error={errors.uom}>
            <Input value={draft.uom} onChange={(e) => onChange({ uom: e.target.value })} placeholder="pcs" />
          </Field>
          <Field label="Barcode" error={errors.barcode} help="EAN-13 or your own label code.">
            <Input value={draft.barcode} onChange={(e) => onChange({ barcode: e.target.value })} className="font-mono" inputMode="numeric" autoComplete="off" />
          </Field>
          <Field label="Tracking" error={errors.tracking} help={draft.tracking !== 'none' ? 'Needs lots and serials turned on for the workspace.' : undefined}>
            <Select value={draft.tracking} onChange={(e) => onChange({ tracking: e.target.value as Tracking })} options={(['none', 'lot', 'serial'] as const).map((t) => ({ value: t, label: TRACKING[t] }))} />
          </Field>
        </div>
      </FormCard>

      <FormCard title="Price" description={pricesLocked ? WORKSPACE_PRICES : 'The regular price. Seasons and price events adjust it automatically.'}>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="List price" required error={errors.list_price_minor}>
            <MoneyInput
              currency={currency}
              value={draft.list_price}
              onChange={(e) => onChange({ list_price: e.target.value })}
              placeholder="1,450"
              disabled={pricesLocked}
            />
          </Field>
          <Field label={tax.label} error={errors.tax_rate_bp} help={tax.help}>
            <Input inputMode="decimal" value={draft.tax_percent} onChange={(e) => onChange({ tax_percent: e.target.value })} trailing="%" />
          </Field>
          {mode === 'create' ? (
            <Field label="Opening cost" error={errors.cost_minor} help="Purchase receipts keep the average cost up to date afterwards.">
              <MoneyInput currency={currency} value={draft.cost} onChange={(e) => onChange({ cost: e.target.value })} placeholder="900" />
            </Field>
          ) : product ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-sm font-medium text-fg">Average cost</span>
              <span className="flex h-8.5 items-center gap-2 text-sm">
                <Money minor={product.cost_minor} currency={product.currency} fraction="auto" className="text-fg" />
                {margin !== null ? <span className="text-xs text-fg-subtle">{margin}% margin at list price</span> : null}
              </span>
              <span className="text-xs text-fg-subtle">Updated by purchase receipts (moving average).</span>
            </div>
          ) : null}
        </div>
      </FormCard>

      <FormCard
        title="Season"
        description="Sell some things only part of the year: winter wear, monsoon raincoats, the wedding season."
        aside={
          <Switch
            checked={draft.is_seasonal}
            onCheckedChange={(v) => onChange({ is_seasonal: v, active_months: v && months.length === 0 ? [11, 12, 1, 2] : draft.active_months })}
            aria-label="Sold by season"
            tone="product"
            disabled={disabled || pricesLocked}
          />
        }
      >
        {!draft.is_seasonal ? (
          <p className="text-sm text-fg-muted">Sold all year at the list price. Turn this on to pick the months it is in season.</p>
        ) : (
          <div className="grid gap-6 md:grid-cols-[auto_minmax(0,1fr)] md:items-start">
            <div className="flex flex-col items-center gap-2">
              <SeasonRing value={months} onChange={(m) => onChange({ active_months: m })} nowMonth={nowMonth} disabled={disabled || pricesLocked} size={232} aria-describedby="season-help" />
              <p id="season-help" className="max-w-[232px] text-center text-xs text-fg-subtle">
                Click or drag across months. Arrow keys and Space work too.
              </p>
            </div>
            <fieldset disabled={pricesLocked} className="flex min-w-0 flex-col gap-4">
              <legend className="sr-only">Season rules</legend>
              <div className="rounded-lg border border-line bg-surface-2/50 p-3.5">
                <p className="text-sm text-fg">
                  {months.length === 0 ? (
                    'No months picked yet.'
                  ) : months.length === 12 ? (
                    'In season every month.'
                  ) : (
                    <>
                      In season <strong className="font-semibold">{formatSeason(months)}</strong>, off season {formatOffSeason(months)}.
                    </>
                  )}
                </p>
                <p className="mt-1 text-xs text-fg-muted">
                  {months.length === 0
                    ? ''
                    : inSeasonNow
                      ? `In season now (${monthLong(nowMonth)}).`
                      : until !== null
                        ? `Off season now. The season starts in ${until} ${until === 1 ? 'month' : 'months'}.`
                        : ''}{' '}
                  Months follow Dhaka time.
                </p>
                {errors.active_months ? (
                  <p role="alert" className="mt-1.5 text-xs font-medium text-down">
                    {errors.active_months}
                  </p>
                ) : null}
              </div>
              <div className="flex flex-wrap gap-1.5" role="group" aria-label="Season presets">
                {SEASON_PRESETS.map((p) => {
                  const on = p.months.length === months.length && p.months.every((m) => months.includes(m))
                  return (
                    <button
                      key={p.id}
                      type="button"
                      aria-pressed={on}
                      onClick={() => onChange({ active_months: normalizeMonths(p.months) })}
                      className={cn(
                        'rounded-full border px-2.5 py-1 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]',
                        on ? 'border-[var(--stock-ink)] bg-product-soft font-medium text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
                      )}
                    >
                      {p.label}
                    </button>
                  )
                })}
              </div>
              <fieldset className="flex flex-col gap-2">
                <legend className="mb-1.5 text-sm font-medium text-fg">Off season</legend>
                {(['off_season_price', 'pre_order', 'hide'] as OffSeasonBehavior[]).map((b) => (
                  <label
                    key={b}
                    className={cn(
                      'flex cursor-pointer items-start gap-3 rounded-lg border px-3 py-2.5 transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-[var(--stock-ink)]',
                      draft.off_season_behavior === b ? 'border-[var(--stock-ink)] bg-product-soft' : 'border-line hover:border-line-strong',
                    )}
                  >
                    <input
                      type="radio"
                      name="off_season_behavior"
                      value={b}
                      checked={draft.off_season_behavior === b}
                      onChange={() => onChange({ off_season_behavior: b })}
                      className="mt-0.5 size-4 accent-[var(--stock-ink)]"
                    />
                    <span className="min-w-0">
                      <span className="block text-sm font-medium text-fg">{OFF_SEASON[b].label}</span>
                      <span className="block text-xs text-fg-muted">{OFF_SEASON[b].hint}</span>
                    </span>
                  </label>
                ))}
              </fieldset>
              {draft.off_season_behavior === 'off_season_price' ? (
                <Field label="Off-season price" error={errors.off_season_price_minor} help="Leave empty to keep selling at the list price.">
                  <MoneyInput currency={currency} value={draft.off_season_price} onChange={(e) => onChange({ off_season_price: e.target.value })} placeholder="1,290" className="max-w-48" />
                </Field>
              ) : null}
            </fieldset>
          </div>
        )}
      </FormCard>

      <FormCard title="Live codes and photos" description="Shoppers comment a code (A12) during a Facebook Live or in chat to order. Codes are unique in the workspace.">
        <Field label="Live codes" error={errors.codes}>
          <TagInput
            value={draft.codes}
            onChange={(next) => onChange({ codes: [...new Set(next.map((v) => normalizeCode(String(v))).filter(Boolean))] })}
            placeholder="A12, then Enter"
          />
        </Field>
        <Field label="Photo links" error={errors.images} help="https:// links or paths on your shop's site. The first photo is the cover.">
          <TagInput value={draft.images} onChange={(next) => onChange({ images: next.map(String) })} placeholder="https://…/hoodie.jpg" />
        </Field>
      </FormCard>

      {isVariant ? (
        <FormCard title="Variant attributes" description="What makes this variant different from the others.">
          <AttributeRows value={draft.attributes} onChange={(attributes) => onChange({ attributes })} disabled={disabled} />
        </FormCard>
      ) : null}

      {mode === 'create' ? (
        <FormCard title="Sizes and colours" description="Each combination becomes a variant with its own SKU, live code and stock. Leave empty for a single product.">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Sizes">
              <TagInput value={draft.sizes} onChange={(next) => onChange({ sizes: next.map(String) })} placeholder="S, M, L, XL" />
            </Field>
            <Field label="Colours">
              <TagInput value={draft.colours} onChange={(next) => onChange({ colours: next.map(String) })} placeholder="Black, Navy" />
            </Field>
          </div>
          {matrix.length ? (
            <div className="rounded-lg border border-line bg-surface-2/50 p-3 text-sm">
              <p className="font-medium text-fg">Creates {matrix.length} variants</p>
              <p className="mt-1 text-fg-muted">{matrix.map((v) => Object.values(v.attributes).join(' / ')).join(', ')}</p>
            </div>
          ) : null}
        </FormCard>
      ) : null}
    </fieldset>
  )
}

/** Key / value rows (size, color, fabric). */
export function AttributeRows({ value, onChange, disabled }: { value: Array<[string, string]>; onChange: (v: Array<[string, string]>) => void; disabled?: boolean }) {
  const rows = value.length ? value : ([['size', '']] as Array<[string, string]>)
  return (
    <div className="flex flex-col gap-2">
      {rows.map(([k, v], i) => (
        <div key={i} className="flex items-center gap-2">
          <Input aria-label={`Attribute ${i + 1} name`} value={k} onChange={(e) => onChange(rows.map((r, j) => (j === i ? [e.target.value, r[1]] : r)))} placeholder="size" className="w-32" />
          <Input aria-label={`Attribute ${i + 1} value`} value={v} onChange={(e) => onChange(rows.map((r, j) => (j === i ? [r[0], e.target.value] : r)))} placeholder="M" className="flex-1" />
          <IconButton aria-label={`Remove attribute ${k || i + 1}`} size="sm" disabled={disabled} onClick={() => onChange(rows.filter((_, j) => j !== i))}>
            <Trash2 />
          </IconButton>
        </div>
      ))}
      <div>
        <Button size="sm" variant="ghost" icon={<Plus />} disabled={disabled} onClick={() => onChange([...rows, ['', '']])}>
          Add attribute
        </Button>
      </div>
    </div>
  )
}
