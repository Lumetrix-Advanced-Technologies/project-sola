import { describe, expect, it } from 'vitest'
import type { LiveClaim, LiveComment } from '@owletly/sdk/modules/live'
import { INITIAL_ROOM, MAX_COMMENTS, roomReducer, upsertRows } from './stream'
import { highlightComment, parsedChips } from './parse'
import { perMinute } from '../components/Counters'

const comment = (id: string, at: string, rev = 1, over: Partial<LiveComment> = {}): LiveComment =>
  ({
    id,
    session_id: 's1',
    platform: 'facebook',
    external_comment_id: id,
    author_external_id: 'a',
    author_name: 'Rina',
    text: 'A1 M 2ta',
    source: 'simulated',
    parsed: { intent: 'claim', code: 'A1', qty: 2, qty_explicit: true, size: 'M' },
    action: 'claimed',
    action_reason: '',
    product_id: null,
    claim_id: null,
    contact_id: null,
    reply_kind: '',
    reply_status: 'none',
    reply_error: '',
    replied_at: null,
    public_reply_status: 'none',
    commented_at: at,
    processed_at: null,
    rev,
    created_at: at,
    updated_at: at,
    ...over,
  }) as LiveComment

describe('room reducer', () => {
  it('keeps the highest rev of a row the stream repeats inside its overlap window', () => {
    const a1 = comment('a', '2026-12-01T10:00:00Z', 1, { action: 'pending' })
    const a2 = comment('a', '2026-12-01T10:00:00Z', 2, { action: 'claimed' })
    const rows = upsertRows(upsertRows([], [a2], () => 0), [a1], () => 0)
    expect(rows).toHaveLength(1)
    expect(rows[0]!.action).toBe('claimed')
  })

  it('orders comments newest first and marks only arrivals after the snapshot as fresh', () => {
    let s = roomReducer(INITIAL_ROOM, {
      type: 'event',
      at: 1,
      event: { type: 'snapshot', id: '1', data: { comments: [comment('old', '2026-12-01T10:00:00Z')], claims: [], cursor: '1', more: false } },
    })
    s = roomReducer(s, { type: 'event', at: 2, event: { type: 'comment', id: '2', data: comment('new', '2026-12-01T10:01:00Z') } })
    expect(s.comments.map((c) => c.id)).toEqual(['new', 'old'])
    expect(s.fresh.has('new')).toBe(true)
    expect(s.fresh.has('old')).toBe(false)
    expect(s.status).toBe('open')
  })

  it('caps the comments held in memory', () => {
    const many = Array.from({ length: MAX_COMMENTS + 20 }, (_, i) => comment(`c${i}`, new Date(Date.UTC(2026, 11, 1, 10, 0, i)).toISOString()))
    const s = roomReducer(INITIAL_ROOM, { type: 'merge', comments: many })
    expect(s.comments).toHaveLength(MAX_COMMENTS)
    expect(s.comments[0]!.id).toBe(`c${MAX_COMMENTS + 19}`)
  })

  it('an end event for the session ends the room; a max-duration end does not', () => {
    const open = roomReducer(INITIAL_ROOM, { type: 'status', status: 'open' })
    expect(roomReducer(open, { type: 'event', at: 1, event: { type: 'end', id: '9', data: { reason: 'max_duration' } } }).status).toBe('open')
    expect(roomReducer(open, { type: 'event', at: 1, event: { type: 'end', id: '9', data: { reason: 'session_ended' } } }).status).toBe('ended')
  })

  it('claims upsert by id', () => {
    const claim = { id: 'k', rev: 1, created_at: '2026-12-01T10:00:00Z', status: 'locked' } as LiveClaim
    let s = roomReducer(INITIAL_ROOM, { type: 'merge', claims: [claim] })
    s = roomReducer(s, { type: 'merge', claims: [{ ...claim, rev: 2, status: 'ordered' }] })
    expect(s.claims).toHaveLength(1)
    expect(s.claims[0]!.status).toBe('ordered')
  })
})

describe('parse highlighting', () => {
  it('marks the code, quantity and size the server read, with Bangla digits', () => {
    const segs = highlightComment('#a-1 M ২টা', { intent: 'claim', code: 'A1', qty: 2, qty_explicit: true, size: 'M' })
    expect(segs.filter((s) => s.kind).map((s) => [s.kind, s.text])).toEqual([
      ['code', '#a-1'],
      ['size', 'M'],
      ['qty', '২টা'],
    ])
  })

  it('chips summarise the parse', () => {
    expect(parsedChips({ intent: 'claim', code: 'A2', qty: 1, size: 'XL', color: 'black' }).map((c) => c.label)).toEqual(['A2', 'XL', 'black'])
  })
})

describe('feed rate', () => {
  it('buckets comments per minute, oldest first', () => {
    const now = Date.parse('2026-12-01T10:10:00Z')
    const rate = perMinute([comment('a', '2026-12-01T10:09:30Z'), comment('b', '2026-12-01T10:09:10Z'), comment('c', '2026-12-01T10:05:00Z'), comment('d', '2026-12-01T09:00:00Z')], now, 10)
    expect(rate).toHaveLength(10)
    expect(rate[9]).toBe(2)
    expect(rate[5]).toBe(1)
    expect(rate.reduce((a, b) => a + b, 0)).toBe(3)
  })
})
