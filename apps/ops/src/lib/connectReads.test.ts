import { describe, expect, it, vi } from 'vitest'
import { createClient } from '@owletly/sdk'
import type { FlagState } from '@owletly/sdk/modules/ops'
import type { JSONSchema } from '@owletly/ui'
import { connectionVerdict } from './connect'
import {
  actorName,
  appCredentialTone,
  fromEnvironment,
  connectReads,
  connectionAsRow,
  globalAsRow,
  metaAssetProblems,
  orderLabel,
  owedSentence,
  parseAppCredentials,
  parseConnectionDetail,
  parseConnections,
  parseDataDeletions,
  parseDeadLetters,
  parseGlobalConnections,
  parseInbox,
  parseOrderLinks,
  parsePlatforms,
  parsePrivacyReviews,
  parseSyncRuns,
  parseTenantMeta,
  parseApiKeys,
  platformInfos,
  replayBlockedText,
  secretState,
  skipSentence,
  type SecretView,
  privacyReviewOverdue,
} from './connectReads'
import { globalOnlyPaths, markGlobalOnly } from './schema'

const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const DARAZ = '01a23fed-02fc-7e14-b9c1-4881987715f7'
const NOW = Date.parse('2026-12-05T00:00:00Z')

// Shapes as owletly-core answered them on 2026-12-05 (trimmed).
const PLATFORMS = {
  data: [
    {
      platform: 'daraz',
      name: 'Daraz',
      kind: 'marketplace',
      auth: 'oauth2',
      capabilities: ['catalog.read', 'orders.read'],
      api_version: 'open-platform-2024',
      regions: ['BD', 'PK'],
      collects_payment: true,
      channel_fulfils: true,
      docs: 'https://open.daraz.com/apps/doc/doc',
      live_gate: 'Daraz Open Platform ISV app approval (F-4)',
      rate_limit: 'per-app QPS limits; error code ApiCallLimit',
      mode: 'simulator',
      live_adapter: true,
      app_configured: false,
      flag: { key: 'connect.daraz.enabled', default: true, global: null, effective: true },
      connections: 5,
      errors: 0,
    },
    { platform: 'shopify', name: 'Shopify', kind: 'store', api_version: '2026-10', api_version_override: '2026-07', live_adapter: true, app_configured: true, flag: { key: 'connect.shopify.enabled', default: true, global: false, effective: false }, connections: 1, errors: 1 },
    { name: 'no platform key' },
  ],
}

const secret = (over: Partial<SecretView> = {}): SecretView => ({ set: true, hint: '••••a1b2', source: 'platform_env', env: 'OWLETLY_DARAZ_APP_SECRET', ...over })

describe('platform profiles', () => {
  it('reads every profile defensively and drops rows without a platform', () => {
    const p = parsePlatforms(PLATFORMS)
    expect(p.map((x) => x.platform)).toEqual(['daraz', 'shopify'])
    expect(p[0]).toMatchObject({ name: 'Daraz', kind: 'marketplace', api_version: 'open-platform-2024', api_version_override: null, live_gate: 'Daraz Open Platform ISV app approval (F-4)', live_adapter: true, app_configured: false, connections: 5 })
    expect(p[1]?.flag).toEqual({ key: 'connect.shopify.enabled', default: true, global: false, effective: false })
    expect(parsePlatforms(null)).toEqual([])
  })

  it('builds the cards from the profiles, or from the flags alone when they cannot be read', () => {
    const flags: FlagState[] = [
      { key: 'connect.daraz.enabled', module: 'connect', description: 'Kill switch / live gate for Daraz: … gate is cleared (Daraz ISV (F-4)) and an operator switches it on.', default: true, global: null, tenant: null, effective: true },
      { key: 'connect.open_platform.mcp', module: 'connect', description: 'The MCP server', default: true, global: null, tenant: null, effective: true },
    ]
    const fromProfiles = platformInfos(parsePlatforms(PLATFORMS), flags, [])
    // the gallery order; platforms the server does not know (and that have no flag) are left out
    expect(fromProfiles.map((i) => i.platform)).toEqual(['shopify', 'daraz'])
    expect(fromProfiles[0]).toMatchObject({ name: 'Shopify', apiVersion: '2026-10', apiVersionOverride: '2026-07', liveAdapter: true, appConfigured: true, fromProfiles: true })
    const fallback = platformInfos(null, flags, ['daraz'])
    expect(fallback.find((i) => i.platform === 'daraz')).toMatchObject({ name: 'Daraz', gate: 'Daraz ISV (F-4)', liveAdapter: true, appConfigured: null, fromProfiles: false })
    expect(fallback.find((i) => i.platform === 'shopify')).toMatchObject({ flag: null, liveAdapter: false })
    expect(fallback).toHaveLength(8)
  })
})

describe('app credentials (masked)', () => {
  const raw = {
    data: [
      { platform: 'daraz', name: 'Daraz', configured: true, client_id: '501234', api_version: 'open-platform-2025', client_secret: secret(), webhook_secret: { set: false }, extras: {}, source: 'platform_env', env: { provider: 'daraz', configured: true, variables: ['OWLETLY_DARAZ_APP_KEY', 'OWLETLY_DARAZ_APP_SECRET'], set: ['OWLETLY_DARAZ_APP_KEY', 'OWLETLY_DARAZ_APP_SECRET'] }, updated_at: '2026-12-05T01:00:00Z', updated_by: 'platform_admin:01a2 (Owletly Ops)' },
      { platform: 'meta_catalog', name: 'Meta catalog', configured: true, client_id: '1234', client_secret: secret({ env: 'OWLETLY_META_APP_SECRET' }), webhook_secret: { set: false }, extras: { config_id: { set: true, hint: '••••g-01', source: 'db' }, verify_token: secret({ env: 'OWLETLY_META_VERIFY_TOKEN', hint: '••••oken' }) }, source: 'platform_env', meta_app: true },
      { platform: 'aliexpress', name: 'AliExpress', configured: false, client_secret: { set: false }, webhook_secret: { set: false }, extras: {}, source: 'none', env: { provider: 'aliexpress', configured: false, variables: ['OWLETLY_ALIEXPRESS_APP_KEY', 'OWLETLY_ALIEXPRESS_APP_SECRET'], set: ['OWLETLY_ALIEXPRESS_APP_KEY'] } },
      { platform: 'amazon', name: 'Amazon', configured: false, client_secret: { set: false }, webhook_secret: { set: false }, extras: {}, source: 'none' },
    ],
  }

  it('reads the hints and the variable each secret comes from; never a vault key, nothing sealed', () => {
    const c = parseAppCredentials(raw)
    expect(c.byPlatform.get('daraz')).toMatchObject({ configured: true, client_id: '501234', api_version: 'open-platform-2025', client_secret: { hint: '••••a1b2', source: 'platform_env', env: 'OWLETLY_DARAZ_APP_SECRET' } })
    expect(c.byPlatform.get('meta_catalog')?.extras.config_id).toMatchObject({ set: true, hint: '••••g-01', source: 'db', env: null })
    expect(c.byPlatform.get('meta_catalog')?.extras.verify_token).toMatchObject({ set: true, hint: '••••oken', source: 'platform_env', env: 'OWLETLY_META_VERIFY_TOKEN' })
    expect(c.byPlatform.get('amazon')?.client_id).toBeNull()
    expect(fromEnvironment(c.byPlatform.get('daraz'))).toBe(true)
    expect(fromEnvironment(c.byPlatform.get('amazon'))).toBe(false)
    expect(appCredentialTone(c.byPlatform.get('daraz')!)).toBe('ok')
    expect(appCredentialTone(c.byPlatform.get('aliexpress')!)).toBe('degraded')
    expect(appCredentialTone(c.byPlatform.get('amazon')!)).toBe('neutral')
  })

  it('says where one secret comes from', () => {
    expect(secretState(secret({ set: false }))).toEqual({ tone: 'neutral', text: 'Not set' })
    expect(secretState(secret())).toEqual({ tone: 'ok', text: 'From OWLETLY_DARAZ_APP_SECRET (deploy/prod/.env).' })
    expect(secretState(secret({ env: null })).text).toBe('From the server environment (deploy/prod/.env).')
  })
})

const CONN = {
  id: DARAZ,
  platform: 'daraz',
  platform_name: 'Daraz',
  mode: 'simulator',
  status: 'active',
  display_name: 'Dhaka Threads on Daraz',
  external_account_id: 'daraz-bdt-771fc6ab1d',
  external_account_name: 'Dhaka Threads on Daraz',
  shop_domain: 'daraz-bdt-771fc6ab1d.daraz.sim.owletly.test',
  settings: { sync: { orders: true, inventory: true, catalog: true, payouts: true, fulfillment: true } },
  api_version: 'open-platform-2024',
  ops_killed: false,
  last_success_at: '2026-12-04T15:57:11Z',
  last_error_code: 'not_found',
  last_error: 'channel object not found',
  last_error_at: '2026-12-04T12:47:25Z',
  consecutive_failures: 0,
  connected_by: 'seed',
  connected_at: '2026-12-04T07:20:27Z',
  credential_kind: 'oauth',
  webhooks_url: 'http://localhost:5173/hooks/connect/simulator',
  webhooks_at: '2026-12-04T09:10:54Z',
  credentials: { token_hint: '••••886f', key_id: 'ke81a006f', scopes: [], expires_at: '2026-12-11T07:20:27Z', refreshable: true },
  health: { status: 'ok', last_success_at: '2026-12-04T15:57:11Z', lag_seconds: 120, runs_24h: 156, failed_24h: 7, error_rate: 0.0449, consecutive_failures: 0, rate_limited: false, dirty_links: 0, dead_webhooks: 1, open_alerts: 0 },
}

describe('one workspace’s connections', () => {
  it('reads connections (disconnected too) and feeds the same verdict rules as the health rows', () => {
    const list = parseConnections({ data: [CONN, { ...CONN, id: 'gone', status: 'disconnected', disconnected_at: '2026-12-04T12:14:30Z', pause_reason: 'disconnected by the owner', health: null }, { nope: true }] }, T1)
    expect(list).toHaveLength(2)
    expect(list[0]).toMatchObject({ tenant_id: T1, last_error: 'channel object not found', credentials: { token_hint: '••••886f', refreshable: true }, privacy_review: null })
    const row = connectionAsRow(list[0]!)
    expect(row).toMatchObject({ connection_id: DARAZ, lag_seconds: 120, runs_24h: 156, failed_24h: 7, dead_webhooks: 1, last_error_code: 'not_found' })
    expect(connectionVerdict(row, { now: NOW, lagLimit: 1800 }).level).toBe('degraded') // a dead webhook
    expect(connectionVerdict(connectionAsRow(list[1]!), { now: NOW }).reasons[0]).toMatch(/^Disconnected/)
  })

  it('reads one connection with its counts and its privacy review', () => {
    const d = parseConnectionDetail(
      {
        connection: { ...CONN, platform: 'meta_catalog', privacy_review: { reason: 'meta_data_deletion', ref: 'JVFKRX365J4QAR6BEQWK', at: '2026-12-05T00:00:00Z' }, reconnected_at: '2026-12-04T15:49:38Z' },
        counts: { order_links: { failed: 2, imported: 7 }, listing_links: { linked: 7, unmatched: 5 }, open_alerts: 0, privacy_requests_open: 1, webhooks: { processed: 12, dead: 1 }, runs_24h: 156, failed_runs_24h: 7 },
      },
      T1,
    )!
    expect(d.connection.privacy_review).toEqual({ reason: 'meta_data_deletion', ref: 'JVFKRX365J4QAR6BEQWK', at: '2026-12-05T00:00:00Z', due_at: null, disconnected_at: null })
    expect(d.connection.reconnected_at).toBe('2026-12-04T15:49:38Z')
    // review 2 gap: the flag carries the operator's deadline (P2i) and the automatic disconnect (NEW-16), as connect sends them
    const flagged = parseConnectionDetail(
      { connection: { ...CONN, platform: 'meta_catalog', privacy_review: { reason: 'meta_data_deletion', ref: 'R1', at: '2026-12-05T00:00:00Z', due_at: '2026-12-19T00:00:00Z', disconnected_at: '2026-12-05T00:00:01Z' } }, counts: {} },
      T1,
    )!.connection.privacy_review!
    expect(flagged).toMatchObject({ due_at: '2026-12-19T00:00:00Z', disconnected_at: '2026-12-05T00:00:01Z' })
    expect(privacyReviewOverdue(flagged, Date.parse('2026-12-18T00:00:00Z'))).toBe(false)
    expect(privacyReviewOverdue(flagged, Date.parse('2026-12-20T00:00:00Z'))).toBe(true)
    expect(privacyReviewOverdue({ ...flagged, due_at: null }, Date.parse('2027-01-01T00:00:00Z'))).toBe(false)
    expect(d.counts).toMatchObject({ order_links: { failed: 2, imported: 7 }, webhooks: { dead: 1 }, privacy_requests_open: 1, failed_runs_24h: 7 })
    expect(parseConnectionDetail({ counts: {} }, T1)).toBeNull()
  })

  it('reads sync runs with their error text and failed items', () => {
    const p = parseSyncRuns({
      data: [
        { id: 'r1', kind: 'orders_pull', trigger: 'schedule', status: 'partial', items_ok: 3, items_failed: 2, error_code: 'items_failed', detail: { item_errors: [{ ref: '#1042', code: 'unlinked_listing', message: 'listing is not linked' }], cursor: 'x', more: false, topic: 'order.created' }, started_at: '2026-12-04T12:00:00Z', finished_at: '2026-12-04T12:00:01Z' },
        { id: 'r2', kind: 'fulfillment_push', status: 'failed', error_code: 'not_found', error: 'channel object not found', detail: { ready_to_ship: false }, started_at: '2026-12-04T11:00:00Z' },
      ],
      next_cursor: 'abc',
    })
    expect(p.next_cursor).toBe('abc')
    expect(p.data[0]).toMatchObject({ item_errors: [{ ref: '#1042', code: 'unlinked_listing', message: 'listing is not linked' }] })
    expect(p.data[0]?.detail).toEqual({ topic: 'order.created' }) // paging bookkeeping is left out
    expect(p.data[1]).toMatchObject({ error: 'channel object not found', detail: { ready_to_ship: 'false' }, finished_at: null, item_errors: [] })
  })

  it('reads the webhook inbox with replay eligibility, and the dead letters', () => {
    const page = parseInbox({ data: [{ id: 'w1', topic: 'app.uninstalled', status: 'processed', attempts: 1, body_retained: false, received_at: '2026-12-04T12:00:00Z', replayable: false, replay_blocked: 'uninstall_is_final' }], next_cursor: null })
    expect(page.data[0]).toMatchObject({ replayable: false, replay_blocked: 'uninstall_is_final', object_id: null })
    expect(replayBlockedText('uninstall_is_final')).toBe('An uninstall is final: the owner reconnects instead.')
    expect(replayBlockedText('connection_disconnected')).toMatch(/disconnected/)
    expect(replayBlockedText('something_new')).toBe('This webhook cannot be replayed (something_new).')
    const dead = parseDeadLetters({ webhooks: { data: [{ id: 'w2', status: 'dead', attempts: 8, replayable: true }], next_cursor: 'more' }, jobs: [{ id: 'j1', kind: 'connect.pull_catalog', status: 'dead' }], replay: {} })
    expect(dead).toMatchObject({ moreWebhooks: true, webhooks: [{ id: 'w2', attempts: 8 }], jobs: [{ id: 'j1' }] })
  })
})

describe('order imports and every workspace’s connections', () => {
  // GET /ops/v1/tenants/{tid}/connect/connections/{cid}/order-links as owletly-core answered it on 2026-12-05 (trimmed)
  const LINKS = {
    data: [
      { id: 'ol1', connection_id: DARAZ, external_order_id: 'daraz-bdt-771fc6ab1d-O-8937', external_number: '#DA-8937', state: 'failed', import_error: 'unlinked_listing: listings not linked to Owletly products: daraz-bdt-771fc6ab1d-V-3', attempts: 3, external_status: 'paid', created_at: '2026-12-05T01:00:00Z', last_synced_at: '2026-12-05T02:00:00Z', total_minor: 129900 },
      { id: 'ol2', connection_id: DARAZ, external_order_id: 'daraz-O-7921', state: 'skipped', skip_reason: 'dismissed', dismissed_by: 'platform_admin:01a2 (Owletly Ops)', dismissed_reason: 'A test order', dismissed_at: '2026-12-05T03:00:00Z', import_error: 'unlinked_listing: x', attempts: 2, created_at: '2026-12-04T00:00:00Z', last_synced_at: '2026-12-05T03:00:00Z' },
      { id: '', state: 'failed' },
      'junk',
    ],
    next_cursor: 'c2',
  }

  it('reads order links defensively: failed ones with their error, dismissed ones with who and why', () => {
    const page = parseOrderLinks(LINKS)
    expect(page.next_cursor).toBe('c2')
    expect(page.data.map((l) => l.id)).toEqual(['ol1', 'ol2'])
    const [failed, dismissed] = page.data
    expect(failed).toMatchObject({ external_number: '#DA-8937', state: 'failed', attempts: 3, import_error: expect.stringMatching(/^unlinked_listing/), skip_reason: null, order_id: null })
    expect(orderLabel(failed!)).toBe('#DA-8937')
    expect(orderLabel(dismissed!)).toBe('daraz-O-7921') // no number: the channel's id
    expect(skipSentence(dismissed!)).toBe('Dismissed by Owletly Ops (Owletly operations): “A test order”. It is never imported, even if the channel sends it again.')
    expect(parseOrderLinks(null)).toEqual({ data: [], next_cursor: null })
  })

  it('says why an order was left out, in words', () => {
    const base = { dismissed_by: null, dismissed_reason: null, external_status: null }
    expect(skipSentence({ ...base, skip_reason: 'dismissed', dismissed_by: 'user:u1 (Nusrat Jahan)', dismissed_reason: ' ' })).toBe('Dismissed by Nusrat Jahan. It is never imported, even if the channel sends it again.')
    expect(skipSentence({ ...base, skip_reason: 'dismissed', dismissed_by: 'api_key:01a2' })).toMatch(/^Dismissed by an API key\./)
    expect(skipSentence({ ...base, skip_reason: 'dismissed', dismissed_by: 'api_key:01a2 (Zapier)' })).toMatch(/^Dismissed by the API key “Zapier”\./)
    expect(skipSentence({ ...base, skip_reason: 'dismissed', dismissed_by: 'platform_admin:01a23fac-20e0-75a0-95ff-467ed45a9cf0' })).toMatch(/^Dismissed by an operator \(Owletly operations\)\./)
    expect(skipSentence({ ...base, skip_reason: 'history_too_old' })).toMatch(/30 days before the connection/)
    expect(skipSentence({ ...base, skip_reason: 'history_closed' })).toMatch(/Already finished before the connection/)
    expect(skipSentence({ ...base, skip_reason: 'test_order' })).toMatch(/test order/)
    expect(skipSentence({ ...base, skip_reason: null, external_status: 'cancelled' })).toMatch(/Cancelled on the channel/)
    expect(skipSentence({ ...base, skip_reason: 'new_reason' })).toBe('Not imported (new_reason).')
    expect(owedSentence({ status_sync_error: null, fulfillment_error: 'not_found', rts_error: null })).toBe('tracking not sent yet (not_found). Retried by itself.')
    expect(owedSentence({ status_sync_error: null, fulfillment_error: null, rts_error: null })).toBeNull()
  })

  it('reads every workspace’s connections (disconnected too) as rows without sync counters', () => {
    const rows = parseGlobalConnections({
      data: [
        { tenant_id: T1, connection_id: DARAZ, platform: 'daraz', status: 'disconnected', mode: 'simulator', connected_at: '2026-12-01T00:00:00Z', disconnected_at: '2026-12-04T00:00:00Z', ops_killed: false, failed_imports: 2 },
        { tenant_id: T1, connection_id: '', platform: 'x' },
      ],
    })
    expect(rows).toEqual([{ tenant_id: T1, connection_id: DARAZ, platform: 'daraz', status: 'disconnected', mode: 'simulator', connected_at: '2026-12-01T00:00:00Z', disconnected_at: '2026-12-04T00:00:00Z', last_error_code: null, ops_killed: false, failed_imports: 2 }])
    const row = globalAsRow(rows[0]!)
    expect(row).toMatchObject({ status: 'disconnected', runs_24h: 0, lag_seconds: null, last_success_at: null })
    expect(connectionVerdict(row, { now: NOW }).level).toBe('down')
  })
})

describe('Meta and privacy', () => {
  it('reads a workspace’s Meta without ever keeping the person behind a Facebook login', () => {
    const m = parseTenantMeta(
      {
        mode: 'simulator',
        enabled: true,
        app_ready: true,
        graph_version: 'v26.0',
        logins: [
          { id: 'l1', kind: 'facebook', external_id: '••••8733', name: 'A Person', token_type: 'USER', token_hint: '••••MifQ', scopes: ['pages_messaging'], expires_at: '2027-02-02T00:00:00Z', status: 'active' },
          { id: 'l2', kind: 'whatsapp', external_id: '••••8733', name: 'Dhaka Threads Ltd. Outlet (TEST)', token_type: 'SYSTEM_USER', status: 'active' },
        ],
        assets: [{ id: 'a1', channel: 'whatsapp', name: '+880 1811', status: 'active', token_valid: true, subscription_state: 'subscribed', registration_state: 'pending', register_by: '2026-12-04T00:00:00Z', info: { quality_rating: 'GREEN' } }],
        capi: { enabled: true, mode: 'meta_sources', sent_24h: 4, failed_24h: 1, pending: 0 },
        catalog_connections: [{ ...CONN, platform: 'meta_catalog', privacy_review: { reason: 'meta_data_deletion', ref: 'CODE' } }],
      },
      T1,
    )
    expect(m.logins[0]?.business_name).toBeNull()
    expect(JSON.stringify(m)).not.toContain('A Person')
    expect(m.logins[1]?.business_name).toBe('Dhaka Threads Ltd. Outlet (TEST)')
    expect(m.capi).toEqual({ enabled: true, mode: 'meta_sources', sent_24h: 4, failed_24h: 1, pending: 0 })
    expect(m.catalog_connections[0]?.privacy_review?.ref).toBe('CODE')
    expect(metaAssetProblems(m.assets[0]!, NOW)).toEqual(['Number registration overdue'])
    expect(metaAssetProblems({ ...m.assets[0]!, registration_state: 'registered', token_valid: false, token_expires_at: '2026-12-06T00:00:00Z' }, NOW)).toEqual(['Token invalid', 'Token expires within 7 days'])
    expect(metaAssetProblems({ ...m.assets[0]!, status: 'disconnected' }, NOW)).toEqual([])
  })

  it('reads data deletion requests (keyset-paged by next_before) and the review queue', () => {
    const p = parseDataDeletions({
      data: [{ id: 'd1', confirmation_code: 'JVFKRX365J4QAR6BEQWK', kind: 'data_deletion', status: 'completed', workspace_ids: [T1], workspaces: 1, logins_erased: 1, assets_disconnected: 2, catalog_flagged: 1, attempts: 1, requested_at: '2026-12-04T12:15:15Z', catalog_reviews: [{ tenant_id: T1, connection_id: 'c9', platform: 'meta_catalog', status: 'active', reason: 'meta_data_deletion', ref: 'JVFKRX365J4QAR6BEQWK' }] }],
      next_before: '2026-12-04T12:15:15Z',
      resolve_action: 'connect.resolve_privacy_review',
    })
    expect(p.next_cursor).toBe('2026-12-04T12:15:15Z')
    expect(p.data[0]).toMatchObject({ catalog_flagged: 1, catalog_reviews: [{ connection_id: 'c9', ref: 'JVFKRX365J4QAR6BEQWK' }], last_error: null })
    expect(parsePrivacyReviews({ data: [{ tenant_id: T1, connection_id: 'c9', platform: 'meta_catalog', status: 'active', reason: 'meta_data_deletion', ref: 'X' }, {}] })).toHaveLength(1)
  })

  it('reads API keys, active first, and names actors', () => {
    const keys = parseApiKeys({
      data: [
        { id: 'k1', name: 'Old Zapier', prefix: 'owletly_sk_R4QV9b', scopes: ['read'], roles: ['owner'], created_at: '2026-12-04T15:53:03Z', last_used_at: '2026-12-04T15:53:03Z', expires_at: null, revoked_at: '2026-12-04T15:53:05Z' },
        { id: 'k2', name: 'Claude', prefix: 'owletly_sk_GMuPUj', scopes: ['mcp:read', 'mcp:write'], roles: ['admin'], created_at: '2026-12-01T00:00:00Z', last_used_at: null, expires_at: null, revoked_at: null },
      ],
    })
    expect(keys.map((k) => k.id)).toEqual(['k2', 'k1'])
    expect(keys[0]).toMatchObject({ last_used_at: null, expires_at: null })
    expect(actorName('platform_admin:01a2-ffff (Owletly Ops)')).toBe('Owletly Ops')
    expect(actorName('user:01a23fac-210c-7618-9dbf-bc37fffb040b')).toBeNull()
    expect(actorName('seed')).toBe('seed')
    expect(actorName(null)).toBeNull()
  })
})

describe('requests: every workspace read carries the access reason', () => {
  function capture(body: unknown) {
    const urls: string[] = []
    const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
      urls.push(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url)
      return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
    })
    return { urls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
  }

  it('builds the documented routes with reason, filters and cursor', async () => {
    const { urls, client } = capture({ data: [], next_cursor: null })
    await connectReads.connections(client, T1, { reason: 'INC-0042 রিপোর্ট' })
    await connectReads.connections(client, T1, { reason: 'x', includeDisconnected: false })
    await connectReads.runs(client, T1, DARAZ, { reason: 'INC-1', status: 'failed', kind: null, limit: 25, cursor: 'c1' })
    await connectReads.webhooks(client, T1, DARAZ, { reason: 'INC-1', status: null, topic: 'order.created', limit: 25 })
    await connectReads.meta(client, T1, {})
    await connectReads.apiKeys(client, T1, { reason: 'INC-1' })
    await connectReads.dataDeletions(client, { status: 'failed', before: '2026-12-04T12:15:15Z', limit: 25 })
    await connectReads.orderLinks(client, T1, DARAZ, { reason: 'INC-1', status: 'failed', limit: 25 })
    await connectReads.orderLinks(client, T1, DARAZ, { reason: '', status: 'all', cursor: 'c2' })
    await connectReads.allConnections(client, { limit: 500 })
    const paths = urls.map((u) => {
      const x = new URL(u)
      return `${x.pathname}?${[...x.searchParams].map(([k, v]) => `${k}=${v}`).join('&')}`
    })
    expect(paths).toEqual([
      `/ops/v1/tenants/${T1}/connect/connections?reason=INC-0042 রিপোর্ট`,
      `/ops/v1/tenants/${T1}/connect/connections?reason=x&include_disconnected=false`,
      `/ops/v1/tenants/${T1}/connect/connections/${DARAZ}/runs?reason=INC-1&status=failed&limit=25&cursor=c1`,
      `/ops/v1/tenants/${T1}/connect/connections/${DARAZ}/webhooks?reason=INC-1&topic=order.created&limit=25`,
      `/ops/v1/tenants/${T1}/connect/meta?`,
      `/ops/v1/tenants/${T1}/api-keys?reason=INC-1`,
      '/ops/v1/connect/meta/data-deletions?status=failed&before=2026-12-04T12:15:15Z&limit=25',
      `/ops/v1/tenants/${T1}/connect/connections/${DARAZ}/order-links?reason=INC-1&status=failed&limit=25`,
      `/ops/v1/tenants/${T1}/connect/connections/${DARAZ}/order-links?status=all&cursor=c2`,
      '/ops/v1/connect/connections?limit=500',
    ])
  })
})

describe('global-only settings', () => {
  const schema: JSONSchema = {
    type: 'object',
    properties: { open_platform: { type: 'object', properties: { mcp_ip_rate_per_minute: { type: 'integer', description: 'Per address.' }, mcp_rate_per_minute: { type: 'integer' } } } },
  }

  it('shows them read-only on a workspace layer only, with the reason', () => {
    const paths = globalOnlyPaths({ global_only_paths: ['open_platform.mcp_ip_rate_per_minute', 'nope.nothing', 3] })
    expect(paths).toEqual(['open_platform.mcp_ip_rate_per_minute', 'nope.nothing'])
    const tenant = markGlobalOnly(schema, paths, true)
    const op = tenant.properties?.open_platform?.properties
    expect(op?.mcp_ip_rate_per_minute).toMatchObject({ readOnly: true, description: 'Per address. Read-only for a workspace: platform-wide, change it with every workspace selected.' })
    expect(op?.mcp_rate_per_minute?.readOnly).toBeUndefined()
    expect(schema.properties?.open_platform?.properties?.mcp_ip_rate_per_minute?.readOnly).toBeUndefined() // not mutated
    expect(markGlobalOnly(schema, paths, false)).toBe(schema)
    expect(globalOnlyPaths({})).toEqual([])
  })
})
