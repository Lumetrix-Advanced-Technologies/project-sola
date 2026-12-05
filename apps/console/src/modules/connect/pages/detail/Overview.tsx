import { useOwletlyQuery } from '@owletly/sdk/react'
import { can, connect, connectKeys, type Connection, type SyncRun } from '@owletly/sdk/modules/connect'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, KeyValue, SkeletonText, StatusPill, formatRelative } from '@owletly/ui'
import { channelHealth, RUN_KIND_LABEL, RUN_STATUS } from '../../lib/health'
import { infoOf } from '../../lib/platforms'
import { ProblemNotice } from '../../lib/problem'
import { Stat } from '../../components/bits'
import { TestTools } from '../../components/TestTools'
import type { DetailProps } from './types'

/** "user:… (Nusrat Jahan)" → "Nusrat Jahan". */
export function actorName(raw: string | undefined): string | undefined {
  if (!raw) return undefined
  const m = /\(([^)]+)\)\s*$/.exec(raw)
  if (m) return m[1]
  return raw.startsWith('user:') || raw.startsWith('apikey:') ? undefined : raw
}

/**
 * What the channel's orders need, from the health's exact counts (2026-12-05): imports that failed and were not
 * dismissed, shipments whose tracking owletly still owes the channel (and how many carry a problem), ready-to-ship
 * requests waiting for the channel. Empty when the counts are absent or zero.
 */
export function orderAttention(
  h: Pick<NonNullable<Connection['health']>, 'failed_imports' | 'fulfillments_due' | 'fulfillment_errors' | 'rts_pending'>,
  name: string,
): { key: string; text: string; tone?: 'down' }[] {
  const out: { key: string; text: string; tone?: 'down' }[] = []
  const n = (v: number | undefined) => Math.max(0, v ?? 0)
  const failed = n(h.failed_imports)
  if (failed) out.push({ key: 'failed', tone: 'down', text: `${failed} ${failed === 1 ? 'order' : 'orders'} from ${name} not imported yet: each says why.` })
  const due = n(h.fulfillments_due)
  // fulfillment_error says why one waits (the connection is paused) or why the channel refused it: each order shows it
  const withError = Math.min(due, n(h.fulfillment_errors))
  if (due)
    out.push({
      key: 'tracking',
      text: `Tracking of ${due} ${due === 1 ? 'shipment' : 'shipments'} not sent to ${name} yet${withError ? ` (${withError} with a problem, said on the order)` : ''}.`,
    })
  const rts = n(h.rts_pending)
  if (rts) out.push({ key: 'rts', text: `${rts} ${rts === 1 ? 'parcel is' : 'parcels are'} waiting for ${name} to confirm “ready to ship”.` })
  return out
}

const SYNC_WORDS: { key: keyof Connection['settings']['sync']; label: string; cap: string[] }[] = [
  { key: 'orders', label: 'Import orders', cap: ['orders.read'] },
  { key: 'inventory', label: 'Push stock', cap: ['inventory.write'] },
  { key: 'catalog', label: 'Sync the catalog', cap: ['catalog.read', 'catalog.write'] },
  { key: 'payouts', label: 'Read payouts', cap: ['payouts.read'] },
  { key: 'fulfillment', label: 'Send tracking back', cap: ['fulfillment.write'] },
]

export function OverviewTab({ connection: c, canManage, onTab }: DetailProps) {
  const h = channelHealth(c)
  const hs = c.health
  const runs = useOwletlyQuery(connectKeys.runs(c.id, { limit: 5 }), (cl, { signal }) => connect.listRuns(cl, c.id, { limit: 5 }, { signal }), { staleTime: 10_000 })
  const name = infoOf(c.platform).short
  const syncs = SYNC_WORDS.filter((s) => s.cap.some((cap) => c.capabilities.includes(cap as never)))
  const limitedUntil = hs?.rate_limited_until ?? c.rate_limited_until
  return (
    <div className="flex flex-col gap-6">
      <Card>
        <CardHeader title="Health" description={h.detail} actions={<StatusPill status={h.pill} label={h.label} />} />
        <CardBody>
          <dl className="grid grid-cols-2 gap-2 md:grid-cols-4">
            <Stat label="Last successful sync" value={hs?.last_success_at ? formatRelative(hs.last_success_at) : 'Not yet'} hint={hs?.last_success_at ? <DateTime value={hs.last_success_at} /> : undefined} />
            <Stat
              label="Failed syncs, 24 h"
              value={hs ? `${Math.round(hs.error_rate * 100)}%` : '—'}
              hint={hs ? `${hs.failed_24h} of ${hs.runs_24h} runs` : undefined}
              tone={hs && hs.error_rate > 0.2 ? 'down' : hs && hs.failed_24h > 0 ? 'degraded' : undefined}
            />
            <Stat
              label="Rate limit"
              value={hs?.rate_limited ? 'Slowed down' : 'Not limited'}
              hint={hs?.rate_limited && limitedUntil ? `Resumes ${formatRelative(limitedUntil)}` : undefined}
              tone={hs?.rate_limited ? 'degraded' : undefined}
            />
            <Stat
              label="Open alerts"
              value={hs?.open_alerts ?? 0}
              tone={hs?.open_alerts ? 'down' : undefined}
              hint={hs?.open_alerts ? <button type="button" className="text-accent-strong underline-offset-2 hover:underline" onClick={() => onTab('alerts')}>See alerts</button> : undefined}
            />
          </dl>
          {hs && (hs.dirty_links > 0 || hs.dead_webhooks > 0 || hs.consecutive_failures > 0 || orderAttention(hs, name).length > 0) ? (
            <ul className="mt-3 flex flex-col gap-1 text-sm text-fg-muted">
              {hs.consecutive_failures > 0 ? <li>{hs.consecutive_failures} syncs in a row failed{c.last_error ? `: ${c.last_error}` : ''}.</li> : null}
              {hs.dirty_links > 0 ? <li>{hs.dirty_links} {hs.dirty_links === 1 ? 'listing is' : 'listings are'} waiting for a stock push.</li> : null}
              {hs.dead_webhooks > 0 ? (
                <li>
                  {hs.dead_webhooks} {name} {hs.dead_webhooks === 1 ? 'update' : 'updates'} could not be processed after 8 tries. The regular sync picks the changes up; the owletly team can replay them.
                </li>
              ) : null}
              {orderAttention(hs, name).map((a) => (
                <li key={a.key} className={a.tone === 'down' ? 'text-down' : undefined}>
                  {a.text}{' '}
                  <button type="button" className="text-accent-strong underline-offset-2 hover:underline" onClick={() => onTab('orders')}>
                    See orders
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
        </CardBody>
      </Card>

      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <CardHeader
            title="Last sync runs"
            actions={
              <Button size="sm" variant="ghost" onClick={() => onTab('runs')}>
                See all
              </Button>
            }
          />
          <CardBody>
            {runs.isPending ? (
              <SkeletonText lines={4} label="Loading runs" />
            ) : runs.isError ? (
              <ProblemNotice error={runs.error} compact onRetry={() => void runs.refetch()} />
            ) : runs.data.data.length === 0 ? (
              <p className="text-sm text-fg-muted">No sync has run yet. The first runs start within a minute of connecting.</p>
            ) : (
              <ul className="flex flex-col divide-y divide-line">
                {runs.data.data.map((r) => (
                  <RunLine key={r.id} run={r} />
                ))}
              </ul>
            )}
          </CardBody>
        </Card>

        <Card>
          <CardHeader title="What syncs" description="Change these under Settings." actions={<Button size="sm" variant="ghost" onClick={() => onTab('settings')}>Settings</Button>} />
          <CardBody>
            {syncs.length === 0 ? (
              <p className="text-sm text-fg-muted">This channel has nothing to sync on a schedule: it is used from the Supplier orders tab.</p>
            ) : (
              <ul className="flex flex-col gap-1.5 text-sm">
                {syncs.map((s) => (
                  <li key={s.key} className="flex items-center justify-between gap-3">
                    <span className="text-fg">{s.label}</span>
                    {c.settings.sync[s.key] ? <Badge tone="ok">On</Badge> : <Badge>Off</Badge>}
                  </li>
                ))}
                <li className="flex items-center justify-between gap-3">
                  <span className="text-fg">Catalog led by</span>
                  <span className="text-fg-muted">{c.settings.catalog_source === 'owletly' ? 'owletly' : name}</span>
                </li>
                <li className="flex items-center justify-between gap-3">
                  <span className="text-fg">Units held back from every listing</span>
                  <span className="tabular-nums text-fg-muted">{c.settings.default_buffer}</span>
                </li>
              </ul>
            )}
          </CardBody>
        </Card>
      </div>

      {c.mode === 'simulator' && canManage && c.status === 'active' && (can(c, 'orders.read') || can(c, 'payouts.read')) ? <TestTools connection={c} /> : null}

      <Card>
        <CardHeader title="Connection" />
        <CardBody>
          <KeyValue
            columns={2}
            items={[
              { label: 'Account', value: c.external_account_name || c.external_account_id },
              { label: 'Account id', value: c.external_account_id, mono: true, copy: c.external_account_id },
              ...(c.shop_domain ? [{ label: 'Shop', value: c.shop_domain, mono: true }] : []),
              { label: 'Currency', value: c.currency ?? '—' },
              { label: 'Connected', value: <span><DateTime value={c.connected_at} />{actorName(c.connected_by) ? ` by ${actorName(c.connected_by)}` : ''}</span> },
              ...(c.reconnected_at ? [{ label: 'Reconnected', value: <DateTime value={c.reconnected_at} /> }] : []),
              {
                label: 'Access',
                value: c.credentials ? (
                  <span>
                    <span className="font-mono">{c.credentials.token_hint}</span>
                    {c.credential_kind === 'api_key' ? ' (pasted API key)' : ''}
                    {c.credentials.expires_at ? (
                      <>
                        {' '}· {c.credentials.refreshable ? 'renews by itself' : 'expires'} <DateTime value={c.credentials.expires_at} format="date" />
                      </>
                    ) : null}
                  </span>
                ) : (
                  '—'
                ),
              },
              ...(c.credentials?.scopes.length
                ? [
                    {
                      label: 'Granted',
                      value: (
                        <ul className="flex flex-wrap gap-1" aria-label="Permissions granted">
                          {c.credentials.scopes.map((s) => (
                            <li key={s} className="max-w-full break-all rounded-sm bg-fg/5 px-1.5 py-0.5 font-mono text-2xs text-fg-muted">
                              {s}
                            </li>
                          ))}
                        </ul>
                      ),
                    },
                  ]
                : []),
              {
                label: `Updates from ${name}`,
                value: c.webhooks_error ? (
                  <span className="text-down">Not registered: {c.webhooks_error}</span>
                ) : c.webhooks_at ? (
                  <span>
                    Registered <DateTime value={c.webhooks_at} format="relative" />
                  </span>
                ) : (
                  'Read on a schedule'
                ),
              },
              ...(c.clearing_account_code ? [{ label: 'Books clearing account', value: c.clearing_account_code, mono: true }] : []),
              { label: 'API version', value: c.api_version, mono: true },
              ...(c.credentials?.key_id ? [{ label: 'Sealed with key', value: c.credentials.key_id, mono: true }] : []),
            ]}
          />
          <p className="mt-3 text-xs text-fg-subtle">
            owletly keeps {name}’s access sealed and never shows it: only the last four characters above. Platform data serves your business only and is never used to train AI models.
          </p>
        </CardBody>
      </Card>
    </div>
  )
}

export function RunLine({ run: r }: { run: SyncRun }) {
  const s = RUN_STATUS[r.status] ?? { label: r.status, pill: 'neutral' as const }
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm first:pt-0 last:pb-0">
      <StatusPill status={s.pill} label={s.label} />
      <span className="min-w-0 flex-1 truncate text-fg">{RUN_KIND_LABEL[r.kind] ?? r.kind}</span>
      <span className="text-xs tabular-nums text-fg-subtle">
        {r.items_ok} ok{r.items_failed ? `, ${r.items_failed} failed` : ''}
      </span>
      <DateTime value={r.started_at} format="relative" className="text-xs text-fg-subtle" />
      {r.error ? <p className="w-full truncate text-xs text-down">{r.error}</p> : null}
    </li>
  )
}
