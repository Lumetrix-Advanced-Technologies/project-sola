import { describe, expect, it, vi } from 'vitest'
import { createClient } from '@owletly/sdk'
import { LOOKUP_MAX_PAGES, fetchTenantLookup } from './tenants'

const tenant = (i: number) => ({ id: `t-${i}`, slug: `shop-${i}`, name: `Shop ${i}` })

/** A fake owletly-core answering GET /ops/v1/tenants a page at a time (keyset cursor = the next index). */
function pagedCore(total: number) {
  const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input))
    const limit = Number(url.searchParams.get('limit'))
    const from = Number(url.searchParams.get('cursor') ?? 0)
    const data = Array.from({ length: Math.max(0, Math.min(limit, total - from)) }, (_, k) => tenant(from + k))
    const next = from + data.length < total ? String(from + data.length) : null
    return new Response(JSON.stringify({ data, next_cursor: next }), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetchFn, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

// Review 2 gap: the lookup read only the first 200 workspaces, so beyond that ids showed as short ids and pickers
// could not offer the workspace.
describe('the tenant lookup', () => {
  it('reads every workspace, a page of 200 at a time, so the 201st has its name', async () => {
    const core = pagedCore(450)
    const all = await fetchTenantLookup(core.client)
    expect(all.data).toHaveLength(450)
    expect(all.data[449]).toMatchObject({ id: 't-449', name: 'Shop 449' })
    expect(all.next_cursor).toBeNull()
    expect(core.fetchFn).toHaveBeenCalledTimes(3)
    expect(String(core.fetchFn.mock.calls[1]![0])).toContain('cursor=200')
  })

  it('stops at a bound and says there are more', async () => {
    const core = pagedCore(200 * LOOKUP_MAX_PAGES + 5)
    const all = await fetchTenantLookup(core.client)
    expect(all.data).toHaveLength(200 * LOOKUP_MAX_PAGES)
    expect(all.next_cursor).not.toBeNull()
    expect(core.fetchFn).toHaveBeenCalledTimes(LOOKUP_MAX_PAGES)
  })
})
