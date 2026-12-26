import { useMemo, useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ExternalLink, FileClock, RotateCcw, Save } from 'lucide-react'
import { ops, opsKeys, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, Field, Input, PageContainer, PageHeader, TabList, Tabs, buttonClass, cn, formatMoney } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../../components/QueryState'
import { useCan } from '../../lib/access'
import {
  annualFreeMonths,
  applyDrafts,
  bundleListPrice,
  catalogCurrencies,
  catalogPatch,
  everythingPrice,
  nextCatalog,
  parseCatalogSetting,
  priceChanges,
  priceInput,
  priceKey,
  validateCatalog,
  type CatalogSettings,
  type PriceChange,
  type PriceDrafts,
  type PriceRef,
} from '../../lib/catalog'
import { PUBLISHED_PRICING, type PublishedPricing } from '../../lib/publicPricing'
import { parsePricingSetting } from '../../lib/pricingV2'
import { ApprovalDialog, ApprovalStatusCard, type SaveMode } from './ApprovalParts'
import { PricingV2Editor } from './PricingV2Editor'

const PRICING_DOC = '/kb/product/pricing.md'
const money = (minor: number | undefined, currency: string) => (minor === undefined ? '—' : formatMoney(minor, { currency, fraction: 'auto' }))

/**
 * ops → Pricing. Two tabs over billing's global settings:
 *
 * - **Plans and tokens** (default; ADR-0027, founders D-1121 and D-1124 of 2026-12-11): the `pricing` setting, pricing
 *   v2: each product's tiers, the token packs, the bundles of plans and the metered actions' tokens (PricingV2Editor).
 *   owletly.com/pricing shows these, from a released snapshot (the card there says how far behind it is).
 * - **Module prices** (v1, ADR-0026 §5; founders B-10, NEW-7, P2-05, P2-14): the `catalog` setting, the legacy per-module
 *   prices, superseded by plans and tokens (v2.2, approved by the founders); workspaces that pay per module renew at them (N-06).
 *
 * Operators edit the proposed prices per currency and record the founders' approval; every save is an audited PATCH of
 * one setting with the operator's reason (and the layer version read, so two operators never overwrite each other).
 * `published` is the snapshot this release of the site was built from (tests pass their own).
 */
export function PricingPage({ published = PUBLISHED_PRICING }: { published?: PublishedPricing | null } = {}) {
  const q = useOwletlyQuery(opsKeys.settings('billing', null), (c, { signal }) => ops.getSettings(c, 'billing', null, { signal }))
  const catalog = useMemo(() => parseCatalogSetting(q.data?.effective), [q.data])
  const pricing = useMemo(() => parsePricingSetting(q.data?.effective), [q.data])
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') === 'modules' ? 'modules' : 'tokens'

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Pricing"
        description="What Owletly sells: each product’s Free start, Pay as you go and plans, the token packs and what each metered action costs, per currency with tax included. Prices stay a proposal until you record the founders’ approval; each catalogue says whether it is approved."
        actions={
          <div className="flex flex-wrap gap-2">
            <Link to={PRICING_DOC} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              <FileClock aria-hidden="true" />
              Price research
            </Link>
            <a href="https://owletly.com/pricing/" target="_blank" rel="noreferrer" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              <ExternalLink aria-hidden="true" />
              Public pricing page
            </a>
          </div>
        }
      />
      <Tabs value={tab} onValueChange={(v) => setParams(v === 'modules' ? { tab: 'modules' } : {}, { replace: true })} className="mb-6">
        <TabList
          aria-label="Pricing"
          items={[
            { value: 'tokens', label: 'Plans and tokens' },
            { value: 'modules', label: 'Module prices (v1)' },
          ]}
        />
      </Tabs>
      {q.isPending ? (
        <PageSkeleton tiles={3} />
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : tab === 'tokens' ? (
        pricing ? (
          <PricingV2Editor key={q.data.global_meta?.version ?? 0} view={q.data} pricing={pricing} published={published} />
        ) : (
          <Card>
            <CardBody>
              <p className="text-sm text-fg-muted">
                Pricing v2 is not configured: billing’s <code>pricing</code> setting has no products or actions, so no tiers, packs or token prices are offered.{' '}
                <Link to="/modules/billing?tab=settings" className="underline">
                  Billing settings
                </Link>
              </p>
            </CardBody>
          </Card>
        )
      ) : !catalog ? (
        <Card>
          <CardBody>
            <p className="text-sm text-fg-muted">
              Per-module billing is not configured: billing’s <code>catalog</code> setting has no modules, so only the plan ladder is sold.{' '}
              <Link to="/modules/billing?tab=settings" className="underline">
                Billing settings
              </Link>
            </p>
          </CardBody>
        </Card>
      ) : (
        <CatalogEditor key={q.data.global_meta?.version ?? 0} view={q.data} catalog={catalog} />
      )}
    </PageContainer>
  )
}

function CatalogEditor({ view, catalog }: { view: SettingsView; catalog: CatalogSettings }) {
  const can = useCan()
  const canWrite = can('ops.settings.write')
  const [drafts, setDrafts] = useState<PriceDrafts>({})
  const [saving, setSaving] = useState<null | 'prices' | 'approve' | 'proposal'>(null)
  const currencies = catalogCurrencies(catalog)
  const edited = useMemo(() => applyDrafts(catalog, drafts), [catalog, drafts])
  const errors = useMemo(() => validateCatalog(edited, drafts), [edited, drafts])
  const changes = useMemo(() => priceChanges(catalog, edited), [catalog, edited])
  const invalid = Object.keys(errors).some((k) => k !== 'status')

  const setDraft = (ref: PriceRef, text: string) =>
    setDrafts((d) => {
      const key = priceKey(ref)
      const current = ref.kind === 'module' ? catalog.modules.find((m) => m.code === ref.code)?.prices?.[ref.currency] : catalog.bundles.find((b) => b.code === ref.code)?.prices[ref.currency]
      const next = { ...d }
      if (text === priceInput(current, ref.currency)) delete next[key]
      else next[key] = text
      return next
    })

  return (
    <div className="flex flex-col gap-8">
      <p className="max-w-3xl text-sm text-fg-muted">
        The per-module prices of 2026-12-07 (v1): the legacy catalogue, superseded by plans and tokens (v2.2, approved by the founders). Workspaces that pay
        per module keep renewing at them; the public pricing page no longer shows them.
      </p>
      <StatusCard catalog={catalog} canWrite={canWrite} onApprove={() => setSaving('approve')} onProposal={() => setSaving('proposal')} />

      <section aria-labelledby="prices-h" className="flex flex-col gap-3">
        <SectionTitle id="prices-h" description="Monthly list prices, tax included (P2-05). A yearly selection costs annual_months months. Free modules cost nothing; coming-soon modules are listed but not sold.">
          Modules
        </SectionTitle>
        <PriceTable
          currencies={currencies}
          rows={catalog.modules.map((m) => ({
            kind: 'module' as const,
            code: m.code,
            name: m.name,
            meta: (
              <>
                <Badge tone={m.kind === 'core' ? 'accent' : m.kind === 'free' ? 'info' : 'neutral'}>{m.kind === 'core' ? 'Always included' : m.kind === 'free' ? 'Free, optional' : 'Paid'}</Badge>
                {m.availability === 'coming_soon' ? <Badge tone="degraded">Coming soon</Badge> : null}
                {m.requires?.length ? <span className="text-xs text-fg-subtle">needs {m.requires.join(', ')}</span> : null}
              </>
            ),
            prices: m.prices ?? {},
            fixed: m.kind === 'free',
          }))}
          drafts={drafts}
          errors={errors}
          canWrite={canWrite}
          onDraft={setDraft}
        />
      </section>

      <section aria-labelledby="bundles-h" className="flex flex-col gap-3">
        <SectionTitle id="bundles-h" description="A bundle’s price replaces its modules’ prices when a selection has them all; the largest saving wins. A bundle costs more than nothing and at most its modules’ sum.">
          Bundles
        </SectionTitle>
        <PriceTable
          currencies={currencies}
          rows={edited.bundles.map((b) => ({
            kind: 'bundle' as const,
            code: b.code,
            name: b.name,
            meta: <span className="text-xs text-fg-subtle">{b.modules.join(' + ')}</span>,
            prices: catalog.bundles.find((x) => x.code === b.code)?.prices ?? {},
            hint: (cur: string) => {
              const list = bundleListPrice(edited, b, cur)
              const p = b.prices[cur]
              return p !== undefined && list > 0 ? `of ${money(list, cur)}, saves ${Math.round(((list - p) / list) * 100)} %` : undefined
            },
          }))}
          drafts={drafts}
          errors={errors}
          canWrite={canWrite}
          onDraft={setDraft}
        />
      </section>

      <section aria-labelledby="terms-h" className="flex flex-col gap-3">
        <SectionTitle id="terms-h" description="Changed in billing settings (audited). The pilot stays free while charging is off: CF-24 waits for a live Bangladeshi billing rail, real tax invoices and the legal pages.">
          Terms
        </SectionTitle>
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <Fact label="Yearly" value={`${catalog.annual_months} months (${annualFreeMonths(catalog.annual_months)} free)`} />
          <Fact label="Plan ladder on sale" value={catalog.offer_legacy_plans ? 'Yes, for old plan endpoints' : 'No, modules only'} />
          <Fact label="Pilot (Q-7)" value={catalog.pilot.charging ? `${catalog.pilot.discount_bps / 100} % off for ${catalog.pilot.months} months` : `Free (charging off), ${catalog.pilot.months} months`} />
          <Fact label="Everything, per month" value={currencies.map((c) => money(everythingPrice(edited, c).total, c)).join(' · ')} />
        </div>
        <Link to="/modules/billing?tab=settings" className={cn(buttonClass({ variant: 'link', size: 'sm' }), 'self-start')}>
          Billing settings
        </Link>
      </section>

      <AuditTrail
        title="Catalogue history"
        filter={{ resource: 'platform.module_settings', resource_id: 'billing:global' }}
        match={(e) => JSON.stringify(e.after ?? '').includes('"catalog"')}
      />

      {changes.length > 0 || invalid ? (
        <div className="sticky bottom-0 z-10 -mx-4 flex flex-wrap items-center justify-between gap-3 border-t border-line bg-surface/95 px-4 py-3 backdrop-blur sm:mx-0 sm:rounded-lg sm:border">
          <p className="text-sm text-fg" aria-live="polite">
            {invalid ? 'Fix the marked prices to save.' : `${changes.length} ${changes.length === 1 ? 'price' : 'prices'} changed, not saved.`}
            {catalog.status === 'approved' && changes.length ? <span className="text-fg-muted"> Saving makes the catalogue a proposal again unless you record the founders’ approval.</span> : null}
          </p>
          <div className="flex gap-2">
            <Button variant="ghost" size="sm" icon={<RotateCcw />} onClick={() => setDrafts({})}>
              Discard
            </Button>
            <Button size="sm" icon={<Save />} disabled={invalid || !canWrite} onClick={() => setSaving('prices')}>
              Save prices…
            </Button>
          </div>
        </div>
      ) : null}

      <SaveDialog
        mode={saving}
        view={view}
        before={catalog}
        edited={edited}
        changes={changes}
        onClose={() => setSaving(null)}
        onSaved={() => {
          setDrafts({})
          setSaving(null)
        }}
      />
    </div>
  )
}

function Fact({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border border-line bg-surface px-4 py-3">
      <p className="text-xs text-fg-subtle">{label}</p>
      <p className="mt-0.5 text-sm font-medium text-fg">{value}</p>
    </div>
  )
}

function StatusCard({ catalog, canWrite, onApprove, onProposal }: { catalog: CatalogSettings; canWrite: boolean; onApprove: () => void; onProposal: () => void }) {
  const approved = catalog.status === 'approved'
  return (
    <ApprovalStatusCard
      approved={approved}
      by={catalog.approved_by}
      on={catalog.approved_on}
      pendingBadge="Legacy (v1), not approved"
      text={
        approved
          ? 'The founders approved these v1 prices: the console quotes them without the “proposed” mark. owletly.com/pricing shows plans and tokens, not these.'
          : 'Engineering’s v1 prices (P2-14), never approved: the founders approved plans and tokens (v2.2) instead. The console marks them as subject to change (Owletly’s prices are the plans per product); owletly.com/pricing no longer shows them.'
      }
      note={catalog.note}
      canWrite={canWrite}
      onApprove={onApprove}
      onProposal={onProposal}
    />
  )
}

interface PriceRow {
  kind: PriceRef['kind']
  code: string
  name: string
  meta: ReactNode
  prices: Record<string, number>
  /** Free modules: no price to type. */
  fixed?: boolean
  hint?: (currency: string) => string | undefined
}

function PriceTable({
  currencies,
  rows,
  drafts,
  errors,
  canWrite,
  onDraft,
}: {
  currencies: string[]
  rows: PriceRow[]
  drafts: PriceDrafts
  errors: Record<string, string>
  canWrite: boolean
  onDraft: (ref: PriceRef, text: string) => void
}) {
  return (
    <div className="overflow-x-auto rounded-lg border border-line bg-surface">
      <table className="w-full min-w-[44rem] text-sm">
        <thead>
          <tr className="border-b border-line text-left text-xs text-fg-subtle">
            <th scope="col" className="px-4 py-2.5 font-medium">
              Name
            </th>
            {currencies.map((c) => (
              <th key={c} scope="col" className="px-3 py-2.5 font-medium">
                {c} a month
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.code} className="border-b border-line align-top last:border-0">
              <th scope="row" className="px-4 py-3 text-left font-normal">
                <span className="block font-medium text-fg">{r.name}</span>
                <span className="mt-1 flex flex-wrap items-center gap-1.5">
                  <code className="text-2xs text-fg-subtle">{r.code}</code>
                  {r.meta}
                </span>
              </th>
              {currencies.map((cur) => {
                const ref: PriceRef = { kind: r.kind, code: r.code, currency: cur }
                const key = priceKey(ref)
                const dirty = key in drafts
                const value = dirty ? drafts[key]! : priceInput(r.prices[cur], cur)
                const err = errors[key]
                if (r.fixed)
                  return (
                    <td key={cur} className="px-3 py-3 text-fg-muted">
                      Free
                    </td>
                  )
                return (
                  <td key={cur} className="px-3 py-2">
                    <Field error={err} help={!err ? r.hint?.(cur) : undefined} className="min-w-[8rem]">
                      <Input
                        size="sm"
                        inputMode="decimal"
                        aria-label={`${r.name} in ${cur} a month`}
                        value={value}
                        disabled={!canWrite}
                        className={cn(dirty && !err && 'border-accent')}
                        onChange={(e) => onDraft(ref, e.target.value)}
                      />
                    </Field>
                  </td>
                )
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function SaveDialog({
  mode,
  view,
  before,
  edited,
  changes,
  onClose,
  onSaved,
}: {
  mode: SaveMode
  view: SettingsView
  before: CatalogSettings
  edited: CatalogSettings
  changes: PriceChange[]
  onClose: () => void
  onSaved: () => void
}) {
  return (
    <ApprovalDialog
      mode={mode}
      view={view}
      approved={before.status === 'approved'}
      title={mode === 'approve' ? 'Record the founders’ approval' : mode === 'proposal' ? 'Mark the catalogue as a proposal again?' : 'Save the new prices?'}
      // BUG-0985: since N-06 owletly.com/pricing shows plans and tokens (v2.2), never these v1 prices, so neither text may say
      // the public page shows them, marks them as proposed or stops being indexed; the v1 status only moves the console's mark
      description={
        mode === 'proposal'
          ? 'The console marks these v1 prices as subject to change again. owletly.com/pricing shows plans and tokens, not these, so it does not change. Nothing a workspace already pays changes.'
          : 'Saved v1 prices apply to new module selections and to renewals of workspaces that pay per module. owletly.com/pricing shows plans and tokens, not these. Audited with your reason.'
      }
      confirmLabel={mode === 'approve' ? 'Record approval' : mode === 'proposal' ? 'Mark as proposal' : 'Save prices'}
      values={(approval) =>
        catalogPatch(mode === 'proposal' ? { ...before, status: 'proposal' as const, approved_by: '', approved_on: '' } : nextCatalog(before, mode === 'approve' ? before : edited, approval))
      }
      savedTitle={mode === 'proposal' ? 'Catalogue is a proposal again' : 'Prices saved'}
      changes={
        <ul className="max-h-60 overflow-y-auto rounded-md border border-line text-sm" aria-label="Price changes">
          {changes.map((c) => (
            <li key={priceKey(c)} className="flex flex-wrap justify-between gap-2 border-b border-line px-3 py-2 last:border-0">
              <span className="text-fg">
                {c.name} <span className="text-fg-subtle">({c.currency})</span>
              </span>
              <span className="tabular-nums text-fg-muted">
                {money(c.from, c.currency)} → <span className="font-medium text-fg">{money(c.to, c.currency)}</span>
              </span>
            </li>
          ))}
        </ul>
      }
      approveAgain="The founders approved these new prices (otherwise the catalogue becomes a proposal again)."
      approveNow="The founders approved these prices: record it with this save."
      noteHelp="Shown with the catalogue, e.g. where the decision is recorded."
      notePlaceholder="Founders’ price list of …"
      onClose={onClose}
      onSaved={onSaved}
    />
  )
}
