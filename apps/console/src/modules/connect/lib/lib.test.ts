import { describe, expect, it } from 'vitest'
import { ProblemError } from '@owletly/sdk'
import type { Alert, Link, PlatformView, SyncRun } from '@owletly/sdk/modules/connect'
import type { MetaAsset } from '@owletly/sdk/modules/connectMeta'
import { hasPermission } from './access'
import { canReplay, channelHealth, formatDuration, reconnectWhy, replayStream } from './health'
import { capabilityWords, gateLine, gateText, infoOf, metaGateLine, moneyLine, remittedTaxNote, shopifyShop, validateShop } from './platforms'
import { PROBLEM_TEXT, problemMessage } from './problem'
import { reconnectReturnPath, safeConsentUrl, stripReturn } from './returns'
import { QUEUE_TTL_MS, clearRtsQueued, markRtsQueued, resetRtsQueueForTests, rtsDone, rtsQueuedAt, rtsState } from './rtsQueue'
import { parseSignupMessage } from './metaSdk'
import { platformSettings, settingError, shopApiError } from '../components/ConnectDialog'
import { disconnectEffects } from '../components/DisconnectDialog'
import { dismissReasonError, reasonPresets } from '../components/DismissImportDialog'
import { accountLabel, reconnectKeeps } from '../components/ReconnectDialog'
import { pinError } from '../components/MetaFlow'
import { pickable } from '../components/ProductPicker'
import { simRef } from '../components/TestTools'
import { reconnectReturnFor, tabsFor } from '../pages/ConnectionDetail'
import { alertsFor } from '../pages/detail/Alerts'
import { needsAttention, stockRule } from '../pages/detail/Listings'
import { clearingBasis, ledgerNote, parseMajor } from '../pages/detail/Money'
import { privacyNote } from '../pages/detail/Privacy'
import { canAskReady, dismissedBy, importErrorText, paymentText, rtsFailedText, skipText, trackingOwed } from '../pages/detail/Orders'
import { actorName, orderAttention } from '../pages/detail/Overview'
import { itemErrors, itemErrorText } from '../pages/detail/Runs'
import { cleanLocationMap, locationNote, sameMap, settingsPatch } from '../pages/detail/Settings'
import { canCancelSourcing } from '../pages/detail/Sourcing'
import { attentionText, metaDisconnectEffects } from '../pages/MetaChannels'
import { conn } from '../test/fixtures'

const platform = (over: Partial<PlatformView> = {}): PlatformView => ({
  platform: 'daraz',
  name: 'Daraz',
  kind: 'marketplace',
  auth: 'oauth2',
  capabilities: ['catalog.read', 'catalog.write', 'inventory.write', 'orders.read'],
  api_version: 'x',
  needs_shop_domain: false,
  collects_payment: true,
  channel_fulfils: true,
  docs: '',
  live_gate: 'Daraz Open Platform ISV app approval (F-4)',
  rate_limit: '',
  enabled: true,
  mode: 'simulator',
  live_available: false,
  available: true,
  connections: 0,
  ...over,
})

describe('platforms: words and gates', () => {
  it('says what a platform syncs in plain words, without repeating itself', () => {
    expect(capabilityWords(['catalog.read', 'catalog.write', 'inventory.read', 'inventory.write', 'orders.read'])).toEqual([
      'Imports orders',
      'Keeps stock in sync',
      'Publishes your products',
    ])
    expect(capabilityWords(['sourcing'])).toEqual(['Supplier products and dropship orders'])
  })

  it('drops internal gate ids and is honest about simulator and live', () => {
    expect(gateText('Daraz Open Platform ISV app approval (F-4)')).toBe('Daraz Open Platform ISV app approval')
    expect(gateLine(platform())).toBe('Test mode: a simulated account, nothing real is touched. Live needs: Daraz Open Platform ISV app approval.')
    expect(gateLine(platform({ platform: 'woocommerce', live_gate: 'none (the shop must be served over HTTPS)' }))).toBe(
      'Test mode: a simulated account, nothing real is touched. Live needs no approval; the shop must be served over HTTPS.',
    )
    expect(gateLine(platform({ mode: 'live', available: false, reason: 'live_gate_pending' }))).toBe('Not available yet. Waiting for: Daraz Open Platform ISV app approval.')
    expect(gateLine(platform({ enabled: false, reason: 'disabled_by_operations' }))).toMatch(/Switched off by the Owletly team/)
    expect(gateLine(platform({ mode: 'live', live_available: true }))).toMatch(/^Live: you sign in on the platform itself/)
  })

  it('tells who holds the money (Owletly never does)', () => {
    expect(moneyLine(platform())).toMatch(/channel collects the money; Owletly records it/)
    expect(moneyLine(platform({ kind: 'sourcing' }))).toMatch(/Owletly never moves money/)
    expect(moneyLine(platform({ landing_link: true }))).toMatch(/your own Owletly checkout/)
    expect(moneyLine(platform({ collects_payment: false }))).toMatch(/You collect the money/)
  })

  it('Meta gate line follows mode, flag and app readiness', () => {
    expect(metaGateLine({ mode: 'simulator', enabled: true, app_ready: true })).toMatch(/^Test mode: a simulated Meta business/)
    expect(metaGateLine({ mode: 'live', enabled: true, app_ready: false })).toMatch(/^Not available yet/)
    expect(metaGateLine({ mode: 'live', enabled: false, app_ready: true })).toMatch(/Switched off/)
  })

  it('validates shop addresses before the API does', () => {
    expect(validateShop('woocommerce', 'http://shop.example.com')).toMatch(/must start with https/)
    expect(validateShop('woocommerce', 'https://shop.example.com')).toBeNull()
    expect(validateShop('woocommerce', '')).toMatch(/Enter your shop/)
    expect(validateShop('shopify', 'my-store')).toBeNull()
    expect(validateShop('shopify', 'https://my-store.myshopify.com/admin')).toBeNull()
    expect(validateShop('shopify', 'www.mystore.com')).toMatch(/myshopify\.com/)
    // the admin link the owner has open in another tab (the API accepts it since BUG-0698; the console refused it)
    expect(validateShop('shopify', 'https://admin.shopify.com/store/my-store/products')).toBeNull()
    expect(validateShop('shopify', 'admin.shopify.com/settings')).toMatch(/admin link/)
  })

  it('reads a Shopify store the way the API does: name, myshopify.com address or admin link, never another host', () => {
    // the cases of connect's TestShopifyShopForms (service.go shopifyShop), plus a few more
    const good: Record<string, string> = {
      'my-store': 'my-store.myshopify.com',
      '  My-Store ': 'my-store.myshopify.com',
      'my-store.myshopify.com': 'my-store.myshopify.com',
      'https://my-store.myshopify.com': 'my-store.myshopify.com',
      'https://my-store.myshopify.com/': 'my-store.myshopify.com',
      'http://My-Store.myshopify.com/admin/products?x=1': 'my-store.myshopify.com',
      'my-store.myshopify.com.': 'my-store.myshopify.com',
      'admin.shopify.com/store/my-store': 'my-store.myshopify.com',
      'https://admin.shopify.com/store/my-store': 'my-store.myshopify.com',
      'https://admin.shopify.com/store/my-store/orders': 'my-store.myshopify.com',
      'https://admin.shopify.com/store/My-Store?tab=1': 'my-store.myshopify.com',
      'https://www.admin.shopify.com/store/my-store/products/123': 'my-store.myshopify.com',
      'dhaka-threads': 'dhaka-threads.myshopify.com',
    }
    for (const [raw, want] of Object.entries(good)) expect(shopifyShop(raw), raw).toBe(want)
    const bad = ['', 'shop.example.com', 'https://shop.example.com/admin', 'admin.shopify.com', 'admin.shopify.com/store', 'https://admin.shopify.com/settings/my-store', 'my store', 'my_store',
      'evil.com/x.myshopify.com', 'my-store.myshopify.com.evil.com', 'my-store.myshopify.com:8443', 'a', '-store', 'user@my-store.myshopify.com', 'https://admin.shopify.com/store/evil.com',
      'javascript:alert(1)', 'a'.repeat(62)]
    for (const raw of bad) expect(shopifyShop(raw), raw).toBeNull()
  })

  it('falls back to a monogram for an unknown platform', () => {
    expect(infoOf('tiktok').monogram).toBe('Ti')
  })
})

describe('health', () => {
  it('maps the API verdict to the five states', () => {
    expect(channelHealth(conn()).key).toBe('ok')
    expect(channelHealth(conn({ status: 'paused', pause_reason: 'holiday' }))).toMatchObject({ key: 'paused', detail: 'Paused: holiday. Resume it to sync again.' })
    expect(channelHealth(conn({ ops_killed: true })).label).toBe('Paused by Owletly')
    expect(channelHealth(conn({ status: 'error', last_error_code: 'reconnect_required' })).label).toBe('Reconnect needed')
    expect(channelHealth(conn({ health: { ...conn().health!, status: 'degraded', rate_limited: true } })).key).toBe('rate_limited')
    expect(channelHealth(conn({ health: { ...conn().health!, status: 'degraded', consecutive_failures: 3 } }))).toMatchObject({ key: 'lagging', detail: 'The last 3 syncs failed. Owletly keeps retrying.' })
    expect(channelHealth(conn({ health: { ...conn().health!, lag_seconds: 8 * 3600 } }))).toMatchObject({ key: 'lagging', detail: 'No successful sync for 8 h.' })
    // a sourcing-only connection never lags (nothing runs on a schedule)
    const sourcing = conn({ settings: { ...conn().settings, sync: { orders: false, inventory: false, catalog: false, payouts: false, fulfillment: false } }, health: { ...conn().health!, lag_seconds: 99_999 } })
    expect(channelHealth(sourcing).key).toBe('ok')
  })

  it('sends every errored connection to an in-place reconnect, saying why', () => {
    expect(reconnectWhy(conn())).toBeNull()
    expect(reconnectWhy(conn({ status: 'paused', last_error_code: 'reconnect_required' }))).toBeNull()
    expect(reconnectWhy(conn({ status: 'error', last_error_code: 'reconnect_required' }))).toBe('access')
    expect(reconnectWhy(conn({ status: 'error', last_error_code: 'channel_unauthorized' }))).toBe('access')
    expect(reconnectWhy(conn({ status: 'error', last_error_code: 'app_uninstalled' }))).toBe('uninstalled')
    expect(reconnectWhy(conn({ status: 'error', last_error_code: 'too_many_failures' }))).toBe('failures')
    expect(channelHealth(conn({ status: 'error', last_error_code: 'app_uninstalled' }))).toMatchObject({ label: 'Reconnect needed', detail: expect.stringMatching(/removed on the platform.*kept/) })
    expect(channelHealth(conn({ status: 'error', last_error_code: 'too_many_failures', last_error: '5 syncs failed in a row' })).detail).toBe(
      'Syncing stopped: 5 syncs failed in a row. Reconnect it to start again; nothing is lost.',
    )
    expect(channelHealth(conn({ status: 'error', last_error_code: 'reconnect_required' })).detail).toMatch(/nothing is lost/)
    // health "down" on a connection that is not in error keeps the old advice
    expect(channelHealth(conn({ health: { ...conn().health!, status: 'down' } })).detail).toMatch(/Try “Sync now”/)
  })

  it('names the account a reconnect must use and what it keeps', () => {
    expect(accountLabel(conn())).toBe('Dhaka Threads (dhaka.myshopify.com)')
    expect(accountLabel(conn({ external_account_name: '', shop_domain: undefined, external_account_id: 'biz_X' }))).toBe('biz_X')
    expect(accountLabel(conn({ external_account_name: 'biz_X', shop_domain: undefined, external_account_id: 'biz_X' }))).toBe('biz_X')
    expect(reconnectKeeps(conn({ platform: 'daraz' }))).toContain('Customers who came from Daraz')
    expect(reconnectReturnPath('c 1')).toBe('/apps/connections/c%201')
  })

  it('takes a consent return on a connection page only when it is about that connection', () => {
    expect(reconnectReturnFor({ result: 'connected', platform: 'shopify', connectionId: 'c1', reconnected: true }, 'c1')).not.toBeNull()
    expect(reconnectReturnFor({ result: 'connected', platform: 'shopify', connectionId: 'c1' }, 'c1')).toBeNull()
    expect(reconnectReturnFor({ result: 'connected', platform: 'shopify', connectionId: 'c2', reconnected: true }, 'c1')).toBeNull()
    expect(reconnectReturnFor({ result: 'error', platform: 'shopify', code: 'account_mismatch', connectionId: 'c1' }, 'c1')).not.toBeNull()
    expect(reconnectReturnFor({ result: 'error', platform: 'shopify', code: 'account_mismatch', connectionId: 'c2' }, 'c1')).toBeNull()
    expect(reconnectReturnFor({ result: 'error', platform: 'shopify', code: 'access_denied' }, 'c1')).not.toBeNull()
    expect(reconnectReturnFor(null, 'c1')).toBeNull()
  })

  it('formats durations', () => {
    expect(formatDuration(30)).toBe('30 s')
    expect(formatDuration(600)).toBe('10 min')
    expect(formatDuration(5 * 3600)).toBe('5 h')
    expect(formatDuration(5 * 86400)).toBe('5 days')
  })

  it('only failed pull and push runs can be run again', () => {
    const run = (kind: SyncRun['kind'], status: SyncRun['status']) => ({ kind, status })
    expect(replayStream('catalog_push')).toBe('catalog')
    expect(replayStream('webhook')).toBeNull()
    expect(canReplay(run('orders_pull', 'failed'))).toBe(true)
    expect(canReplay(run('orders_pull', 'succeeded'))).toBe(false)
    expect(canReplay(run('webhook', 'failed'))).toBe(false)
    expect(canReplay(run('payouts_pull', 'rate_limited'))).toBe(true)
  })
})

describe('access and problems', () => {
  it('reads permissions like the API', () => {
    expect(hasPermission(['*'], 'connect.manage')).toBe(true)
    expect(hasPermission(['connect.read'], 'connect.manage')).toBe(false)
    expect(hasPermission(['*.read'], 'connect.read')).toBe(true)
    expect(hasPermission(['connect.*'], 'connect.manage')).toBe(true)
  })

  it('turns consent return codes and problems into sentences', () => {
    expect(problemMessage('access_denied')).toBe('You chose not to allow access, so nothing was connected.')
    expect(problemMessage('weird_code')).toBe('The connection did not complete (weird_code). Start again.')
    expect(problemMessage(new ProblemError({ status: 403, title: 'Forbidden', type: 'x', code: 'forbidden' }))).toMatch(/Your role cannot do this/)
  })

  // BUG-0651: the name is "Owletly" in running text (D-1081); account_already_connected still said "an owletly workspace".
  it('writes the name as the founders decided in every problem sentence', () => {
    expect(problemMessage('account_already_connected')).toBe('That account is already connected to an Owletly workspace. Disconnect it there first.')
    for (const [code, text] of Object.entries(PROBLEM_TEXT)) expect(text, code).not.toMatch(/(^|[^@.\w/-])owletly(?![.\w@-])/)
  })

  it('puts the API’s shop answer under the field', () => {
    const unsafe = new ProblemError({ status: 422, title: 'x', type: 'x', code: 'unsafe_url', detail: 'URLs with credentials are not accepted' })
    expect(shopApiError(unsafe)).toBe('Owletly cannot use that address (URLs with credentials are not accepted). Use your shop’s public https address.')
    const field = new ProblemError({ status: 400, title: 'x', type: 'x', code: 'validation_failed', errors: [{ field: 'shop_domain', code: 'invalid', message: 'your-shop.myshopify.com' }] })
    expect(shopApiError(field)).toBe('That address is not valid here. For example: your-shop.myshopify.com')
    expect(shopApiError(new ProblemError({ status: 503, title: 'x', type: 'x', code: 'platform_disabled' }))).toBeUndefined()
  })
})

describe('consent round trip', () => {
  it('strips only the round trip’s parameters', () => {
    expect(stripReturn('?connect=connected&platform=daraz&connection=c1&tab=x')).toBe('?tab=x')
    expect(stripReturn('?meta=whatsapp&state=s&code=c&waba_id=1&phone_number_id=2&business_id=3')).toBe('')
  })

  it('accepts only http(s) consent pages', () => {
    expect(safeConsentUrl('http://localhost:5173/public/v1/connect/simulator/consent?state=x')).toMatch(/^http:/)
    expect(safeConsentUrl('javascript:alert(1)')).toBeNull()
    expect(safeConsentUrl(undefined)).toBeNull()
  })

  it('reads Embedded Signup messages from Meta only', () => {
    const data = JSON.stringify({ type: 'WA_EMBEDDED_SIGNUP', event: 'FINISH', data: { waba_id: 'w', phone_number_id: 'p', business_id: 'b' } })
    expect(parseSignupMessage({ origin: 'https://www.facebook.com', data })).toEqual({ event: 'FINISH', waba_id: 'w', phone_number_id: 'p', business_id: 'b' })
    expect(parseSignupMessage({ origin: 'https://evil.example', data })).toBeNull()
    expect(parseSignupMessage({ origin: 'https://www.facebook.com', data: { type: 'WA_EMBEDDED_SIGNUP', event: 'CANCEL', data: { current_step: 'PHONE' } } })).toEqual({ event: 'CANCEL', current_step: 'PHONE' })
    expect(parseSignupMessage({ origin: 'https://www.facebook.com', data: 'not json' })).toBeNull()
  })

  it('checks the WhatsApp PIN', () => {
    expect(pinError('')).toMatch(/Enter the 6-digit PIN/)
    expect(pinError('12345')).toBe('The PIN is exactly 6 digits.')
    expect(pinError('123456')).toBeNull()
  })
})

describe('platform settings', () => {
  const spec = { key: 'marketplace_ids', label: 'Marketplaces', pattern: '^[A-Z0-9]{10,14}$', list: true }
  it('validates enum, pattern and lists like the API', () => {
    expect(settingError(spec, 'ATVPDKIKX0DER, A1F83G8C2ARO7P')).toBeNull()
    expect(settingError(spec, 'ATVPDKIKX0DER, nope')).toBe('“nope” is not a valid value.')
    expect(settingError({ key: 'country', label: 'Country', enum: ['BD', 'PK'] }, 'IN')).toBe('Choose one of BD, PK.')
    expect(settingError(spec, '')).toBeNull()
  })
  it('sends only what the owner filled in', () => {
    expect(platformSettings([spec, { key: 'region', label: 'Region' }], { marketplace_ids: ' A, B ', region: '' })).toEqual({ marketplace_ids: 'A,B' })
    expect(platformSettings([spec], {})).toBeUndefined()
  })
  it('builds the settings PATCH from what changed, with the version', () => {
    const c = conn({ settings: { ...conn().settings, platform: { country: 'BD' } } })
    const base = {
      version: 3,
      display_name: c.display_name,
      catalog_source: 'owletly' as const,
      create_missing_products: false,
      sync: { ...c.settings.sync },
      default_buffer: '0',
      auto_pause: 'default' as const,
      warehouse_id: '',
      location_map: {} as Record<string, string>,
      default_location_id: '',
      auto_courier_booking: false,
      withhold: 'default' as const,
      auto_order_suppliers: [] as string[],
      platform: { country: 'BD' },
    }
    expect(settingsPatch(c, base, [{ key: 'country' }])).toEqual({ version: 3 })
    expect(settingsPatch(c, { ...base, default_buffer: '2', auto_pause: 'off', sync: { ...base.sync, payouts: false }, platform: { country: '' } }, [{ key: 'country' }])).toEqual({
      version: 3,
      default_buffer: 2,
      auto_pause_on_oversell: false,
      sync: { ...base.sync, payouts: false },
      platform: { country: '' },
    })
    expect(settingsPatch(conn({ settings: { ...c.settings, auto_pause_on_oversell: true, warehouse_id: 'w1' } }), { ...base, auto_pause: 'default', warehouse_id: '' })).toMatchObject({
      clear_auto_pause_on_oversell: true,
      clear_warehouse: true,
    })
    expect(settingsPatch(c, { ...base, location_map: { ' loc-1 ': 'w1', '': 'w2', 'loc-2': '' } })).toMatchObject({ location_map: { 'loc-1': 'w1' } })
    // the same mapping in another key order is not a change; emptying it sends {} (the API replaces the whole map)
    const mapped = conn({ settings: { ...c.settings, location_map: { a: 'w1', b: 'w2' } } })
    expect(settingsPatch(mapped, { ...base, version: mapped.version, location_map: { b: 'w2', a: 'w1' } }, [{ key: 'country' }])).not.toHaveProperty('location_map')
    expect(settingsPatch(mapped, { ...base, location_map: {} })).toMatchObject({ location_map: {} })
  })

  it('sends the Phase 2 connection settings only when they change (courier booking, last units, unmapped locations, trusted suppliers)', () => {
    const c = conn()
    const base = {
      version: 3,
      display_name: c.display_name,
      catalog_source: 'owletly' as const,
      create_missing_products: false,
      sync: { ...c.settings.sync },
      default_buffer: '0',
      auto_pause: 'default' as const,
      warehouse_id: '',
      location_map: {} as Record<string, string>,
      default_location_id: '',
      auto_courier_booking: false,
      withhold: 'default' as const,
      auto_order_suppliers: [] as string[],
      platform: {},
    }
    expect(settingsPatch(c, { ...base, auto_courier_booking: true, withhold: 'on', default_location_id: 'loc-9', auto_order_suppliers: [' Shenzhen Co ', 'Shenzhen Co', ''] })).toEqual({
      version: 3,
      auto_courier_booking: true,
      withhold_safety_buffer: true,
      default_location_id: 'loc-9',
      auto_order_suppliers: ['Shenzhen Co'],
    })
    const set = conn({ settings: { ...c.settings, withhold_safety_buffer: false, default_location_id: 'loc-9', auto_order_suppliers: ['A'] } })
    expect(settingsPatch(set, { ...base, withhold: 'default', default_location_id: '', auto_order_suppliers: [] })).toEqual({
      version: set.version,
      clear_withhold_safety_buffer: true,
      default_location_id: '',
      auto_order_suppliers: [],
    })
  })

  it('maps channel locations honestly: primary by default, only mapped ones once any is mapped', () => {
    expect(cleanLocationMap({ ' x ': 'w', y: '' })).toEqual({ x: 'w' })
    expect(sameMap({ a: '1', b: '2' }, { b: '2', a: '1' })).toBe(true)
    expect(sameMap({ a: '1' }, { a: '2' })).toBe(false)
    expect(sameMap({ a: '1' }, { a: '1', b: '2' })).toBe(false)
    const main = { external_id: 'L1', primary: true, active: true }
    const pickup = { external_id: 'L2', primary: false, active: true }
    expect(locationNote(main, {}, 'every warehouse', 'Shopify')).toBe('Owletly sets its stock from every warehouse while no location is mapped.')
    expect(locationNote(pickup, {}, 'every warehouse', 'Shopify')).toBe('Owletly leaves its stock as it is on Shopify.')
    expect(locationNote(pickup, { L2: 'w1' }, 'every warehouse', 'Shopify')).toBe('Owletly sets its stock from this warehouse.')
    expect(locationNote(main, { L2: 'w1' }, 'every warehouse', 'Shopify')).toBe('Owletly leaves its stock as it is on Shopify.')
    expect(locationNote({ ...pickup, active: false }, { L2: 'w1' }, 'x', 'Shopify')).toMatch(/inactive on Shopify/)
  })
})

const link = (over: Partial<Link> = {}): Link => ({
  id: 'l1',
  connection_id: 'c1',
  external_listing_id: 'x',
  external_variant_id: 'v1',
  external_title: 'Lawn Three-Piece (Mint)',
  status: 'linked',
  paused: false,
  push_dirty: false,
  push_failures: 0,
  channel_held: false,
  issues: [],
  created_at: '',
  updated_at: '',
  product_id: 'p1',
  ...over,
})

describe('listings, alerts, orders, money', () => {
  it('flags what needs the owner', () => {
    expect(needsAttention(link())).toBe(false)
    expect(needsAttention(link({ status: 'proposed' }))).toBe(true)
    expect(needsAttention(link({ paused: true }))).toBe(true)
    expect(needsAttention(link({ issues: [{ code: 'x', severity: 'disapproved', message: 'm' }] }))).toBe(true)
    expect(needsAttention(link({ issues: [{ code: 'x', severity: 'warning', message: 'm' }] }))).toBe(false)
  })

  it('explains the stock rule', () => {
    expect(stockRule(link(), 0)).toBe('All available stock')
    expect(stockRule(link({ buffer_qty: '2', max_qty: '10' }), 0)).toBe('Available minus 2 held back, at most 10')
    expect(stockRule(link(), 3)).toBe('Available minus 3 held back')
    expect(stockRule(link({ channel_held: true }), 0)).toMatch(/never pushes/)
    expect(stockRule(link({ paused: true }), 0)).toBe('Paused: shows 0')
  })

  it('shows a connection its own alerts, its listings’ and oversells of what it sells', () => {
    const a = (over: Partial<Alert>): Alert => ({ id: 'a', product_id: 'p9', source: 'push', detail: '', links_paused: 1, status: 'open', created_at: '', ...over })
    const alerts = [a({ id: '1', connection_id: 'c1' }), a({ id: '2', link_id: 'l1' }), a({ id: '3', source: 'import', product_id: 'p1', connection_id: 'c2' }), a({ id: '4', connection_id: 'c2' })]
    expect(alertsFor(alerts, 'c1', [link()]).map((x) => x.id)).toEqual(['1', '2', '3'])
  })

  it('says why an order was not imported', () => {
    expect(skipText('history_closed')).toMatch(/Already finished before you connected/)
    expect(skipText('history_too_old')).toMatch(/more than 30 days/)
    expect(skipText('test_order')).toMatch(/A test order .*no stock or money moved/)
    expect(skipText({ skip_reason: undefined, external_status: 'cancelled' })).toMatch(/Cancelled on the channel before Owletly saw it/)
    expect(skipText({ skip_reason: '', external_status: 'paid' })).toBe('Not imported.')
    expect(skipText('weird_reason')).toBe('Not imported (weird_reason).')
    expect(importErrorText('unlinked_listing: listings not linked')).toMatch(/Link them under Listings/)
    expect(importErrorText('invalid_tax: the channel charged tax on an order without amounts')).toMatch(/does not add up.*without amounts/)
    // BUG-0704: an unpaid Daraz COD order is collected by Daraz, never "collected" already and never by the courier
    expect(paymentText({ platform_collected: true, payment_method: 'daraz_cod', payment_status: 'cod' }, 'daraz')).toBe('Daraz collects cash on delivery')
    expect(paymentText({ platform_collected: true, payment_method: 'cod', payment_status: 'pending' }, 'daraz')).toBe('Daraz collects cash on delivery')
    expect(paymentText({ platform_collected: true, payment_method: 'cod', payment_status: 'paid' }, 'daraz')).toBe('Daraz collected it (cod)')
    expect(paymentText({ platform_collected: true, payment_method: 'shopify_payments', payment_status: 'paid' }, 'shopify')).toBe('Shopify collected it (shopify payments)')
    expect(paymentText({ platform_collected: false, payment_method: 'cod', payment_status: 'cod' }, 'woocommerce')).toMatch(/your courier collects/)
  })

  it('says who dismissed an import and why', () => {
    expect(skipText({ skip_reason: 'dismissed', dismissed_by: 'user:u1 (Nusrat Jahan)', dismissed_reason: 'A test order.' })).toBe('Dismissed by Nusrat Jahan: “A test order.”')
    expect(skipText({ skip_reason: 'dismissed', dismissed_by: 'user:u1', dismissed_reason: ' ' })).toBe('Dismissed, so Owletly does not import it.')
    expect(dismissedBy('platform_admin:op1 (Rafi Ops)')).toBe('the Owletly team')
    expect(dismissedBy('api_key:k1 (Zapier)')).toBe('the API key “Zapier”')
    expect(dismissedBy('system:retry')).toBeUndefined()
    expect(dismissedBy(undefined)).toBeUndefined()
    expect(dismissReasonError('  ')).toMatch(/Say why/)
    expect(dismissReasonError('ok')).toMatch(/Say why/)
    expect(dismissReasonError('A test order')).toBeNull()
    expect(dismissReasonError('x'.repeat(301))).toMatch(/At most 300/)
    expect(dismissReasonError('ব'.repeat(300))).toBeNull()
    expect(reasonPresets('Daraz')).toContain('Cancelled on Daraz')
  })

  it('offers ready to ship only until the channel answers, and only while the order is open on the channel', () => {
    const o = { fulfilled_by_channel: true, state: 'imported' as const, order_id: 'o1', external_status: 'paid' }
    expect(canAskReady(o)).toBe(true)
    expect(canAskReady({ ...o, external_status: 'processing' })).toBe(true)
    expect(canAskReady({ ...o, external_status: 'pending' })).toBe(true)
    // nothing left to pack: shipped, delivered or closed on the channel (2026-12-05: returned Daraz orders offered it)
    for (const st of ['shipped', 'delivered', 'cancelled', 'returned', 'refunded']) expect(canAskReady({ ...o, external_status: st })).toBe(false)
    expect(canAskReady({ ...o, rts_at: '2026-12-05T00:00:00Z' })).toBe(false)
    expect(canAskReady({ ...o, channel_tracking: 'DEX1' })).toBe(false)
    expect(canAskReady({ ...o, state: 'failed' })).toBe(false)
    expect(canAskReady({ ...o, order_id: undefined })).toBe(false)
    expect(canAskReady({ ...o, fulfilled_by_channel: false })).toBe(false)
  })

  it('remembers a queued ready-to-ship for a while, across this tab', () => {
    resetRtsQueueForTests()
    const t0 = Date.UTC(2026, 11, 5, 3, 0)
    markRtsQueued('o1', t0)
    expect(rtsQueuedAt('o1', t0 + 60_000)).toBe(t0)
    expect(rtsQueuedAt('o1', t0 + QUEUE_TTL_MS + 1)).toBeNull()
    expect(rtsQueuedAt('o2', t0)).toBeNull()
    expect(JSON.parse(window.sessionStorage.getItem('owletly.connect.rts-queued') ?? '{}')).toEqual({ o1: t0 })
    clearRtsQueued('o1')
    expect(rtsQueuedAt('o1', t0)).toBeNull()
    expect(rtsDone({ rts_at: 'x' })).toBe(true)
    expect(rtsDone({ channel_tracking: 'T' })).toBe(true)
    expect(rtsDone({})).toBe(false)
    expect(rtsDone(undefined)).toBe(false)
  })

  it('says when tracking is still owed to the channel (retried by the tick), and only for merchant-shipped orders', () => {
    const o: Parameters<typeof trackingOwed>[0] = { fulfilled_by_channel: false, fulfillment_due_at: '2026-12-05T03:00:00Z', fulfillment_retry_at: '2026-12-05T03:00:00Z' }
    expect(trackingOwed(o)).toEqual({ error: '', retrying: true })
    expect(trackingOwed({ ...o, fulfillment_error: ' channel_unavailable: timeout ' })).toEqual({ error: 'channel_unavailable: timeout', retrying: true })
    // refused by the channel: no retry time (setFulfillmentRetry nil), it waits for a new tracking number or Sync now
    expect(trackingOwed({ ...o, fulfillment_retry_at: undefined, fulfillment_error: 'invalid_tracking: unknown carrier' })).toEqual({ error: 'invalid_tracking: unknown carrier', retrying: false })
    expect(trackingOwed({ ...o, fulfillment_pushed_at: '2026-12-05T03:01:00Z' })).toBeNull()
    expect(trackingOwed({ ...o, fulfillment_due_at: undefined })).toBeNull()
    expect(trackingOwed({ ...o, fulfilled_by_channel: true })).toBeNull()
  })

  it('reads the server’s own ready-to-ship state first, and this tab’s marker only between a 202 and the next read', () => {
    const asked = '2026-12-05T03:00:00Z'
    const t0 = Date.parse(asked)
    // the server keeps the queued request: waiting on every device, whatever this tab remembers
    expect(rtsState({ rts_requested_at: asked }, null)).toEqual({ kind: 'waiting', since: t0, server: true })
    expect(rtsState({ rts_requested_at: asked }, t0 + 5_000)).toEqual({ kind: 'waiting', since: t0, server: true })
    // no server state yet (the list read before the 202): this tab's marker
    expect(rtsState({}, t0 + 5_000)).toEqual({ kind: 'waiting', since: t0 + 5_000, server: false })
    expect(rtsState(undefined, t0)).toEqual({ kind: 'waiting', since: t0, server: false })
    // the channel refused it, or owletly gave up asking: ask again (beats a stale marker)
    expect(rtsState({ rts_error: 'not ready to ship: daraz_order_packed: package already packed' }, t0)).toEqual({
      kind: 'failed',
      error: 'daraz_order_packed: package already packed',
      gaveUp: false,
    })
    expect(rtsState({ rts_error: 'gave up after retries: channel_unavailable: Daraz did not answer' }, null)).toEqual({
      kind: 'failed',
      error: 'channel_unavailable: Daraz did not answer',
      gaveUp: true,
    })
    expect(rtsState({ rts_error: 'daraz: package already packed' }, null)).toEqual({ kind: 'failed', error: 'daraz: package already packed', gaveUp: false })
    expect(rtsState({ rts_error: '  ' }, null)).toEqual({ kind: 'none' })
    // the channel answered: done, whatever else is set
    expect(rtsState({ rts_at: asked, rts_requested_at: asked, rts_error: 'x' }, t0)).toEqual({ kind: 'done' })
    expect(rtsState({ channel_tracking: 'DZ1' }, null)).toEqual({ kind: 'done' })
    expect(rtsState({ rts_requested_at: 'not a time' }, null)).toEqual({ kind: 'none' })
    expect(rtsState({ rts_requested_at: undefined, rts_error: undefined }, null)).toEqual({ kind: 'none' })
  })

  it('a request the server queued is waiting, not refused, although its rts_error says why it waits (connect setRTSQueued)', () => {
    const asked = '2026-12-05T03:00:00Z'
    // exactly what ReadyToShip's 202 and the retry job write: rts_requested_at AND rts_error "waiting for <channel>: …"
    expect(rtsState({ rts_requested_at: asked, rts_error: 'waiting for Daraz: channel_unavailable: the channel did not answer' }, null)).toEqual({
      kind: 'waiting',
      since: Date.parse(asked),
      server: true,
      reason: 'channel_unavailable: the channel did not answer',
    })
    expect(rtsState({ rts_requested_at: asked, rts_error: 'waiting for the channel: rate_limited: slow down' }, null)).toMatchObject({ kind: 'waiting', reason: 'rate_limited: slow down' })
    expect(rtsFailedText({ error: 'daraz_order_packed: package already packed', gaveUp: false }, 'Daraz')).toBe('Daraz did not take “ready to ship”: daraz_order_packed: package already packed')
    expect(rtsFailedText({ error: 'channel_unavailable: timeout', gaveUp: true }, 'Daraz')).toBe('Daraz did not answer, so Owletly stopped asking: channel_unavailable: timeout. Ask again.')
  })

  it('reads a failed run’s item errors in words', () => {
    const run = { detail: { item_errors: [{ ref: '#DA-1001', code: 'unlinked_listing', message: 'listings not linked to Owletly products: v1' }, { code: 'rate_limited' }, null, { ref: 'x' }] } }
    expect(itemErrors(run as never)).toHaveLength(2)
    expect(itemErrorText(itemErrors(run as never)[0]!)).toMatch(/Link them under Listings/)
    expect(itemErrorText({ code: 'reconnect_required' })).toMatch(/Reconnect it/)
    expect(itemErrorText({ code: 'weird_thing', message: 'the channel said no' })).toBe('The channel said no')
    expect(itemErrorText({ code: 'weird_thing' })).toBe('weird thing')
    expect(itemErrors({ detail: undefined })).toEqual([])
    expect(itemErrors({ detail: { item_errors: 'x' } as never })).toEqual([])
  })

  it('parses amounts typed in the major unit', () => {
    expect(parseMajor('1,234.5')).toBe(123450)
    expect(parseMajor('৳ 120')).toBe(12000)
    expect(parseMajor('')).toBe(0)
    expect(parseMajor('12.345')).toBeNull()
    expect(parseMajor('abc')).toBeNull()
  })

  it('says how the clearing view counts each order and matches it to the balance', () => {
    expect(clearingBasis({ per_order: true, books_available: true }, 'Shopify')).toMatch(/total less the fee Shopify kept and anything Shopify took off it.*payouts list the orders they pay/)
    expect(clearingBasis({ per_order: false, books_available: true }, 'Daraz')).toMatch(/do not list their orders, so the balance is matched to the newest orders first/)
    expect(clearingBasis({ per_order: false, books_available: false }, 'Whop')).toMatch(/Every order not paid out yet is counted as owed/)
    expect(clearingBasis({ books_available: true }, 'Daraz')).toMatch(/newest orders first/)
  })

  it('explains a balance that is not the books balance: another currency, or books not answering', () => {
    // a USD Whop shop in a BDT workspace (2026-12-05 review): books keeps BDT, the view is the orders' USD
    expect(ledgerNote({ books_available: false, currency: 'USD', ledger_balance_minor: 1_234_500, ledger_currency: 'BDT' })).toEqual({ kind: 'currency', ledgerCurrency: 'BDT', ledgerMinor: 1_234_500 })
    expect(ledgerNote({ books_available: false, currency: 'BDT', ledger_balance_minor: 0 })).toEqual({ kind: 'unavailable' })
    expect(ledgerNote({ books_available: false, currency: 'BDT', ledger_currency: 'bdt' })).toEqual({ kind: 'unavailable' })
    expect(ledgerNote({ books_available: true, currency: 'BDT', ledger_balance_minor: 500, ledger_currency: 'BDT' })).toBeNull()
  })

  it('names marketplace-facilitator tax only on Amazon', () => {
    expect(remittedTaxNote('amazon')).toMatch(/Amazon collects and pays the sales tax.*not in these totals or your tax/)
    for (const p of ['daraz', 'shopify', 'woocommerce', 'whop']) expect(remittedTaxNote(p)).toBeNull()
  })

  it('on the Orders tab, points at each order’s own remitted tax instead of the order page', () => {
    const orders = remittedTaxNote('amazon', 'orders')
    expect(orders).toMatch(/shown under each order’s total: Amazon collects and pays it, so it is not in these totals or your tax/)
    expect(orders).not.toMatch(/order’s page/)
    // the Money tab keeps its wording (its totals are the clearing account's, not per order)
    expect(remittedTaxNote('amazon', 'money')).toBe(remittedTaxNote('amazon'))
    for (const p of ['daraz', 'shopify', 'woocommerce', 'whop']) expect(remittedTaxNote(p, 'orders')).toBeNull()
  })

  it('names what the channel’s orders need from the health’s exact counts', () => {
    expect(orderAttention({}, 'Shopify')).toEqual([])
    expect(orderAttention({ failed_imports: 0, fulfillments_due: 0, fulfillment_errors: 0, rts_pending: 0 }, 'Shopify')).toEqual([])
    expect(orderAttention({ failed_imports: 3, fulfillments_due: 2, fulfillment_errors: 1, rts_pending: 1 }, 'Daraz')).toEqual([
      { key: 'failed', tone: 'down', text: '3 orders from Daraz not imported yet: each says why.' },
      { key: 'tracking', text: 'Tracking of 2 shipments not sent to Daraz yet (1 with a problem, said on the order).' },
      { key: 'rts', text: '1 parcel is waiting for Daraz to confirm “ready to ship”.' },
    ])
    expect(orderAttention({ fulfillments_due: 1 }, 'Shopify')[0]?.text).toBe('Tracking of 1 shipment not sent to Shopify yet.')
  })

  it('says a cancelled disconnect erasure erased nothing, and shows a failure as an error', () => {
    expect(privacyNote({ status: 'cancelled', kind: 'disconnect_erasure', error: 'cancelled: the account was connected again before the erasure ran' }, 'Daraz')).toEqual({
      text: 'Not run: you connected this Daraz account again before it ran, so nothing was erased.',
      tone: 'muted',
    })
    expect(privacyNote({ status: 'failed', kind: 'customer_redact', error: ' crm unavailable ' }, 'Shopify')).toEqual({ text: 'crm unavailable', tone: 'down' })
    expect(privacyNote({ status: 'completed', kind: 'customer_redact' }, 'Shopify')).toBeNull()
  })

  it('cancels supplier orders only before they are placed', () => {
    expect(canCancelSourcing('draft')).toBe(true)
    expect(canCancelSourcing('confirmed')).toBe(true)
    expect(canCancelSourcing('placed')).toBe(false)
  })

  it('picks link targets and publish targets', () => {
    const p = { parent_id: null, variant_count: 3, archived_at: null, type: 'stockable' as const }
    expect(pickable(p, 'publish')).toBe(true)
    expect(pickable(p, 'link')).toBe(false)
    expect(pickable({ ...p, parent_id: 't', variant_count: 0 }, 'link')).toBe(true)
    expect(pickable({ ...p, type: 'service' as never }, 'publish')).toBe(false)
  })
})

describe('detail page', () => {
  it('shows tabs by capability and role', () => {
    expect(tabsFor(conn(), undefined, true)).toEqual(['overview', 'listings', 'orders', 'alerts', 'money', 'runs', 'privacy', 'settings'])
    expect(tabsFor(conn(), undefined, false)).not.toContain('privacy')
    expect(tabsFor(conn({ platform: 'aliexpress', capabilities: ['sourcing'] }), undefined, true)).toEqual(['overview', 'sourcing', 'runs', 'privacy', 'settings'])
    expect(tabsFor(conn({ capabilities: ['catalog.write', 'inventory.write'] }), { collects_payment: false }, true)).not.toContain('money')
  })

  it('names who connected it', () => {
    expect(actorName('user:01a2 (Nusrat Jahan)')).toBe('Nusrat Jahan')
    expect(actorName('user:01a2')).toBeUndefined()
    expect(actorName('seed')).toBe('seed')
  })

  it('says exactly what a disconnect removes and keeps', () => {
    const fx = disconnectEffects(conn())
    expect(fx.removed.join(' ')).toMatch(/revoked where Shopify allows it/)
    expect(fx.removed.join(' ')).toMatch(/erased from your CRM/)
    expect(fx.kept.join(' ')).toMatch(/Every imported order/)
    expect(fx.kept.join(' ')).toMatch(/books entry/)
    expect(disconnectEffects(conn({ credential_kind: 'api_key', platform: 'whop' })).removed[0]).toMatch(/delete the key itself in Whop/)
  })

  it('reads the simulator’s answer', () => {
    expect(simRef({ order: { number: '#WO-1' } })).toBe('#WO-1')
    expect(simRef({ payout: { external_id: 'P-1' } })).toBe('P-1')
    expect(simRef({})).toBe('')
  })
})

describe('Meta assets', () => {
  const asset = (over: Partial<MetaAsset> = {}): MetaAsset => ({
    id: 'a1',
    login_id: 'l1',
    channel: 'messenger',
    account_id: '100',
    name: 'Dhaka Threads',
    status: 'active',
    token_hint: '••••abcd',
    token_valid: true,
    subscribed_fields: ['messages'],
    subscription_state: 'subscribed',
    registration_state: 'not_applicable',
    reauth_required: false,
    ...over,
  })
  it('explains what needs attention', () => {
    expect(attentionText(asset())).toBeNull()
    expect(attentionText(asset({ token_valid: false }))).toMatch(/Connect again/)
    expect(attentionText(asset({ subscription_state: 'failed' }))).toMatch(/Re-subscribe/)
    expect(attentionText(asset({ channel: 'whatsapp', registration_state: 'expired' }))).toMatch(/14 days/)
    expect(attentionText(asset({ channel: 'whatsapp', registration_state: 'pending', register_by: '2026-12-05T00:00:00Z' }), new Date('2026-12-04T12:00:00Z'))).toMatch(/must finish by/)
  })
  it('says a page takes its Instagram account along, and what stays', () => {
    const fx = metaDisconnectEffects(asset(), '@dhaka')
    expect(fx.removed).toContain('The Instagram account @dhaka disconnects with its page')
    expect(fx.kept[0]).toBe('Every conversation, message, contact and order')
    expect(metaDisconnectEffects(asset({ channel: 'whatsapp' })).removed.join(' ')).toMatch(/sealed PIN/)
  })
})
