import { describe, expect, it } from 'vitest'
import type { AuditEntry, Job } from '@owletly/sdk/modules/ops'
import {
  channelSummary,
  connectionVerdict,
  credentialInput,
  filterConnections,
  gateCodes,
  healthRead,
  healthReadFor,
  healthUnreadReason,
  healthUnreadReasonFor,
  jobLabel,
  jobTrigger,
  lagLimitSeconds,
  mcpCallsFromAudit,
  metaRowProblems,
  metaWorkspaceProblems,
  metaWorkspaceRows,
  parseChannelHealth,
  parseConnectHealth,
  parseMetaHealth,
  parsePlatformFlag,
  parseReplay,
  parseRewrap,
  platformOfFlag,
  replaySentence,
  rewrapClean,
  summarizePlatforms,
  validateCredentialForm,
  type ConnectionRow,
  type CredentialForm,
} from './connect'
import { OPS_NAV, documentTitle, isActivePath } from '../shell/nav'

const NOW = Date.parse('2026-12-04T12:00:00Z')
const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const T2 = '01a240c4-872c-789f-acf9-280696f55fb3'

const row = (over: Partial<ConnectionRow> = {}): ConnectionRow => ({
  tenant_id: T1,
  connection_id: 'c-1',
  platform: 'shopify',
  mode: 'simulator',
  status: 'active',
  ops_killed: false,
  last_success_at: '2026-12-04T11:59:00Z',
  lag_seconds: 60,
  last_error_code: null,
  consecutive_failures: 0,
  rate_limited_until: null,
  runs_24h: 100,
  failed_24h: 0,
  error_rate: 0,
  dead_webhooks: 0,
  dirty_links: 0,
  open_alerts: 0,
  ...over,
})

const audit = (over: Partial<AuditEntry> & Pick<AuditEntry, 'action'>): AuditEntry => ({
  id: Math.random().toString(36).slice(2),
  at: '2026-12-04T10:00:00Z',
  actor: { type: 'platform_admin', id: 'op-1', name: 'Owletly Ops' },
  tenant_id: null,
  resource: 'action',
  resource_id: over.action,
  ...over,
})

describe('platform flags', () => {
  const desc =
    "Kill switch / live gate for Daraz: off = new connections are refused and every sync of its connections pauses (cursors kept). On by default in simulator mode; in live mode off until the platform's gate is cleared (Daraz Open Platform ISV app approval (F-4)) and an operator switches it on."

  it('reads the name and the gate (with nested parentheses) from the manifest wording', () => {
    expect(parsePlatformFlag(desc)).toEqual({ name: 'Daraz', gate: 'Daraz Open Platform ISV app approval (F-4)' })
    expect(gateCodes('Partner account (F-1), App Review (F-2) and F-1 again')).toEqual(['F-1', 'F-2'])
    expect(parsePlatformFlag('Something else')).toEqual({ name: null, gate: null })
  })

  it('maps flag keys to platforms', () => {
    expect(platformOfFlag('connect.google_merchant.enabled')).toBe('google_merchant')
    expect(platformOfFlag('connect.listing_ai')).toBeNull()
    expect(platformOfFlag('connect.open_platform.mcp')).toBeNull()
  })
})

describe('parseConnectHealth', () => {
  it('reads the health document defensively', () => {
    const h = parseConnectHealth({
      status: 'degraded',
      details: {
        integrations_mode: 'simulator',
        live_adapters: ['shopify', 3],
        platforms_disabled: ['amazon'],
        vault_key_id: 'ke81',
        connections: [{ tenant_id: T1, connection_id: 'c-1', platform: 'shopify', status: 'active', runs_24h: '7', rate_limited_until: '2026-12-04T12:30:00Z' }, 'junk'],
        counts: { connections: 1, errored: 0, rate_limited: 1, dead_webhooks: 0 },
        open_platform: { tenants: [{ tenant_id: T1, mcp_requests_24h: 11 }], problem_endpoints: [{ tenant_id: T1, endpoint_id: 'e1', host: 'hooks.example.com', status: 'disabled' }], totals: { mcp_requests_24h: 11 } },
      },
    })
    expect(h.mode).toBe('simulator')
    expect(h.liveAdapters).toEqual(['shopify'])
    expect(h.platformsDisabled).toEqual(['amazon'])
    expect(h.connections).toHaveLength(1)
    expect(h.connections[0]?.runs_24h).toBe(0) // a string is not a count
    expect(h.connections[0]?.rate_limited_until).toBe('2026-12-04T12:30:00Z')
    expect(h.openPlatform?.tenants[0]?.mcp_requests_24h).toBe(11)
    expect(h.openPlatform?.problem_endpoints[0]?.host).toBe('hooks.example.com')
    expect(h.openPlatform?.totals.mcp_requests_24h).toBe(11)
  })

  it('survives a missing document', () => {
    const h = parseConnectHealth(undefined)
    expect(h.connections).toEqual([])
    expect(h.openPlatform).toBeNull()
    expect(h.mode).toBe('unknown')
  })
})

describe('connectionVerdict (runbook §3)', () => {
  it('is healthy when nothing is wrong', () => {
    expect(connectionVerdict(row(), { now: NOW })).toEqual({ level: 'ok', reasons: [] })
  })

  it('is down in error, with the plain reason for known codes', () => {
    const v = connectionVerdict(row({ status: 'error', last_error_code: 'reconnect_required' }), { now: NOW })
    expect(v.level).toBe('down')
    expect(v.reasons[0]).toMatch(/connect it again/)
    expect(connectionVerdict(row({ status: 'disconnected' }), { now: NOW }).level).toBe('down')
  })

  it('is paused by the kill switch, the platform flag or the owner', () => {
    expect(connectionVerdict(row({ ops_killed: true }), { now: NOW }).reasons[0]).toMatch(/kill switch/)
    expect(connectionVerdict(row(), { now: NOW, platformOff: true }).reasons[0]).toMatch(/Shopify is switched off/)
    expect(connectionVerdict(row({ status: 'paused' }), { now: NOW }).reasons[0]).toMatch(/owner/)
  })

  it('is degraded on failures, throttling, dead webhooks, a high error rate or lag', () => {
    const v = connectionVerdict(
      row({ consecutive_failures: 2, last_error_code: 'timeout', rate_limited_until: '2026-12-04T12:10:00Z', dead_webhooks: 1, runs_24h: 10, failed_24h: 3, error_rate: 0.3, lag_seconds: 4000 }),
      { now: NOW, lagLimit: 1800 },
    )
    expect(v.level).toBe('degraded')
    expect(v.reasons).toHaveLength(5)
    expect(v.reasons[0]).toBe('The last 2 syncs failed (timeout).')
    // a past rate limit and a 5 % error rate are fine
    expect(connectionVerdict(row({ rate_limited_until: '2026-12-04T11:00:00Z', error_rate: 0.05 }), { now: NOW }).level).toBe('ok')
  })

  it('derives the lag limit from the orders poll', () => {
    expect(lagLimitSeconds(300)).toBe(1800)
    expect(lagLimitSeconds(60)).toBe(900)
    expect(lagLimitSeconds(undefined)).toBe(1800)
  })
})

describe('summarizePlatforms and filterConnections', () => {
  const rows = [
    row({ connection_id: 'a', platform: 'daraz', tenant_id: T1, lag_seconds: 10 }),
    row({ connection_id: 'b', platform: 'daraz', tenant_id: T2, lag_seconds: 5000, consecutive_failures: 1 }),
    row({ connection_id: 'c', platform: 'daraz', tenant_id: T2, status: 'error', ops_killed: true, dead_webhooks: 2, open_alerts: 1 }),
    row({ connection_id: 'd', platform: 'shopify', rate_limited_until: '2026-12-04T13:00:00Z' }),
  ]

  it('aggregates per platform across tenants', () => {
    const s = summarizePlatforms(rows, { now: NOW, lagLimit: 1800 })
    const d = s.get('daraz')!
    expect(d).toMatchObject({ connections: 3, tenants: 2, active: 2, errored: 1, killed: 1, deadWebhooks: 2, openAlerts: 1, maxLagSeconds: 5000, lagging: 1, degraded: 1 })
    expect(s.get('shopify')).toMatchObject({ connections: 1, rateLimited: 1, degraded: 1 })
    expect(s.get('amazon')).toBeUndefined()
  })

  it('filters by tenant, platform, status, health and text, worst first', () => {
    const v = rows.map((r) => ({ row: r, verdict: connectionVerdict(r, { now: NOW, lagLimit: 1800 }) }))
    const name = (id: string) => (id === T1 ? 'Dhaka Threads dhaka-threads' : 'Probe e2e')
    expect(filterConnections(v, {}, name).map((x) => x.row.connection_id)).toEqual(['c', 'b', 'd', 'a'])
    expect(filterConnections(v, { platform: 'daraz', level: 'degraded' }, name).map((x) => x.row.connection_id)).toEqual(['b'])
    expect(filterConnections(v, { status: 'killed' }, name).map((x) => x.row.connection_id)).toEqual(['c'])
    expect(filterConnections(v, { q: 'dhaka' }, name).map((x) => x.row.connection_id)).toEqual(['d', 'a'])
    expect(filterConnections(v, { tenant: T2, status: 'active' }, name).map((x) => x.row.connection_id)).toEqual(['b'])
  })

  it('lists disconnected connections (one workspace’s read) last, though their verdict is down', () => {
    const gone = row({ connection_id: 'g', status: 'disconnected', lag_seconds: 99_999 })
    const v = [...rows, gone].map((r) => ({ row: r, verdict: connectionVerdict(r, { now: NOW, lagLimit: 1800 }) }))
    expect(v.at(-1)?.verdict.level).toBe('down')
    expect(filterConnections(v, {}, () => '').map((x) => x.row.connection_id)).toEqual(['c', 'b', 'd', 'a', 'g'])
    expect(filterConnections(v, { status: 'disconnected' }, () => '').map((x) => x.row.connection_id)).toEqual(['g'])
  })
})

describe('jobs', () => {
  const job = (kind: string, payload: unknown, status = 'done'): Job => ({
    id: `${kind}-${JSON.stringify(payload)}`,
    kind,
    tenant_id: T1,
    status,
    attempts: 1,
    max_attempts: 8,
    run_at: '2026-12-04T11:00:00Z',
    payload,
    created_at: '2026-12-04T11:00:00Z',
    updated_at: '2026-12-04T11:00:00Z',
  })

  it('names a dead job and why it ran', () => {
    expect(jobLabel('connect.pull_catalog')).toBe('Read listings')
    expect(jobLabel('connect.something_new')).toBe('something new')
    expect(jobTrigger(job('connect.pull_orders', { connection_id: 'c-1', trigger: 'ops' }))).toBe('ops')
    expect(jobTrigger(job('connect.tick', null))).toBeNull()
  })
})

describe('MCP calls (an audit trail)', () => {
  it('reads the assistants’ write calls, newest first, never their inputs', () => {
    const calls = mcpCallsFromAudit([
      audit({ action: 'connect.mcp.tool_called', resource: 'connect.mcp_tool', resource_id: 'adjust_stock', tenant_id: T1, at: '2026-12-04T09:00:00Z', after: { tool: 'adjust_stock', outcome: 'error', error_code: 'insufficient_scope', api_key_id: 'k1' } }),
      audit({ action: 'connect.mcp.tool_called', resource: 'connect.mcp_tool', resource_id: 'create_order', tenant_id: T1, at: '2026-12-04T10:00:00Z', after: { tool: 'create_order', outcome: 'ok' } }),
      audit({ action: 'identity.api_key.created', tenant_id: T1 }),
    ])
    expect(calls.map((c) => c.tool)).toEqual(['create_order', 'adjust_stock'])
    expect(calls[1]).toMatchObject({ outcome: 'error', error_code: 'insufficient_scope', api_key_id: 'k1' })
  })
})

describe('webhook replay answer (run 4: {webhook, outcome, note})', () => {
  it('reports what the replay did, never “processed” for an ignored or failed import', () => {
    const ignored = parseReplay({ webhook: { id: 'w', status: 'ignored', error: 'connection not syncing', topic: 'order.created' }, outcome: 'ignored', note: 'connection not syncing' })!
    expect(replaySentence(ignored)).toMatchObject({ tone: 'degraded', text: expect.stringMatching(/^Replayed, then ignored: connection not syncing\. Its connection is paused/) })
    const failedImport = parseReplay({ webhook: { id: 'w', status: 'processed', topic: 'order.created' }, outcome: 'processed', note: 'order not imported: unlinked_listing: listing is not linked' })!
    expect(replaySentence(failedImport)).toMatchObject({ tone: 'degraded', text: 'Replayed and processed, but order not imported: unlinked_listing: listing is not linked. Fix the cause (a link, a product), then replay again.' })
    const ok = parseReplay({ webhook: { id: 'w', status: 'processed', topic: 'order.updated' }, outcome: 'processed', note: '' })!
    expect(replaySentence(ok)).toEqual({ tone: 'ok', text: 'Replayed: the order.updated webhook was pulled from the platform again and processed.' })
    // an older server without outcome / note: the row's own state and error
    expect(parseReplay({ webhook: { id: 'w', status: 'dead', error: 'gave up' } })).toMatchObject({ status: 'dead', note: 'gave up' })
    expect(parseReplay({ ok: true })).toBeNull()
  })
})

describe('Meta health', () => {
  it('reads closer’s meta_connect and says what needs attention', () => {
    const h = parseMetaHealth({ status: 'ok', details: { meta_connect: { mode: 'simulator', graph_version: 'v26.0', counts: { invalid_tokens: 1 }, workspaces: [{ tenant_id: T1, assets: 4, invalid_tokens: 1, tokens_expiring_7d: 2, capi_failed_24h: 0 }] } } })
    expect(h.graphVersion).toBe('v26.0')
    expect(h.present).toBe(true)
    expect(metaWorkspaceProblems(h.workspaces[0]!)).toEqual(['1 invalid token: the owner must reconnect', '2 tokens expire within 7 days'])
    expect(parseMetaHealth({ status: 'ok', details: {} }).present).toBe(false)
  })

  // N-08: the connected inbox channels (one-click or not) come apart from the one-click assets
  it('reads closer’s channels and words them', () => {
    const h = parseChannelHealth({ details: { channels: { workspaces: [{ tenant_id: T1, messenger: 1, instagram: 1, whatsapp: 1, needs_attention: 0 }, { tenant_id: T2, whatsapp: 3 }] } } })
    expect(h.present).toBe(true)
    expect(h.workspaces).toEqual([
      { tenant_id: T1, messenger: 1, instagram: 1, whatsapp: 1, needs_attention: 0 },
      { tenant_id: T2, messenger: 0, instagram: 0, whatsapp: 3, needs_attention: 0 },
    ])
    expect(channelSummary(h.workspaces[0]!)).toBe('Facebook Page, Instagram and WhatsApp number')
    expect(channelSummary(h.workspaces[1]!)).toBe('3 WhatsApp numbers')
    expect(channelSummary({ tenant_id: T1, messenger: 2, instagram: 0, whatsapp: 1, needs_attention: 0 })).toBe('2 Facebook Pages and WhatsApp number')
    expect(channelSummary({ tenant_id: T1, messenger: 0, instagram: 0, whatsapp: 0, needs_attention: 0 })).toBe('')
    expect(parseChannelHealth({ details: { channels: { error: 'internal' } } })).toEqual({ workspaces: [], truncated: false, present: true, error: 'internal' })
    expect(parseChannelHealth(null).present).toBe(false)
  })

  // N-08 review: a list closer could not read must not read as "none connected"
  it('keeps why a health list could not be read', () => {
    const read = parseChannelHealth({ details: { channels: { workspaces: [] } } })
    expect(healthRead(read)).toBe(true)
    // closer's channel_health() failed
    const failed = parseChannelHealth({ details: { channels: { error: 'internal' } } })
    expect(healthRead(failed)).toBe(false)
    expect(healthUnreadReason(failed)).toBe('internal')
    // ops' health check timed out: every detail replaced by {error}
    const timedOut = { status: 'degraded', details: { error: 'health check timed out' } }
    expect(parseChannelHealth(timedOut)).toEqual({ workspaces: [], truncated: false, present: false, error: 'health check timed out' })
    expect(parseMetaHealth(timedOut)).toMatchObject({ present: false, error: 'health check timed out' })
    // an owletly-core older than closer migration 0011: meta_connect without channels
    const older = parseChannelHealth({ details: { meta_connect: { workspaces: [] } } })
    expect(healthRead(older)).toBe(false)
    expect(healthUnreadReason(older)).toBe('this owletly-core does not report it')
    // closer's meta_health() failed
    const meta = parseMetaHealth({ status: 'degraded', details: { meta_connect: { error: 'internal' } } })
    expect(meta).toMatchObject({ present: true, error: 'internal', workspaces: [] })
    expect(healthRead(meta)).toBe(false)
    expect(parseMetaHealth({ status: 'ok', details: { meta_connect: { workspaces: [] } } }).error).toBeNull()
  })

  // BUG-1028: closer caps both lists (meta_health 500 workspaces, channel_health 1,500 rows) and now says so; a workspace
  // missing from a capped list is unread there, never "none connected"
  it('reads a capped list as unread for a workspace it does not list', () => {
    const capped = parseChannelHealth({ details: { channels: { workspaces: [{ tenant_id: T1, messenger: 1 }], truncated: true } } })
    expect(capped.truncated).toBe(true)
    expect(healthRead(capped)).toBe(true)
    expect(healthReadFor(capped, T1)).toBe(true)
    expect(healthReadFor(capped, T2)).toBe(false)
    expect(healthUnreadReasonFor(capped, T2)).toBe('closer’s list is capped and stops before this workspace')
    expect(healthUnreadReasonFor(capped, T1)).toBe('')
    // a complete list speaks for every workspace, listed or not
    const complete = parseChannelHealth({ details: { channels: { workspaces: [{ tenant_id: T1, messenger: 1 }], truncated: false } } })
    expect(healthReadFor(complete, T2)).toBe(true)
    // an unread list keeps its own reason
    const failed = parseChannelHealth({ details: { channels: { error: 'internal' } } })
    expect(healthReadFor(failed, T1)).toBe(false)
    expect(healthUnreadReasonFor(failed, T1)).toBe('internal')
    const meta = parseMetaHealth({ details: { meta_connect: { workspaces: [{ tenant_id: T1, assets: 1 }], truncated: true } } })
    expect(meta.truncated).toBe(true)
    expect(healthReadFor(meta, T2)).toBe(false)
    expect(parseMetaHealth({ details: { meta_connect: { workspaces: [] } } }).truncated).toBe(false)
  })

  it('joins the one-click assets and the inbox channels per workspace', () => {
    const meta = parseMetaHealth({ details: { meta_connect: { workspaces: [{ tenant_id: T1, assets: 4, invalid_tokens: 1 }] } } }).workspaces
    const ch = parseChannelHealth({ details: { channels: { workspaces: [{ tenant_id: T1, messenger: 2, instagram: 1, whatsapp: 1, needs_attention: 1 }, { tenant_id: T2, whatsapp: 1, needs_attention: 2 }] } } }).workspaces
    const rows = metaWorkspaceRows(meta, ch)
    expect(rows.map((r) => [r.tenant_id, r.assets, r.channels?.whatsapp])).toEqual([
      [T1, 4, 1],
      [T2, 0, 1],
    ])
    expect(metaRowProblems(rows[0]!)).toEqual(['1 invalid token: the owner must reconnect', '1 channel needs attention in the inbox settings'])
    expect(metaRowProblems(rows[1]!)).toEqual(['2 channels need attention in the inbox settings'])
    expect(metaWorkspaceRows(meta, [])[0]!.channels).toBeNull()
  })
})

describe('app credentials form', () => {
  const base: CredentialForm = { platform: 'meta_catalog', client_id: '1234', client_secret_env: '', webhook_secret_env: '', api_version: '', extras: [], secret_extras: [] }

  it('refuses typed secrets: only OWLETLY_CONNECT_* variable names', () => {
    expect(validateCredentialForm({ ...base, client_id: '' })).toEqual({ client_id: 'Required.' })
    expect(validateCredentialForm({ ...base, client_secret_env: 'sk_live_123' }).client_secret_env).toMatch(/OWLETLY_CONNECT_/)
    expect(validateCredentialForm({ ...base, client_secret_env: 'OWLETLY_CONNECT_META_APP_SECRET' })).toEqual({})
    expect(validateCredentialForm({ ...base, extras: [{ key: 'Config-Id', value: 'x' }] })['extras.0']).toBe('Names are snake_case.')
    expect(validateCredentialForm({ ...base, secret_extras: [{ key: 'verify_token', env: 'abc' }] })['secret_extras.0']).toMatch(/OWLETLY_CONNECT_/)
  })

  it('builds the action input: blanks keep stored secrets and extras, removed extras are sent empty', () => {
    const input = credentialInput({
      ...base,
      client_secret_env: ' OWLETLY_CONNECT_META_APP_SECRET ',
      api_version: ' v27.0 ',
      extras: [
        { key: 'config_id', value: 'cfg-2', stored: true },
        { key: 'whatsapp_config_id', value: '', stored: true },
        { key: 'old_extra', value: 'ignored', stored: true, remove: true },
        { key: 'never_stored', value: '', remove: true },
        { key: 'unused', value: '' },
      ],
      secret_extras: [
        { key: 'verify_token', env: 'OWLETLY_CONNECT_META_VERIFY_TOKEN' },
        { key: 'other', env: '' },
      ],
    })
    expect(input).toEqual({
      platform: 'meta_catalog',
      client_id: '1234',
      client_secret_env: 'OWLETLY_CONNECT_META_APP_SECRET',
      api_version: 'v27.0',
      extra: { config_id: 'cfg-2', old_extra: '' },
      extra_secret_env: { verify_token: 'OWLETLY_CONNECT_META_VERIFY_TOKEN' },
    })
    // nothing to change: no extra and no secret keys at all
    expect(credentialInput(base)).toEqual({ platform: 'meta_catalog', client_id: '1234' })
  })
})

describe('rewrap', () => {
  it('reads the per-module answer and calls a run clean only without errors', () => {
    const r = parseRewrap({ rewrapped: 3, key_id: 'k2', modules: [{ module: 'closer', installed: true, rewrapped: 4 }, { module: 'payments', installed: false }] })!
    expect(r).toEqual({ rewrapped: 3, key_id: 'k2', modules: [{ module: 'closer', installed: true, rewrapped: 4, error: null }, { module: 'payments', installed: false, rewrapped: null, error: null }] })
    expect(rewrapClean(r)).toBe(true)
    expect(rewrapClean({ ...r, modules: [{ module: 'closer', installed: true, rewrapped: 0, error: 'rewrap_failed' }] })).toBe(false)
    expect(parseRewrap('nope')).toBeNull()
  })
})

describe('nav', () => {
  it('has a Connect section with its own title and the platforms in its palette keywords', () => {
    const item = OPS_NAV.find((n) => n.to === '/connect')
    expect(item?.label).toBe('Connect')
    expect(item?.keywords).toEqual(expect.arrayContaining(['shopify', 'daraz', 'mcp', 'app credentials']))
    expect(documentTitle('/connect')).toBe('Connect · Owletly ops')
    expect(isActivePath('/connect', '/connect')).toBe(true)
  })
})
