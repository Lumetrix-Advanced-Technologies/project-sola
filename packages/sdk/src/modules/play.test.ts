import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { ProblemError } from '../problem'
import { bpToPercent, canPlay, formatVoucherCode, play, segmentAngle, tokenFromUrl, wonVoucher } from './play'
import type { PublicResult } from './play'

type Call = { url: string; init: RequestInit }

function mockFetch(response: () => Response) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return response()
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
const headers = (c: Call) => c.init.headers as Record<string, string>

describe('play public API', () => {
  it('reads and plays a game with the token as the only credential', async () => {
    const m = mockFetch(() => json({ state: 'ready', can_play: true, plays_remaining: 1, segments: [], campaign: {} }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'merchant-jwt', fetch: m.fetch })
    await play.getGame(c, 'tok/en+1')
    await play.playGame(c, 'tok/en+1')
    const [get, post] = m.calls
    expect(get!.url).toBe('https://api.test/public/v1/play/games/tok%2Fen%2B1')
    expect(headers(get!).Authorization).toBeUndefined() // never send the merchant's bearer to a public page
    expect(post!.url).toBe('https://api.test/public/v1/play/games/tok%2Fen%2B1/play')
    expect(post!.init.method).toBe('POST')
    expect(headers(post!).Authorization).toBeUndefined()
    expect(headers(post!)['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/) // a retried tap replays the result
  })

  it('does not sign the merchant out on a dead link', async () => {
    const onUnauthorized = vi.fn()
    const m = mockFetch(() => json({ type: 'urn:owletly:problem:link_expired', title: 'Not Found', status: 404, code: 'link_expired' }, 404))
    const c = createClient({ baseUrl: '', onUnauthorized, fetch: m.fetch })
    await expect(play.getGame(c, 'x')).rejects.toMatchObject({ status: 404, code: 'link_expired' })
    await expect(play.getGame(c, 'x')).rejects.toBeInstanceOf(ProblemError)
    expect(onUnauthorized).not.toHaveBeenCalled()
  })
})

describe('play tenant API', () => {
  it('builds paths, queries and bodies', async () => {
    const m = mockFetch(() => json({ data: [], next_cursor: null }))
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await play.listCampaigns(c, { status: 'active', kind: 'spin_wheel', limit: 20 })
    await play.listVouchers(c, { campaign_id: 'c1', status: 'redeemed' })
    await play.issueLink(c, 'c 1', { contact_id: 'k1', ttl_hours: 24 })
    await play.voidVoucher(c, 'v1', 'mistake')
    await play.updateCampaign(c, 'c1', { budget_minor: null, version: 3 })
    await play.endCampaign(c, 'c1')
    const u = m.calls.map((x) => `${x.init.method} ${x.url}`)
    expect(u[0]).toBe('GET /v1/play/campaigns?status=active&kind=spin_wheel&limit=20')
    expect(u[1]).toBe('GET /v1/play/vouchers?campaign_id=c1&status=redeemed')
    expect(u[2]).toBe('POST /v1/play/campaigns/c%201/links')
    expect(m.calls[2]!.init.body).toBe('{"contact_id":"k1","ttl_hours":24}')
    expect(u[3]).toBe('POST /v1/play/vouchers/v1/void')
    expect(m.calls[3]!.init.body).toBe('{"reason":"mistake"}')
    expect(u[4]).toBe('PATCH /v1/play/campaigns/c1')
    expect(m.calls[4]!.init.body).toBe('{"budget_minor":null,"version":3}') // null clears the budget
    expect(u[5]).toBe('POST /v1/play/campaigns/c1/end')
    expect(headers(m.calls[0]!).Authorization).toBe('Bearer tok')
  })
})

describe('play helpers', () => {
  it('extracts tokens from play URLs', () => {
    expect(tokenFromUrl('https://shop.example/play/abc_DEF-123?x=1#y')).toBe('abc_DEF-123')
    expect(tokenFromUrl('abc_DEF-123')).toBe('abc_DEF-123')
    expect(tokenFromUrl('  https://shop.example/play/abc/  ')).toBe('abc')
  })

  it('computes the rotation that stops a wheel on a segment', () => {
    // 4 segments, pointer at the top, clockwise rotation: segment 0 centre is 45° clockwise of the pointer,
    // so the wheel must turn 315° to bring it under it.
    expect(segmentAngle(0, 4)).toBe(315)
    expect(segmentAngle(1, 4)).toBe(225)
    expect(segmentAngle(3, 4)).toBe(45)
    expect(segmentAngle(0, 1)).toBe(180)
    expect(segmentAngle(-1, 4)).toBe(0) // not on the wheel: no rotation
    expect(segmentAngle(2, 0)).toBe(0)
    for (let n = 1; n <= 12; n++) for (let i = 0; i < n; i++) expect(segmentAngle(i, n)).toBeGreaterThanOrEqual(0)
  })

  it('formats codes and basis points', () => {
    expect(formatVoucherCode('k7m29qxt')).toBe('K7M2-9QXT')
    expect(formatVoucherCode('K7M2-9QXT')).toBe('K7M2-9QXT')
    expect(formatVoucherCode('K7M29Q')).toBe('K7M2-9Q')
    expect(formatVoucherCode('K7M2')).toBe('K7M2')
    expect(bpToPercent(1000)).toBe(10)
    expect(bpToPercent(1250)).toBe(12.5)
  })

  it('decides whether to show the play button and the voucher', () => {
    expect(canPlay({ state: 'ready', can_play: true })).toBe(true)
    expect(canPlay({ state: 'already_played', can_play: false })).toBe(false)
    expect(canPlay({ state: 'exhausted', can_play: false })).toBe(false)
    const win = { outcome: 'win', voucher: { code: 'K7M29QXT' } } as unknown as PublicResult
    expect(wonVoucher(win)?.code).toBe('K7M29QXT')
    expect(wonVoucher({ outcome: 'nothing' } as PublicResult)).toBeUndefined()
    expect(wonVoucher(undefined)).toBeUndefined()
  })
})
