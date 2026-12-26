import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { readOnlyWrite } from './capture'
import { CONSOLE_CHOICES, QUOTE_BUDGET_MAX, QUOTE_BUDGET_SETTING, setQuoteBudget } from './quotes.ts'

const ROOT = join(import.meta.dirname, '../../../..')
const read = (p: string) => readFileSync(join(ROOT, p), 'utf8')

// The quote screens are found by their controls: when the console renames one, the recorder would quietly record
// nothing for it, so these checks fail first.
describe('the console screens the recorder asks quotes on', () => {
  const routes = read('apps/console/src/modules/billing/routes.tsx')
  const products = read('apps/console/src/modules/billing/pages/Products.tsx')
  const modules = read('apps/console/src/modules/billing/pages/Modules.tsx')

  it('are routes of the console', () => {
    for (const s of CONSOLE_CHOICES) expect(routes, s.path).toContain(`path: '${s.path.slice(1)}'`)
  })

  it('still have the controls the recorder picks', () => {
    expect(products).toContain('name="interval"')
    expect(products).toContain('name={`${product.code}-tier`}')
    expect(products).toContain('aria-label="One seat more"')
    expect(modules).toContain('aria-label="Billing period"')
    expect(modules).toContain('aria-pressed={picked}')
    expect(read('packages/ui/src/components/form.tsx')).toContain('role="switch"')
  })

  it('quote through a request the walk lets through', () => {
    expect(read('packages/sdk/src/modules/billing.ts')).toContain('c.post<{ quote: Quote; preview: ModuleChange }>(`${API}/quote`')
    expect(readOnlyWrite('POST', '/v1/billing/quote')).toBe(true)
  })
})

describe('the checkout form the recorder asks quotes on', () => {
  // the form and its pieces (the line rows with the quantity buttons, the payment choices)
  const form = read('apps/checkout/src/checkout/CheckoutForm.tsx') + read('apps/checkout/src/checkout/CheckoutParts.tsx')

  it('still has the district picker, the payment choices and the quantity buttons', () => {
    expect(form).toContain('name="district"')
    expect(form).toContain('name="payment"')
    expect(form).toContain('name="addressMode"')
    expect(form).toMatch(/role="group" aria-label=\{name\}/)
    expect(readOnlyWrite('POST', '/public/v1/checkout/links/demo-link-1/quote')).toBe(true)
  })
})

describe('the checkout quote budget the recorder raises (setQuoteBudget)', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('is still core’s setting, with the same ceiling', () => {
    const settings = read('services/core/internal/modules/checkout/settings.go')
    const field = new RegExp(`QuoteRequestsPerHour\\s+int\\s+\`json:"${QUOTE_BUDGET_SETTING}"[^\`]*\``).exec(settings)?.[0]
    expect(field).toBeDefined()
    expect(field).toContain(`min:"1" max:"${QUOTE_BUDGET_MAX}"`)
    // the demo payment link alone takes more than the default: every district with every payment method
    expect(Number(/default:"(\d+)"/.exec(field ?? '')?.[1])).toBeLessThan(64 * 2)
  })

  it('patches the shop’s checkout settings as the operator, and puts the default back', async () => {
    const calls: { url: string; init: RequestInit }[] = []
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      calls.push({ url, init })
      return new Response('{}', { status: 200 })
    })
    await setQuoteBudget('http://127.0.0.1:8099', 'op-token', 'tenant 1', QUOTE_BUDGET_MAX)
    await setQuoteBudget('http://127.0.0.1:8099', 'op-token', 'tenant 1', null)
    expect(calls.map((c) => [c.url, c.init.method])).toEqual([
      ['http://127.0.0.1:8099/ops/v1/modules/checkout/settings?tenant_id=tenant%201', 'PATCH'],
      ['http://127.0.0.1:8099/ops/v1/modules/checkout/settings?tenant_id=tenant%201', 'PATCH'],
    ])
    expect(JSON.parse(String(calls[0]!.init.body)).values).toEqual({ quote_requests_per_hour: 10_000 })
    expect(JSON.parse(String(calls[1]!.init.body)).values).toEqual({ quote_requests_per_hour: null })
    expect((calls[0]!.init.headers as Record<string, string>).Authorization).toBe('Bearer op-token')
  })

  it('says so when core refuses', async () => {
    vi.stubGlobal('fetch', async () => new Response('{"code":"forbidden"}', { status: 403 }))
    await expect(setQuoteBudget('http://127.0.0.1:8099', 't', 'x', 5)).rejects.toThrow(/HTTP 403/)
  })
})
