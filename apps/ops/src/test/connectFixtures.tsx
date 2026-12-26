// The fixtures and the fake API of the ops Connect tests (connect.test.tsx, connectMeta.test.tsx and connectPlatform.test.tsx
// in pages/connect).
import { vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import { render } from '@testing-library/react'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { AuditEntry, Job } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { AccessReasonProvider } from '../lib/access'
import { ConnectPage } from '../pages/connect/ConnectPage'

export const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
export const T2 = '01a240c4-872c-789f-acf9-280696f55fb3'
export const SHOP = '01a23fed-0256-738b-9f61-7797be287133'
export const DARAZ = '01a23fed-02fc-7e14-b9c1-4881987715f7'
const DARAZ2 = '01a240c4-8796-742d-8b96-e17bf08b0dd5'
export const WOO_GONE = '01a240ec-d7ce-7ea4-8bac-08736c2e8b99'
export const CATALOG = '01a24200-0000-7000-8000-00000000ca7a'
export const INBOX = '01a240f0-8ee3-7063-b33e-c740f79e1c45'
const DEAD_INBOX = '01a240f0-dead-7063-b33e-c740f79e1c45'
const WHOP_GONE = '01a240c4-9999-7d2d-8b96-e17bf08b0dd5'
export const OL1 = '01a24300-0000-7000-8000-0000000000a1'
export const CODE = 'JVFKRX365J4QAR6BEQWK'
export const REASON = 'INC-0042 connect drill'
const NOW = new Date().toISOString()

const gate = (name: string, g: string) =>
  `Kill switch / live gate for ${name}: off = new connections are refused and every sync of its connections pauses (cursors kept). On by default in simulator mode; in live mode off until the platform's gate is cleared (${g}) and an operator switches it on.`

const flag = (key: string, description: string, effective = true) => ({ key, module: key.split('.')[0], description, default: true, global: null, tenant: null, effective })

const conn = (over: Record<string, unknown>) => ({
  tenant_id: T1,
  connection_id: SHOP,
  platform: 'shopify',
  mode: 'simulator',
  status: 'active',
  ops_killed: false,
  last_success_at: NOW,
  lag_seconds: 12,
  last_error_code: 'items_failed',
  consecutive_failures: 0,
  runs_24h: 97,
  failed_24h: 5,
  error_rate: 0.05,
  dead_webhooks: 0,
  dirty_links: 0,
  open_alerts: 0,
  ...over,
})

export const connectModule = {
  manifest: { id: 'connect', product: 'owletly', name: 'Owletly connect', tagline: 'Apps & channels', color: '#0E2E32', version: '0.4.0', tier: 'suite', permissions: [], settings: { schema: { type: 'object', properties: {} }, defaults: {} }, flags: [], actions: [], publishes: [], consumes: [], integrations: [], metrics: [] },
  health: {
    status: 'ok',
    details: {
      integrations_mode: 'simulator',
      live_adapters: ['shopify', 'daraz', 'whop'],
      platforms_disabled: [],
      vault_key_id: 'ke81a006f',
      connections: [
        conn({}),
        conn({ connection_id: DARAZ, platform: 'daraz', consecutive_failures: 2, last_error_code: 'not_found' }),
        conn({ tenant_id: T2, connection_id: DARAZ2, platform: 'daraz', last_error_code: undefined, failed_24h: 0, error_rate: 0 }),
      ],
      counts: { connections: 3, errored: 0, rate_limited: 0, dead_webhooks: 0 },
      open_platform: {
        tenants: [{ tenant_id: T1, webhook_endpoints: 2, endpoints_failing: 1, endpoints_disabled: 0, endpoints_auto_disabled: 0, deliveries_pending: 3, deliveries_failed_24h: 4, mcp_requests_24h: 11, mcp_tool_calls_24h: 4, mcp_errors_24h: 1, mcp_refused_24h: 1, mcp_rate_limited_24h: 0, mcp_error_rate: 0.09, mcp_last_call_at: NOW }],
        problem_endpoints: [{ tenant_id: T1, endpoint_id: '01a240ff-0000-7000-8000-00000000e001', host: 'hooks.example.com', status: 'active', consecutive_failures: 7, failing_since: NOW, last_error: 'HTTP 500' }],
        totals: { webhook_endpoints: 2, endpoints_failing: 1, endpoints_disabled: 0, deliveries_pending: 3, deliveries_failed_24h: 4, mcp_requests_24h: 11, mcp_errors_24h: 1, mcp_rate_limited_24h: 0 },
      },
    },
  },
  enablement: { enabled: 3, disabled: 0 },
  kill_switches: [],
  flags: [
    flag('connect.shopify.enabled', gate('Shopify', 'flag text, superseded by the profile')),
    flag('connect.daraz.enabled', gate('Daraz', 'Daraz Open Platform ISV app approval (F-4)')),
    flag('connect.whop.enabled', gate('Whop', 'Whop app approval if listed (F-6)')),
    flag('connect.open_platform.mcp', 'The MCP server'),
  ],
  actions: [{ key: 'connect.rewrap_secrets', title: 'Re-seal secrets', description: '', dangerous: false, scope: 'global', runnable: true, last_run: null }],
  event_stats: { published_24h_by_type: { 'connect.order.imported': 44, 'connect.sync.failed': 10 }, outbox_pending: 0, consumers_24h: {}, dead_letters: 0 },
  jobs: { pending: 3, dead: 1 },
}

export const closerModule = {
  ...connectModule,
  manifest: { ...connectModule.manifest, id: 'closer' },
  health: {
    status: 'ok',
    details: {
      meta_connect: {
        mode: 'simulator',
        graph_version: 'v26.0',
        counts: { invalid_tokens: 1 },
        workspaces: [{ tenant_id: T1, assets: 4, invalid_tokens: 1, tokens_expiring_7d: 0, subscription_problems: 0, registration_pending: 0, registration_overdue: 0, capi_failed_24h: 0, capi_sent_24h: 2 }],
      },
      // every connected inbox channel (closer.channel_accounts), one-click or not (N-08)
      channels: {
        workspaces: [
          { tenant_id: T1, messenger: 2, instagram: 1, whatsapp: 1, needs_attention: 0 },
          { tenant_id: T2, messenger: 1, instagram: 1, whatsapp: 1, needs_attention: 1 },
        ],
      },
    },
  },
  flags: [],
  actions: [],
}

const identityModule = { ...connectModule, manifest: { ...connectModule.manifest, id: 'identity' }, health: { status: 'ok', details: { active_api_keys: 1 } }, flags: [], actions: [] }

const profile = (platform: string, name: string, over: Record<string, unknown> = {}) => ({
  platform,
  name,
  kind: 'store',
  auth: 'oauth2',
  capabilities: [],
  api_version: 'v1',
  docs: `https://${platform}.example/docs`,
  live_gate: null,
  rate_limit: null,
  mode: 'simulator',
  live_adapter: true,
  app_configured: false,
  flag: { key: `connect.${platform}.enabled`, default: true, global: null, effective: true },
  connections: 0,
  errors: 0,
  ...over,
})

const PLATFORMS = {
  data: [
    profile('shopify', 'Shopify', { api_version: '2026-10', live_gate: 'Partner account, app review, App Store billing model (F-1)', rate_limit: 'leaky bucket, 2 requests a second', connections: 1 }),
    profile('daraz', 'Daraz', { kind: 'marketplace', api_version: 'open-platform-2024', api_version_override: 'open-platform-2025', live_gate: 'Daraz Open Platform ISV app approval (F-4)', app_configured: true, connections: 2 }),
    profile('whop', 'Whop', { api_version: '2026-12-04-1', live_gate: 'Whop app approval if listed (F-6)' }),
  ],
}

// D-1676: Owletly's app at a platform lives in the server environment (OWLETLY_<PLATFORM>_*); connect keeps public extras only
const envSecret = (env: string, hint: string) => ({ set: true, hint, source: 'platform_env', env })
const APP_CREDS = {
  data: [
    // the environment holds Shopify's app; no extras
    {
      platform: 'shopify',
      name: 'Shopify',
      configured: true,
      client_id: 'shp-env-client-id',
      client_secret: envSecret('OWLETLY_SHOPIFY_CLIENT_SECRET', '••••0001'),
      webhook_secret: { set: false },
      extras: {},
      source: 'platform_env',
      env: { provider: 'shopify', configured: true, variables: ['OWLETLY_SHOPIFY_CLIENT_ID', 'OWLETLY_SHOPIFY_CLIENT_SECRET'], set: ['OWLETLY_SHOPIFY_CLIENT_ID', 'OWLETLY_SHOPIFY_CLIENT_SECRET'] },
    },
    // half set in the environment: owletly-core refuses such a file at start; ops names the missing variable
    {
      platform: 'aliexpress',
      name: 'AliExpress',
      configured: false,
      client_secret: { set: false },
      webhook_secret: { set: false },
      extras: {},
      source: 'none',
      env: { provider: 'aliexpress', configured: false, variables: ['OWLETLY_ALIEXPRESS_APP_KEY', 'OWLETLY_ALIEXPRESS_APP_SECRET'], set: ['OWLETLY_ALIEXPRESS_APP_KEY'] },
    },
    // the environment holds Daraz's app and an operator stored an API version override
    {
      platform: 'daraz',
      name: 'Daraz',
      configured: true,
      client_id: '501234',
      api_version: 'open-platform-2025',
      client_secret: envSecret('OWLETLY_DARAZ_APP_SECRET', '••••a1b2'),
      webhook_secret: { set: false },
      extras: {},
      source: 'platform_env',
      env: { provider: 'daraz', configured: true, variables: ['OWLETLY_DARAZ_APP_KEY', 'OWLETLY_DARAZ_APP_SECRET'], set: ['OWLETLY_DARAZ_APP_KEY', 'OWLETLY_DARAZ_APP_SECRET'] },
      updated_at: '2026-12-05T01:00:00Z',
      updated_by: 'platform_admin:01a2 (Owletly Ops)',
    },
    // Owletly's one Meta app: the verify token is the environment's, the configuration id a stored public extra
    {
      platform: 'meta_catalog',
      name: 'Meta catalog (Facebook & Instagram Shops)',
      configured: true,
      client_id: '7788',
      client_secret: envSecret('OWLETLY_META_APP_SECRET', '••••beef'),
      webhook_secret: { set: false },
      extras: { config_id: { set: true, hint: '••••g-01', source: 'db' }, verify_token: envSecret('OWLETLY_META_VERIFY_TOKEN', '••••oken') },
      source: 'platform_env',
      env: { provider: 'meta', configured: true, variables: ['OWLETLY_META_APP_ID', 'OWLETLY_META_APP_SECRET', 'OWLETLY_META_VERIFY_TOKEN'], set: ['OWLETLY_META_APP_ID', 'OWLETLY_META_APP_SECRET', 'OWLETLY_META_VERIFY_TOKEN'] },
      meta_app: true,
    },
    { platform: 'whop', name: 'Whop', configured: false, client_secret: { set: false }, webhook_secret: { set: false }, extras: {}, source: 'none', env: { provider: 'whop', configured: false, variables: ['OWLETLY_WHOP_CLIENT_ID', 'OWLETLY_WHOP_CLIENT_SECRET'], set: [] } },
  ],
}

const apiConn = (id: string, over: Record<string, unknown> = {}) => ({
  id,
  platform: 'shopify',
  platform_name: 'Shopify',
  mode: 'simulator',
  status: 'active',
  display_name: 'Dhaka Threads on Shopify',
  external_account_id: 'shopify-bdt-b7fd0ca514',
  external_account_name: 'Dhaka Threads on Shopify',
  shop_domain: 'shopify-bdt-b7fd0ca514.shopify.sim.owletly.test',
  settings: { sync: { orders: true } },
  api_version: '2026-10',
  ops_killed: false,
  last_success_at: NOW,
  last_error_code: 'items_failed',
  last_error: '2 orders could not be imported',
  consecutive_failures: 0,
  connected_by: 'user:01a23fac-210c-7618-9dbf-bc37fffb040b (Nusrat Jahan)',
  connected_at: '2026-12-04T07:20:26Z',
  reconnected_at: '2026-12-04T15:49:38Z',
  credential_kind: 'oauth',
  webhooks_url: 'http://localhost:5173/hooks/connect/simulator',
  webhooks_at: '2026-12-04T15:49:38Z',
  credentials: { token_hint: '••••886f', key_id: 'ke81a006f', scopes: [], expires_at: '2099-01-01T00:00:00Z', refreshable: true },
  health: { status: 'ok', last_success_at: NOW, lag_seconds: 12, runs_24h: 97, failed_24h: 5, error_rate: 0.05, consecutive_failures: 0, rate_limited: false, dirty_links: 0, dead_webhooks: 1, open_alerts: 0 },
  ...over,
})

const TENANT_CONNS = {
  data: [
    apiConn(SHOP),
    apiConn(DARAZ, { platform: 'daraz', platform_name: 'Daraz', external_account_name: 'Dhaka Threads on Daraz', last_error_code: 'not_found', last_error: 'channel object not found' }),
    apiConn(WOO_GONE, { platform: 'woocommerce', platform_name: 'WooCommerce', status: 'disconnected', external_account_name: 'Dhaka Threads Outlet', disconnected_at: '2026-12-04T12:14:30Z', pause_reason: 'disconnected by the owner', credentials: null }),
  ],
}

const RUNS = {
  data: [
    {
      id: 'r1',
      connection_id: SHOP,
      kind: 'orders_pull',
      trigger: 'schedule',
      status: 'partial',
      items_ok: 3,
      items_failed: 2,
      error_code: 'items_failed',
      detail: { item_errors: [{ ref: '#1042', code: 'unlinked_listing', message: 'listing shopify-V-s4 is not linked' }] },
      started_at: '2026-12-04T12:00:00Z',
      finished_at: '2026-12-04T12:00:01Z',
    },
    { id: 'r2', connection_id: SHOP, kind: 'fulfillment_push', trigger: 'manual', status: 'failed', items_ok: 0, items_failed: 0, error_code: 'not_found', error: 'channel object not found', detail: { ready_to_ship: false }, started_at: '2026-12-04T11:00:00Z', finished_at: '2026-12-04T11:00:00Z' },
  ],
  next_cursor: 'more-runs',
}
const RUNS_PAGE_2 = { data: [{ id: 'r3', connection_id: SHOP, kind: 'catalog_pull', trigger: 'ops', status: 'succeeded', items_ok: 12, items_failed: 0, started_at: '2026-12-04T10:00:00Z', finished_at: '2026-12-04T10:00:03Z' }], next_cursor: null }

const inbox = (id: string, over: Record<string, unknown> = {}) => ({ id, connection_id: SHOP, platform: 'shopify', event_id: `evt-${id.slice(-4)}`, topic: 'order.created', object_id: 'shopify-O-1', status: 'processed', attempts: 1, body_retained: false, received_at: NOW, processed_at: NOW, replayable: true, ...over })
const WEBHOOKS = { data: [inbox(INBOX, { status: 'failed', error: 'order not imported: unlinked_listing' }), inbox('01a240f0-0000-7063-b33e-c740f79e9999', { topic: 'app.uninstalled', object_id: null, replayable: false, replay_blocked: 'uninstall_is_final' })], next_cursor: null }

// a connection's order links (GET …/connections/{cid}/order-links): failed by default, ?status=skipped|imported|all
const link = (id: string, over: Record<string, unknown>) => ({ id, connection_id: SHOP, external_order_id: `shopify-O-${id.slice(-2)}`, state: 'failed', attempts: 3, created_at: NOW, last_synced_at: NOW, ...over })
const ORDER_LINKS = [
  link(OL1, { external_number: '#1042', import_error: 'unlinked_listing: listing shopify-V-s4 is not linked' }),
  link('01a24300-0000-7000-8000-0000000000a2', { external_number: '#1043', import_error: 'invalid_tax: the channel charged tax on an order without amounts', attempts: 1 }),
  link('01a24300-0000-7000-8000-0000000000a3', { external_number: '#1001', state: 'skipped', skip_reason: 'dismissed', dismissed_by: 'platform_admin:01a2 (Owletly Ops)', dismissed_reason: 'A test order', dismissed_at: NOW, import_error: 'unlinked_listing: listing shopify-V-s1 is not linked' }),
  link('01a24300-0000-7000-8000-0000000000a4', { external_number: '#1000', state: 'imported', order_id: '01a24300-1111-7000-8000-0000000000b4', fulfillment_error: 'not_found' }),
]

// every workspace's connections (GET /ops/v1/connect/connections): ids and states, failed imports; disconnected ones too
const GLOBAL = {
  data: [
    { tenant_id: T1, connection_id: SHOP, platform: 'shopify', status: 'active', mode: 'simulator', connected_at: NOW, ops_killed: false, failed_imports: 2, last_error_code: 'items_failed' },
    { tenant_id: T1, connection_id: DARAZ, platform: 'daraz', status: 'active', mode: 'simulator', connected_at: NOW, ops_killed: false, failed_imports: 0 },
    { tenant_id: T2, connection_id: DARAZ2, platform: 'daraz', status: 'active', mode: 'simulator', connected_at: NOW, ops_killed: false, failed_imports: 0 },
    { tenant_id: T1, connection_id: WOO_GONE, platform: 'woocommerce', status: 'disconnected', mode: 'simulator', connected_at: NOW, disconnected_at: '2026-12-04T12:14:30Z', ops_killed: false, failed_imports: 1 },
    { tenant_id: T2, connection_id: WHOP_GONE, platform: 'whop', status: 'disconnected', mode: 'simulator', connected_at: NOW, disconnected_at: '2026-12-03T00:00:00Z', ops_killed: false, failed_imports: 0 },
  ],
}

const job = (over: Partial<Job>): Job => ({ id: 'j', kind: 'connect.pull_orders', tenant_id: T1, status: 'done', attempts: 1, max_attempts: 8, run_at: NOW, created_at: NOW, updated_at: NOW, finished_at: NOW, ...over })
const DEAD = {
  webhooks: { data: [inbox(DEAD_INBOX, { status: 'dead', attempts: 8, error: 'gave up after 8 attempts' })], next_cursor: null },
  jobs: [job({ id: 'j4', kind: 'connect.pull_catalog', status: 'dead', last_error: 'not_found: channel object not found', payload: { connection_id: SHOP, trigger: 'ops' } })],
  replay: { webhook: 'connect.replay_webhook', job: 'POST /ops/v1/jobs/{id}/retry' },
}

const META = {
  mode: 'simulator',
  enabled: true,
  app_ready: true,
  app_source: 'platform_env',
  graph_version: 'v26.0',
  logins: [
    { id: 'l1', kind: 'facebook', external_id: '••••8733', name: 'A Person', token_type: 'USER', token_hint: '••••MifQ', scopes: ['pages_messaging'], expires_at: '2099-02-02T00:00:00Z', status: 'active' },
    { id: 'l2', kind: 'whatsapp', external_id: '••••8733', name: 'Dhaka Threads Outlet (TEST)', token_type: 'SYSTEM_USER', token_hint: '••••QSJ9', scopes: [], status: 'active' },
  ],
  assets: [
    { id: 'a1', login_id: 'l1', channel_account_id: 'ca-1', channel: 'messenger', name: 'Dhaka Threads (TEST page)', status: 'active', token_hint: '••••IWDs', token_valid: true, subscribed_fields: ['messages', 'feed'], subscription_state: 'subscribed', registration_state: 'not_applicable', reauth_required: false },
    { id: 'a2', login_id: 'l2', channel_account_id: 'ca-2', channel: 'whatsapp', name: '+880 1811-386254', status: 'active', token_hint: '••••QSJ9', token_valid: true, subscribed_fields: [], subscription_state: 'failed', registration_state: 'registered', reauth_required: false, info: { quality_rating: 'GREEN' } },
  ],
  capi: { enabled: true, mode: 'meta_sources', sent_24h: 2, failed_24h: 0, pending: 0 },
  catalog_connections: [apiConn(CATALOG, { platform: 'meta_catalog', platform_name: 'Meta catalog', external_account_name: 'Dhaka Threads catalog', privacy_review: { reason: 'meta_data_deletion', ref: CODE, at: NOW, due_at: '2026-12-01T00:00:00Z' } })],
}

const REVIEWS = { data: [{ tenant_id: T1, connection_id: CATALOG, platform: 'meta_catalog', status: 'active', reason: 'meta_data_deletion', ref: CODE, at: NOW }] }
const DELETIONS = {
  data: [
    { id: 'd1', confirmation_code: CODE, kind: 'data_deletion', status: 'completed', workspace_ids: [T1, T2], workspaces: 2, logins_erased: 1, assets_disconnected: 2, catalog_flagged: 1, attempts: 1, requested_at: '2026-12-05T00:10:00Z', completed_at: '2026-12-05T00:10:01Z', catalog_reviews: REVIEWS.data },
    { id: 'd2', confirmation_code: 'AAAABBBBCCCCDDDDEEEE', kind: 'deauthorize', status: 'failed', workspace_ids: [], workspaces: 0, logins_erased: 0, assets_disconnected: 0, catalog_flagged: 0, attempts: 8, last_error: 'graph timeout', requested_at: '2026-12-04T00:00:00Z', catalog_reviews: [] },
  ],
  next_before: null,
  resolve_action: 'connect.resolve_privacy_review',
}

const API_KEYS = {
  data: [
    { id: 'k1', name: 'Claude on my laptop', prefix: 'owletly_sk_je9mh3', scopes: ['mcp:read', 'mcp:write'], roles: ['admin'], created_by: 'u1', created_at: '2026-12-01T00:00:00Z', last_used_at: NOW, expires_at: null, revoked_at: null },
    { id: 'k2', name: 'Old Zapier', prefix: 'owletly_sk_OldOld', scopes: ['read', 'write', 'webhooks:manage'], roles: ['admin'], created_by: 'u1', created_at: '2026-12-01T00:00:00Z', last_used_at: null, expires_at: null, revoked_at: '2026-12-02T00:00:00Z' },
  ],
}

const audit = (over: Partial<AuditEntry> & Pick<AuditEntry, 'action'>): AuditEntry => ({
  id: `${over.action}-${over.resource_id ?? ''}-${over.at ?? ''}`,
  at: '2026-12-04T10:00:00Z',
  actor: { type: 'platform_admin', id: 'op', name: 'Owletly Ops' },
  tenant_id: null,
  resource: 'action',
  resource_id: over.action,
  ...over,
})

export const OL_WAITING = '01a24300-0000-7000-8000-0000000000b1'
const OL_DECIDED = '01a24300-0000-7000-8000-0000000000b2'
export const ASSIST1 = '01a24400-0000-7000-8000-00000000a551'
const AUDIT: AuditEntry[] = [
  audit({ action: 'connect.mcp.tool_called', resource: 'connect.mcp_tool', resource_id: 'adjust_stock', tenant_id: T1, after: { tool: 'adjust_stock', outcome: 'error', error_code: 'insufficient_scope', api_key_id: 'k1' } }),
  // NEW-33: one dismissal request still waiting, one an operator already decided
  audit({ action: 'connect.order.dismiss_requested', resource: 'connect.order_link', resource_id: OL_WAITING, tenant_id: T1, at: '2026-12-05T09:00:00Z', actor: { type: 'user', id: 'owner', name: 'Rahim' }, after: { connection_id: DARAZ, external_order_id: 'DZ-7781', reason: 'Buyer cancelled by phone' } }),
  audit({ action: 'connect.order.dismiss_requested', resource: 'connect.order_link', resource_id: OL_DECIDED, tenant_id: T1, at: '2026-12-04T09:00:00Z', after: { connection_id: DARAZ, external_order_id: 'DZ-7700', reason: 'Duplicate' } }),
  audit({ action: 'connect.order.import_dismissed', resource: 'connect.order_link', resource_id: OL_DECIDED, tenant_id: T1, at: '2026-12-04T11:00:00Z' }),
  // NEW-35 and P2h
  audit({ action: 'connect.connection.account_move_allowed', resource: 'connect.connection', resource_id: SHOP, tenant_id: T1, at: '2026-12-06T08:00:00Z', after: { until: '2026-12-09T08:00:00Z', reason: 'Shop sold to a new company', account: 'old-shop.myshopify.com' } }),
  audit({ action: 'connect.settlement.booked', resource: 'connect.settlement', resource_id: 'st1', tenant_id: T1, at: '2026-12-06T07:00:00Z', after: { settlement_id: 'ST-2026-11', orders: 3, net_minor: 1234500, fees_minor: 4500, fees_kept_on_refunds_minor: 1200 } }),
  audit({ action: 'connect.reconciliation.accept', resource: 'connect.reconciliation_item', resource_id: 'r1', tenant_id: T1, at: '2026-12-06T07:30:00Z', before: { reason: 'amount_mismatch' }, after: { note: 'Courier fee changed mid-month' } }),
]

const tenants = [
  { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', status: 'active', country: 'BD', currency: 'BDT', timezone: 'Asia/Dhaka', locale: 'bn-BD', plan: 'growth', created_at: NOW, updated_at: NOW },
  { id: T2, slug: 'e2e-probe', name: 'E2E Probe', status: 'active', country: 'BD', currency: 'BDT', timezone: 'Asia/Dhaka', locale: 'en', plan: 'trial', created_at: NOW, updated_at: NOW },
]

const settings = {
  module_id: 'connect',
  tenant_id: null,
  schema: {
    type: 'object',
    properties: {
      open_platform: {
        type: 'object',
        title: 'Open platform',
        properties: {
          mcp_rate_per_minute: { type: 'integer', minimum: 1, maximum: 10000 },
          mcp_ip_rate_per_minute: { type: 'integer', minimum: 1, maximum: 100000, description: 'Per client address, checked before the API key.', 'x-global-only': true },
        },
      },
    },
  },
  defaults: {},
  global: null,
  tenant: null,
  effective: { orders_poll_interval_seconds: 300, callback_base_url: 'https://api.owletly.test', open_platform: { mcp_rate_per_minute: 120, mcp_ip_rate_per_minute: 300 } },
  global_meta: { exists: false, version: 0 },
  tenant_meta: { exists: false, version: 0 },
  secrets: [],
  secret_paths: [],
  tenant_overrides: 0,
  global_only: false,
  global_only_paths: ['open_platform.mcp_ip_rate_per_minute'],
}

const ACTION_RESULT: Record<string, unknown> = {
  'connect.resync_connection': { queued: ['orders', 'inventory'] },
  'connect.replay_webhook': { webhook: { id: INBOX, status: 'processed', topic: 'order.created', platform: 'shopify', connection_id: SHOP, error: 'order not imported: unlinked_listing: listing shopify-V-s4 is not linked' }, outcome: 'processed', note: 'order not imported: unlinked_listing: listing shopify-V-s4 is not linked' },
  'connect.disconnect_connection': { connection_id: SHOP, status: 'disconnected' },
  'connect.resolve_privacy_review': { connection_id: CATALOG, status: 'disconnected', decision: 'disconnect' },
  'connect.set_app_extras': { platform: 'daraz', api_version: 'open-platform-2025', extra: { pii_role: 'false' } },
  'connect.rewrap_secrets': { rewrapped: 3, key_id: 'ke81a006f', modules: [{ module: 'closer', installed: true, rewrapped: 4 }, { module: 'payments', installed: true, rewrapped: 0 }] },
  'connect.disable_webhook_endpoint': { ok: true },
  'connect.dismiss_import': { order_link: { id: OL1, state: 'skipped', skip_reason: 'dismissed' } },
  'connect.list_assist_requests': { data: [{ id: ASSIST1, tenant_id: T1, platform: 'woocommerce', status: 'open', created_at: '2026-12-06T10:00:00Z', updated_at: '2026-12-06T10:00:00Z' }] },
  'connect.handle_assist_request': { id: ASSIST1, status: 'in_progress' },
  'identity.oauth_clients': {
    clients: [
      { client_id: 'oc_claude', kind: 'dynamic', client_name: 'Claude Desktop', redirect_uris: ['http://127.0.0.1:33418/callback?state=x', 'https://claude.ai/api/mcp/auth_callback'], token_endpoint_auth_method: 'none', created_at: '2026-12-01T00:00:00Z', last_used_at: NOW, active_grants: 2 },
      { client_id: 'oc_bad', kind: 'metadata_document', client_name: 'Scraper', redirect_uris: ['https://scrape.example/cb'], token_endpoint_auth_method: 'none', created_at: '2026-12-02T00:00:00Z', blocked_at: '2026-12-03T00:00:00Z', blocked_reason: 'Exfiltrating orders', active_grants: 0 },
    ],
  },
  'identity.oauth_block_client': { client_id: 'oc_claude', blocked: true },
}

/** `closerHealth` replaces closer's health in GET /ops/v1/modules/closer (N-08 review: unread channel lists). */
export function fakeApi(over: { closerHealth?: unknown } = {}) {
  const calls: { method: string; path: string; body: unknown }[] = []
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    const p = url.pathname
    const q = url.searchParams
    calls.push({ method, path: p + url.search, body })
    if (p === '/ops/v1/me') return json(200, { user_id: 'u', name: 'Ops', email: 'ops@owletly.local', read_only: false, permissions: ['ops.action.run', 'ops.flag.write', 'ops.settings.write', 'ops.job.manage', 'ops.tenant.read', 'ops.integration.read'] })
    if (p === '/ops/v1/tenants') return json(200, { data: tenants, next_cursor: null })
    if (p === '/ops/v1/modules/connect') return json(200, connectModule)
    if (p === '/ops/v1/modules/closer') return json(200, over.closerHealth === undefined ? closerModule : { ...closerModule, health: over.closerHealth })
    if (p === '/ops/v1/modules/identity') return json(200, identityModule)
    if (p === '/ops/v1/modules/connect/settings') return json(200, { ...settings, tenant_id: q.get('tenant_id') })
    if (/^\/ops\/v1\/modules\/[a-z]+\/flags$/.test(p)) return json(200, { data: [] })
    if (p.startsWith('/ops/v1/flags/')) return json(200, { ...flag(decodeURIComponent(p.split('/').pop()!), ''), overrides: [] })
    if (p === '/ops/v1/flags' && method === 'PUT') return json(200, { ...body, effective: body.value })
    if (p === '/ops/v1/audit') return json(200, { data: AUDIT.filter((e) => e.action.startsWith(q.get('action') ?? '') && (!q.get('tenant_id') || e.tenant_id === q.get('tenant_id'))), next_cursor: null })
    if (/^\/ops\/v1\/modules\/[a-z]+\/jobs$/.test(p)) return json(200, { data: [], next_cursor: null, stats: [], kinds: [] })
    // connect's ops read APIs
    if (p === '/ops/v1/connect/platforms') return json(200, PLATFORMS)
    if (p === '/ops/v1/connect/app-credentials') return json(200, APP_CREDS)
    if (p === '/ops/v1/connect/privacy-reviews') return json(200, REVIEWS)
    if (p === '/ops/v1/connect/connections') return json(200, q.get('status') ? { data: GLOBAL.data.filter((c) => c.status === q.get('status')) } : GLOBAL)
    if (p === '/ops/v1/connect/meta/data-deletions') return json(200, q.get('status') ? { ...DELETIONS, data: DELETIONS.data.filter((d) => d.status === q.get('status')) } : DELETIONS)
    const tr = /^\/ops\/v1\/tenants\/([^/]+)\/(?:connect\/)?(.+)$/.exec(p)
    if (tr && method === 'GET') {
      const [, tid, rest] = tr
      if (tid !== T1) return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'not_found' })
      if (rest === 'connections') return json(200, TENANT_CONNS)
      if (rest === 'meta') return json(200, META)
      if (rest === 'api-keys') return json(200, API_KEYS)
      const c = /^connections\/([^/]+)(?:\/(.+))?$/.exec(rest!)
      if (c) {
        const [, cid, sub] = c
        const one = TENANT_CONNS.data.find((x) => x.id === cid)
        if (!one) return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'not_found', detail: 'connection not found' })
        if (!sub)
          return json(200, { connection: one, counts: { order_links: { imported: 7, failed: 2 }, listing_links: { linked: 7, unmatched: 5 }, open_alerts: 0, privacy_requests_open: 0, webhooks: { processed: 12, failed: 1, dead: 1 }, runs_24h: 97, failed_runs_24h: 5 } })
        if (sub === 'runs') return json(200, q.get('cursor') === 'more-runs' ? RUNS_PAGE_2 : q.get('status') ? { data: RUNS.data.filter((r) => r.status === q.get('status')), next_cursor: null } : RUNS)
        if (sub === 'webhooks') return json(200, WEBHOOKS)
        if (sub === 'dead-letters') return json(200, DEAD)
        if (sub === 'order-links') {
          const st = q.get('status') ?? 'failed'
          return json(200, { data: ORDER_LINKS.filter((l) => l.connection_id === cid && (st === 'all' || l.state === st)), next_cursor: null })
        }
      }
    }
    const act = /^\/ops\/v1\/modules\/([a-z]+)\/actions\/([a-z_.]+)$/.exec(p)
    if (act && method === 'POST') {
      if (act[2] === 'connect.set_app_extras' && body.input.api_version === 'v1.0') {
        return json(400, { type: 'urn:Owletly:problem:validation_failed', title: 'Bad Request', status: 400, code: 'validation_failed', detail: 'invalid api_version: v1.0 is not a Graph API version Owletly knows' })
      }
      return json(200, { action: act[2], module_id: act[1], ok: true, result: ACTION_RESULT[act[2]!] ?? {}, tenant_id: body.tenant_id ?? null, dangerous: false, duration_ms: 3 })
    }
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

export function renderAt(path: string, ui = <ConnectPage />, over: { closerHealth?: unknown } = {}) {
  const api = fakeApi(over)
  render(
    <MemoryRouter initialEntries={[path]}>
      <OwletlyProvider client={api.client}>
        <AccessReasonProvider>
          <ToastProvider>{ui}</ToastProvider>
        </AccessReasonProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

/** Read-type actions a view runs when it opens (audited reads, not changes). */
const READ_ACTION = /\/actions\/(identity\.oauth_clients|connect\.list_assist_requests)$/
export const posts = (api: ReturnType<typeof fakeApi>) => api.calls.filter((c) => c.method !== 'GET' && !READ_ACTION.test(c.path))
export const reads = (api: ReturnType<typeof fakeApi>, pattern: RegExp) => api.calls.filter((c) => c.method === 'GET' && pattern.test(c.path))
