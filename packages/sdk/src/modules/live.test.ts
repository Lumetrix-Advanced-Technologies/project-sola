import { describe, expect, it } from 'vitest'
import { createClient } from '../client'
import { parseSseFrame, streamLiveSession, type LiveStreamEvent } from './live'

const enc = new TextEncoder()

/** A text/event-stream body that sends `frames` and then stays open (like a proxy holding a dead upstream). */
function hangingStream(frames: string[], signal?: AbortSignal | null): ReadableStream<Uint8Array> {
  return new ReadableStream({
    start(ctrl) {
      for (const f of frames) ctrl.enqueue(enc.encode(f))
      signal?.addEventListener('abort', () => ctrl.error(new DOMException('aborted', 'AbortError')))
    },
  })
}

describe('live stream client', () => {
  it('parses SSE frames, ignoring comments', () => {
    expect(parseSseFrame('id: 5\nevent: stats\ndata: {"a":1}')).toEqual({ id: '5', event: 'stats', data: '{"a":1}' })
    expect(parseSseFrame(': keep-alive')).toBeNull()
  })

  it('replaces a connection that goes silent, resuming from the last event id', async () => {
    const calls: Array<Record<string, string>> = []
    const urls: string[] = []
    const events: LiveStreamEvent[] = []
    const errors: string[] = []
    const ctl = new AbortController()
    const fakeFetch = (async (url: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ ...(init?.headers as Record<string, string>) })
      urls.push(String(url))
      const frames =
        calls.length === 1
          ? ['retry: 3000\n\n', 'id: 100\nevent: stats\ndata: {"comments":1}\n\n']
          : ['id: 101\nevent: stats\ndata: {"comments":2}\n\n']
      if (calls.length === 2) setTimeout(() => ctl.abort(), 30)
      return new Response(hangingStream(frames, init?.signal), { status: 200, headers: { 'content-type': 'text/event-stream' } })
    }) as typeof fetch
    // the API on the page's own origin: the cursor travels as the Last-Event-ID header
    const c = createClient({ baseUrl: globalThis.location.origin })
    await streamLiveSession(c, 's1', {
      getToken: () => 'jwt',
      onEvent: (e) => events.push(e),
      onError: (e) => errors.push(String(e)),
      signal: ctl.signal,
      idleTimeoutMs: 40,
      fetch: fakeFetch,
    })
    expect(calls).toHaveLength(2)
    expect(calls[0]!['Last-Event-ID']).toBeUndefined()
    expect(calls[1]!['Last-Event-ID']).toBe('100')
    expect(urls[1]).toBe(`${globalThis.location.origin}/v1/live/sessions/s1/stream`)
    expect(calls[1]!.Authorization).toBe('Bearer jwt')
    expect(events.map((e) => e.id)).toEqual(['100', '101'])
    expect(errors[0]).toMatch(/no data for 40 ms/)
  })

  // The console on app.<domain> against api.<domain> (production) or any split host: a reconnect sends the cursor as
  // ?since= (live/http.go reads it), so its CORS preflight asks for no header but Authorization (hosting-topology WEB-1).
  it('resumes a cross-origin stream with ?since= instead of the Last-Event-ID header', async () => {
    const calls: Array<{ url: string; headers: Record<string, string> }> = []
    const ctl = new AbortController()
    const fakeFetch = (async (url: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(url), headers: { ...(init?.headers as Record<string, string>) } })
      const frames = calls.length === 1 ? ['id: 2026-12-28T10:00:00Z/7\nevent: stats\ndata: {"comments":1}\n\n'] : []
      if (calls.length === 2) setTimeout(() => ctl.abort(), 30)
      return new Response(hangingStream(frames, init?.signal), { status: 200, headers: { 'content-type': 'text/event-stream' } })
    }) as typeof fetch
    expect(globalThis.location.origin).not.toBe('https://api.owletly.test')
    const c = createClient({ baseUrl: 'https://api.owletly.test' })
    await streamLiveSession(c, 's1', { getToken: () => 'jwt', onEvent: () => {}, signal: ctl.signal, idleTimeoutMs: 40, fetch: fakeFetch })
    expect(calls).toHaveLength(2)
    expect(calls[0]!.url).toBe('https://api.owletly.test/v1/live/sessions/s1/stream')
    expect(calls[1]!.url).toBe('https://api.owletly.test/v1/live/sessions/s1/stream?since=2026-12-28T10%3A00%3A00Z%2F7')
    for (const call of calls) {
      expect(Object.keys(call.headers).sort()).toEqual(['Accept', 'Authorization'])
    }
  })

  it('without an idle timeout a quiet connection is left alone', async () => {
    let calls = 0
    const ctl = new AbortController()
    const fakeFetch = (async (_url: RequestInfo | URL, init?: RequestInit) => {
      calls++
      return new Response(hangingStream(['retry: 3000\n\n'], init?.signal), { status: 200 })
    }) as typeof fetch
    setTimeout(() => ctl.abort(), 60)
    await streamLiveSession(createClient({ baseUrl: 'https://api.test' }), 's1', { getToken: () => null, onEvent: () => {}, signal: ctl.signal, fetch: fakeFetch })
    expect(calls).toBe(1)
  })
})
