import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronRight, History, Plug, ShieldAlert } from 'lucide-react'
import { ops, opsKeys, type TenantDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, EmptyState, Skeleton, StatusPill, buttonClass } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import {
  STATUS_LABEL,
  connectionVerdict,
  lagLimitSeconds,
  parseConnectHealth,
  LEVEL_RANK,
} from '../../lib/connect'
import {
  channelSummary,
  healthReadFor,
  healthUnreadReasonFor,
  metaWorkspaceProblems,
  parseChannelHealth,
  parseMetaHealth,
} from '../../lib/metaHealth'
import { count, plural } from '../../lib/format'
import { useAllConnections, usePrivacyReviews, useTenantConnections } from '../connect/data'
import { ResolveReviewDialog, ReviewActions, type ReviewChoice } from '../connect/PrivacyReview'
import { LevelPill, PlatformName, useModule } from '../connect/shared'

/**
 * The tenant page's view of owletly connect: this workspace's connections and their health, its alerts, its Meta channels
 * and its open-platform use (webhook endpoints, MCP). Opening the tenant reads no more of its data (D-932): the rows come
 * from the modules' health checks, the privacy-review flags from connect's global queue and the failed-import and
 * disconnected counts from the cross-workspace connection list (ids and states only, none of them audited). The
 * disconnected connections themselves (their names) need the workspace's own connections read, which is audited, so it
 * runs only when the operator asks for it. The Connect section holds the rest of the levers.
 */
export function ConnectPanel({ t }: { t: TenantDetail }) {
  const connect = useModule('connect')
  const closer = useModule('closer')
  const settings = useOwletlyQuery(opsKeys.settings('connect', null), (c, { signal }) => ops.getSettings(c, 'connect', null, { signal }), { staleTime: 60_000 })
  const enabled = t.modules?.connect !== false
  const health = parseConnectHealth(connect.data?.health)
  const now = connect.dataUpdatedAt // when the health was read (0 only while there is no data, and then no rows)
  const poll = settings.data?.effective?.orders_poll_interval_seconds
  const lagLimit = lagLimitSeconds(typeof poll === 'number' ? poll : null)
  const rows = health.connections
    .filter((c) => c.tenant_id === t.id)
    .map((row) => ({ row, verdict: connectionVerdict(row, { now, lagLimit, platformOff: health.platformsDisabled.includes(row.platform) }) }))
    .sort((a, b) => LEVEL_RANK[a.verdict.level] - LEVEL_RANK[b.verdict.level])
  const metaHealth = parseMetaHealth(closer.data?.health)
  const meta = metaHealth.workspaces.find((w) => w.tenant_id === t.id) ?? null
  // every inbox channel the workspace connected (one-click or not); meta counts the one-click assets only (N-08). A list
  // closer could not read (its query failed, the health check timed out, an older core), or one capped before this
  // workspace (BUG-1028), is never "none connected".
  const channelHealth = parseChannelHealth(closer.data?.health)
  const channels = channelHealth.workspaces.find((w) => w.tenant_id === t.id) ?? null
  const channelsRead = healthReadFor(channelHealth, t.id)
  const metaRead = healthReadFor(metaHealth, t.id)
  const channelText = channels ? channelSummary(channels) : ''
  const op = health.openPlatform?.tenants.find((x) => x.tenant_id === t.id) ?? null
  const alerts = rows.reduce((n, r) => n + r.row.open_alerts, 0)
  const dead = rows.reduce((n, r) => n + r.row.dead_webhooks, 0)
  const attention = rows.filter((r) => r.verdict.level === 'down' || r.verdict.level === 'degraded').length
  const metaProblems = meta ? metaWorkspaceProblems(meta) : []
  const reviewsQ = usePrivacyReviews()
  const reviews = (reviewsQ.data ?? []).filter((r) => r.tenant_id === t.id)
  const reviewOf = new Map(reviews.map((r) => [r.connection_id, r]))
  const [review, setReview] = useState<ReviewChoice | null>(null)
  // ids, states and failed imports of every workspace's connections (not a read of this workspace's data)
  const everyWorkspace = useAllConnections()
  const listed = everyWorkspace.data?.filter((g) => g.tenant_id === t.id) ?? null
  const failedOf = new Map((listed ?? []).map((g) => [g.connection_id, g.failed_imports]))
  const failed = rows.reduce((n, r) => n + (failedOf.get(r.row.connection_id) ?? 0), 0)
  const goneCount = listed ? listed.filter((g) => g.status === 'disconnected').length : null
  const [showGone, setShowGone] = useState(false)
  const all = useTenantConnections(showGone ? t.id : null)
  const gone = (all.data ?? []).filter((c) => c.status === 'disconnected')

  return (
    <section aria-labelledby="tenant-connect-h">
      <Card>
        <CardHeader
          title={
            <span id="tenant-connect-h" className="inline-flex items-center gap-2">
              <Plug className="size-4 text-fg-subtle" aria-hidden="true" />
              Owletly connect
            </span>
          }
          description="Channels this workspace sells on, its Meta inbox channels and its own integrations."
          actions={
            <Link to={`/connect?tab=connections&tenant=${t.id}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              Open in Connect
            </Link>
          }
        />
        <CardBody className="flex flex-col gap-5">
          {!enabled ? <p className="text-sm text-fg-muted">connect is switched off for this workspace (Modules above): nothing syncs and its pages answer 403.</p> : null}
          {connect.isPending ? (
            <Skeleton className="h-24" />
          ) : connect.isError ? (
            <ProblemNotice error={connect.error} onRetry={() => void connect.refetch()} retrying={connect.isFetching} compact />
          ) : (
            <>
              <div className="flex flex-wrap gap-2 text-xs" aria-label="Connect summary">
                <Badge tone={attention ? 'degraded' : 'neutral'}>{attention ? `${attention} ${attention === 1 ? 'needs' : 'need'} attention` : 'Nothing needs attention'}</Badge>
                <Badge tone={alerts ? 'degraded' : 'neutral'}>{plural(alerts, 'open alert')}</Badge>
                <Badge tone={dead ? 'down' : 'neutral'}>{plural(dead, 'dead webhook')}</Badge>
                {listed ? <Badge tone={failed ? 'degraded' : 'neutral'}>{plural(failed, 'failed import')}</Badge> : null}
                {reviews.length ? <Badge tone="degraded">{plural(reviews.length, 'privacy review')} waiting</Badge> : null}
              </div>
              {rows.length === 0 ? (
                <EmptyState size="sm" title="No channels connected" description="The owner connects Shopify, Daraz and the rest from Apps & channels in the console." />
              ) : (
                <ul className="divide-y divide-line rounded-md border border-line">
                  {rows.map(({ row, verdict }) => (
                    <li key={row.connection_id}>
                      <Link
                        to={`/connect?tab=connections&tenant=${t.id}&conn=${row.connection_id}`}
                        className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 outline-none hover:bg-fg/3 focus-visible:bg-fg/4 focus-visible:shadow-[inset_2px_0_0_var(--color-accent)]"
                      >
                        <span className="min-w-0 flex-1">
                          <PlatformName platform={row.platform} />
                          <span className="mt-0.5 block text-xs text-fg-subtle">
                            {STATUS_LABEL[row.status] ?? row.status}
                            {row.ops_killed ? ', stopped by ops' : ''}
                            {row.last_success_at ? (
                              <>
                                , last good sync <DateTime value={row.last_success_at} format="relative" />
                              </>
                            ) : ', never synced'}
                            {verdict.reasons[0] ? ` · ${verdict.reasons[0]}` : ''}
                          </span>
                        </span>
                        {reviewOf.has(row.connection_id) ? <Badge tone="degraded">Privacy review</Badge> : null}
                        {failedOf.get(row.connection_id) ? <Badge tone="degraded">{plural(failedOf.get(row.connection_id) ?? 0, 'failed import')}</Badge> : null}
                        <LevelPill verdict={verdict} />
                        <ChevronRight className="size-4 text-fg-subtle" aria-hidden="true" />
                      </Link>
                    </li>
                  ))}
                </ul>
              )}
            </>
          )}

          {reviews.length ? (
            <div role="status" className="flex flex-col gap-2 rounded-md border border-degraded/40 bg-degraded/6 p-3 text-sm">
              <p className="flex items-start gap-2 text-fg">
                <ShieldAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
                <span>
                  <span className="font-medium">{plural(reviews.length, 'connection waits', 'connections wait')} for your privacy review.</span>{' '}
                  <span className="text-fg-muted">The person who connected this shop’s Meta catalog asked Meta to delete their data. Disconnect it or keep it.</span>
                </span>
              </p>
              <ul className="flex flex-col gap-2">
                {reviews.map((r) => (
                  <li key={r.connection_id} className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                    <span className="min-w-0 flex-1">
                      <PlatformName platform={r.platform} />
                      <span className="mt-0.5 block text-xs text-fg-subtle">
                        Request <span className="font-mono">{r.ref}</span>
                        {r.at ? (
                          <>
                            , flagged <DateTime value={r.at} format="relative" />
                          </>
                        ) : null}
                      </span>
                    </span>
                    <ReviewActions review={r} onPick={setReview} compact />
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          <div className="flex flex-col gap-2">
            {!showGone ? (
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <Button size="sm" variant="ghost" icon={<History />} onClick={() => setShowGone(true)}>
                  Show disconnected connections{goneCount !== null ? ` (${count(goneCount)})` : ''}
                </Button>
                <span className="text-xs text-fg-subtle">Reads this workspace’s connections: recorded in its audit log with your access reason.</span>
              </div>
            ) : all.isPending ? (
              <Skeleton className="h-10" />
            ) : all.isError ? (
              <ProblemNotice error={all.error} onRetry={() => void all.refetch()} retrying={all.isFetching} compact />
            ) : gone.length === 0 ? (
              <p className="text-sm text-fg-subtle">No disconnected connections. Reading them was recorded in the workspace’s audit log.</p>
            ) : (
              <>
                <h4 className="text-sm font-medium text-fg">Disconnected</h4>
                <ul className="divide-y divide-line rounded-md border border-line" aria-label="Disconnected connections">
                  {gone.map((c) => (
                    <li key={c.id}>
                      <Link
                        to={`/connect?tab=connections&tenant=${t.id}&conn=${c.id}`}
                        className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 outline-none hover:bg-fg/3 focus-visible:bg-fg/4 focus-visible:shadow-[inset_2px_0_0_var(--color-accent)]"
                      >
                        <span className="min-w-0 flex-1">
                          <PlatformName platform={c.platform} />
                          <span className="mt-0.5 block text-xs text-fg-subtle">
                            {c.external_account_name || c.display_name || 'Account'}
                            {c.disconnected_at ? (
                              <>
                                , disconnected <DateTime value={c.disconnected_at} format="date" />
                              </>
                            ) : null}
                          </span>
                        </span>
                        <Badge tone="neutral">Disconnected</Badge>
                        <ChevronRight className="size-4 text-fg-subtle" aria-hidden="true" />
                      </Link>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </div>

          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="rounded-md border border-line p-3">
              <div className="mb-1 flex items-center justify-between gap-2">
                <h4 className="text-sm font-medium text-fg">Meta</h4>
                <Link to={`/connect?tab=meta&tenant=${t.id}`} className={buttonClass({ variant: 'link', size: 'sm' })}>
                  Details
                </Link>
              </div>
              {closer.isPending ? (
                <Skeleton className="h-8" />
              ) : closer.isError ? (
                <p className="text-sm text-fg-subtle">closer’s health could not be read.</p>
              ) : (meta && meta.assets) || channelText ? (
                <div className="flex flex-col gap-1 text-sm">
                  {channelText ? (
                    <span className="text-fg">{channelText} connected</span>
                  ) : !channelsRead ? (
                    <span className="text-xs text-degraded">The inbox channels could not be read: {healthUnreadReasonFor(channelHealth, t.id)}.</span>
                  ) : null}
                  {meta && meta.assets ? (
                    <>
                      <span className={channelText ? 'text-xs text-fg-subtle' : 'text-fg'}>
                        {plural(meta.assets, 'Page, account or number', 'Pages, accounts and numbers')} connected with one click
                      </span>
                      {metaProblems.length ? (
                        metaProblems.map((p) => (
                          <span key={p} className="text-xs text-degraded">
                            {p}
                          </span>
                        ))
                      ) : (
                        <span className="self-start">
                          <StatusPill status="ok" label="Tokens and webhooks fine" />
                        </span>
                      )}
                    </>
                  ) : !metaRead ? (
                    <span className="text-xs text-degraded">The one-click token and webhook health could not be read: {healthUnreadReasonFor(metaHealth, t.id)}.</span>
                  ) : (
                    <span className="text-xs text-fg-subtle">
                      {metaHealth.mode === 'simulator' ? 'Simulator channels (seeded or test IDs), not one-click' : 'Connected with a pasted token, not one-click'}: no token or
                      webhook health to show.
                    </span>
                  )}
                  {channels?.needs_attention ? (
                    <span className="text-xs text-degraded">{plural(channels.needs_attention, 'channel needs', 'channels need')} attention in the inbox settings</span>
                  ) : null}
                  {meta ? <span className="text-xs text-fg-subtle">Conversions API, 24 h: {count(meta.capi_sent_24h)} sent, {count(meta.capi_failed_24h)} failed</span> : null}
                </div>
              ) : !channelsRead ? (
                <p className="text-sm text-degraded">The connected channels could not be read: {healthUnreadReasonFor(channelHealth, t.id)}.</p>
              ) : (
                // "none" rests on the inbox-channel list, which every one-click asset is in too (closer attachChannel); an
                // unread one-click list is still noted under it (BUG-1029)
                <div className="flex flex-col gap-1">
                  <p className="text-sm text-fg-subtle">No Facebook, Instagram or WhatsApp connected.</p>
                  {!metaRead ? (
                    <p className="text-xs text-degraded">The one-click token and webhook health could not be read: {healthUnreadReasonFor(metaHealth, t.id)}.</p>
                  ) : null}
                </div>
              )}
            </div>
            <div className="rounded-md border border-line p-3">
              <div className="mb-1 flex items-center justify-between gap-2">
                <h4 className="text-sm font-medium text-fg">Open platform</h4>
                <Link to={`/connect?tab=open-platform&tenant=${t.id}`} className={buttonClass({ variant: 'link', size: 'sm' })}>
                  Details
                </Link>
              </div>
              {op ? (
                <div className="flex flex-col gap-1 text-sm">
                  <span className="text-fg">
                    {plural(op.webhook_endpoints, 'webhook endpoint')}
                    {op.endpoints_failing || op.endpoints_disabled ? <span className="text-degraded"> ({op.endpoints_failing} failing, {op.endpoints_disabled} disabled)</span> : null}
                  </span>
                  <span className="text-xs text-fg-subtle">
                    MCP, 24 h: {plural(op.mcp_requests_24h, 'request')}, {plural(op.mcp_errors_24h, 'error')}, {count(op.mcp_rate_limited_24h)} rate-limited
                  </span>
                  {op.mcp_last_call_at ? (
                    <span className="text-xs text-fg-subtle">
                      Last MCP call <DateTime value={op.mcp_last_call_at} format="relative" />
                    </span>
                  ) : null}
                </div>
              ) : (
                <p className="text-sm text-fg-subtle">No webhook endpoints and no MCP traffic in the last 24 hours.</p>
              )}
            </div>
          </div>
        </CardBody>
      </Card>
      <ResolveReviewDialog choice={review} onClose={() => setReview(null)} />
    </section>
  )
}
