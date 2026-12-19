import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { createClient } from '@owletly/sdk'
import type { Message } from '@owletly/sdk/modules/closer'
import { renderAt } from '../../payments/test/harness'
import { MessageBubble } from './MessageBubble'

// BUG-1044: a WhatsApp photo carries a media id and no URL, so the inbox showed only a "Photo" chip. It is now fetched
// through Owletly (GET /v1/closer/messages/{id}/attachments/{n}) with the session's token and shown from a blob: URL;
// the chip stays while it loads and when Owletly cannot get it. Photos with an https URL load directly as before.

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 7, 7, 7])
const BLOB_URL = 'blob:http://console.test/photo-1'

const msg = (over: Partial<Message>): Message =>
  ({
    id: 'm1',
    conversation_id: 'c1',
    channel: 'whatsapp',
    direction: 'in',
    sender: 'customer',
    type: 'image',
    body: '',
    attachments: [],
    status: 'received',
    flags: [],
    created_at: '2026-12-19T03:00:00Z',
    ...over,
  }) as unknown as Message

/** A client whose photo proxy answers `photo` (status 200 with the PNG, or a problem). */
function photoClient(photo: 200 | 404) {
  const calls: { path: string; headers: Record<string, string> }[] = []
  const fetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input))
    calls.push({ path: url.pathname, headers: (init?.headers ?? {}) as Record<string, string> })
    if (url.pathname.includes('/attachments/') && photo === 200) return new Response(PNG, { status: 200, headers: { 'content-type': 'image/png' } })
    const code = url.pathname.includes('/attachments/') ? 'media_unavailable' : 'route_not_found'
    return new Response(JSON.stringify({ status: 404, code, title: 'Not Found' }), { status: 404, headers: { 'content-type': 'application/problem+json' } })
  })
  return { calls, client: createClient({ baseUrl: 'http://core.test', getToken: () => 'jwt', fetch: fetch as unknown as typeof globalThis.fetch, retries: 0 }) }
}

describe('<MessageBubble> photos', () => {
  const create = vi.fn((_b: Blob) => BLOB_URL)
  const revoke = vi.fn((_u: string) => {})
  beforeEach(() => {
    create.mockClear()
    revoke.mockClear()
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke })
  })
  afterEach(() => {
    Object.assign(URL, { createObjectURL: undefined, revokeObjectURL: undefined })
  })

  it('shows a WhatsApp photo (a media id, no URL) from Owletly’s proxy and frees it when it goes', async () => {
    const { calls, client } = photoClient(200)
    const m = msg({ attachments: [{ type: 'image', id: 'wa-media-1', mime_type: 'image/jpeg' }] })
    const { unmount } = renderAt(<MessageBubble m={m} />, { path: '/closer', client, roles: ['agent'] })
    expect(screen.getByText('Photo')).toBeInTheDocument() // the chip while it loads
    const img = await screen.findByRole('img', { name: 'Photo from the customer' })
    await waitFor(() => expect(img).toHaveAttribute('src', BLOB_URL))
    expect(img.closest('a')).toHaveAttribute('href', BLOB_URL)
    expect(screen.queryByText('Photo')).toBeNull()
    const call = calls.find((c) => c.path === '/v1/closer/messages/m1/attachments/0')
    expect(call?.headers.Authorization).toBe('Bearer jwt')
    expect(await (create.mock.calls[0]![0] as Blob).arrayBuffer()).toEqual(PNG.buffer)
    unmount()
    expect(revoke).toHaveBeenCalledWith(BLOB_URL)
  })

  it('keeps the chip when Owletly cannot get the photo', async () => {
    const { calls, client } = photoClient(404)
    const m = msg({ attachments: [{ type: 'image', id: 'wa-media-gone', caption: 'Red one' }] })
    renderAt(<MessageBubble m={m} />, { path: '/closer', client, roles: ['agent'] })
    await waitFor(() => expect(calls.some((c) => c.path.endsWith('/attachments/0'))).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.getByText('Red one')).toBeInTheDocument()
    expect(screen.queryByRole('img')).toBeNull()
    expect(create).not.toHaveBeenCalled()
  })

  it('loads an https photo directly and asks nothing of the proxy (Messenger CDN, a merchant’s own host)', () => {
    const { calls, client } = photoClient(200)
    const m = msg({
      channel: 'messenger',
      attachments: [
        { type: 'image', url: 'https://scontent.xx.fbcdn.net/v/t1/p.jpg' },
        { type: 'image', url: 'https://shop.example/hoodie.jpg', caption: 'Hoodie' },
      ],
    })
    renderAt(<MessageBubble m={m} />, { path: '/closer', client, roles: ['agent'] })
    const imgs = screen.getAllByRole('img')
    expect(imgs.map((i) => i.getAttribute('src'))).toEqual(['https://scontent.xx.fbcdn.net/v/t1/p.jpg', 'https://shop.example/hoodie.jpg'])
    expect(calls.filter((c) => c.path.includes('/attachments/'))).toEqual([])
  })
})
