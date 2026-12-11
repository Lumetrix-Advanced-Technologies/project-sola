import { useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, ExternalLink, FileClock, Globe, RotateCcw, Save, Tags } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, ConfirmDialog, DateTime, Field, Input, PageContainer, PageHeader, Textarea, Tooltip, buttonClass, cn, formatMoney, useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import {
  annualFreeMonths,
  applyDrafts,
  bundleListPrice,
  catalogCurrencies,
  catalogPatch,
  everythingPrice,
  isIsoDate,
  nextCatalog,
  parseCatalogSetting,
  priceChanges,
  priceInput,
  priceKey,
  validateCatalog,
  type Approval,
  type CatalogSettings,
  type PriceChange,
  type PriceDrafts,
  type PriceRef,
} from '../../lib/catalog'
import { PUBLISHED_PRICING, pricingDrift, type PublishedPricing } from '../../lib/publicPricing'

const PRICING_DOC = '/kb/product/pricing.md'
const SITE_RUNBOOK = '/kb/runbooks/web-hosting.md'
const money = (minor: number | undefined, currency: string) => (minor === undefined ? '—' : formatMoney(minor, { currency, fraction: 'auto' }))

/**
 * ops → Pricing: the module catalogue Owletly sells (per-module billing, ADR-0026 §5; founders B-10, NEW-7, P2-05,
 * P2-14). Operators edit the proposed prices per currency and record the founders' approval; every save is an audited
 * PATCH of billing's `catalog` setting with the operator's reason (and the layer version read, so two operators never
 * overwrite each other). The console configurator reads this catalogue live. The public pricing page (owletly.com/pricing)
 * does NOT: it is pre-rendered from a committed snapshot when the site is released, so the page shows that snapshot's
 * date and status and what the public page still shows differently (review 2; lib/publicPricing.ts). `published` is the
 * snapshot this release was built from (tests pass their own).
 */
export function PricingPage({ published = PUBLISHED_PRICING }: { published?: PublishedPricing | null } = {}) {
  const q = useOwletlyQuery(opsKeys.settings('billing', null), (c, { signal }) => ops.getSettings(c, 'billing', null, { signal }))
  const catalog = useMemo(() => parseCatalogSetting(q.data?.effective), [q.data])

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Pricing"
        description="The modules Owletly sells, their monthly prices per currency (tax included), the bundles and the pilot terms. Engineering’s prices stay a proposal until you record the founders’ approval."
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
      {q.isPending ? (
        <PageSkeleton tiles={3} />
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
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
        <CatalogEditor key={q.data.global_meta?.version ?? 0} view={q.data} catalog={catalog} published={published} />
      )}
    </PageContainer>
  )
}

function CatalogEditor({ view, catalog, published }: { view: SettingsView; catalog: CatalogSettings; published: PublishedPricing | null }) {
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
      <StatusCard catalog={catalog} canWrite={canWrite} onApprove={() => setSaving('approve')} onProposal={() => setSaving('proposal')} />
      <PublicPageCard catalog={catalog} published={published} />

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
    <Card>
      <CardBody className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex min-w-0 flex-col gap-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <Tags className="size-4 text-fg-subtle" aria-hidden="true" />
            {approved ? (
              <Badge tone="ok" icon={<BadgeCheck />}>
                Approved by the founders
              </Badge>
            ) : (
              <Badge tone="degraded">Proposal, not approved</Badge>
            )}
            {approved ? (
              <span className="text-sm text-fg-muted">
                {catalog.approved_by}, {catalog.approved_on}
              </span>
            ) : null}
          </div>
          <p className="max-w-3xl text-sm text-fg-muted">
            {approved
              ? 'These are the founders’ prices: the console quotes them without the “proposed” mark. owletly.com/pricing shows them as final, and is indexed, only from the site release whose snapshot carries the approval (below).'
              : 'Engineering’s proposal (P2-14: premium, attracts buyers, does not undersell). The console marks these prices as proposed, and owletly.com/pricing does too (not indexed) while the snapshot it is built from is a proposal.'}
          </p>
          {catalog.note ? <p className="max-w-3xl text-xs text-fg-subtle">{catalog.note}</p> : null}
        </div>
        <Tooltip content={canWrite ? (approved ? 'Back to a proposal, for example while the founders reconsider.' : 'Record that the founders approved these prices: who and when.') : NO_PERMISSION}>
          <span className="inline-flex">
            {approved ? (
              <Button variant="secondary" size="sm" disabled={!canWrite} onClick={onProposal}>
                Mark as a proposal…
              </Button>
            ) : (
              <Button size="sm" icon={<BadgeCheck />} disabled={!canWrite} onClick={onApprove}>
                Record the founders’ approval…
              </Button>
            )}
          </span>
        </Tooltip>
      </CardBody>
    </Card>
  )
}

/**
 * owletly.com/pricing next to this catalogue (review 2, S3): the public page is pre-rendered from the committed
 * snapshot when the site is released, so a price change or the approval reaches it only with the next site release
 * after the snapshot is refreshed. Shows the snapshot's date and status and what the page still shows differently.
 */
function PublicPageCard({ catalog, published }: { catalog: CatalogSettings; published: PublishedPricing | null }) {
  const lines = useMemo(() => (published ? pricingDrift(catalog, published) : []), [catalog, published])
  const shown = lines.slice(0, 8)
  return (
    <section aria-labelledby="public-page-h">
      <Card>
        <CardBody className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <Globe className="size-4 text-fg-subtle" aria-hidden="true" />
            <h2 id="public-page-h" className="text-sm font-medium text-fg">
              owletly.com/pricing
            </h2>
            {!published ? (
              <Badge tone="degraded">Snapshot unreadable</Badge>
            ) : lines.length ? (
              <Badge tone="degraded">Behind this catalogue</Badge>
            ) : (
              <Badge tone="ok" icon={<BadgeCheck />}>
                Matches this catalogue
              </Badge>
            )}
          </div>
          <p className="max-w-3xl text-sm text-fg-muted">
            The public page does not read this catalogue: it is built from a snapshot of it when the site is released.
            {published ? (
              <>
                {' '}
                This release’s snapshot was taken <DateTime value={published.fetched_at} format="date" /> and shows the prices{' '}
                {published.status === 'approved' ? 'as final; the page is indexed.' : 'as proposed and is not indexed.'}
              </>
            ) : (
              ' This release’s snapshot could not be read, so what the page shows is unknown here.'
            )}
          </p>
          {shown.length ? (
            <ul aria-label="What the public page shows differently" className="flex list-disc flex-col gap-1 pl-5 text-sm text-fg">
              {shown.map((l, i) => (
                <li key={i}>{l.text}</li>
              ))}
              {lines.length > shown.length ? <li className="text-fg-muted">and {lines.length - shown.length} more</li> : null}
            </ul>
          ) : null}
          <p className="max-w-3xl text-xs text-fg-subtle">
            To publish a change, engineering refreshes the snapshot from production (<code>npm run pricing:snapshot -w @owletly/site</code>) and releases the
            site; <code>npm run pricing:check -w @owletly/site</code> lists what still differs.{' '}
            <Link to={SITE_RUNBOOK} className="underline">
              Web hosting runbook
            </Link>
          </p>
        </CardBody>
      </Card>
    </section>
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
  mode: null | 'prices' | 'approve' | 'proposal'
  view: SettingsView
  before: CatalogSettings
  edited: CatalogSettings
  changes: PriceChange[]
  onClose: () => void
  onSaved: () => void
}) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [reason, setReason] = useState('')
  const [approve, setApprove] = useState(false)
  const [by, setBy] = useState('')
  const [on, setOn] = useState(() => new Date().toISOString().slice(0, 10))
  const [note, setNote] = useState('')
  const recording = mode === 'approve' || (mode === 'prices' && approve)
  const title = mode === 'approve' ? 'Record the founders’ approval' : mode === 'proposal' ? 'Mark the catalogue as a proposal again?' : 'Save the new prices?'

  const reset = () => {
    setReason('')
    setApprove(false)
    setBy('')
    setNote('')
  }

  return (
    <ConfirmDialog
      open={mode !== null}
      onClose={() => {
        reset()
        onClose()
      }}
      size="lg"
      title={title}
      description={
        mode === 'proposal'
          ? 'The public pricing page will mark the prices as proposed again and stop being indexed. Nothing a workspace already pays changes.'
          : 'Saved prices apply to new selections and to renewals; the public pricing page shows them at its next build. Audited with your reason.'
      }
      confirmLabel={mode === 'approve' ? 'Record approval' : mode === 'proposal' ? 'Mark as proposal' : 'Save prices'}
      onConfirm={async () => {
        if (reason.trim().length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this change.')
        let approval: Approval | null = null
        if (recording) {
          if (!by.trim()) throw new Error('Name who approved the prices (the founders, and who recorded it).')
          if (!isIsoDate(on)) throw new Error('The approval date is YYYY-MM-DD.')
          approval = { by, on, note }
        }
        const next =
          mode === 'proposal' ? { ...before, status: 'proposal' as const, approved_by: '', approved_on: '' } : nextCatalog(before, mode === 'approve' ? before : edited, approval)
        try {
          await ops.patchSettings(client, 'billing', { values: catalogPatch(next), reason: reason.trim(), expected_version: view.global_meta?.version })
        } catch (e) {
          if (e instanceof ProblemError && e.code === 'settings_version_conflict') throw new Error('Someone saved billing settings meanwhile. Close this, reload the page and make your change again.', { cause: e })
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        void qc.invalidateQueries({ queryKey: opsKeys.settings('billing', null) })
        void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
        toast({ tone: 'ok', title: mode === 'approve' || approval ? 'Founders’ approval recorded' : mode === 'proposal' ? 'Catalogue is a proposal again' : 'Prices saved', description: 'Audited with your reason.' })
        reset()
        onSaved()
      }}
    >
      <div className="flex flex-col gap-4">
        {mode === 'prices' ? (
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
        ) : null}
        {mode === 'prices' && before.status === 'approved' ? (
          <label className="flex items-start gap-2 text-sm text-fg">
            <input type="checkbox" className="mt-1" checked={approve} onChange={(e) => setApprove(e.target.checked)} />
            <span>The founders approved these new prices (otherwise the catalogue becomes a proposal again).</span>
          </label>
        ) : null}
        {mode === 'prices' && before.status !== 'approved' ? (
          <label className="flex items-start gap-2 text-sm text-fg">
            <input type="checkbox" className="mt-1" checked={approve} onChange={(e) => setApprove(e.target.checked)} />
            <span>The founders approved these prices: record it with this save.</span>
          </label>
        ) : null}
        {recording ? (
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Approved by" required help="The founders who approved, as the decision log names them.">
              <Input value={by} maxLength={200} onChange={(e) => setBy(e.target.value)} placeholder="Founders (names)" />
            </Field>
            <Field label="Approved on" required>
              <Input type="date" value={on} onChange={(e) => setOn(e.target.value)} />
            </Field>
            <Field label="Note" className="sm:col-span-2" help="Shown with the catalogue, e.g. where the decision is recorded.">
              <Input value={note} maxLength={1000} onChange={(e) => setNote(e.target.value)} placeholder="Founders’ price list of …" />
            </Field>
          </div>
        ) : null}
        <Field label="Reason" required help="Recorded in the audit log. A decision-log row or ticket works best.">
          <Textarea rows={2} value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />
        </Field>
      </div>
    </ConfirmDialog>
  )
}
