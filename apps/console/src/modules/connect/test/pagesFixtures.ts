import type { PlatformView } from '@owletly/sdk/modules/connect'
import type { MetaConnectStatus } from '@owletly/sdk/modules/connectMeta'
import { fakeApi, me, type Handler } from './harness'
import { conn } from './fixtures'

export const OWNER = { roles: ['owner'], permissions: ['*'] }
export const VIEWER = { roles: ['sales'], permissions: ['connect.read', 'connect.webhook.read', 'sales.read'] }

const pv = (over: Partial<PlatformView>): PlatformView => ({
  platform: 'woocommerce',
  name: 'WooCommerce',
  kind: 'store',
  auth: 'key_grant',
  capabilities: ['catalog.read', 'catalog.write', 'inventory.write', 'orders.read', 'fulfillment.write'],
  api_version: 'wc/v3',
  needs_shop_domain: true,
  collects_payment: false,
  channel_fulfils: false,
  docs: '',
  live_gate: 'none (the shop must be served over HTTPS)',
  rate_limit: '',
  enabled: true,
  mode: 'simulator',
  live_available: false,
  available: true,
  connections: 0,
  ...over,
})

const PLATFORMS = [
  pv({}),
  pv({ platform: 'shopify', name: 'Shopify store', auth: 'oauth2', live_gate: 'Partner account, app review (F-1)', connections: 1 }),
  pv({ platform: 'whop', name: 'Whop', kind: 'digital', auth: 'oauth2_pkce', needs_shop_domain: false, api_key_paste: true, collects_payment: true, live_gate: 'Whop app approval if listed (F-6)' }),
]

export const META: MetaConnectStatus = {
  mode: 'simulator',
  enabled: true,
  app_ready: true,
  graph_version: 'v26.0',
  logins: [],
  assets: [],
  capi: { enabled: false, mode: 'meta_sources', sent_24h: 0, failed_24h: 0, pending: 0 },
}

export function api(who: { roles: string[]; permissions: string[] }, extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/connect/platforms' && method === 'GET' ? { body: { data: PLATFORMS, mode: 'simulator' } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections' && method === 'GET' ? { body: { data: [conn()] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ credentials: { token_hint: '••••9733', key_id: 'k1', scopes: ['read_orders'], refreshable: true } }) } : undefined),
    ({ path }) => (path === '/v1/connect/alerts' ? { body: { data: [] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/meta' && method === 'GET' ? { body: META } : undefined),
    ({ path }) => (path.endsWith('/runs') ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/stock/products' ? { body: { data: [{ id: 'p1', sku: 'DT-1', name: 'Lawn Three-Piece (Mint)', parent_id: 't1', variant_count: 0, archived_at: null, type: 'stockable' }], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/stock/warehouses' ? { body: { data: [] } } : undefined),
  ])
}
