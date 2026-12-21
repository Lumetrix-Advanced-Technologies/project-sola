import { StrictMode, useState, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import { AccessReasonProvider } from './access'
import type { OrderLinkFilter } from './connectReads'
import { useConnectionDetail, useOrderLinks, useTenantMeta } from '../pages/connect/data'

/**
 * One operator action is one audited read (ops.tenant_data.viewed), in dev too: under StrictMode (main.tsx) React
 * mounts, unmounts and mounts again, and an audited read that handed React Query its AbortSignal was cancelled and sent
 * a second time (owletly-core had already served and audited the first). lib/audited.ts; audited.scan.test.ts checks
 * that every read sending the access reason goes through it.
 */

const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const C1 = '01a23fed-02fc-7e14-b9c1-4881987715f7'
const REASON = 'INC-0042 connect drill'

function fakeApi() {
  const reads: string[] = []
  const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url)
    reads.push(url.pathname + url.search)
    if (url.pathname.endsWith('/order-links')) return json({ data: [], next_cursor: url.searchParams.get('cursor') ? null : 'page-2' })
    return json({})
  })
  return { reads, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderStrict(ui: ReactNode) {
  const api = fakeApi()
  render(
    <StrictMode>
      <OwletlyProvider client={api.client}>
        <AccessReasonProvider>{ui}</AccessReasonProvider>
      </OwletlyProvider>
    </StrictMode>,
  )
  return api
}

/** Lets a late duplicate (a remount's second fetch) reach the fake API before counting. */
const settle = () => new Promise((r) => setTimeout(r, 30))
const count = (reads: string[], path: RegExp) => reads.filter((r) => path.test(r)).length

function OrderLinks() {
  const [status, setStatus] = useState<OrderLinkFilter>('failed')
  const q = useOrderLinks(T1, C1, status)
  return (
    <div>
      <p>{q.isSuccess && !q.isFetching ? `${status}: ${q.data.pages.length} page(s)` : 'loading'}</p>
      <button type="button" onClick={() => setStatus('all')}>
        Every state
      </button>
      <button type="button" onClick={() => void q.fetchNextPage()}>
        Load more
      </button>
    </div>
  )
}

function Detail() {
  const detail = useConnectionDetail(T1, C1)
  const meta = useTenantMeta(T1)
  return <p>{detail.isSuccess && meta.isSuccess ? 'read' : 'loading'}</p>
}

beforeEach(() => window.sessionStorage.setItem('owletly.ops.access-reason', REASON))
afterEach(() => window.sessionStorage.clear())

describe('audited reads under StrictMode', () => {
  it('opening a connection’s imports reads its order links once (cursor-paged read)', async () => {
    const api = renderStrict(<OrderLinks />)
    await screen.findByText('failed: 1 page(s)')
    await settle()
    expect(count(api.reads, /\/order-links\?/)).toBe(1)
    expect(api.reads.find((r) => r.includes('/order-links'))).toContain('reason=INC-0042+connect+drill')
  })

  it('opening a connection reads its detail and the workspace’s Meta state once each (single reads)', async () => {
    const api = renderStrict(<Detail />)
    await screen.findByText('read')
    await settle()
    expect(count(api.reads, new RegExp(`/connections/${C1}\\?`))).toBe(1)
    expect(count(api.reads, /\/connect\/meta\?/)).toBe(1)
  })

  it('another filter or "Load more" is a new action: exactly one more read each', async () => {
    const api = renderStrict(<OrderLinks />)
    await screen.findByText('failed: 1 page(s)')
    await userEvent.click(screen.getByRole('button', { name: 'Every state' }))
    await screen.findByText('all: 1 page(s)')
    await settle()
    expect(count(api.reads, /\/order-links\?/)).toBe(2)
    expect(count(api.reads, /\/order-links\?.*status=all/)).toBe(1)
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByText('all: 2 page(s)')
    await settle()
    expect(count(api.reads, /\/order-links\?/)).toBe(3)
    expect(count(api.reads, /\/order-links\?.*cursor=page-2/)).toBe(1)
  })
})
