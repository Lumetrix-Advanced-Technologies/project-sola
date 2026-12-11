import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, KeyRound, RotateCcw } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type FlagState, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardHeader, DataTable, DateTime, Field, Input, Skeleton, StatTile, Tooltip, buttonClass, useToast, type Column, type JSONSchema } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { ScopePicker, useScopeLabel } from '../../components/ScopePicker'
import { auditedKey, useAuditedQuery } from '../../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { SCOPE_LABEL, mcpCallsFromAudit, type McpCall, type OpenPlatformTenant, type ProblemEndpoint } from '../../lib/connect'
import { type ApiKeyView } from '../../lib/connectReads'
import { count, plural, shortId } from '../../lib/format'
import { globalOnlyPaths, markGlobalOnly } from '../../lib/schema'
import { TenantRef, useTenantLookup } from '../../lib/tenants'
import { FlagsPanel } from '../../panels/FlagsPanel'
import { SettingsPanel } from '../../panels/SettingsPanel'
import { patchFromChanges } from '../module/SettingsTab'
import { useAuditByAction, useTenantApiKeys } from './data'
import { OAuthClients } from './OAuthClients'
import { OutcomeLine, Provenance, ReasonDialog, useModule, useRunAction, type ConnectCtx, type Outcome, SrOnlyHeader } from './shared'

const OP_FLAGS = ['connect.open_platform.mcp', 'connect.open_platform.webhooks', 'connect.listing_ai', 'identity.api_keys']
const pct = (r: number) => `${Math.round(r * 1000) / 10} %`

/**
 * The open platform across workspaces (ADR-0025 §5-§6): outbound webhook endpoints and their health, the MCP server's
 * traffic and errors, each workspace's API keys (prefix and scopes only), the switches and the rate limits.
 * Problems here are the owner's to fix and never make connect degraded; operators watch for floods and broken endpoints.
 */
export function OpenPlatformTab({ ctx }: { ctx: ConnectCtx }) {
  const [params, setParams] = useSearchParams()
  const tenantId = params.get('tenant')
  const { byId } = useTenantLookup()
  const identity = useModule('identity')
  const op = ctx.health.openPlatform
  const totals = op?.totals ?? {}
  const activeKeys = (identity.data?.health.details as { active_api_keys?: unknown } | undefined)?.active_api_keys
  const setTenant = (id: string | null) => {
    const sp = new URLSearchParams(params)
    if (id) sp.set('tenant', id)
    else sp.delete('tenant')
    setParams(sp, { replace: true })
  }

  const cols: Column<OpenPlatformTenant>[] = [
    { id: 'tenant', header: 'Workspace', cell: (t) => <TenantRef id={t.tenant_id} byId={byId} /> },
    {
      id: 'endpoints',
      header: 'Webhook endpoints',
      cell: (t) => (
        <span className="text-xs">
          <span className="text-fg">{count(t.webhook_endpoints)}</span>
          {t.endpoints_failing ? <span className="text-degraded">, {t.endpoints_failing} failing</span> : null}
          {t.endpoints_disabled ? <span className="text-down">, {t.endpoints_disabled} disabled{t.endpoints_auto_disabled ? ` (${t.endpoints_auto_disabled} automatically)` : ''}</span> : null}
        </span>
      ),
    },
    {
      id: 'deliveries',
      header: 'Deliveries',
      hideOnMobile: true,
      cell: (t) => (
        <span className="text-xs text-fg-muted">
          {count(t.deliveries_pending)} waiting{t.deliveries_failed_24h ? <span className="text-down">, {count(t.deliveries_failed_24h)} failed 24 h</span> : ''}
        </span>
      ),
    },
    {
      id: 'mcp',
      header: 'MCP, 24 h',
      cell: (t) =>
        t.mcp_requests_24h ? (
          <span className="flex flex-col text-xs">
            <span className="text-fg">
              {plural(t.mcp_requests_24h, 'request')}, {plural(t.mcp_tool_calls_24h, 'tool call')}
            </span>
            <span className={t.mcp_error_rate > 0.2 ? 'text-down' : 'text-fg-subtle'}>
              {plural(t.mcp_errors_24h, 'error')} ({pct(t.mcp_error_rate)}), {count(t.mcp_refused_24h)} refused, {count(t.mcp_rate_limited_24h)} rate-limited
            </span>
          </span>
        ) : (
          <span className="text-xs text-fg-faint">No traffic</span>
        ),
    },
    { id: 'last', header: 'Last MCP call', hideOnMobile: true, cell: (t) => (t.mcp_last_call_at ? <span className="text-xs text-fg-muted"><DateTime value={t.mcp_last_call_at} format="relative" /></span> : <span className="text-fg-faint">—</span>) },
  ]

  return (
    <div className="flex flex-col gap-8">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile label="Webhook endpoints" value={count(totals.webhook_endpoints ?? 0)} hint={`${count(totals.endpoints_failing ?? 0)} failing, ${count(totals.endpoints_disabled ?? 0)} disabled`} />
        <StatTile label="Deliveries" value={count(totals.deliveries_pending ?? 0)} hint={`waiting; ${count(totals.deliveries_failed_24h ?? 0)} failed in 24 h`} />
        <StatTile label="MCP requests, 24 h" value={count(totals.mcp_requests_24h ?? 0)} hint={`${count(totals.mcp_errors_24h ?? 0)} errors, ${count(totals.mcp_rate_limited_24h ?? 0)} rate-limited`} />
        <StatTile label="Active API keys" value={typeof activeKeys === 'number' ? count(activeKeys) : '—'} hint="Every workspace (identity)" />
      </div>
      {ctx.health.openPlatformError ? <ProblemNotice error={new Error(`connect could not read the open platform’s health: ${ctx.health.openPlatformError}`)} compact /> : null}

      <section aria-labelledby="cx-op-ws">
        <SectionTitle id="cx-op-ws" description="Workspaces with webhook endpoints or MCP traffic. Choose one to see its API keys and its assistants’ write calls.">
          Workspaces
        </SectionTitle>
        <div className="min-w-0">
          <DataTable
            columns={cols}
            rows={op?.tenants ?? []}
            getRowId={(t) => t.tenant_id}
            onRowClick={(t) => setTenant(t.tenant_id)}
            selectedId={tenantId ?? undefined}
            density="compact"
            caption="Open platform per workspace"
            empty="No workspace uses webhooks or the MCP server yet."
          />
        </div>
      </section>

      <ProblemEndpoints endpoints={op?.problem_endpoints ?? []} />

      <OAuthClients />

      {tenantId ? <WorkspaceOpenPlatform tenantId={tenantId} /> : null}

      <OpenPlatformFlags tenantId={tenantId} setTenantId={setTenant} />
      <OpenPlatformSettings ctx={ctx} tenantId={tenantId} setTenantId={setTenant} />
    </div>
  )
}

function ProblemEndpoints({ endpoints }: { endpoints: ProblemEndpoint[] }) {
  const { byId } = useTenantLookup()
  const can = useCan()
  const run = useRunAction('connect')
  const { toast } = useToast()
  const [disabling, setDisabling] = useState<ProblemEndpoint | null>(null)
  const cols: Column<ProblemEndpoint>[] = [
    { id: 'tenant', header: 'Workspace', cell: (e) => <TenantRef id={e.tenant_id} byId={byId} /> },
    { id: 'host', header: 'Host', cell: (e) => <span className="font-mono text-xs text-fg">{e.host}</span> },
    { id: 'status', header: 'State', cell: (e) => <Badge tone={e.status === 'disabled' ? 'down' : 'degraded'}>{e.status === 'disabled' ? `Disabled${e.disabled_reason ? ` (${e.disabled_reason})` : ''}` : 'Failing'}</Badge> },
    { id: 'fails', header: 'Failures in a row', align: 'right', hideOnMobile: true, cell: (e) => <span className="tabular-nums">{count(e.consecutive_failures)}</span> },
    { id: 'since', header: 'Failing since', hideOnMobile: true, cell: (e) => (e.failing_since ? <DateTime value={e.failing_since} format="relative" /> : '—') },
    { id: 'err', header: 'Last error', hideOnMobile: true, cell: (e) => (e.last_error ? <span className="line-clamp-1 max-w-64 font-mono text-2xs text-down" title={e.last_error}>{e.last_error}</span> : '—') },
    {
      id: 'act',
      header: <SrOnlyHeader>Actions</SrOnlyHeader>,
      align: 'right',
      cell: (e) =>
        e.status !== 'disabled' ? (
          <Tooltip content={can('ops.action.run') ? 'Stop deliveries to it; the owner can enable it again' : NO_PERMISSION}>
            <span className="inline-flex">
              <Button size="sm" variant="ghost" icon={<Ban />} disabled={!can('ops.action.run')} onClick={() => setDisabling(e)} aria-label={`Disable the endpoint at ${e.host}`}>
                Disable
              </Button>
            </span>
          </Tooltip>
        ) : null,
    },
  ]
  return (
    <section aria-labelledby="cx-op-ep">
      <SectionTitle id="cx-op-ep" description="Endpoints that keep failing or were disabled. Only the host is shown: a receiver’s path can carry its own secret. Endpoints disable themselves after repeated failures and the owner is told.">
        Failing and disabled webhook endpoints
      </SectionTitle>
      <div className="min-w-0">
        <DataTable columns={cols} rows={endpoints} getRowId={(e) => e.endpoint_id} density="compact" caption="Problem webhook endpoints" empty="Every endpoint is delivering." />
      </div>
      <ReasonDialog
        open={disabling !== null}
        onClose={() => setDisabling(null)}
        tone="danger"
        title={disabling ? `Disable the endpoint at ${disabling.host}?` : ''}
        description="Deliveries to it stop and its pending deliveries are cancelled; nothing is deleted. The owner sees a notice and can enable it again from the console."
        reasonRequired
        confirmLabel="Disable endpoint"
        onConfirm={async (reason) => {
          if (!disabling) return
          await run('connect.disable_webhook_endpoint', { input: { endpoint_id: disabling.endpoint_id, reason }, tenant_id: disabling.tenant_id, reason })
          toast({ tone: 'degraded', title: 'Endpoint disabled', description: disabling.host })
          setDisabling(null)
        }}
      />
    </section>
  )
}

function WorkspaceOpenPlatform({ tenantId }: { tenantId: string }) {
  const { byId } = useTenantLookup()
  const t = byId.get(tenantId)
  const keysQ = useTenantApiKeys(tenantId)
  const mcpQ = useAuditByAction('connect.mcp.tool_called', tenantId, { limit: 50 })
  const keys = keysQ.data ?? []
  const calls = mcpCallsFromAudit(mcpQ.data?.data ?? [])
  const prefixOf = new Map(keys.map((k) => [k.id, k.prefix]))
  const can = useCan()
  const canRun = can('ops.action.run')
  const identityRun = useRunAction('identity')
  const connectRun = useRunAction('connect')
  const [revokeOpen, setRevokeOpen] = useState(false)
  const [deliveryId, setDeliveryId] = useState('')
  const [outcome, setOutcome] = useState<Outcome>(null)
  const [replaying, setReplaying] = useState(false)
  const [showRevoked, setShowRevoked] = useState(false)
  const [allCalls, setAllCalls] = useState(false)
  const name = t?.name ?? shortId(tenantId)
  const active = keys.filter((k) => !k.revoked_at)
  const revoked = keys.filter((k) => k.revoked_at)
  const shownKeys = showRevoked ? [...active, ...revoked] : active
  const shownCalls = allCalls ? calls : calls.slice(0, 10)

  const keyCols: Column<ApiKeyView>[] = [
    {
      id: 'name',
      header: 'Key',
      cell: (k) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-fg">{k.name || 'Unnamed'}</span>
          <span className="font-mono text-2xs text-fg-subtle">{k.prefix}…</span>
        </span>
      ),
    },
    {
      id: 'scopes',
      header: 'Scopes',
      cell: (k) => (
        <span className="flex flex-wrap gap-1">
          {k.scopes.map((s) => (
            <Badge key={s} tone={s.startsWith('mcp') ? 'accent' : 'neutral'}>
              {SCOPE_LABEL[s] ?? s}
            </Badge>
          ))}
        </span>
      ),
    },
    { id: 'roles', header: 'Roles', hideOnMobile: true, cell: (k) => <span className="text-xs text-fg-muted">{k.roles.join(', ') || '—'}</span> },
    {
      id: 'created',
      header: 'Created',
      hideOnMobile: true,
      cell: (k) => (
        <span className="text-xs text-fg-muted">
          <DateTime value={k.created_at} format="date" />
        </span>
      ),
    },
    {
      id: 'used',
      header: 'Last used',
      hideOnMobile: true,
      cell: (k) => (k.last_used_at ? <span className="text-xs text-fg-muted"><DateTime value={k.last_used_at} format="relative" /></span> : <span className="text-xs text-fg-subtle">Never</span>),
    },
    { id: 'state', header: 'State', cell: (k) => (k.revoked_at ? <Badge tone="neutral">Revoked <DateTime value={k.revoked_at} format="date" /></Badge> : <Badge tone="ok">Active</Badge>) },
  ]

  const callCols: Column<McpCall>[] = [
    { id: 'at', header: 'When', cell: (c) => <DateTime value={c.at} format="relative" /> },
    { id: 'tool', header: 'Tool', cell: (c) => <span className="font-mono text-xs">{c.tool}</span> },
    { id: 'outcome', header: 'Outcome', cell: (c) => <Badge tone={c.outcome === 'ok' ? 'ok' : 'down'}>{c.outcome === 'ok' ? 'OK' : c.error_code ?? c.outcome}</Badge> },
    { id: 'key', header: 'Key', hideOnMobile: true, cell: (c) => <span className="font-mono text-2xs text-fg-subtle">{c.api_key_id ? (prefixOf.get(c.api_key_id) ? `${prefixOf.get(c.api_key_id)}…` : shortId(c.api_key_id)) : '—'}</span> },
  ]

  return (
    <section aria-labelledby="cx-op-one" className="flex flex-col gap-5 rounded-xl border border-line bg-surface p-4 sm:p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="cx-op-one" className="font-display text-lg font-medium text-fg">
            {name}
          </h2>
          <p className="text-sm text-fg-muted">{keysQ.isPending ? 'Reading its API keys…' : `${plural(active.length, 'active API key')}${keys.length > active.length ? `, ${keys.length - active.length} revoked` : ''}.`}</p>
        </div>
        <Link to={`/tenants/${tenantId}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
          Open the tenant
        </Link>
      </div>

      <div>
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-medium text-fg">API keys</h3>
          <Tooltip content={!canRun ? NO_PERMISSION : 'After a leak: every key of this workspace stops working at once.'}>
            <span className="inline-flex">
              <Button size="sm" variant="danger" icon={<KeyRound />} disabled={!canRun || active.length === 0} onClick={() => setRevokeOpen(true)}>
                Revoke every key…
              </Button>
            </span>
          </Tooltip>
        </div>
        {keysQ.isError ? (
          <ProblemNotice error={keysQ.error} onRetry={() => void keysQ.refetch()} retrying={keysQ.isFetching} compact />
        ) : (
          <div className="min-w-0">
            <DataTable
              columns={keyCols}
              rows={shownKeys}
              loading={keysQ.isPending}
              getRowId={(k) => k.id}
              density="compact"
              caption="API keys"
              empty={revoked.length ? 'No active key.' : 'This workspace has never created an API key.'}
            />
          </div>
        )}
        {revoked.length ? (
          <Button size="sm" variant="ghost" className="mt-1" aria-expanded={showRevoked} onClick={() => setShowRevoked((v) => !v)}>
            {showRevoked ? 'Hide revoked keys' : `Show ${plural(revoked.length, 'revoked key')}`}
          </Button>
        ) : null}
        <div className="mt-2">
          <Provenance>From identity’s key list (reading it was recorded in this workspace’s audit log). The prefix, roles and scopes only; the secret was shown once to its owner. Keys do not expire: they stay active until revoked.</Provenance>
        </div>
      </div>

      <div>
        <h3 className="mb-2 text-sm font-medium text-fg">Assistants’ write calls over MCP</h3>
        {mcpQ.isError ? (
          <ProblemNotice error={mcpQ.error} onRetry={() => void mcpQ.refetch()} compact />
        ) : (
          <div className="min-w-0">
            <DataTable columns={callCols} rows={shownCalls} loading={mcpQ.isPending} getRowId={(c) => c.id} density="compact" caption="MCP write calls" empty="No write tool was called." />
          </div>
        )}
        {calls.length > 10 ? (
          <Button size="sm" variant="ghost" className="mt-1" aria-expanded={allCalls} onClick={() => setAllCalls((v) => !v)}>
            {allCalls ? 'Show the latest 10' : `Show all ${count(calls.length)}`}
          </Button>
        ) : null}
        <p className="mt-2 text-xs text-fg-subtle">From this workspace’s audit log: the latest 50 write-tool calls (never their inputs). Read calls are counted above, not logged.</p>
      </div>

      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-medium text-fg">Replay one outbound delivery</h3>
        <p className="text-xs text-fg-muted">Sends it again as a new delivery with the same event id, so the receiver can dedupe. The owner finds the delivery id in the console’s delivery log.</p>
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={async (e) => {
            e.preventDefault()
            if (!deliveryId.trim()) return
            setReplaying(true)
            setOutcome(null)
            try {
              await connectRun('connect.replay_webhook_delivery', { input: { delivery_id: deliveryId.trim() }, tenant_id: tenantId })
              setOutcome({ tone: 'ok', text: 'Delivery queued again.' })
              setDeliveryId('')
            } catch (err) {
              setOutcome({ tone: 'down', text: err instanceof ProblemError && err.is('endpoint_disabled') ? 'Its endpoint is disabled: the owner must enable it first.' : 'Replay refused.', error: err instanceof ProblemError && err.is('endpoint_disabled') ? undefined : err })
            } finally {
              setReplaying(false)
            }
          }}
        >
          <Field label="Delivery id" className="min-w-0 flex-1 basis-64">
            <Input size="sm" className="font-mono" spellCheck={false} value={deliveryId} onChange={(e) => setDeliveryId(e.target.value)} placeholder="01a2…" />
          </Field>
          <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
            <span className="inline-flex">
              <Button type="submit" size="sm" variant="secondary" icon={<RotateCcw />} loading={replaying} disabled={!canRun || !deliveryId.trim()}>
                Replay delivery
              </Button>
            </span>
          </Tooltip>
        </form>
        <OutcomeLine outcome={outcome} />
      </div>

      <ReasonDialog
        open={revokeOpen}
        onClose={() => setRevokeOpen(false)}
        tone="danger"
        title={`Revoke every API key of ${name}?`}
        description="Every key stops working immediately: automations (Zapier, Make, n8n) and AI assistants connected over MCP lose access until the owner creates new keys. Use it after a leak."
        requireText={t?.slug}
        reasonRequired
        confirmLabel="Revoke every key"
        reasonPlaceholder="Key leaked in a public repo, ticket #1234"
        onConfirm={async (reason) => {
          await identityRun('identity.revoke_all_api_keys', { input: {}, tenant_id: tenantId, confirm: true, reason })
          void keysQ.refetch()
          setOutcome({ tone: 'ok', text: 'Every API key of this workspace is revoked.' })
          setRevokeOpen(false)
        }}
      />
    </section>
  )
}

function OpenPlatformFlags({ tenantId, setTenantId }: { tenantId: string | null; setTenantId: (id: string | null) => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const can = useCan()
  const scopeLabel = useScopeLabel(tenantId)
  const [reason, setReason] = useState('')
  const connect = useOwletlyQuery(opsKeys.flags('connect', tenantId), (c, { signal }) => ops.moduleFlags(c, 'connect', tenantId, { signal }))
  const identity = useOwletlyQuery(opsKeys.flags('identity', tenantId), (c, { signal }) => ops.moduleFlags(c, 'identity', tenantId, { signal }))
  const flags: FlagState[] = [...(connect.data?.data ?? []), ...(identity.data?.data ?? [])].filter((f) => OP_FLAGS.includes(f.key)).sort((a, b) => OP_FLAGS.indexOf(a.key) - OP_FLAGS.indexOf(b.key))
  return (
    <section aria-labelledby="cx-op-flags" className="flex flex-col gap-3">
      <SectionTitle id="cx-op-flags" description="The MCP server, outbound webhooks, the AI listing writer and API keys. Off never loses anything: pending deliveries wait.">
        Open platform switches
      </SectionTitle>
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
        <ScopePicker value={tenantId} onChange={setTenantId} label="Toggling for" />
        <p className="text-xs text-fg-subtle">{tenantId ? 'A workspace override beats the global value.' : 'Global values apply to every workspace without an override.'}</p>
      </div>
      {connect.isPending || identity.isPending ? (
        <Skeleton className="h-48" />
      ) : connect.isError || identity.isError ? (
        <ProblemNotice error={connect.error ?? identity.error} onRetry={() => void Promise.all([connect.refetch(), identity.refetch()])} />
      ) : (
        <FlagsPanel
          flags={flags}
          layer={tenantId ? 'tenant' : 'global'}
          scopeLabel={scopeLabel}
          readOnly={!can('ops.flag.write')}
          toolbar={
            can('ops.flag.write') ? (
              <Field label="Reason for changes" help="Optional. Sent with every toggle below and kept in the audit log." inline>
                <Input size="sm" value={reason} maxLength={300} onChange={(e) => setReason(e.target.value)} placeholder="INC-0011: MCP flood from one workspace" />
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
          }}
        />
      )}
    </section>
  )
}

/** connect's open_platform settings (rate limits, retries, auto-disable) through the generic settings panel. */
export function OpenPlatformSettings({ ctx, tenantId, setTenantId }: { ctx: ConnectCtx; tenantId: string | null; setTenantId: (id: string | null) => void }) {
  const qc = useQueryClient()
  const client = useOwletlyClient()
  const can = useCan()
  const { toast } = useToast()
  const { reason: accessReason } = useAccessReason()
  const scopeLabel = useScopeLabel(tenantId)
  // a workspace's layer is an audited read: the reason it sends is in the key, so another reason reads (and is recorded) again
  const sentReason = tenantId ? accessReason : undefined
  const key = auditedKey(opsKeys.settings('connect', tenantId), sentReason)
  const q = useAuditedQuery(key, (c) => ops.getSettings(c, 'connect', tenantId, { reason: sentReason || undefined }))
  const v = q.data
  const full = (v?.schema ?? ctx.module.manifest.settings.schema) as JSONSchema
  const sub = (full.properties as Record<string, JSONSchema> | undefined)?.open_platform
  // the server refuses global-only settings on a workspace layer (422 global_only): show them read-only there
  const globalOnly = useMemo(() => globalOnlyPaths(v).filter((p) => p.startsWith('open_platform.')), [v])
  const schema = useMemo<JSONSchema | null>(() => (sub ? markGlobalOnly({ type: 'object', properties: { open_platform: sub } }, globalOnly, Boolean(tenantId)) : null), [sub, globalOnly, tenantId])
  const meta = tenantId ? v?.tenant_meta : v?.global_meta
  const value = { open_platform: (v?.effective as { open_platform?: unknown } | undefined)?.open_platform ?? {} }
  const version = `${tenantId ?? 'global'}:${meta?.version ?? 0}:${v ? 'ready' : 'loading'}`
  return (
    <section aria-labelledby="cx-op-settings" className="flex flex-col gap-3">
      <SectionTitle id="cx-op-settings" description="Per-key and per-address MCP limits, outbound retry and auto-disable policy.">
        Rate limits and delivery policy
      </SectionTitle>
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
        <ScopePicker value={tenantId} onChange={setTenantId} label="Editing" />
        <p className="text-xs text-fg-subtle">{tenantId ? 'Writes only what you change to this workspace’s layer. Opening it was recorded in its audit log.' : 'Every workspace without its own override.'}</p>
      </div>
      {q.isPending ? (
        <Skeleton className="h-64" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : !schema ? (
        <Card>
          <CardHeader title="No open platform settings" description="This connect build does not declare them." />
        </Card>
      ) : (
        <SettingsPanel
          title={tenantId ? `Values for ${scopeLabel}` : 'Values for every workspace'}
          schema={schema}
          value={value}
          version={version}
          scopeLabel={tenantId ? scopeLabel : 'all workspaces'}
          readOnly={!can('ops.settings.write')}
          description={!can('ops.settings.write') ? NO_PERMISSION : undefined}
          onSave={async ({ changes, reason }) => {
            try {
              const next: SettingsView = await ops.patchSettings(client, 'connect', { values: patchFromChanges(changes), reason: reason || undefined, tenant_id: tenantId, expected_version: meta?.version ?? 0 })
              qc.setQueryData(key, next)
              void qc.invalidateQueries({ queryKey: ['ops', 'modules', 'connect', 'settings'] })
              void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
              toast({ tone: 'ok', title: 'Open platform settings saved', description: `${plural(changes.length, 'change')} for ${tenantId ? scopeLabel : 'all workspaces'}, audited.` })
            } catch (e) {
              if (e instanceof ProblemError && e.is('settings_version_conflict')) {
                void q.refetch()
                throw new Error('Someone saved these settings while you were editing. The latest values are loading; review them and save again.', { cause: e })
              }
              throw e
            }
          }}
        />
      )}
    </section>
  )
}
