import { Link } from 'react-router'
import { KeyRound } from 'lucide-react'
import { ops, opsKeys, type OpsPaymentProvider, type TenantDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Card, CardBody, CardHeader, Skeleton } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { useAccessReason } from '../../lib/access'
import { merchantCredentials, providerState, railLabel } from '../../lib/billing'
import { humanPath } from '../../lib/format'

/**
 * How this tenant's shoppers can pay online (ADR-0021 Flow B): per provider, whether the country pack offers it,
 * whether it is enabled, whether it can take a payment now, its mode, and which credentials the payments module
 * stores for it (presence only, masked: values never leave the API (owletly-core)).
 */
export function PaymentProvidersCard({ t }: { t: TenantDetail }) {
  const { reason } = useAccessReason()
  const q = useOwletlyQuery([...opsKeys.integrations(t.id), reason], (c, { signal }) => ops.integrations(c, { tenant_id: t.id, reason: reason || undefined }, { signal }), {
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
        <Flag label="In country pack" on={p.available} />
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
