import { useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, Globe, RotateCcw, Save, Tags } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, ConfirmDialog, DateTime, Field, Input, Textarea, Tooltip, cn, formatMoney, useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import type { Approval } from '../../lib/catalog'
import {
  applyV2Drafts,
  bundleListV2,
  isIsoDate,
  nextPricing,
  packName,
  per1000,
  pricingPatch,
  v2Changes,
  v2Currencies,
  v2Input,
  v2Key,
  validatePricing,
  type PricingV2,
  type V2Change,
  type V2Drafts,
  type V2Ref,
} from '../../lib/pricingV2'
import { pricingDrift, type PublishedPricing } from '../../lib/publicPricing'

const SITE_RUNBOOK = '/kb/runbooks/web-hosting.md'
const money = (minor: number | undefined, currency: string) => (minor === undefined ? '—' : formatMoney(minor, { currency, fraction: 'auto' }))
const KIND: Record<string, { label: string; tone: 'accent' | 'info' | 'neutral' | 'ok' }> = {
  free: { label: 'Free start', tone: 'info' },
  payg: { label: 'Pay as you go', tone: 'info' },
  plan: { label: 'Plan', tone: 'accent' },
  add_on: { label: 'Add-on', tone: 'neutral' },
}

/**
 * ops → Pricing, v2 (ADR-0027, founders D-1121 and D-1124): the products' tiers, the token packs, the bundles of plans
 * and the metered actions' tokens, per currency, as billing's `pricing` setting holds them. Engineering's proposal until
 * an operator records the founders' approval; every save is an audited PATCH of the whole setting with the reason and
 * the version read (two operators never overwrite each other). The console quotes these prices at once; the public
 * page only from the site release whose snapshot carries them (the card below).
 */
export function PricingV2Editor({ view, pricing, published }: { view: SettingsView; pricing: PricingV2; published: PublishedPricing | null }) {
  const can = useCan()
  const canWrite = can('ops.settings.write')
  const [drafts, setDrafts] = useState<V2Drafts>({})
  const [saving, setSaving] = useState<null | 'prices' | 'approve' | 'proposal'>(null)
  const currencies = v2Currencies(pricing)
  const edited = useMemo(() => applyV2Drafts(pricing, drafts), [pricing, drafts])
  const { errors, warnings } = useMemo(() => validatePricing(edited, drafts), [edited, drafts])
  const changes = useMemo(() => v2Changes(pricing, edited), [pricing, edited])
  const invalid = Object.keys(errors).some((k) => k !== 'status')

  const setDraft = (ref: V2Ref, text: string) =>
    setDrafts((d) => {
      const k = v2Key(ref)
      const next = { ...d }
      if (text === v2Input(pricing, ref)) delete next[k]
      else next[k] = text
      return next
    })
  const cell = (ref: V2Ref, label: string, hint?: string) => (
    <EditCell refKey={v2Key(ref)} value={v2Key(ref) in drafts ? drafts[v2Key(ref)]! : v2Input(pricing, ref)} label={label} dirty={v2Key(ref) in drafts} error={errors[v2Key(ref)]} hint={warnings[v2Key(ref)] ?? hint} canWrite={canWrite} onChange={(t) => setDraft(ref, t)} />
  )
  const big = [...edited.packs].sort((a, b) => b.tokens - a.tokens)[0]

  return (
    <div className="flex flex-col gap-8">
      <V2StatusCard pricing={pricing} canWrite={canWrite} onApprove={() => setSaving('approve')} onProposal={() => setSaving('proposal')} />
      <PublicPageCard pricing={pricing} published={published} />

      {edited.products.map((pr) => (
        <section key={pr.code} aria-labelledby={`p-${pr.code}-h`} className="flex flex-col gap-3">
          <SectionTitle id={`p-${pr.code}-h`} description={pr.availability === 'coming_soon' ? 'Coming soon: listed, not sold.' : undefined}>
            {pr.name}
          </SectionTitle>
          <EditTable
            label={`${pr.name} tiers`}
            head={['Tier', 'Tokens', ...currencies.map((c) => `${c} a month`)]}
            rows={pr.tiers.map((t) => {
              const fixed = t.kind === 'free' || t.kind === 'payg'
              return {
                key: t.code,
                head: (
                  <>
                    <span className="block font-medium text-fg">{t.name}</span>
                    <span className="mt-1 flex flex-wrap items-center gap-1.5">
                      <code className="text-2xs text-fg-subtle">{t.code}</code>
                      <Badge tone={KIND[t.kind]?.tone ?? 'neutral'}>{KIND[t.kind]?.label ?? t.kind}</Badge>
                      {t.recommended ? <Badge tone="ok">Most popular</Badge> : null}
                      {t.seats ? <span className="text-xs text-fg-subtle">{t.seats === 1 ? '1 seat' : `${t.seats} seats`}</span> : null}
                    </span>
                  </>
                ),
                cells: [
                  t.kind === 'plan' ? (
                    cell({ kind: 'plan_tokens', code: t.code }, `${pr.name} ${t.name} tokens a month`, 'a month')
                  ) : (
                    <span className="text-sm text-fg-muted">{t.free_start_tokens ? `${t.free_start_tokens.toLocaleString('en-US')} once` : '—'}</span>
                  ),
                  ...currencies.map((cur) =>
                    fixed ? (
                      <span key={cur} className="text-sm text-fg-muted">
                        No fee
                      </span>
                    ) : (
                      cell({ kind: 'tier', code: t.code, currency: cur }, `${pr.name} ${t.name} in ${cur} a month`, t.tokens_per_period && big ? perTokenHint(t.prices[cur], t.tokens_per_period, cur) : undefined)
                    ),
                  ),
                ],
              }
            })}
          />
        </section>
      ))}

      <section aria-labelledby="packs-h" className="flex flex-col gap-3">
        <SectionTitle id="packs-h" description="Prepaid tokens for Pay as you go or on top of a plan; tax is charged when a pack is bought. A plan’s token should cost less than the biggest pack’s.">
          Token packs
        </SectionTitle>
        <EditTable
          label="Token packs"
          head={['Pack', ...currencies]}
          rows={edited.packs.map((k) => ({
            key: k.code,
            head: (
              <>
                <span className="block font-medium text-fg">{packName(k)}</span>
                <code className="text-2xs text-fg-subtle">{k.code}</code>
              </>
            ),
            cells: currencies.map((cur) => cell({ kind: 'pack', code: k.code, currency: cur }, `${packName(k)} in ${cur}`, perTokenHint(k.prices[cur], k.tokens, cur))),
          }))}
        />
      </section>

      {edited.bundles.length ? (
        <section aria-labelledby="tb-h" className="flex flex-col gap-3">
          <SectionTitle id="tb-h" description="A bundle’s price replaces its plans’ prices when a selection has them all; never above their sum.">
            Bundles of plans
          </SectionTitle>
          <EditTable
            label="Bundles of plans"
            head={['Bundle', ...currencies.map((c) => `${c} a month`)]}
            rows={edited.bundles.map((b) => ({
              key: b.code,
              head: (
                <>
                  <span className="block font-medium text-fg">{b.name}</span>
                  <span className="text-xs text-fg-subtle">{b.tiers.join(' + ')}</span>
                </>
              ),
              cells: currencies.map((cur) => {
                const list = bundleListV2(edited, b, cur)
                const p = b.prices[cur]
                return cell({ kind: 'bundle', code: b.code, currency: cur }, `${b.name} in ${cur} a month`, p !== undefined && list > 0 ? `of ${money(list, cur)}, saves ${Math.round(((list - p) / list) * 100)} %` : undefined)
              }),
            }))}
          />
        </section>
      ) : null}

      <section aria-labelledby="actions-h" className="flex flex-col gap-3">
        <SectionTitle
          id="actions-h"
          description="Tokens per metered action (per-country costs for SMS and WhatsApp are kept as they are). What one costs in money follows the smallest pack. A customer conversation is priced per conversation, never per reply: an auto-reply is never dearer than an AI chat, and a conversation pays the higher of the two, never both."
        >
          Metered actions
        </SectionTitle>
        <EditTable
          label="Metered actions"
          head={['Action', 'Tokens', 'At the smallest pack']}
          rows={edited.actions.map((a) => {
            const small = [...edited.packs].sort((x, y) => x.tokens - y.tokens)[0]
            return {
              key: a.code,
              head: (
                <>
                  <span className="block font-medium text-fg">{a.name}</span>
                  <span className="mt-1 flex flex-wrap items-center gap-1.5">
                    <code className="text-2xs text-fg-subtle">{a.code}</code>
                    {a.availability === 'coming_soon' ? <Badge tone="degraded">Coming soon</Badge> : null}
                    {typeof a.unit === 'string' && a.unit ? <span className="text-xs text-fg-subtle">per {a.unit}</span> : null}
                    {typeof a.supersedes === 'string' && a.supersedes ? (
                      <Badge tone="info">replaces {edited.actions.find((x) => x.code === a.supersedes)?.name ?? a.supersedes} in the same conversation</Badge>
                    ) : null}
                    {a.country_tokens ? (
                      <span className="text-xs text-fg-subtle">
                        {Object.entries(a.country_tokens)
                          .map(([c, n]) => `${c} ${n}`)
                          .join(' · ')}
                      </span>
                    ) : null}
                  </span>
                </>
              ),
              cells: [
                cell({ kind: 'action', code: a.code }, `${a.name} tokens`),
                <span key="p" className="text-sm tabular-nums text-fg-muted">
                  {small ? currencies.map((cur) => money(Math.round(((small.prices[cur] ?? 0) * a.tokens) / small.tokens), cur)).join(' · ') : '—'}
                </span>,
              ],
            }
          })}
        />
      </section>

      <AuditTrail
        title="Pricing history"
        filter={{ resource: 'platform.module_settings', resource_id: 'billing:global' }}
        match={(e) => JSON.stringify(e.after ?? '').includes('"pricing"')}
      />

      {changes.length > 0 || invalid ? (
        <div className="sticky bottom-0 z-10 -mx-4 flex flex-wrap items-center justify-between gap-3 border-t border-line bg-surface/95 px-4 py-3 backdrop-blur sm:mx-0 sm:rounded-lg sm:border">
          <p className="text-sm text-fg" aria-live="polite">
            {invalid ? 'Fix the marked values to save.' : `${changes.length} ${changes.length === 1 ? 'value' : 'values'} changed, not saved.`}
            {pricing.status === 'approved' && changes.length ? <span className="text-fg-muted"> Saving makes the prices a proposal again unless you record the founders’ approval.</span> : null}
          </p>
          <div className="flex gap-2">
            <Button variant="ghost" size="sm" icon={<RotateCcw />} onClick={() => setDrafts({})}>
              Discard
            </Button>
            <Button size="sm" icon={<Save />} disabled={invalid || !canWrite} onClick={() => setSaving('prices')}>
              Save pricing…
            </Button>
          </div>
        </div>
      ) : null}

      <V2SaveDialog
        mode={saving}
        view={view}
        before={pricing}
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

/** "Tk 78 per 1,000 tokens" for a price and its tokens. */
function perTokenHint(price: number | undefined, tokens: number | undefined, cur: string): string | undefined {
  const v = per1000(price, tokens)
  return v === null ? undefined : `${money(v, cur)} per 1,000 tokens`
}

function EditCell({
  refKey,
  value,
  label,
  dirty,
  error,
  hint,
  canWrite,
  onChange,
}: {
  refKey: string
  value: string
  label: string
  dirty: boolean
  error?: string
  hint?: string
  canWrite: boolean
  onChange: (text: string) => void
}) {
  return (
    <Field key={refKey} error={error} help={!error ? hint : undefined} className="min-w-[8rem]">
      <Input size="sm" inputMode="decimal" aria-label={label} value={value} disabled={!canWrite} className={cn(dirty && !error && 'border-accent')} onChange={(e) => onChange(e.target.value)} />
    </Field>
  )
}

function EditTable({ label, head, rows }: { label: string; head: string[]; rows: { key: string; head: ReactNode; cells: ReactNode[] }[] }) {
  return (
    <div className="overflow-x-auto rounded-lg border border-line bg-surface">
      <table className="w-full min-w-[44rem] text-sm" aria-label={label}>
        <thead>
          <tr className="border-b border-line text-left text-xs text-fg-subtle">
            {head.map((h) => (
              <th key={h} scope="col" className="px-3 py-2.5 font-medium first:px-4">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.key} className="border-b border-line align-top last:border-0">
              <th scope="row" className="px-4 py-3 text-left font-normal">
                {r.head}
              </th>
              {r.cells.map((c, i) => (
                <td key={i} className="px-3 py-2">
                  {c}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function V2StatusCard({ pricing, canWrite, onApprove, onProposal }: { pricing: PricingV2; canWrite: boolean; onApprove: () => void; onProposal: () => void }) {
  const approved = pricing.status === 'approved'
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
                {pricing.approved_by}, {pricing.approved_on}
              </span>
            ) : pricing.proposed_by ? (
              <span className="text-sm text-fg-muted">
                proposed by {pricing.proposed_by}
                {pricing.proposed_on ? `, ${pricing.proposed_on}` : ''}
              </span>
            ) : null}
          </div>
          <p className="max-w-3xl text-sm text-fg-muted">
            {approved
              ? 'The founders’ prices: the console quotes and sells the tiers, and token packs are sold at these prices.'
              : 'Engineering’s proposal (D-1121: premium, not far above comparable apps). The console marks it as proposed and quotes tiers without selling them; nothing is charged in the alpha.'}
          </p>
          {pricing.note ? <p className="max-w-3xl text-xs text-fg-subtle">{pricing.note}</p> : null}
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
 * owletly.com/pricing next to these prices (review 2, S3): the public page is pre-rendered from the committed snapshot
 * when the site is released, so a price change or the approval reaches it only with the next site release after the
 * snapshot is refreshed. Shows the snapshot's date and status and what the page still shows differently.
 */
function PublicPageCard({ pricing, published }: { pricing: PricingV2; published: PublishedPricing | null }) {
  const lines = useMemo(() => (published ? pricingDrift(pricing, published) : []), [pricing, published])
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
              <Badge tone="degraded">Behind these prices</Badge>
            ) : (
              <Badge tone="ok" icon={<BadgeCheck />}>
                Matches these prices
              </Badge>
            )}
          </div>
          <p className="max-w-3xl text-sm text-fg-muted">
            The public page does not read these prices: it is built from a snapshot of them when the site is released.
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

function changeText(c: V2Change): string {
  if (c.currency) return `${money(c.from, c.currency)} → ${money(c.to, c.currency)}`
  return `${c.from?.toLocaleString('en-US') ?? '—'} → ${c.to.toLocaleString('en-US')} ${c.unit}`
}

function V2SaveDialog({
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
  before: PricingV2
  edited: PricingV2
  changes: V2Change[]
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
  const title = mode === 'approve' ? 'Record the founders’ approval of pricing v2' : mode === 'proposal' ? 'Mark pricing v2 as a proposal again?' : 'Save pricing v2?'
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
          ? 'The console marks the prices as proposed again and stops selling tiers; the public page follows with its next release. Packs already bought keep their tokens.'
          : 'Saved prices apply to new quotes, packs and plan periods; the public pricing page shows them from its next release. Audited with your reason.'
      }
      confirmLabel={mode === 'approve' ? 'Record approval' : mode === 'proposal' ? 'Mark as proposal' : 'Save pricing'}
      onConfirm={async () => {
        if (reason.trim().length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this change.')
        let approval: Approval | null = null
        if (recording) {
          if (!by.trim()) throw new Error('Name who approved the prices (the founders, and who recorded it).')
          if (!isIsoDate(on)) throw new Error('The approval date is YYYY-MM-DD.')
          approval = { by, on, note }
        }
        const next = mode === 'proposal' ? { ...before, status: 'proposal' as const, approved_by: '', approved_on: '' } : nextPricing(before, mode === 'approve' ? before : edited, approval)
        try {
          await ops.patchSettings(client, 'billing', { values: pricingPatch(next), reason: reason.trim(), expected_version: view.global_meta?.version })
        } catch (e) {
          if (e instanceof ProblemError && e.code === 'settings_version_conflict') throw new Error('Someone saved billing settings meanwhile. Close this, reload the page and make your change again.', { cause: e })
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        void qc.invalidateQueries({ queryKey: opsKeys.settings('billing', null) })
        void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
        toast({ tone: 'ok', title: approval ? 'Founders’ approval recorded' : mode === 'proposal' ? 'Pricing is a proposal again' : 'Pricing saved', description: 'Audited with your reason.' })
        reset()
        onSaved()
      }}
    >
      <div className="flex flex-col gap-4">
        {mode === 'prices' ? (
          <ul className="max-h-60 overflow-y-auto rounded-md border border-line text-sm" aria-label="Pricing changes">
            {changes.map((c) => (
              <li key={c.key} className="flex flex-wrap justify-between gap-2 border-b border-line px-3 py-2 last:border-0">
                <span className="text-fg">
                  {c.name} <span className="text-fg-subtle">({c.currency ?? c.unit})</span>
                </span>
                <span className="tabular-nums text-fg-muted">{changeText(c)}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {mode === 'prices' ? (
          <label className="flex items-start gap-2 text-sm text-fg">
            <input type="checkbox" className="mt-1" checked={approve} onChange={(e) => setApprove(e.target.checked)} />
            <span>
              {before.status === 'approved'
                ? 'The founders approved these new prices (otherwise they become a proposal again).'
                : 'The founders approved these prices: record it with this save.'}
            </span>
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
            <Field label="Note" className="sm:col-span-2" help="Shown with the prices, e.g. the decision-log row.">
              <Input value={note} maxLength={1000} onChange={(e) => setNote(e.target.value)} placeholder="Founders’ prices of …" />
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
