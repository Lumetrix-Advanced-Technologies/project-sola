import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BellRing, ExternalLink, RefreshCw, Unplug } from 'lucide-react'
import { ops, opsKeys, type FlagState } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, DataTable, DateTime, Dialog, EmptyState, Field, Input, Select, Skeleton, StatusPill, Tooltip, buttonClass, cn, type Column } from '@owletly/ui'
import { ProblemNotice, SectionTitle, TableSkeleton } from '../../components/QueryState'
import { ScopePicker, useScopeLabel } from '../../components/ScopePicker'
import { NO_PERMISSION, useCan } from '../../lib/access'
import {
  META_CHANNEL_LABEL,
  STATUS_LABEL,
  channelSummary,
  dataDeletionStatusPath,
  healthRead,
  healthReadFor,
  healthUnreadReason,
  metaRowProblems,
  metaWorkspaceProblems,
  metaWorkspaceRows,
  parseChannelHealth,
  parseMetaHealth,
  platformLook,
  type MetaWorkspaceRow,
} from '../../lib/connect'
import {
  DELETION_STATUS_LOOK,
  META_APP_SOURCE_LABEL,
  metaAssetProblems,
  privacyReviewOverdue,
  secretState,
  type MetaAssetView,
  type MetaDeletionView,
  type MetaLoginView,
  type PrivacyReviewRow,
} from '../../lib/connectReads'
import { count, plural, shortId } from '../../lib/format'
import { TenantRef, useTenantLookup } from '../../lib/tenants'
import { FlagsPanel } from '../../panels/FlagsPanel'
import { JobRows } from './ConnectionDrawer'
import { useAppCredentials, useDataDeletions, usePrivacyReviews, useTenantMeta } from './data'
import { ResolveReviewDialog, ReviewActions, type ReviewChoice } from './PrivacyReview'
import { Fact, OutcomeLine, Provenance, ReasonDialog, ToneBadge, useModule, useRunAction, type ConnectCtx, type Outcome, SrOnlyHeader } from './shared'

const META_FLAGS = ['closer.meta_connect', 'closer.capi', 'connect.meta_catalog.enabled']
const API = import.meta.env.VITE_OWLETLY_API_URL ?? ''

type Pending =
  | { kind: 'disconnect'; label: string; input: Record<string, unknown> }
  | { kind: 'resubscribe' | 'refresh'; label: string; input: Record<string, unknown> }
  | null

/**
 * Meta, per workspace: the Facebook Pages, Instagram accounts and WhatsApp numbers connected to the inbox (closer), those
 * connected with one click with their tokens and webhook subscriptions, the Conversions API, Meta's data deletion
 * requests and the Meta catalog connections flagged for a privacy review. Live counters come from closer's health check
 * (`details.channels`: every inbox channel, one-click, pasted token, seeded or simulated; `details.meta_connect`: the
 * one-click assets, N-08); one workspace's logins and assets from GET /ops/v1/tenants/{tid}/connect/meta (audited);
 * requests and reviews from connect's and closer's ops reads.
 */
export function MetaTab({ ctx }: { ctx: ConnectCtx }) {
  const [params, setParams] = useSearchParams()
  const tenantId = params.get('tenant')
  const closer = useModule('closer')
  const meta = parseMetaHealth(closer.data?.health)
  const channels = parseChannelHealth(closer.data?.health)
  const rows = metaWorkspaceRows(meta.workspaces, channels.workspaces)
  const creds = useAppCredentials()
  const { byId } = useTenantLookup()
  const setTenant = (id: string | null) => {
    const sp = new URLSearchParams(params)
    if (id) sp.set('tenant', id)
    else sp.delete('tenant')
    setParams(sp, { replace: true })
  }
  const metaApp = creds.data?.byPlatform.get('meta_catalog') ?? null
  const appSecret = metaApp?.client_secret.set ? secretState(metaApp.client_secret) : null
  const problems = rows.filter((w) => metaRowProblems(w).length).length
  const connected = rows.filter((w) => w.assets > 0 || w.channels !== null).length
  const oneClick = meta.workspaces.filter((w) => w.assets > 0).length
  const has = (k: string) => Boolean(metaApp?.extras[k]?.set)

  const columns: Column<MetaWorkspaceRow>[] = [
    { id: 'tenant', header: 'Workspace', cell: (w) => <TenantRef id={w.tenant_id} byId={byId} /> },
    {
      id: 'channels',
      header: 'Inbox channels',
      cell: (w) => (w.channels && channelSummary(w.channels) ? <span className="text-xs text-fg">{channelSummary(w.channels)}</span> : <span className="text-fg-faint">—</span>),
    },
    { id: 'assets', header: 'With one click', align: 'right', cell: (w) => <span className="tabular-nums">{count(w.assets)}</span> },
    {
      id: 'state',
      header: 'Needs attention',
      cell: (w) => {
        const p = metaRowProblems(w)
        return p.length ? (
          <span className="flex flex-col gap-0.5 text-xs text-degraded">
            {p.map((x) => (
              <span key={x}>{x}</span>
            ))}
          </span>
        ) : (
          <StatusPill status="ok" label="Healthy" />
        )
      },
    },
    {
      id: 'capi',
      header: 'Conversions API, 24 h',
      hideOnMobile: true,
      cell: (w) => (
        <span className="text-xs text-fg-muted">
          {count(w.capi_sent_24h)} sent{w.capi_failed_24h ? <span className="text-down">, {count(w.capi_failed_24h)} failed</span> : ''}
        </span>
      ),
    },
    {
      id: 'wa',
      header: 'WhatsApp registration',
      hideOnMobile: true,
      cell: (w) => (w.registration_pending || w.registration_overdue ? <span className="text-xs text-degraded">{w.registration_pending} pending, {w.registration_overdue} overdue</span> : <span className="text-fg-faint">—</span>),
    },
  ]

  return (
    <div className="flex flex-col gap-8">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <Card>
          <CardBody>
            <dl className="flex flex-col gap-3">
              <Fact label="Graph API version (pinned)" value={<span className="font-mono">{meta.graphVersion ?? 'not reported'}</span>} />
              <Fact label="Mode" value={meta.mode === 'simulator' ? 'Simulator: TEST pages and numbers only' : meta.mode === 'live' ? 'Live Meta APIs' : meta.mode} />
            </dl>
          </CardBody>
        </Card>
        <Card>
          <CardBody>
            <dl className="flex flex-col gap-3">
              <Fact
                label="Owletly’s Meta app"
                value={
                  creds.isPending ? (
                    'Reading…'
                  ) : metaApp?.configured ? (
                    <>
                      {'From the server environment, OWLETLY_META_* (app '}
                      <span className="font-mono text-xs">{metaApp.client_id}</span>)
                      {appSecret && appSecret.tone !== 'ok' ? <span className={cn('block text-xs', appSecret.tone === 'down' ? 'text-down' : 'text-degraded')}>{appSecret.text}</span> : null}
                    </>
                  ) : creds.isError ? (
                    <span className="text-fg-subtle">Could not be read</span>
                  ) : (
                    <span className="text-degraded">Not set in the server environment (OWLETLY_META_APP_ID, _APP_SECRET, _VERIFY_TOKEN)</span>
                  )
                }
              />
              <Fact
                label="Configuration"
                value={
                  metaApp?.configured
                    ? [has('config_id') ? 'login config' : '', has('whatsapp_config_id') ? 'WhatsApp signup config' : '', has('verify_token') ? 'webhook verify token' : ''].filter(Boolean).join(', ') || 'none of the extras'
                    : '—'
                }
              />
            </dl>
          </CardBody>
        </Card>
        <Card>
          <CardBody>
            <dl className="flex flex-col gap-3">
              <Fact
                label="Workspaces with Meta"
                value={
                  <>
                    {count(connected)}
                    <span className="block text-xs text-fg-subtle">{count(oneClick)} with one click</span>
                  </>
                }
              />
              <Fact label="Needing attention" value={problems ? <span className="text-degraded">{count(problems)}</span> : 'None'} />
            </dl>
          </CardBody>
        </Card>
        <Card>
          <CardBody>
            <dl className="flex flex-col gap-3">
              <Fact label="Invalid tokens" value={count(meta.counts.invalid_tokens)} />
              <Fact label="Conversions API failed, 24 h" value={count(meta.counts.capi_failed_24h)} />
            </dl>
          </CardBody>
        </Card>
      </div>

      <section aria-labelledby="cx-meta-ws">
        <SectionTitle
          id="cx-meta-ws"
          description="Every Page, Instagram account and number connected to a workspace’s inbox (with one click, a pasted token, the demo seed or the simulator), and live counters from closer’s token and webhook check of the one-click ones (every few hours, or now with Check tokens). Choose a workspace to see its one-click Pages, Instagram accounts and numbers."
        >
          Workspaces
        </SectionTitle>
        {closer.isPending ? (
          <div className="rounded-lg border border-line bg-surface">
            <TableSkeleton rows={4} />
          </div>
        ) : closer.isError ? (
          <ProblemNotice error={closer.error} onRetry={() => void closer.refetch()} retrying={closer.isFetching} />
        ) : !meta.present && !channels.present ? (
          <EmptyState
            size="sm"
            title="closer reports no Meta health"
            description={meta.error ? `Its health check could not be read: ${meta.error}.` : 'The module may not be deployed, or Meta connect is not built into this owletly-core.'}
          />
        ) : (
          <div className="flex min-w-0 flex-col gap-2">
            {/* N-08 review: a list closer could not read is said so, never shown as "no workspace connected" */}
            {!healthRead(channels) ? (
              <p className="text-xs text-degraded">The inbox channels could not be read: {healthUnreadReason(channels)}. Only workspaces with one-click assets are listed.</p>
            ) : null}
            {!healthRead(meta) ? <p className="text-xs text-degraded">The one-click token and webhook counters could not be read: {healthUnreadReason(meta)}.</p> : null}
            {/* BUG-1028: closer caps both lists; the counts cover the workspaces listed, and one past the cap is not "none" */}
            {(healthRead(channels) && channels.truncated) || (healthRead(meta) && meta.truncated) ? (
              <p className="text-xs text-degraded">
                closer’s {channels.truncated && meta.truncated ? 'lists are' : channels.truncated ? 'inbox channel list is' : 'one-click list is'} capped: workspaces past the cap are not listed and not counted
                here. Open a workspace from its tenant page to read its Meta assets.
              </p>
            ) : null}
            <DataTable
              columns={columns}
              rows={rows}
              getRowId={(w) => w.tenant_id}
              onRowClick={(w) => setTenant(w.tenant_id)}
              selectedId={tenantId ?? undefined}
              density="compact"
              caption="Meta per workspace"
              empty={healthRead(channels) ? 'No workspace has connected Facebook, Instagram or WhatsApp.' : 'No workspace has connected Facebook, Instagram or WhatsApp with one click.'}
            />
          </div>
        )}
      </section>

      {tenantId ? (
        <WorkspaceMeta
          ctx={ctx}
          tenantId={tenantId}
          health={rows.find((w) => w.tenant_id === tenantId) ?? null}
          channelsRead={healthReadFor(channels, tenantId)}
          metaRead={healthReadFor(meta, tenantId)}
        />
      ) : null}

      <PrivacyReviews />

      <MetaFlags tenantId={tenantId} setTenantId={setTenant} />

      <DataDeletions />
    </div>
  )
}

const LOGIN_KIND: Record<string, string> = { whatsapp: 'WhatsApp business', facebook: 'Facebook Login for Business' }

function WorkspaceMeta({ ctx, tenantId, health, channelsRead, metaRead }: { ctx: ConnectCtx; tenantId: string; health: MetaWorkspaceRow | null; channelsRead: boolean; metaRead: boolean }) {
  const { byId } = useTenantLookup()
  const t = byId.get(tenantId)
  const q = useTenantMeta(tenantId)
  const v = q.data
  const can = useCan()
  const canRun = can('ops.action.run')
  const run = useRunAction('closer')
  const [pending, setPending] = useState<Pending>(null)
  const [capiOpen, setCapiOpen] = useState(false)
  const [review, setReview] = useState<ReviewChoice | null>(null)
  const [outcome, setOutcome] = useState<Outcome>(null)
  const name = t?.name ?? shortId(tenantId)
  const now = q.dataUpdatedAt || ctx.now
  const inbox = health?.channels ? channelSummary(health.channels) : ''

  const runQuiet = async (key: string, input: Record<string, unknown>, done: string) => {
    setOutcome(null)
    try {
      const res = await run(key, { input, tenant_id: tenantId })
      const warnings = ((res.result as { warnings?: unknown } | undefined)?.warnings ?? []) as string[]
      setOutcome({ tone: 'ok', text: warnings.length ? `${done} With warnings: ${warnings.join('; ')}` : done })
    } catch (e) {
      setOutcome({ tone: 'down', text: 'Refused.', error: e })
    }
  }

  const assetCols: Column<MetaAssetView>[] = [
    {
      id: 'name',
      header: 'Asset',
      cell: (a) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-fg">{a.name || shortId(a.id)}</span>
          <span className="text-xs text-fg-subtle">{META_CHANNEL_LABEL[a.channel] ?? a.channel}</span>
        </span>
      ),
    },
    {
      id: 'status',
      header: 'State',
      cell: (a) => {
        const p = metaAssetProblems(a, now)
        return (
          <span className="flex flex-col items-start gap-0.5">
            <Badge tone={a.status === 'active' ? (p.length ? 'degraded' : 'ok') : a.status === 'disconnected' ? 'neutral' : 'degraded'}>{a.status}</Badge>
            {p.length ? <span className="text-xs text-degraded">{p.join(', ')}</span> : null}
          </span>
        )
      },
    },
    {
      id: 'token',
      header: 'Token',
      hideOnMobile: true,
      cell: (a) => (
        <span className="flex flex-col text-xs">
          <span className="font-mono text-fg">{a.token_hint ?? '—'}</span>
          {a.status === 'disconnected' ? (
            <span className="text-fg-subtle">Token deleted</span>
          ) : (
            <span className={a.reauth_required || !a.token_valid ? 'text-down' : 'text-fg-subtle'}>
              {a.reauth_required ? 'Owner must reconnect' : !a.token_valid ? 'Invalid' : 'Valid'}
              {a.token_expires_at ? (
                <>
                  , expires <DateTime value={a.token_expires_at} format="date" />
                </>
              ) : ', does not expire'}
            </span>
          )}
          {a.token_checked_at ? (
            <span className="text-fg-subtle">
              Checked <DateTime value={a.token_checked_at} format="relative" />
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'sub',
      header: 'Webhooks',
      hideOnMobile: true,
      cell: (a) => (
        <span className="text-xs text-fg-muted" title={a.subscribed_fields.join(', ')}>
          {a.subscription_state}
          {a.subscribed_fields.length ? `, ${plural(a.subscribed_fields.length, 'field')}` : ''}
          {a.registration_state !== 'not_applicable' ? (
            <span className="block">
              number {a.registration_state}
              {a.register_by && a.registration_state === 'pending' ? (
                <>
                  {' '}
                  by <DateTime value={a.register_by} format="date" />
                </>
              ) : null}
            </span>
          ) : null}
          {a.info.quality_rating ? <span className="block">quality {a.info.quality_rating.toLowerCase()}</span> : null}
          {a.last_error ? <span className="block break-words text-down">{a.last_error}</span> : null}
        </span>
      ),
    },
    {
      id: 'act',
      header: <SrOnlyHeader>Actions</SrOnlyHeader>,
      align: 'right',
      cell: (a) =>
        a.status !== 'disconnected' && a.channel_account_id ? (
          <span className="flex justify-end gap-1">
            <Button size="sm" variant="ghost" disabled={!canRun} onClick={() => setPending({ kind: 'resubscribe', label: a.name, input: { channel_account_id: a.channel_account_id } })} aria-label={`Re-subscribe ${a.name}`}>
              Re-subscribe
            </Button>
            <Button size="sm" variant="ghost" disabled={!canRun} className="text-down" onClick={() => setPending({ kind: 'disconnect', label: a.name, input: { channel_account_id: a.channel_account_id } })} aria-label={`Disconnect ${a.name}`}>
              Disconnect
            </Button>
          </span>
        ) : null,
    },
  ]

  const loginCols: Column<MetaLoginView>[] = [
    {
      id: 'kind',
      header: 'Login',
      cell: (l) => (
        <span className="flex min-w-0 flex-col">
          <span className="text-fg">{LOGIN_KIND[l.kind] ?? l.kind}</span>
          <span className="truncate text-xs text-fg-subtle">{l.business_name ?? <span className="font-mono">{l.external_id}</span>}</span>
        </span>
      ),
    },
    { id: 'status', header: 'Status', cell: (l) => <Badge tone={l.status === 'active' ? 'ok' : l.status === 'reauth_required' ? 'down' : 'neutral'}>{l.status === 'reauth_required' ? 'Reconnect needed' : l.status}</Badge> },
    {
      id: 'token',
      header: 'Token',
      hideOnMobile: true,
      cell: (l) => (
        <span className="flex flex-col text-xs">
          <span className="font-mono text-fg">{l.token_hint ?? '—'}</span>
          <span className="text-fg-subtle">{l.token_type ? l.token_type.toLowerCase().replace(/_/g, ' ') : ''}</span>
          {l.last_error ? <span className="break-words text-down">{l.last_error}</span> : null}
        </span>
      ),
    },
    {
      id: 'exp',
      header: 'Token expires',
      cell: (l) =>
        l.expires_at ? (
          <span className={cn('text-xs', Date.parse(l.expires_at) - now < 7 * 86_400_000 ? 'text-degraded' : 'text-fg-muted')}>
            <DateTime value={l.expires_at} format="date" />
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">Never (system user)</span>
        ),
    },
    { id: 'scopes', header: 'Permissions', hideOnMobile: true, cell: (l) => <span className="text-xs text-fg-muted" title={l.scopes.join(', ')}>{plural(l.scopes.length, 'permission')}</span> },
    {
      id: 'act',
      header: <SrOnlyHeader>Actions</SrOnlyHeader>,
      align: 'right',
      cell: (l) =>
        l.status !== 'disconnected' ? (
          <span className="flex justify-end gap-1">
            <Button size="sm" variant="ghost" disabled={!canRun} onClick={() => setPending({ kind: 'refresh', label: 'this login', input: { login_id: l.id } })}>
              Check tokens
            </Button>
            <Button size="sm" variant="ghost" disabled={!canRun} className="text-down" onClick={() => setPending({ kind: 'disconnect', label: 'this login and its assets', input: { login_id: l.id } })}>
              Disconnect
            </Button>
          </span>
        ) : null,
    },
  ]

  return (
    <section aria-labelledby="cx-meta-one" className="flex flex-col gap-4 rounded-xl border border-line bg-surface p-4 sm:p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="cx-meta-one" className="font-display text-lg font-medium text-fg">
            {name}
          </h2>
          <p className="text-sm text-fg-muted">
            {inbox ? `Inbox: ${inbox} connected. ` : ''}
            {health && health.assets
              ? `${plural(health.assets, 'asset')} connected with one click. ${metaWorkspaceProblems(health).join('. ') || 'Tokens and webhooks are fine.'}`
              : !metaRead
                ? 'closer’s one-click health does not cover this workspace (its list is capped or could not be read): its one-click assets are listed below.'
                : inbox
                  ? 'None with one click: no Meta login, token or webhook subscription to check.'
                  : channelsRead
                    ? 'closer reports no Meta channel for this workspace.'
                    : 'closer reports no one-click Meta asset for this workspace; its inbox channels could not be read.'}
          </p>
        </div>
        <Link to={`/tenants/${tenantId}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
          Open the tenant
        </Link>
      </div>

      <div className="flex flex-wrap gap-2">
        <Tooltip content={!canRun ? NO_PERMISSION : 'Subscribe Owletly’s app to every Page and WhatsApp account of the workspace again.'}>
          <span className="inline-flex">
            <Button size="sm" variant="secondary" icon={<BellRing />} disabled={!canRun} onClick={() => setPending({ kind: 'resubscribe', label: 'every asset', input: {} })}>
              Re-subscribe all
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={!canRun ? NO_PERMISSION : 'debug_token every login, re-derive and re-seal page tokens, repair subscriptions, retry a pending WhatsApp registration.'}>
          <span className="inline-flex">
            <Button size="sm" variant="secondary" icon={<RefreshCw />} disabled={!canRun} onClick={() => setPending({ kind: 'refresh', label: 'every login', input: {} })}>
              Check all tokens
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
          <span className="inline-flex">
            <Button size="sm" variant="secondary" disabled={!canRun} onClick={() => setCapiOpen(true)}>
              Resend Conversions API events…
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
          <span className="inline-flex">
            <Button size="sm" variant="danger" icon={<Unplug />} disabled={!canRun} onClick={() => setPending({ kind: 'disconnect', label: 'every Meta login and asset', input: { all: true } })}>
              Disconnect everything…
            </Button>
          </span>
        </Tooltip>
      </div>
      <OutcomeLine outcome={outcome} />

      {q.isPending ? (
        <Skeleton className="h-32" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} compact />
      ) : v ? (
        <>
          <dl className="grid grid-cols-2 gap-x-4 gap-y-3 rounded-md border border-line px-3 py-2.5 sm:grid-cols-4">
            <Fact label="One-click Meta connect" value={v.enabled ? 'On' : <span className="text-degraded">Off (closer.meta_connect)</span>} />
            <Fact label="Meta app in use" value={v.app_source ? (META_APP_SOURCE_LABEL[v.app_source] ?? v.app_source) : v.app_ready ? 'Ready' : <span className="text-degraded">Not configured</span>} />
            <Fact
              label="Conversions API"
              value={
                <>
                  {v.capi.enabled ? (v.capi.mode === 'all_orders' ? 'Every order' : v.capi.mode === 'meta_sources' ? 'Meta-sourced orders' : 'Off') : 'Off'}
                  <span className="block text-xs text-fg-subtle">
                    24 h: {count(v.capi.sent_24h)} sent, <span className={v.capi.failed_24h ? 'text-down' : undefined}>{count(v.capi.failed_24h)} failed</span>, {count(v.capi.pending)} waiting
                  </span>
                </>
              }
            />
            <Fact label="Graph API version" value={<span className="font-mono">{v.graph_version ?? '—'}</span>} />
          </dl>
          {v.warnings.length ? <p className="text-xs text-degraded">{v.warnings.join(' ')}</p> : null}

          {v.catalog_connections.length ? (
            <div className="flex flex-col gap-2">
              <h3 className="text-sm font-medium text-fg">Meta catalog connections (connect)</h3>
              <ul className="divide-y divide-line rounded-md border border-line">
                {v.catalog_connections.map((c) => (
                  <li key={c.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2.5">
                    <span className="min-w-0 flex-1">
                      <Link to={`/connect?tab=connections&tenant=${tenantId}&conn=${c.id}`} className="text-sm text-fg underline-offset-2 hover:underline">
                        {c.external_account_name || c.display_name || platformLook(c.platform).short}
                      </Link>
                      <span className="block text-xs text-fg-subtle">
                        {STATUS_LABEL[c.status] ?? c.status}
                        {c.privacy_review ? ` · waiting for a privacy review (request ${c.privacy_review.ref})` : ''}
                        {c.privacy_review?.disconnected_at ? (
                          <>
                            {' '}
                            · disconnected automatically <DateTime value={c.privacy_review.disconnected_at} format="date" />
                          </>
                        ) : null}
                        {c.privacy_review?.due_at ? (
                          <>
                            {' '}
                            · decide by <DateTime value={c.privacy_review.due_at} format="date" />
                          </>
                        ) : null}
                      </span>
                    </span>
                    {c.privacy_review && privacyReviewOverdue(c.privacy_review) ? <Badge tone="down">Review overdue</Badge> : null}
                    {c.privacy_review ? <ReviewActions review={{ tenant_id: tenantId, connection_id: c.id, platform: c.platform, ref: c.privacy_review.ref }} onPick={setReview} /> : null}
                  </li>
                ))}
              </ul>
              <p className="text-xs text-fg-subtle">Disconnecting Meta here does not touch them: they are connections of the shop’s catalog.</p>
            </div>
          ) : null}

          <div>
            <h3 className="mb-2 text-sm font-medium text-fg">Pages, Instagram accounts and numbers</h3>
            <div className="min-w-0">
              <DataTable columns={assetCols} rows={v.assets} getRowId={(a) => a.id} density="compact" caption="Meta assets" empty="None connected." />
            </div>
          </div>
          <div>
            <h3 className="mb-2 text-sm font-medium text-fg">Logins and their tokens</h3>
            <div className="min-w-0">
              <DataTable columns={loginCols} rows={v.logins} getRowId={(l) => l.id} density="compact" caption="Meta logins" empty="None." />
            </div>
          </div>
          <Provenance>From closer’s Meta connect, as it stands now. Reading it was recorded in this workspace’s audit log. Only masked token hints and ids are shown, never the person behind a login.</Provenance>
        </>
      ) : null}

      <ReasonDialog
        open={pending !== null}
        onClose={() => setPending(null)}
        tone={pending?.kind === 'disconnect' ? 'danger' : 'default'}
        title={pending?.kind === 'disconnect' ? `Disconnect ${pending.label}?` : pending?.kind === 'refresh' ? `Check the tokens of ${pending.label}?` : `Re-subscribe ${pending?.label ?? ''}?`}
        description={
          pending?.kind === 'disconnect'
            ? 'Webhooks are unsubscribed, the sealed tokens and PINs are deleted and the inbox channels are disconnected (a Page takes its Instagram account along). Conversations, messages and orders stay. The owner connects again from Apps & channels.'
            : pending?.kind === 'refresh'
              ? 'Asks Meta whether each token is still valid, re-seals it with the current vault key and repairs missing webhook subscriptions. An invalid login asks the owner to reconnect.'
              : 'Subscribes Owletly’s Meta app to the webhooks again (messages, postbacks, referrals, deliveries, reads, feed).'
        }
        requireText={pending?.kind === 'disconnect' ? (t?.slug ?? undefined) : undefined}
        reasonRequired={pending?.kind === 'disconnect'}
        confirmLabel={pending?.kind === 'disconnect' ? 'Disconnect' : pending?.kind === 'refresh' ? 'Check tokens' : 'Re-subscribe'}
        onConfirm={async (reason) => {
          if (!pending) return
          if (pending.kind === 'disconnect') {
            await run('closer.meta_disconnect', { input: { ...pending.input, reason }, tenant_id: tenantId, confirm: true, reason })
            setOutcome({ tone: 'ok', text: `Disconnected ${pending.label}.` })
          } else {
            const key = pending.kind === 'refresh' ? 'closer.meta_refresh_tokens' : 'closer.meta_resubscribe'
            setPending(null)
            await runQuiet(key, pending.input, pending.kind === 'refresh' ? 'Tokens checked.' : 'Webhooks subscribed again.')
            return
          }
          setPending(null)
        }}
      />
      <CapiDialog
        open={capiOpen}
        onClose={() => setCapiOpen(false)}
        workspace={name}
        onRun={async (input, reason) => {
          const res = await run('closer.capi_resend', { input, tenant_id: tenantId, reason: reason || undefined })
          const r = (res.result ?? {}) as Record<string, unknown>
          setOutcome({ tone: 'ok', text: `Conversions API events queued again${typeof r.queued === 'number' ? `: ${r.queued}` : ''}. Meta deduplicates on the event id.` })
        }}
      />
      <ResolveReviewDialog choice={review} onClose={() => setReview(null)} />
    </section>
  )
}

/**
 * Meta catalog connections flagged for an operator's privacy review (GET /ops/v1/connect/privacy-reviews): the person who
 * connected the catalog asked Meta to delete their data. P2i (NEW-16, CF-29): connect disconnects the catalog at once
 * and the owner can reconnect it in one click; the operator confirms or keeps it before the deadline (overdue first).
 */
export function PrivacyReviews() {
  const q = usePrivacyReviews()
  const { byId } = useTenantLookup()
  const [choice, setChoice] = useState<ReviewChoice | null>(null)
  const rows = q.data ?? []
  const cols: Column<PrivacyReviewRow>[] = [
    { id: 'tenant', header: 'Workspace', cell: (r) => <TenantRef id={r.tenant_id} byId={byId} /> },
    {
      id: 'conn',
      header: 'Connection',
      cell: (r) => (
        <Link to={`/connect?tab=connections&tenant=${r.tenant_id}&conn=${r.connection_id}`} className="flex min-w-0 flex-col underline-offset-2 hover:underline">
          <span className="text-fg">{platformLook(r.platform).short}</span>
          <span className="font-mono text-2xs text-fg-subtle">{shortId(r.connection_id)}</span>
        </Link>
      ),
    },
    {
      id: 'ref',
      header: 'Request',
      hideOnMobile: true,
      cell: (r) => (
        <span className="flex flex-col text-xs">
          <span className="font-mono text-fg">{r.ref}</span>
          {r.at ? (
            <span className="text-fg-subtle">
              Flagged <DateTime value={r.at} format="relative" />
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'due',
      header: 'Decide by',
      cell: (r) =>
        r.due_at ? (
          <span className="flex flex-col text-xs">
            <Badge tone={r.overdue ? 'down' : 'degraded'}>{r.overdue ? 'Overdue' : 'Open'}</Badge>
            <span className="mt-0.5 text-fg-subtle">
              <DateTime value={r.due_at} format="date" />
            </span>
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">no deadline</span>
        ),
    },
    {
      id: 'status',
      header: 'Catalog',
      hideOnMobile: true,
      cell: (r) =>
        r.disconnected_at ? (
          <span className="flex flex-col text-xs">
            <Badge tone="neutral">Disconnected automatically</Badge>
            <span className="mt-0.5 text-fg-subtle">
              <DateTime value={r.disconnected_at} format="relative" />, owner can reconnect
            </span>
          </span>
        ) : (
          <Badge tone={r.status === 'active' ? 'ok' : 'neutral'}>{STATUS_LABEL[r.status] ?? r.status}</Badge>
        ),
    },
    { id: 'act', header: <SrOnlyHeader>Decide</SrOnlyHeader>, align: 'right', cell: (r) => <ReviewActions review={{ ...r, disconnected: Boolean(r.disconnected_at) }} onPick={setChoice} compact /> },
  ]
  return (
    <section aria-labelledby="cx-meta-reviews-h" id="cx-meta-reviews" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="cx-meta-reviews-h"
        description="A person who connected a shop’s Meta catalog asked Meta to delete their data. Their data is erased at once and the catalog is disconnected automatically; the owner was told and can reconnect it with another admin in one click. Confirm the disconnection, or keep the connection when the catalog no longer depends on that person, before the deadline."
      >
        Privacy reviews
      </SectionTitle>
      {q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <div className="min-w-0">
          <DataTable columns={cols} rows={rows} loading={q.isPending} getRowId={(r) => r.connection_id} density="compact" caption="Connections waiting for a privacy review" empty="No connection waits for a privacy review." />
        </div>
      )}
      <ResolveReviewDialog choice={choice} onClose={() => setChoice(null)} />
    </section>
  )
}

function CapiDialog({ open, onClose, workspace, onRun }: { open: boolean; onClose: () => void; workspace: string; onRun: (input: Record<string, unknown>, reason: string) => Promise<void> }) {
  const [orderId, setOrderId] = useState('')
  const [hours, setHours] = useState('24')
  const [failedOnly, setFailedOnly] = useState(true)
  const [reason, setReason] = useState('')
  const [running, setRunning] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const h = Number(hours)
  const invalid = !orderId.trim() && (!Number.isInteger(h) || h < 1 || h > 168)
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={`Resend Conversions API events for ${workspace}`}
      description="One order, or every event of the last hours (at most 168: Meta refuses events older than 7 days). Meta deduplicates on the event id, so a resend never double counts."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={running}
            disabled={invalid}
            onClick={async () => {
              setRunning(true)
              setError(null)
              try {
                await onRun(orderId.trim() ? { order_id: orderId.trim(), failed_only: failedOnly } : { since_hours: h, failed_only: failedOnly }, reason.trim())
                onClose()
              } catch (e) {
                setError(e)
              } finally {
                setRunning(false)
              }
            }}
          >
            Resend
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <Field label="Order id" help="Leave empty to resend by time instead.">
          <Input value={orderId} className="font-mono" spellCheck={false} onChange={(e) => setOrderId(e.target.value)} placeholder="01a2…" />
        </Field>
        <Field label="Last hours" error={!orderId.trim() && invalid ? 'Between 1 and 168.' : undefined}>
          <Input type="number" min={1} max={168} value={hours} disabled={Boolean(orderId.trim())} onChange={(e) => setHours(e.target.value)} />
        </Field>
        <Checkbox label="Only events that failed" checked={failedOnly} onChange={(e) => setFailedOnly(e.target.checked)} />
        <Field label="Reason" help="Optional. Recorded in the audit log.">
          <Input value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />
        </Field>
        {error ? <ProblemNotice error={error} compact /> : null}
      </div>
    </Dialog>
  )
}

/** closer's and connect's Meta switches, for every workspace or one (the generic flags panel). */
function MetaFlags({ tenantId, setTenantId }: { tenantId: string | null; setTenantId: (id: string | null) => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const can = useCan()
  const scopeLabel = useScopeLabel(tenantId)
  const [reason, setReason] = useState('')
  const closer = useOwletlyQuery(opsKeys.flags('closer', tenantId), (c, { signal }) => ops.moduleFlags(c, 'closer', tenantId, { signal }))
  const connect = useOwletlyQuery(opsKeys.flags('connect', tenantId), (c, { signal }) => ops.moduleFlags(c, 'connect', tenantId, { signal }))
  const flags: FlagState[] = [...(closer.data?.data ?? []), ...(connect.data?.data ?? [])].filter((f) => META_FLAGS.includes(f.key)).sort((a, b) => META_FLAGS.indexOf(a.key) - META_FLAGS.indexOf(b.key))
  return (
    <section aria-labelledby="cx-meta-flags" className="flex flex-col gap-3">
      <SectionTitle id="cx-meta-flags" description="One-click connect, the Conversions API and the Meta catalog. Connected accounts keep working when one-click connect is off.">
        Meta switches
      </SectionTitle>
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
        <ScopePicker value={tenantId} onChange={setTenantId} label="Toggling for" />
        <p className="text-xs text-fg-subtle">{tenantId ? 'A workspace override beats the global value.' : 'Global values apply to every workspace without an override.'}</p>
      </div>
      {closer.isPending || connect.isPending ? (
        <Skeleton className="h-40" />
      ) : closer.isError || connect.isError ? (
        <ProblemNotice error={closer.error ?? connect.error} onRetry={() => void Promise.all([closer.refetch(), connect.refetch()])} />
      ) : (
        <FlagsPanel
          flags={flags}
          layer={tenantId ? 'tenant' : 'global'}
          scopeLabel={scopeLabel}
          readOnly={!can('ops.flag.write')}
          toolbar={
            can('ops.flag.write') ? (
              <Field label="Reason for changes" help="Optional. Sent with every toggle below and kept in the audit log." inline>
                <Input size="sm" value={reason} maxLength={300} onChange={(e) => setReason(e.target.value)} placeholder="INC-0009: CAPI misreporting" />
              </Field>
            ) : (
              <p className="text-sm text-fg-muted">{NO_PERMISSION}</p>
            )
          }
          onChange={async (key, value) => {
            if (value === null) await ops.clearFlag(client, key, tenantId, reason.trim() || undefined)
            else await ops.putFlag(client, { key, value, tenant_id: tenantId, reason: reason.trim() || undefined })
            await qc.invalidateQueries({ queryKey: ['ops', 'flags'] })
            void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
            void qc.invalidateQueries({ queryKey: opsKeys.module('closer'), exact: true })
            void qc.invalidateQueries({ queryKey: opsKeys.module('connect'), exact: true })
          }}
        />
      )}
    </section>
  )
}

const DELETION_FILTERS = [
  { value: 'failed', label: 'Needs attention' },
  { value: 'received', label: 'Erasing' },
  { value: 'completed', label: 'Completed' },
]

/**
 * Meta's data deletion and deauthorize requests (closer, global; GET /ops/v1/connect/meta/data-deletions): what each one
 * erased, the Meta catalog connections it flagged, and the erasure jobs that ran out of attempts.
 */
function DataDeletions() {
  const { byId } = useTenantLookup()
  const [status, setStatus] = useState<string | null>(null)
  const [choice, setChoice] = useState<ReviewChoice | null>(null)
  const q = useDataDeletions(status)
  const jobs = useOwletlyQuery(opsKeys.moduleJobs('closer', { kind: 'closer.meta_data_deletion', limit: 50 }), (c, { signal }) => ops.moduleJobs(c, 'closer', { kind: 'closer.meta_data_deletion', limit: 50 }, { signal }), { staleTime: 15_000 })
  const stuck = (jobs.data?.data ?? []).filter((j) => j.status === 'dead' || j.status === 'failed')

  const cols: Column<MetaDeletionView>[] = [
    {
      id: 'at',
      header: 'Requested',
      cell: (r) => (
        <span className="flex flex-col text-xs">
          <DateTime value={r.requested_at} format="datetime" />
          <span className="text-fg-subtle">{r.kind === 'deauthorize' ? 'Removed the app' : 'Data deletion'}</span>
        </span>
      ),
    },
    {
      id: 'code',
      header: 'Confirmation code',
      cell: (r) => (
        <a href={`${API}${dataDeletionStatusPath(r.confirmation_code)}`} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 font-mono text-xs text-fg underline-offset-2 hover:underline">
          {r.confirmation_code}
          <ExternalLink className="size-3" aria-hidden="true" />
          <span className="sr-only">(opens the public status page in a new tab)</span>
        </a>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      cell: (r) => {
        const look = DELETION_STATUS_LOOK[r.status] ?? { label: r.status, tone: 'neutral' as const }
        return (
          <span className="flex flex-col items-start gap-0.5">
            <ToneBadge tone={look.tone}>{look.label}</ToneBadge>
            {r.attempts > 1 || r.last_error ? (
              <span className="text-xs text-fg-subtle">
                {plural(r.attempts, 'attempt')}
                {r.last_error ? <span className="block max-w-64 break-words text-down">{r.last_error}</span> : null}
              </span>
            ) : null}
          </span>
        )
      },
    },
    {
      id: 'ws',
      header: 'Workspaces',
      hideOnMobile: true,
      cell: (r) =>
        r.workspace_ids.length ? (
          <span className="flex flex-col gap-0.5 text-xs">
            {r.workspace_ids.slice(0, 3).map((id) => (
              <TenantRef key={id} id={id} byId={byId} />
            ))}
            {r.workspace_ids.length > 3 ? <span className="text-fg-subtle">and {r.workspace_ids.length - 3} more</span> : null}
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">None matched</span>
        ),
    },
    {
      id: 'erased',
      header: 'Erased',
      hideOnMobile: true,
      cell: (r) => (
        <span className="text-xs text-fg-muted">
          {plural(r.logins_erased, 'login')}, {plural(r.assets_disconnected, 'asset')} disconnected
        </span>
      ),
    },
    {
      id: 'catalog',
      header: 'Meta catalog',
      cell: (r) =>
        r.catalog_reviews.length ? (
          <span className="flex flex-col gap-1.5">
            {r.catalog_reviews.map((rv) => (
              <span key={rv.connection_id} className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <span className="text-xs text-degraded">
                  Waiting: <TenantRef id={rv.tenant_id} byId={byId} />
                </span>
                <ReviewActions review={rv} onPick={setChoice} compact />
              </span>
            ))}
          </span>
        ) : r.catalog_flagged ? (
          <span className="text-xs text-fg-subtle">{plural(r.catalog_flagged, 'catalog')} flagged, all reviewed</span>
        ) : (
          <span className="text-xs text-fg-faint">None</span>
        ),
    },
  ]

  return (
    <section aria-labelledby="cx-meta-dd" className="flex flex-col gap-3">
      <SectionTitle
        id="cx-meta-dd"
        description="When a person removes Owletly in their Facebook settings, Meta asks Owletly to delete their data. Their login’s tokens are erased in every workspace and the assets connected with it are disconnected; conversations and orders stay with the shop. A Meta catalog they connected is flagged for your review."
        aside={
          <div className="flex items-center gap-2">
            <label htmlFor="cx-dd-status" className="text-xs text-fg-subtle">
              Status
            </label>
            <Select id="cx-dd-status" size="sm" className="min-w-40" value={status ?? ''} options={[{ value: '', label: 'Any status' }, ...DELETION_FILTERS]} onChange={(e) => setStatus(e.target.value || null)} />
          </div>
        }
      >
        Data deletion requests
      </SectionTitle>
      {stuck.length ? (
        <Card className="border-down/40">
          <CardHeader title="Erasures that need attention" description="The erasure job ran out of attempts or is retrying: read its error, fix, retry. The person’s status page says “needs attention” meanwhile." />
          <CardBody>
            <JobRows jobs={stuck} />
          </CardBody>
        </Card>
      ) : null}
      {q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <div className="min-w-0">
          <DataTable
            columns={cols}
            rows={q.rows}
            loading={q.isPending}
            getRowId={(r) => r.id}
            density="compact"
            caption="Meta data deletion requests"
            empty={status ? 'No request with this status.' : 'Meta has sent no data deletion request yet.'}
          />
        </div>
      )}
      <div className="flex flex-wrap items-center gap-3">
        {q.hasNextPage ? (
          <Button size="sm" variant="secondary" loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
            Load older requests
          </Button>
        ) : null}
        <p className="text-xs text-fg-subtle">
          {jobs.data ? `${plural((jobs.data.data ?? []).length, 'erasure job')} among the latest 50, ${count(stuck.length)} stuck. ` : ''}A request stores only an HMAC of the person’s id, never the id.
        </p>
      </div>
      <ResolveReviewDialog choice={choice} onClose={() => setChoice(null)} />
    </section>
  )
}
