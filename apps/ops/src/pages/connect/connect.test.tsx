import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { AuditEntry, Job, TenantDetail } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { AccessReasonProvider } from '../../lib/access'
import { ConnectionDrawer } from './ConnectionDrawer'
import { ConnectPage } from './ConnectPage'
import { ConnectPanel } from '../tenant/ConnectPanel'

const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const T2 = '01a240c4-872c-789f-acf9-280696f55fb3'
const SHOP = '01a23fed-0256-738b-9f61-7797be287133'
const DARAZ = '01a23fed-02fc-7e14-b9c1-4881987715f7'
const DARAZ2 = '01a240c4-8796-742d-8b96-e17bf08b0dd5'
const WOO_GONE = '01a240ec-d7ce-7ea4-8bac-08736c2e8b99'
const CATALOG = '01a24200-0000-7000-8000-00000000ca7a'
const INBOX = '01a240f0-8ee3-7063-b33e-c740f79e1c45'
const DEAD_INBOX = '01a240f0-dead-7063-b33e-c740f79e1c45'
const WHOP_GONE = '01a240c4-9999-7d2d-8b96-e17bf08b0dd5'
const OL1 = '01a24300-0000-7000-8000-0000000000a1'
const CODE = 'JVFKRX365J4QAR6BEQWK'
const REASON = 'INC-0042 connect drill'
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

const connectModule = {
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

const closerModule = {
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

const OL_WAITING = '01a24300-0000-7000-8000-0000000000b1'
const OL_DECIDED = '01a24300-0000-7000-8000-0000000000b2'
const ASSIST1 = '01a24400-0000-7000-8000-00000000a551'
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
function fakeApi(over: { closerHealth?: unknown } = {}) {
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

function renderAt(path: string, ui = <ConnectPage />, over: { closerHealth?: unknown } = {}) {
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
const posts = (api: ReturnType<typeof fakeApi>) => api.calls.filter((c) => c.method !== 'GET' && !READ_ACTION.test(c.path))
const reads = (api: ReturnType<typeof fakeApi>, pattern: RegExp) => api.calls.filter((c) => c.method === 'GET' && pattern.test(c.path))

beforeEach(() => window.sessionStorage.setItem('owletly.ops.access-reason', REASON))
afterEach(() => window.sessionStorage.clear())

describe('ops → Connect: platforms', () => {
  it('reads connect’s platform profiles: live gate, pinned API version and override, live adapter, app', async () => {
    const api = renderAt('/connect')
    expect(await screen.findByText('Partner account, app review, App Store billing model (F-1)')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Shopify' })).toBeInTheDocument()
    expect(screen.getByText(/Simulator mode\./)).toBeInTheDocument()
    expect(screen.getAllByText('F-4').length).toBeGreaterThan(0)
    expect(screen.getByText('open-platform-2025')).toBeInTheDocument()
    expect(screen.getByText('Override; pinned open-platform-2024')).toBeInTheDocument()
    expect(screen.getByText('leaky bucket, 2 requests a second')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Shopify API docs/ })).toHaveAttribute('href', 'https://shopify.example/docs')
    // Daraz: two connections in two workspaces, one with failures in a row
    expect(screen.getByText(/2 in 2 workspaces/)).toBeInTheDocument()
    expect(screen.getByText('1 connection degraded')).toBeInTheDocument()
    // the masked hint of the app credentials, never more, and what to do about an older sealing key
    expect(await screen.findByText(/Secret ••••a1b2\. From OWLETLY_DARAZ_APP_SECRET \(deploy\/prod\/.env\)/)).toBeInTheDocument()
    // the privacy review queue is announced
    expect(await screen.findByText('1 connection waits for your privacy review.')).toBeInTheDocument()
    // nothing is rebuilt from the audit log any more
    expect(reads(api, /^\/ops\/v1\/audit/)).toHaveLength(0)
  })

  it('switches a platform off for every workspace only with a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect')
    await user.click(await screen.findByRole('switch', { name: 'Whop: enabled for every workspace' }))
    const dialog = await screen.findByRole('dialog', { name: /Switch off Whop/ })
    expect(within(dialog).getByText(/no workspace has one yet/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Switch off' }))
    expect(await within(dialog).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dialog).getByLabelText(/^Reason/), 'INC-0012 drill')
    await user.click(within(dialog).getByRole('button', { name: 'Switch off' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ method: 'PUT', path: '/ops/v1/flags', body: { key: 'connect.whop.enabled', value: false, tenant_id: null, reason: 'INC-0012 drill' } })
  })
})

describe('ops → Connect: connections', () => {
  it('filters by platform and health, worst first', async () => {
    const user = userEvent.setup()
    renderAt('/connect?tab=connections')
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(rows()[0]).toHaveTextContent('Daraz') // degraded first
    expect(rows()[0]).toHaveTextContent('Degraded')
    // disconnected ones come from the cross-workspace list, on request
    expect(await screen.findByText(/2 disconnected connections are listed with/)).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Health'), 'degraded')
    expect(rows()).toHaveLength(1)
    await user.selectOptions(screen.getByLabelText('Health'), '')
    await user.selectOptions(screen.getByLabelText('Platform'), 'shopify')
    expect(rows()).toHaveLength(1)
    expect(rows()[0]).toHaveTextContent('Last error items_failed')
  })

  it('lists one workspace’s connections from its audited read, disconnected ones last', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&tenant=${T1}`)
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(rows()[2]).toHaveTextContent('Dhaka Threads Outlet')
    expect(rows()[2]).toHaveTextContent('Disconnected')
    expect(screen.getByText(/1 disconnected \(listed last\)\. Reading them was recorded in its audit log/)).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections\?/)[0]?.path).toBe(`/ops/v1/tenants/${T1}/connect/connections?reason=INC-0042+connect+drill`)
    await user.selectOptions(screen.getByLabelText('Status'), 'disconnected')
    expect(rows()).toHaveLength(1)
    // a disconnected connection opens with its levers switched off
    await user.click(rows()[0]!)
    const drawer = await screen.findByRole('dialog', { name: /WooCommerce · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText(/Disconnected .*: disconnected by the owner/)).toBeInTheDocument()
    expect(within(drawer).getByText('Not in use: the connection is disconnected')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Resync…' })).toBeDisabled()
    expect(within(drawer).getByRole('button', { name: 'Disconnect…' })).toBeDisabled()
  })

  it('shows the connection’s facts, counts and sync runs with their error text, paged', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText('2 orders could not be imported')).toBeInTheDocument()
    expect(within(drawer).getByText('••••886f')).toBeInTheDocument()
    expect(within(drawer).getByText(/by Nusrat Jahan/)).toBeInTheDocument()
    expect(within(drawer).getByText(/Reconnected in place/)).toBeInTheDocument()
    expect(within(drawer).getByText('7 imported, 2 failed')).toBeInTheDocument()
    expect(within(drawer).getByText('localhost:5173')).toBeInTheDocument()
    // runs: the error text and the failed items
    expect(await within(drawer).findByText(/listing shopify-V-s4 is not linked/)).toBeInTheDocument()
    expect(within(drawer).getByText('not_found: channel object not found')).toBeInTheDocument()
    expect(within(drawer).getByText('Partly failed', { selector: 'span' })).toBeInTheDocument()
    await user.click(within(drawer).getByRole('button', { name: 'Load more' }))
    expect(await within(drawer).findByText('Read listings', { selector: 'p' })).toBeInTheDocument()
    expect(within(drawer).getByText(/3 entries, the end of the list/)).toBeInTheDocument()
    // every read of the workspace's data carried the access reason
    const tenantReads = reads(api, /^\/ops\/v1\/tenants\//)
    expect(tenantReads.length).toBeGreaterThanOrEqual(3)
    for (const r of tenantReads) expect(r.path).toContain('reason=INC-0042+connect+drill')
    expect(reads(api, /\/runs\?.*cursor=more-runs/)).toHaveLength(1)
    // a server-side filter
    await user.selectOptions(within(drawer).getByLabelText('Outcome'), 'failed')
    await waitFor(() => expect(reads(api, /\/runs\?.*status=failed/)).toHaveLength(1))
  })

  it('resyncs chosen streams of one connection and says what was queued', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Resync…' }))
    const dlg = await screen.findByRole('dialog', { name: /Resync Shopify/ })
    await user.click(within(dlg).getByRole('checkbox', { name: /Listings/ }))
    await user.click(within(dlg).getByRole('checkbox', { name: /Payouts/ }))
    await user.click(within(dlg).getByRole('button', { name: 'Queue resync' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.resync_connection', body: { input: { connection_id: SHOP, streams: ['orders', 'inventory'] }, tenant_id: T1 } })
    expect(await within(drawer).findByText(/Queued now: orders, inventory/)).toBeInTheDocument()
  })

  it('replays a webhook with its real outcome and explains a blocked replay', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('tab', { name: 'Webhook inbox' }))
    const blocked = await within(drawer).findByRole('button', { name: /app\.uninstalled/ })
    await user.click(blocked)
    expect(within(drawer).getAllByText('An uninstall is final: the owner reconnects instead.').length).toBeGreaterThan(0)
    expect(within(drawer).getByRole('button', { name: 'Replay' })).toBeDisabled()
    await user.click(blocked)

    const entry = within(drawer).getByRole('button', { name: /order\.created/ })
    expect(entry).toHaveAttribute('aria-expanded', 'false')
    await user.click(entry)
    expect(entry).toHaveAttribute('aria-expanded', 'true')
    await user.click(within(drawer).getByRole('button', { name: 'Replay' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.replay_webhook', body: { input: { inbox_id: INBOX }, tenant_id: T1 } })
    // processed, but the order did not import: not reported as a clean success
    expect(await within(drawer).findByText(/Replayed and processed, but order not imported: unlinked_listing/)).toBeInTheDocument()
    expect(within(drawer).getByText('This connection')).toBeInTheDocument()
  })

  it('shows dead letters: a dead webhook to replay and a dead job to retry', async () => {
    const user = userEvent.setup()
    renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    // the count covers the dead webhook (detail counts) and the dead job (dead-letters read), before the tab is opened
    expect(await within(drawer).findByRole('tab', { name: /Dead letters\s*2/ })).toBeInTheDocument()
    await user.click(within(drawer).getByRole('tab', { name: /Dead letters/ }))
    expect(await within(drawer).findByText('not_found: channel object not found')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Retry Read listings' })).toBeEnabled()
    await user.click(within(drawer).getByRole('button', { name: /order\.created/ }))
    expect(within(drawer).getByText('gave up after 8 attempts')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Replay' })).toBeEnabled()
  })

  it('disconnects only with the workspace slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Disconnect…' }))
    const dlg = await screen.findByRole('dialog', { name: /Disconnect Shopify from Dhaka Threads Ltd\./ })
    const confirm = within(dlg).getByRole('button', { name: 'Disconnect' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Owner asked, ticket 1234')
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.disconnect_connection',
      body: { input: { connection_id: SHOP, reason: 'Owner asked, ticket 1234' }, tenant_id: T1, confirm: true, reason: 'Owner asked, ticket 1234' },
    })
  })

  it('allows an account move (NEW-35) for a chosen window, with the workspace slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Allow account move…' }))
    const dlg = await screen.findByRole('dialog', { name: /Allow Dhaka Threads Ltd\. to move Shopify to another account\?/ })
    await user.selectOptions(within(dlg).getByLabelText('Window'), '48')
    const confirm = within(dlg).getByRole('button', { name: 'Allow the move' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Store sold, ticket 1301')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.allow_account_move',
      body: { input: { connection_id: SHOP, reason: 'Store sold, ticket 1301', hours: 48 }, tenant_id: T1, confirm: true, reason: 'Store sold, ticket 1301' },
    })
  })

  it('lists every workspace’s disconnected connections on request, and each connection’s failed imports', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=connections')
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    // the failed-import count comes from the cross-workspace list (no workspace read)
    await waitFor(() => expect(rows().find((r) => r.textContent?.includes('Shopify'))).toHaveTextContent('2 failed imports'))
    await user.click(await screen.findByRole('button', { name: 'Status: Disconnected' }))
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(rows()[0]).toHaveTextContent('WooCommerce')
    expect(rows()[0]).toHaveTextContent('1 failed import')
    expect(rows()[1]).toHaveTextContent('Whop')
    expect(screen.getByText(/2 of 5 connections/)).toBeInTheDocument()
    expect(reads(api, /^\/ops\/v1\/tenants\//)).toHaveLength(0)
    // a search finds a disconnected one too
    await user.selectOptions(screen.getByLabelText('Status'), '')
    await user.type(screen.getByLabelText('Search'), 'woo')
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(rows()[0]).toHaveTextContent('Disconnected')
  })

  it('opens a link to a disconnected connection without choosing its workspace first', async () => {
    const api = renderAt(`/connect?tab=connections&conn=${WOO_GONE}`)
    const drawer = await screen.findByRole('dialog', { name: /WooCommerce · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText('Not in use: the connection is disconnected')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Resync…' })).toBeDisabled()
    // the drawer's reads are the workspace's audited ones
    await waitFor(() => expect(reads(api, new RegExp(`/tenants/${T1}/connect/connections/${WOO_GONE}\\?`))).toHaveLength(1))
  })

  it('lists failed imports with their error and dismisses one only with a reason, the owner seeing who and why', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    // the tab counts the failed imports (detail counts); the counts line leads there too
    await user.click(await within(drawer).findByRole('button', { name: 'Imports' }))
    expect(within(drawer).getByRole('tab', { name: /Imports\s*2/ })).toHaveAttribute('aria-selected', 'true')
    const list = await within(drawer).findByRole('list', { name: 'Order imports' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    expect(within(list).getByText('#1042')).toBeInTheDocument()
    expect(within(list).getByText('unlinked_listing: listing shopify-V-s4 is not linked')).toBeInTheDocument()
    expect(within(list).getAllByText(/3 attempts/)).toHaveLength(1)
    const firstRead = reads(api, /\/order-links\?/)[0]!.path
    expect(firstRead).toContain('status=failed')
    expect(firstRead).toContain('reason=INC-0042+connect+drill')

    await user.click(within(list).getByRole('button', { name: 'Dismiss order #1042' }))
    const dlg = await screen.findByRole('dialog', { name: /Dismiss Shopify order #1042\?/ })
    expect(within(dlg).getByText(/never imported later, even if Shopify sends it again/)).toBeInTheDocument()
    expect(within(dlg).getByText(/Shown to the owner in Apps & channels/)).toBeInTheDocument()
    expect(within(dlg).getAllByText('unlinked_listing: listing shopify-V-s4 is not linked').length).toBeGreaterThan(0)
    // no reason, no dismissal
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'The owner asked: a test order')
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.dismiss_import',
      body: { input: { order_link_id: OL1, reason: 'The owner asked: a test order' }, tenant_id: T1, confirm: true, reason: 'The owner asked: a test order' },
    })
    expect(await within(drawer).findByText(/Dismissed #1042: it is never imported/)).toBeInTheDocument()
    // the list and the counts are read again, still with the access reason
    await waitFor(() => expect(reads(api, /\/order-links\?/).length).toBeGreaterThanOrEqual(2))
    for (const r of reads(api, /\/order-links\?/)) expect(r.path).toContain('reason=INC-0042+connect+drill')

    // the other states: dismissed (who and why), imported (what is still owed to the channel)
    await user.selectOptions(within(drawer).getByLabelText('State'), 'skipped')
    expect(await within(drawer).findByText(/Dismissed by Owletly Ops \(Owletly operations\): “A test order”/)).toBeInTheDocument()
    expect(within(drawer).getByText(/It had failed: unlinked_listing/)).toBeInTheDocument()
    expect(within(drawer).queryByRole('button', { name: /^Dismiss order/ })).toBeNull()
    await user.selectOptions(within(drawer).getByLabelText('State'), '')
    expect(await within(drawer).findByText(/Still owed to the channel: tracking not sent yet \(not_found\)/)).toBeInTheDocument()
    expect(within(await within(drawer).findByRole('list', { name: 'Order imports' })).getAllByRole('listitem')).toHaveLength(4)
    expect(reads(api, /\/order-links\?.*status=all/)).toHaveLength(1)
  })

  it('says how to find a connection that is not in the health report', async () => {
    renderAt('/connect?tab=connections&conn=01a2ffff-0000-7000-8000-000000000000')
    expect(await screen.findByText('This connection is not in the health report')).toBeInTheDocument()
    expect(screen.getByText(/choose its workspace in the filters/)).toBeInTheDocument()
  })

  it('renders the drawer standalone for a missing entry without crashing', () => {
    const api = fakeApi()
    render(
      <MemoryRouter>
        <OwletlyProvider client={api.client}>
          <ConnectionDrawer ctx={{ module: connectModule as never, health: {} as never, now: 0, lagLimit: 1800, rows: [], settings: null }} entry={null} missingId={null} onClose={() => undefined} />
        </OwletlyProvider>
      </MemoryRouter>,
    )
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

describe('ops → Connect: app credentials', () => {
  const card = async (heading: string, id: string) => (await screen.findAllByRole('heading', { name: heading }))[0]!.closest(`[id="${id}"]`) as HTMLElement

  it('shows each app as the server environment holds it (D-1676): the variable each secret comes from, masked hints, no vault key', async () => {
    const api = renderAt('/connect?tab=apps')
    const daraz = await card('Daraz', 'app-daraz')
    expect(await within(daraz).findByText(/From the server environment \(OWLETLY_DARAZ_\*\)/)).toBeInTheDocument()
    expect(within(daraz).getByText('501234')).toBeInTheDocument()
    expect(within(daraz).getByText('••••a1b2')).toBeInTheDocument()
    expect(within(daraz).getByText('From OWLETLY_DARAZ_APP_SECRET (deploy/prod/.env).')).toBeInTheDocument()
    expect(within(daraz).getByText('open-platform-2025 (override)')).toBeInTheDocument()
    expect(within(daraz).getByText(/by Owletly Ops/)).toBeInTheDocument()
    expect(within(daraz).queryByText(/vault key/)).not.toBeInTheDocument()
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    expect(within(meta).getByText('config_id: ••••g-01')).toBeInTheDocument()
    expect(within(meta).getByText('verify_token: ••••oken')).toBeInTheDocument()
    expect(within(meta).getByText('From OWLETLY_META_VERIFY_TOKEN (deploy/prod/.env).')).toBeInTheDocument()
    expect(within(meta).getByText(/Owletly’s one Meta app/)).toBeInTheDocument()
    const ali = await card('AliExpress', 'app-aliexpress')
    expect(within(ali).getByText(/Half set in the server environment: OWLETLY_ALIEXPRESS_APP_SECRET missing/)).toBeInTheDocument()
    expect(within(ali).getByText('Half set')).toBeInTheDocument()
    const whop = await card('Whop', 'app-whop')
    expect(within(whop).getByText('Not set')).toBeInTheDocument()
    expect(within(whop).getByText(/in the server environment \(OWLETLY_WHOP_\*, deploy\/prod\/.env\)/)).toBeInTheDocument()
    expect(screen.getByText('https://api.owletly.test/public/v1/connect/oauth/callback')).toBeInTheDocument()
    // no credential field anywhere on the page
    expect(screen.queryByLabelText(/secret variable/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Set app credentials/ })).not.toBeInTheDocument()
    expect(reads(api, /^\/ops\/v1\/audit\?(?!.*resource=action)/)).toHaveLength(0)
  })

  it('stores an API version override and public extras only, after typed confirmation', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    const shopify = await card('Shopify', 'app-shopify')
    await user.click(await within(shopify).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Shopify app/ })
    expect(within(dlg).getByText(/come from the server environment \(OWLETLY_SHOPIFY_\* in deploy\/prod\/.env\) and cannot be entered here/)).toBeInTheDocument()
    expect(within(dlg).queryByLabelText(/Client secret/)).not.toBeInTheDocument()
    expect(within(dlg).queryByRole('textbox', { name: /Client id/ })).not.toBeInTheDocument()
    await user.type(within(dlg).getByLabelText('API version override'), '2026-10')
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Shopify app extras/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Pin the API version')
    await user.type(within(review).getByLabelText(/Type shopify to confirm/), 'shopify')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.set_app_extras', body: { input: { platform: 'shopify', api_version: '2026-10' }, confirm: true, reason: 'Pin the API version' } })
    const input = (posts(api)[0]?.body as { input: Record<string, unknown> }).input
    expect(Object.keys(input).sort()).toEqual(['api_version', 'platform'])
  })

  it('never pre-fills a masked extra: empty keeps it, the remove button sends it empty; the environment’s extras are not editable', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    await user.click(await within(meta).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Meta catalog/ })
    const config = within(dlg).getByLabelText('Facebook Login for Business configuration id')
    expect(config).toHaveValue('')
    expect(config).toHaveAttribute('placeholder', '••••g-01: empty keeps it')
    expect(within(dlg).queryByText('verify_token')).not.toBeInTheDocument()
    await user.click(within(dlg).getByRole('button', { name: 'Remove extra config_id' }))
    expect(config).toBeDisabled()
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Meta catalog/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Config replaced')
    await user.type(within(review).getByLabelText(/Type meta_catalog to confirm/), 'meta_catalog')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]?.body).toMatchObject({ input: { platform: 'meta_catalog', extra: { config_id: '' } } })
    expect((posts(api)[0]?.body as { input: Record<string, unknown> }).input).not.toHaveProperty('client_id')
  })

  it('keeps the review open with the server’s refusal', async () => {
    const user = userEvent.setup()
    renderAt('/connect?tab=apps')
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    await user.click(await within(meta).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Meta catalog/ })
    await user.type(within(dlg).getByLabelText('API version override'), 'v1.0')
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Meta catalog/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Try an old version')
    await user.type(within(review).getByLabelText(/Type meta_catalog to confirm/), 'meta_catalog')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    expect(await within(review).findByText(/not a Graph API version Owletly knows \(400 validation_failed\)/)).toBeInTheDocument()
  })

  it('re-seals every secret and reports each module', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    await user.click(await screen.findByRole('button', { name: 'Re-seal every secret…' }))
    const dlg = await screen.findByRole('dialog', { name: /Re-seal every secret/ })
    await user.click(within(dlg).getByRole('button', { name: 'Re-seal' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.rewrap_secrets', body: { input: {} } })
    expect(await screen.findByText(/Clean run with key ke81a006f: 3 connect values re-sealed/)).toBeInTheDocument()
    expect(screen.getByText('4 re-sealed')).toBeInTheDocument()
  })
})

describe('ops → Connect: Meta', () => {
  it('reads one workspace’s Meta from its audited read, never the person behind a login', async () => {
    const api = renderAt(`/connect?tab=meta&tenant=${T1}`)
    expect(await screen.findByText('Dhaka Threads (TEST page)')).toBeInTheDocument()
    expect(screen.getAllByText('1 invalid token: the owner must reconnect').length).toBeGreaterThan(0)
    expect(screen.getAllByText('••••IWDs').length).toBeGreaterThan(0)
    expect(screen.getByText('Facebook Login for Business')).toBeInTheDocument()
    expect(screen.getByText('••••8733')).toBeInTheDocument()
    expect(screen.getByText('Dhaka Threads Outlet (TEST)')).toBeInTheDocument()
    expect(screen.queryByText('A Person')).toBeNull()
    expect(screen.getByText('Webhooks failed')).toBeInTheDocument()
    expect(screen.getByText('Owletly’s Meta app (server environment, OWLETLY_META_*)')).toBeInTheDocument()
    expect(screen.getByText(/From the server environment, OWLETLY_META_\* \(app/)).toBeInTheDocument()
    expect(screen.getByText('login config, webhook verify token')).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/connect\/meta\?reason=INC-0042/)).toHaveLength(1)
    expect(reads(api, /^\/ops\/v1\/audit/)).toHaveLength(0)
  })

  it('lists data deletion requests with what they erased and the catalogs they flagged', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=meta')
    const table = await screen.findByRole('table', { name: 'Meta data deletion requests' })
    expect(await within(table).findByRole('link', { name: new RegExp(CODE) })).toHaveAttribute('href', `/public/v1/closer/meta/data-deletion/${CODE}`)
    expect(within(table).getByText('1 login, 2 assets disconnected')).toBeInTheDocument()
    expect(within(table).getByText('Needs attention')).toBeInTheDocument()
    expect(within(table).getByText('graph timeout')).toBeInTheDocument()
    expect(within(table).getByText('Removed the app')).toBeInTheDocument()
    expect(within(table).getByRole('button', { name: /Disconnect the Meta catalog connection/ })).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Status'), 'failed')
    await waitFor(() => expect(reads(api, /data-deletions\?status=failed/)).toHaveLength(1))
  })

  it('disconnects a flagged catalog in one action, with the slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=meta')
    const queue = await screen.findByRole('table', { name: 'Connections waiting for a privacy review' })
    await user.click(await within(queue).findByRole('button', { name: /Disconnect the Meta catalog connection/ }))
    const dlg = await screen.findByRole('dialog', { name: /Disconnect the Meta catalog connection of Dhaka Threads Ltd\./ })
    expect(within(dlg).getByText(new RegExp(`request ${CODE}`))).toBeInTheDocument()
    const confirm = within(dlg).getByRole('button', { name: 'Disconnect' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), `Meta data deletion ${CODE}`)
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.resolve_privacy_review',
      body: { input: { connection_id: CATALOG, decision: 'disconnect', reason: `Meta data deletion ${CODE}` }, tenant_id: T1, confirm: true, reason: `Meta data deletion ${CODE}` },
    })
  })

  it('keeps a flagged catalog with a reason, from the workspace’s Meta view', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=meta&tenant=${T1}`)
    const section = (await screen.findByRole('heading', { name: 'Meta catalog connections (connect)' })).parentElement as HTMLElement
    // review 2 gap: the operator's deadline shows with the flag (P2i), overdue in red
    expect(within(section).getByText('Review overdue')).toBeInTheDocument()
    expect(within(section).getByText(/decide by/)).toBeInTheDocument()
    await user.click(within(section).getByRole('button', { name: /Keep the Meta catalog connection/ }))
    const dlg = await screen.findByRole('dialog', { name: /Keep the Meta catalog connection of Dhaka Threads Ltd\./ })
    expect(within(dlg).queryByLabelText(/to confirm/)).toBeNull()
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Shop reconnected with another admin')
    await user.click(within(dlg).getByRole('button', { name: 'Keep connected' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]?.body).toMatchObject({ input: { connection_id: CATALOG, decision: 'keep' }, tenant_id: T1, confirm: true })
  })

  // N-08 review: the Workspaces table read only the one-click assets (meta_connect) and said "No workspace has connected
  // Facebook, Instagram or WhatsApp" while every channel of the dev / simulator alpha was seeded or simulated.
  it('lists every workspace with inbox channels, one-click or not', async () => {
    renderAt('/connect?tab=meta')
    const table = await screen.findByRole('table', { name: 'Meta per workspace' })
    expect(await within(table).findByText('2 Facebook Pages, Instagram and WhatsApp number')).toBeInTheDocument()
    // the second workspace has seeded / simulated channels only: listed, 0 with one click, its channel needing attention
    expect(within(table).getByText('Facebook Page, Instagram and WhatsApp number')).toBeInTheDocument()
    expect(within(table).getByText('1 channel needs attention in the inbox settings')).toBeInTheDocument()
    expect(within(table).getAllByRole('row')).toHaveLength(3)
    expect(screen.getByText('1 with one click')).toBeInTheDocument()
    expect(screen.queryByText(/could not be read/)).toBeNull()
  })

  it('says the inbox channels could not be read instead of "no workspace connected"', async () => {
    const health = { status: 'ok', details: { meta_connect: { mode: 'simulator', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { error: 'internal' } } }
    renderAt('/connect?tab=meta', <ConnectPage />, { closerHealth: health })
    expect(await screen.findByText('The inbox channels could not be read: internal. Only workspaces with one-click assets are listed.')).toBeInTheDocument()
    expect(screen.getByText('No workspace has connected Facebook, Instagram or WhatsApp with one click.')).toBeInTheDocument()
    expect(screen.queryByText('No workspace has connected Facebook, Instagram or WhatsApp.')).toBeNull()
  })

  // BUG-1028: a capped list says so, and a workspace past the cap is not "no Meta channel"
  it('says when closer’s lists are capped and reads a workspace past the cap from its own audited read', async () => {
    const other = { tenant_id: T2, messenger: 1, instagram: 0, whatsapp: 0, needs_attention: 0 }
    const health = {
      status: 'ok',
      details: {
        meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [{ tenant_id: T2, assets: 1 }], truncated: true },
        channels: { workspaces: [other], truncated: true },
      },
    }
    renderAt(`/connect?tab=meta&tenant=${T1}`, <ConnectPage />, { closerHealth: health })
    expect(await screen.findByText(/closer’s lists are capped: workspaces past the cap are not listed and not counted/)).toBeInTheDocument()
    expect(await screen.findByText(/closer’s one-click health does not cover this workspace/)).toBeInTheDocument()
    expect(screen.queryByText('closer reports no Meta channel for this workspace.')).toBeNull()
  })

  it('says why when closer’s whole health check could not be read', async () => {
    renderAt('/connect?tab=meta', <ConnectPage />, { closerHealth: { status: 'degraded', details: { error: 'health check timed out' } } })
    expect(await screen.findByText('Its health check could not be read: health check timed out.')).toBeInTheDocument()
    expect(screen.queryByText(/^No workspace has connected/)).toBeNull()
  })
})

describe('ops → Connect: open platform', () => {
  it('shows a workspace’s API keys from identity (last used, revoked folded) and disables a failing endpoint', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=open-platform&tenant=${T1}`)
    expect(await screen.findByText('Claude on my laptop')).toBeInTheDocument()
    expect(screen.queryByText('Old Zapier')).toBeNull()
    expect(screen.getByText(/Keys do not expire: they stay active until revoked/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Show 1 revoked key' }))
    expect(screen.getByText('Old Zapier')).toBeInTheDocument()
    expect(screen.getByText('Never')).toBeInTheDocument()
    expect(screen.getByText('insufficient_scope')).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/api-keys\?reason=INC-0042/)).toHaveLength(1)
    expect(reads(api, /^\/ops\/v1\/audit\?action=identity/)).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: 'Disable the endpoint at hooks.example.com' }))
    const dlg = await screen.findByRole('dialog', { name: /Disable the endpoint at hooks\.example\.com/ })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Flooding errors, INC-0011')
    await user.click(within(dlg).getByRole('button', { name: 'Disable endpoint' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.disable_webhook_endpoint',
      body: { input: { endpoint_id: '01a240ff-0000-7000-8000-00000000e001', reason: 'Flooding errors, INC-0011' }, tenant_id: T1 },
    })
  })

  it('shows a platform-wide setting read-only on a workspace layer, editable globally (server’s global_only_paths)', async () => {
    renderAt(`/connect?tab=open-platform&tenant=${T1}`)
    const ip = await screen.findByLabelText(/ip rate per minute/i)
    expect(ip).toBeDisabled()
    expect(screen.getByText(/Read-only for a workspace: platform-wide, change it with every workspace selected/)).toBeInTheDocument()
    expect(screen.getByLabelText(/^Mcp rate per minute|MCP rate per minute/i)).toBeEnabled()
    expect(screen.queryByText(/so it is global only/)).toBeNull()
  })

  it('keeps the setting editable on the global layer', async () => {
    renderAt('/connect?tab=open-platform')
    const ip = await screen.findByLabelText(/ip rate per minute/i)
    await waitFor(() => expect(ip).toBeEnabled())
    expect(screen.queryByText(/Read-only for a workspace: platform-wide, change it with every workspace selected/)).toBeNull()
  })
})

describe('ops → Connect: queues (alpha Phase 2)', () => {
  it('works an assist me request: the operator takes it with a note the merchant reads', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=queues')
    const table = await screen.findByRole('table', { name: 'Assist me requests' })
    expect(await within(table).findByText('Dhaka Threads Ltd.')).toBeInTheDocument()
    expect(within(table).getByText('Waiting')).toBeInTheDocument()
    expect(api.calls.find((c) => c.path.endsWith('/actions/connect.list_assist_requests'))?.body).toMatchObject({ input: { status: 'open' } })
    await user.click(within(table).getByRole('button', { name: 'Take it' }))
    const dlg = await screen.findByRole('dialog', { name: 'Take this request?' })
    await user.click(within(dlg).getByRole('button', { name: 'Take it' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'We will call you today at 4 pm')
    await user.click(within(dlg).getByRole('button', { name: 'Take it' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.handle_assist_request',
      body: { input: { request_id: ASSIST1, status: 'in_progress', note: 'We will call you today at 4 pm' }, tenant_id: T1 },
    })
  })

  it('lists only dismissal requests no operator decided yet (NEW-33) and dismisses one with confirmation', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=queues')
    const table = await screen.findByRole('table', { name: 'Dismissal requests' })
    expect(await within(table).findByText('DZ-7781')).toBeInTheDocument()
    expect(within(table).queryByText('DZ-7700')).toBeNull()
    expect(within(table).getByText('Buyer cancelled by phone')).toBeInTheDocument()
    await user.click(within(table).getByRole('button', { name: /Dismiss/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Dismiss order DZ-7781?' })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Checked: no payout includes it')
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.dismiss_import',
      body: { input: { order_link_id: OL_WAITING, reason: 'Checked: no payout includes it' }, tenant_id: T1, confirm: true },
    })
  })

  it('shows account moves and settlement bookings from the audit log', async () => {
    renderAt('/connect?tab=queues')
    const moves = await screen.findByRole('table', { name: 'Account moves' })
    expect(await within(moves).findByText(/Move allowed until/)).toBeInTheDocument()
    expect(within(moves).getByText('Shop sold to a new company')).toBeInTheDocument()
    const settle = await screen.findByRole('table', { name: 'Settlement bookings and reconciliation decisions' })
    expect(await within(settle).findByText('Settlement ST-2026-11 booked: 3 orders')).toBeInTheDocument()
    expect(within(settle).getByText('net 12,345.00 · fees 45.00 · fees kept on refunds 12.00 (expense)')).toBeInTheDocument()
    expect(within(settle).getByText('Reconciliation item accepted as reported (amount mismatch)')).toBeInTheDocument()
  })
})

describe('ops → Connect: AI-assistant sign-in (P2q)', () => {
  it('lists registered applications by host only and blocks one with its name typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=open-platform')
    const table = await screen.findByRole('table', { name: 'Applications registered for AI-assistant sign-in' })
    expect(await within(table).findByText('Claude Desktop')).toBeInTheDocument()
    expect(within(table).getByText('127.0.0.1:33418, claude.ai')).toBeInTheDocument()
    expect(within(table).queryByText(/state=x/)).toBeNull()
    // blocked first
    const rows = within(table).getAllByRole('row').slice(1)
    expect(within(rows[0]!).getByText('Scraper')).toBeInTheDocument()
    expect(within(rows[0]!).getByText('Exfiltrating orders')).toBeInTheDocument()
    await user.click(within(table).getByRole('button', { name: /Block/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Block Claude Desktop?' })
    expect(within(dlg).getByText(/2 workspaces have it connected/)).toBeInTheDocument()
    const confirm = within(dlg).getByRole('button', { name: 'Block' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type Claude Desktop to confirm/), 'Claude Desktop')
    await user.type(within(dlg).getByLabelText(/^Reason/), 'INC-0050 abuse report')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/identity/actions/identity.oauth_block_client',
      body: { input: { client_id: 'oc_claude', blocked: true, reason: 'INC-0050 abuse report' }, tenant_id: null, confirm: true },
    })
  })
})

describe('<ConnectPanel> on the tenant page', () => {
  it('summarises only this workspace’s connections, Meta and open platform', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('Shopify')).toBeInTheDocument()
    const links = screen.getAllByRole('link').filter((a) => a.getAttribute('href')?.includes('conn='))
    expect(links.map((a) => a.getAttribute('href'))).toEqual([`/connect?tab=connections&tenant=${T1}&conn=${DARAZ}`, `/connect?tab=connections&tenant=${T1}&conn=${SHOP}`])
    expect(screen.getByText('1 needs attention')).toBeInTheDocument()
    expect(await screen.findByText('1 invalid token: the owner must reconnect')).toBeInTheDocument()
    expect(screen.getByText(/2 webhook endpoints/)).toBeInTheDocument()
    // failed imports from the cross-workspace list (not a read of the workspace's data)
    expect(await screen.findByText('2 failed imports', { selector: '[aria-label="Connect summary"] *' })).toBeInTheDocument()
    expect(within(links[1]!).getByText('2 failed imports')).toBeInTheDocument()
  })

  it('flags privacy reviews from the global queue and reads disconnected connections only when asked (audited)', async () => {
    const user = userEvent.setup()
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    const api = renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('1 privacy review waiting')).toBeInTheDocument()
    expect(screen.getByText(/1 connection waits for your privacy review/)).toBeInTheDocument()
    expect(screen.getByText(CODE)).toBeInTheDocument()
    // opening the tenant reads none of its connections
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections/)).toHaveLength(0)
    // the count comes from the cross-workspace list (ids and states only); the names need the audited read
    await user.click(await screen.findByRole('button', { name: 'Show disconnected connections (1)' }))
    const gone = await screen.findByRole('list', { name: 'Disconnected connections' })
    expect(within(gone).getByText(/Dhaka Threads Outlet/)).toBeInTheDocument()
    expect(within(gone).getByRole('link')).toHaveAttribute('href', `/connect?tab=connections&tenant=${T1}&conn=${WOO_GONE}`)
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections\?/)[0]?.path).toContain('reason=INC-0042+connect+drill')
    // the decision runs from here too: Keep asks for a reason
    await user.click(screen.getByRole('button', { name: /^Keep the Meta/ }))
    expect(await screen.findByRole('dialog', { name: /Keep the Meta/ })).toBeInTheDocument()
  })

  // N-08: the demo shop's seeded (simulator) channels have no one-click assets; the card said "No Facebook, Instagram or
  // WhatsApp connected" while the console inbox listed all three.
  it('shows channels connected without one-click and says "none" only when there are none', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={shop} />)
    expect(await screen.findByText('Facebook Page, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText(/Simulator channels \(seeded or test IDs\), not one-click: no token or webhook health to show/)).toBeInTheDocument()
    expect(screen.getByText('1 channel needs attention in the inbox settings')).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
  })

  it('lists one-click assets under the connected channels, and "none" for a workspace without any', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('2 Facebook Pages, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText('4 Pages, accounts and numbers connected with one click')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
  })

  it('says no Meta channel is connected when closer reports none for the workspace', async () => {
    const t = { id: '01a24400-0000-7000-8000-0000000000e3', slug: 'empty-shop', name: 'Empty shop', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
  })

  // N-08 review: "none connected" only when closer's channel list was read. Its query failed ({error}), the health check
  // timed out (ops replaces every detail with {error}) or an owletly-core older than closer migration 0011 (no key).
  it.each([
    ['channel_health() failed', { channels: { error: 'internal' } }, 'The connected channels could not be read: internal.'],
    ['an older owletly-core', {}, 'The connected channels could not be read: this owletly-core does not report it.'],
    ['the health check timed out', { error: 'health check timed out' }, 'The connected channels could not be read: health check timed out.'],
  ])('never says "none connected" when the channels could not be read (%s)', async (_, details, text) => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    const meta = 'error' in details ? {} : { meta_connect: { mode: 'simulator', graph_version: 'v26.0', counts: {}, workspaces: [] } }
    renderAt('/tenants/x', <ConnectPanel t={shop} />, { closerHealth: { status: 'ok', details: { ...meta, ...details } } })
    expect(await screen.findByText(text)).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
  })

  // BUG-1029: "none" rests on the inbox-channel list (every one-click asset attaches an inbox channel), but an unread
  // one-click list was not mentioned under it
  it('says "none connected" from the channel list and notes that the one-click health could not be read', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={shop} />, { closerHealth: { status: 'degraded', details: { meta_connect: { error: 'query_failed' }, channels: { workspaces: [] } } } })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: query_failed.')).toBeInTheDocument()
    cleanup()
    // both lists read and empty: "none" alone
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: { status: 'ok', details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { workspaces: [] } } },
    })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
    expect(screen.queryByText(/could not be read/)).not.toBeInTheDocument()
  })

  // BUG-1028: closer caps both health lists (1,500 channel rows, 500 workspaces) and says truncated; a workspace past the
  // cap is missing from a fully read list, which read as "none connected"
  it('never says "none connected" for a workspace past the cap of a truncated list', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    const listed = { tenant_id: T1, messenger: 1, instagram: 0, whatsapp: 0, needs_attention: 0 }
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: {
        status: 'ok',
        details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [], truncated: false }, channels: { workspaces: [listed], truncated: true } },
      },
    })
    expect(await screen.findByText('The connected channels could not be read: closer’s list is capped and stops before this workspace.')).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
    cleanup()
    // channels listed, the one-click list capped before it: not "pasted token, no token or webhook health"
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: {
        status: 'ok',
        details: {
          meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [{ tenant_id: T1, assets: 1 }], truncated: true },
          channels: { workspaces: [{ ...listed, tenant_id: T2 }], truncated: false },
        },
      },
    })
    expect(await screen.findByText('Facebook Page connected')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: closer’s list is capped and stops before this workspace.')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
    cleanup()
    // a complete list without this workspace still says "none"
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: { status: 'ok', details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { workspaces: [listed], truncated: false } } },
    })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
  })

  it('shows one-click assets when the channel list is unread, and channels when the one-click health is', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />, { closerHealth: { status: 'ok', details: { meta_connect: closerModule.health.details.meta_connect, channels: { error: 'internal' } } } })
    expect(await screen.findByText('4 Pages, accounts and numbers connected with one click')).toBeInTheDocument()
    expect(screen.getByText('The inbox channels could not be read: internal.')).toBeInTheDocument()
    cleanup()
    renderAt('/tenants/x', <ConnectPanel t={t} />, { closerHealth: { status: 'degraded', details: { meta_connect: { error: 'internal' }, channels: closerModule.health.details.channels } } })
    expect(await screen.findByText('2 Facebook Pages, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: internal.')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
  })
})
