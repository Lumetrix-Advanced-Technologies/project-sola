import { afterEach, describe, expect, it, vi } from 'vitest'
import type { MetaStart } from '@owletly/sdk/modules/connectMeta'
import { CONSENT_CLOSED_TEXT, POPUP_BLOCKED_TEXT, canOpenPopupNow, loadedFacebookSdk, openLiveConsent } from './metaSdk'

const START: MetaStart = { kind: 'facebook', mode: 'live', state: 'st', expires_at: '2026-12-05T10:15:00Z', app_id: '123', config_id: 'cfg', graph_version: 'v26.0' }

type LoginCb = (r: { status?: string; authResponse?: { code?: string } | null }) => void
function fakeFB(answer: (cb: LoginCb) => void) {
  return { init: vi.fn(), login: vi.fn((cb: LoginCb, _options: Record<string, unknown>) => answer(cb)) }
}

afterEach(() => {
  delete window.FB
})

describe('live Meta consent and popup blockers', () => {
  it('opens Meta’s window synchronously: FB.login runs before openLiveConsent returns, inside the click', async () => {
    let finish: ((r: { authResponse?: { code?: string } | null }) => void) | null = null
    const FB = fakeFB((cb) => {
      finish = cb
    })
    const p = openLiveConsent(START, FB)
    expect(FB.init).toHaveBeenCalledWith({ appId: '123', version: 'v26.0', xfbml: false, cookie: false })
    expect(FB.login).toHaveBeenCalledTimes(1) // no await happened before the popup
    expect(FB.login.mock.calls[0]![1]).toMatchObject({ config_id: 'cfg', response_type: 'code', override_default_response_type: true })
    finish!({ authResponse: { code: 'CODE' } })
    await expect(p).resolves.toEqual({ code: 'CODE', signup: undefined })
  })

  it('tells a blocked window (no code at once) from a window the owner closed', async () => {
    let t = 1000
    const now = () => t
    const blocked = fakeFB((cb) => cb({ status: 'unknown', authResponse: null }))
    await expect(openLiveConsent(START, blocked, now)).rejects.toThrow(POPUP_BLOCKED_TEXT)

    let close: ((r: { authResponse?: null }) => void) | null = null
    const closed = fakeFB((cb) => {
      close = cb
    })
    const p = openLiveConsent(START, closed, now)
    t += 20_000
    close!({ authResponse: null })
    await expect(p).rejects.toThrow(CONSENT_CLOSED_TEXT)
  })

  it('refuses without owletly’s Meta app, and reads user activation defensively', async () => {
    const FB = fakeFB(() => undefined)
    await expect(openLiveConsent({ ...START, app_id: undefined }, FB)).rejects.toThrow(/not set up yet/)
    expect(FB.login).not.toHaveBeenCalled()
    expect(canOpenPopupNow(undefined)).toBe(false)
    expect(canOpenPopupNow({} as Navigator)).toBe(false) // no userActivation API: ask for a click
    expect(canOpenPopupNow({ userActivation: { isActive: true } } as unknown as Navigator)).toBe(true)
    expect(loadedFacebookSdk()).toBeNull()
  })
})
