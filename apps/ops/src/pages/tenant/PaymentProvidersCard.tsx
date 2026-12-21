import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { KeyRound, SlidersHorizontal } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { PAYMENT_OVERRIDE_ACTIONS, ops, opsKeys, type OpsPaymentProvider, type OpsPaymentProviderOverride, type TenantDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, ConfirmDialog, DateTime, Field, Skeleton, Textarea, Tooltip, useToast } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { runAction } from '../../lib/actions'
import { useAuditedQuery } from '../../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { merchantCredentials, overrideProviders, overrideWithheld, providerList, providerState, railLabel } from '../../lib/billing'
import { humanPath } from '../../lib/format'

/**
 * How this tenant's shoppers can pay online (ADR-0021 Flow B): per provider, whether the country pack offers it,
 * whether it is enabled, whether it can take a payment now, its mode, and which credentials the payments module
 * stores for it (presence only, masked: values never leave the API (owletly-core)). Below them, the operator override
 * of the tenant's providers (BUG-0481): it narrows the country pack for this tenant, never adds a provider the country
 * does not offer, and needs a reason the workspace's owners also read.
 */
export function PaymentProvidersCard({ t }: { t: TenantDetail }) {
  const { reason } = useAccessReason()
  const q = useAuditedQuery([...opsKeys.integrations(t.id), reason], (c) => ops.integrations(c, { tenant_id: t.id, reason: reason || undefined }), {
    staleTime: 30_000,
    enabled: t.modules.payments !== undefined,
  })
  const providers = q.data?.payment_providers ?? []

  return (
    <Card>
      <CardHeader
        title="Payment providers"
        description={
          <>
            How shoppers pay this tenant online. Rails follow the country pack ({t.country}); cash on delivery needs no provider.
          </>
        }
      />
      <CardBody className="flex flex-col gap-4">
        {t.modules.payments === false ? <p className="text-sm text-fg-muted">The payments module is off for this tenant: checkout offers cash on delivery only.</p> : null}
        {q.isPending && t.modules.payments !== undefined ? <Skeleton className="h-28 w-full" /> : null}
        {q.isError ? <ProblemNotice error={q.error} compact onRetry={() => void q.refetch()} /> : null}
        {q.data && !providers.length ? <p className="text-sm text-fg-muted">No payment providers reported.</p> : null}
        {providers.length ? (
          <ul className="flex flex-col divide-y divide-line">
            {providers.map((p) => (
              <ProviderRow key={p.name} p={p} creds={merchantCredentials(q.data, p.name)} />
            ))}
          </ul>
        ) : null}
        {q.data?.payment_provider_override ? <OverrideSection t={t} ov={q.data.payment_provider_override} /> : null}
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
          <Link to={`/modules/payments?tab=settings&tenant=${t.id}`} className="text-fg-muted underline underline-offset-2 hover:text-fg">
            Payment settings
          </Link>
          <Link to={`/modules/payments?tab=flags&tenant=${t.id}`} className="text-fg-muted underline underline-offset-2 hover:text-fg">
            Provider kill switches
          </Link>
          {t.country?.toUpperCase() === 'BD' ? (
            <Link to={`/payments/contingency?tenant=${t.id}`} className="text-fg-muted underline underline-offset-2 hover:text-fg">
              Bangladesh contingency
            </Link>
          ) : null}
        </div>
      </CardBody>
    </Card>
  )
}

function ProviderRow({ p, creds }: { p: OpsPaymentProvider; creds: ReturnType<typeof merchantCredentials> }) {
  const state = providerState(p)
  const test = p.mode !== 'live'
  return (
    <li className="flex flex-col gap-2 py-3 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="flex items-center gap-2 font-medium text-fg">
          {railLabel(p.name)}
          {p.default ? <Badge>Default</Badge> : null}
          {test ? <Badge tone="degraded">{p.mode === 'simulator' ? 'Simulator, no money moves' : 'Test mode'}</Badge> : <Badge tone="ok">Live</Badge>}
        </p>
        <Badge tone={state.tone}>{state.label}</Badge>
      </div>
      <dl className="grid grid-cols-3 gap-2 text-xs">
        {/* a provider withheld by the operator override is in the pack but not offered to this tenant (BUG-0481) */}
        <Flag label={p.reason === 'operator_override' ? 'Offered (withheld)' : 'In country pack'} on={p.available} />
        <Flag label="Enabled" on={p.enabled} />
        <Flag label="Ready" on={p.ready && p.available && p.enabled} />
      </dl>
      {p.methods.length ? <p className="text-xs text-fg-muted">Takes {p.methods.map((m) => (m === 'card' ? 'cards' : m === 'bkash' ? 'bKash' : m === 'nagad' ? 'Nagad' : m)).join(', ')}</p> : null}
      {p.available ? (
        <div>
          <p className="mb-1 flex items-center gap-1.5 text-xs text-fg-subtle">
            <KeyRound className="size-3.5" aria-hidden="true" />
            Stored credentials (presence only)
          </p>
          {creds.length ? (
            <ul className="flex flex-col gap-0.5 text-xs">
              {creds.map((c) => (
                <li key={c.path} className="flex items-baseline justify-between gap-3">
                  <span className="truncate text-fg-muted">{humanPath(c.path)}</span>
                  <span className={c.configured ? 'font-mono text-fg' : 'text-fg-subtle'}>{c.configured ? (c.masked ?? 'Set') : 'Not set'}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-fg-subtle">None stored.</p>
          )}
        </div>
      ) : null}
    </li>
  )
}

function Flag({ label, on }: { label: string; on: boolean }) {
  return (
    <div className="rounded-md border border-line px-2 py-1.5">
      <dt className="text-fg-subtle">{label}</dt>
      <dd className={on ? 'font-medium text-fg' : 'text-fg-muted'}>{on ? 'Yes' : 'No'}</dd>
    </div>
  )
}

/**
 * The operator override of the tenant's payment providers (ADR-0021 §3; founders' default of 2026-12-18, BUG-0481):
 * what it keeps and withholds, why, who set it and when, with Override / Change / Clear. The choice offers only the
 * providers the country pack allows now (`allowed`); the payments module refuses anything else too.
 */
export function OverrideSection({ t, ov }: { t: Pick<TenantDetail, 'id' | 'name'>; ov: OpsPaymentProviderOverride }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [editing, setEditing] = useState<'set' | 'clear' | null>(null)
  const [chosen, setChosen] = useState<Set<string>>(new Set())
  const [why, setWhy] = useState('')
  const withheld = overrideWithheld(ov.allowed, chosen)

  const open = (kind: 'set' | 'clear') => {
    setChosen(new Set(ov.active ? ov.providers : ov.allowed))
    setWhy('')
    setEditing(kind)
  }

  async function run(key: string, input: Record<string, unknown>, done: string) {
    const reason = why.trim()
    if (reason.length < 3) throw new Error('Give a reason (at least 3 characters): it is audited and the workspace’s owners read it.')
    try {
      await runAction(client, 'payments', key, { ...input, reason }, { tenantId: t.id, reason })
    } catch (e) {
      throw e instanceof ProblemError ? new Error(`${e.detail || e.title || 'The change was refused.'} (${e.status} ${e.code})`, { cause: e }) : e
    }
    await Promise.all([qc.invalidateQueries({ queryKey: opsKeys.integrations(t.id) }), qc.invalidateQueries({ queryKey: ['ops', 'audit'] })])
    toast({ tone: 'ok', title: done, description: 'Audited with your reason.' })
    setEditing(null)
  }

  const reasonField = (
    <Field label="Reason" required help="Recorded in the audit log and shown to the workspace’s owners on their payments page. Write it for them.">
      <Textarea rows={2} value={why} maxLength={500} onChange={(e) => setWhy(e.target.value)} placeholder="Your bKash merchant account is under review by bKash" />
    </Field>
  )

  return (
    <section aria-label="Operator override" className="rounded-md border border-line px-3 py-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 basis-60">
          <p className="flex items-center gap-2 text-sm font-medium text-fg">
            <SlidersHorizontal className="size-4 text-fg-subtle" aria-hidden="true" />
            Operator override
            {ov.active ? <Badge tone="degraded">In force</Badge> : <Badge>None</Badge>}
          </p>
          <p className="mt-0.5 text-xs text-fg-muted">
            {ov.active
              ? `Keeps ${providerList(ov.providers, 'no online provider (cash on delivery only)')}; withholds ${providerList(ov.withheld, 'nothing now')}.`
              : `None: the country pack decides (${providerList(ov.allowed, 'no online provider')}). An override can only narrow it, never add a provider the country does not offer.`}
          </p>
        </div>
        <div className="flex shrink-0 gap-2">
          <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
            <Button size="sm" variant="secondary" disabled={!canRun || (!ov.active && ov.allowed.length === 0)} onClick={() => open('set')}>
              {ov.active ? 'Change' : 'Override'}
            </Button>
          </Tooltip>
          {ov.active ? (
            <Button size="sm" variant="ghost" disabled={!canRun} onClick={() => open('clear')}>
              Clear
            </Button>
          ) : null}
        </div>
      </div>
      {ov.active ? (
        <dl className="mt-2 grid gap-1 text-xs sm:grid-cols-2">
          <div className="min-w-0">
            <dt className="text-fg-subtle">Reason (the owners read it)</dt>
            <dd className="break-words text-fg">{ov.reason}</dd>
          </div>
          <div className="min-w-0">
            <dt className="text-fg-subtle">Set</dt>
            <dd className="break-words text-fg">
              {ov.set_at ? <DateTime value={ov.set_at} format="datetime" /> : 'Unknown time'}
              {ov.set_by ? ` by ${ov.set_by}` : ''}
            </dd>
          </div>
        </dl>
      ) : null}

      <ConfirmDialog
        open={editing === 'set'}
        onClose={() => setEditing(null)}
        size="md"
        title={`Override the payment providers of ${t.name}?`}
        description="The workspace keeps only the providers ticked below; the rest of its country pack is withheld. New payments by a withheld provider are refused; payments already started still finish. Only providers the country offers now are listed."
        confirmLabel={ov.active ? 'Change override' : 'Override'}
        onConfirm={() =>
          run(PAYMENT_OVERRIDE_ACTIONS.set, { providers: overrideProviders(ov.allowed, chosen) }, `${t.name}: payment providers overridden`)
        }
      >
        <div className="flex flex-col gap-4">
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-sm font-medium text-fg">Providers the workspace keeps</legend>
            {ov.allowed.map((p) => (
              <Checkbox
                key={p}
                label={railLabel(p)}
                checked={chosen.has(p)}
                onChange={(e) => {
                  const next = new Set(chosen)
                  if (e.target.checked) next.add(p)
                  else next.delete(p)
                  setChosen(next)
                }}
              />
            ))}
            <p className="text-xs text-fg-muted">
              {withheld.length ? `Withholds ${providerList(withheld, '')}.` : 'Withholds nothing now (pins the current choice).'}
              {chosen.size === 0 ? ' No online provider: shoppers can pay cash on delivery only.' : ''}
            </p>
          </fieldset>
          {reasonField}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={editing === 'clear'}
        onClose={() => setEditing(null)}
        size="md"
        title={`Clear the payment-provider override of ${t.name}?`}
        description="The country pack decides again, with the merchant’s own choice of providers (which the override left as it was)."
        confirmLabel="Clear override"
        onConfirm={() => run(PAYMENT_OVERRIDE_ACTIONS.clear, {}, `${t.name}: provider override cleared`)}
      >
        {reasonField}
      </ConfirmDialog>
    </section>
  )
}
