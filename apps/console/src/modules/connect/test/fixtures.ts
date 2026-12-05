import type { Connection } from '@owletly/sdk/modules/connect'

/** A healthy simulated Shopify connection; override what a test needs. */
export function conn(over: Partial<Connection> = {}): Connection {
  return {
    id: 'c1',
    platform: 'shopify',
    platform_name: 'Shopify',
    mode: 'simulator',
    status: 'active',
    display_name: 'Dhaka Threads on Shopify',
    external_account_id: 'shop-1',
    external_account_name: 'Dhaka Threads',
    shop_domain: 'dhaka.myshopify.com',
    currency: 'BDT',
    capabilities: ['catalog.read', 'catalog.write', 'inventory.write', 'orders.read', 'fulfillment.write', 'payouts.read', 'customers.read'],
    settings: { catalog_source: 'owletly', sync: { orders: true, inventory: true, catalog: true, payouts: true, fulfillment: true }, default_buffer: 0, create_missing_products: false },
    api_version: '2026-10',
    ops_killed: false,
    consecutive_failures: 0,
    connected_at: '2026-12-04T07:00:00Z',
    created_at: '2026-12-04T07:00:00Z',
    updated_at: '2026-12-04T07:00:00Z',
    version: 3,
    credential_kind: 'oauth',
    health: {
      status: 'ok',
      last_success_at: '2026-12-04T11:00:00Z',
      lag_seconds: 60,
      runs_24h: 10,
      failed_24h: 0,
      error_rate: 0,
      consecutive_failures: 0,
      rate_limited: false,
      dirty_links: 0,
      dead_webhooks: 0,
      open_alerts: 0,
      api_version: '2026-10',
    },
    ...over,
  }
}
