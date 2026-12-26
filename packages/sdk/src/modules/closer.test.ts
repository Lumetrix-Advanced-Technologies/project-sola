import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { ProblemError } from '../problem'
import { closer, closerKeys } from './closer'

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 7, 7, 7])

// BUG-1044: a WhatsApp photo carries a media id only, so the inbox could not show it. closer.attachmentImage reads it
// through Owletly's photo proxy as a Blob (the client's responseType 'blob'), with the session's token; errors are
// still problems.
describe('closer.attachmentImage', () => {
  it('reads the photo as a Blob with the bearer token, asking for an image', async () => {
    const fetch = vi.fn(async (_url: RequestInfo | URL, _init?: RequestInit) => new Response(PNG, { status: 200, headers: { 'content-type': 'image/png' } }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: fetch as unknown as typeof globalThis.fetch })
    const blob = await closer.attachmentImage(c, 'm 1', 2)
    expect(blob).toBeInstanceOf(Blob)
    expect(blob.type).toBe('image/png')
    expect(new Uint8Array(await blob.arrayBuffer())).toEqual(PNG)
    const [url, init] = fetch.mock.calls[0]!
    expect(String(url)).toBe('https://api.test/v1/closer/messages/m%201/attachments/2')
    const h = init!.headers as Record<string, string>
    expect(h.Authorization).toBe('Bearer jwt')
    expect(h.Accept).toBe('image/*, application/problem+json')
    expect(closerKeys.attachmentImage('m1', 2)).toEqual(['closer', 'message', 'm1', 'attachment', 2])
  })

  it('an unavailable photo is a problem, not a Blob', async () => {
    const problem = { type: 'urn:owletly:problem:media_unavailable', title: 'Not Found', status: 404, code: 'media_unavailable', detail: 'whatsapp no longer has this photo' }
    const fetch = vi.fn(async () => new Response(JSON.stringify(problem), { status: 404, headers: { 'content-type': 'application/problem+json' } }))
    const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch, retries: 0 })
    const err = await closer.attachmentImage(c, 'm1', 0).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ProblemError)
    expect(err).toMatchObject({ status: 404, code: 'media_unavailable' })
  })
})

// Beta D5: the owner's training-data opt-in is one PUT of {opted_in} on /v1/closer/training-consent; the view says
// whether the programme is open and whether the opt-in is in effect.
describe('closer.training consent', () => {
  it('reads and sets the opt-in', async () => {
    const view = { available: true, opted_in: true, effective: true }
    const fetch = vi.fn(async (_url: RequestInfo | URL, _init?: RequestInit) => new Response(JSON.stringify(view), { status: 200, headers: { 'content-type': 'application/json' } }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: fetch as unknown as typeof globalThis.fetch })
    expect(await closer.setTrainingConsent(c, true)).toEqual(view)
    const [url, init] = fetch.mock.calls[0]!
    expect(String(url)).toBe('https://api.test/v1/closer/training-consent')
    expect(init!.method).toBe('PUT')
    expect(JSON.parse(String(init!.body))).toEqual({ opted_in: true })
    expect(await closer.getTrainingConsent(c)).toEqual(view)
    expect(String(fetch.mock.calls[1]![0])).toBe('https://api.test/v1/closer/training-consent')
    expect(closerKeys.trainingConsent()).toEqual(['closer', 'training-consent'])
  })
})
