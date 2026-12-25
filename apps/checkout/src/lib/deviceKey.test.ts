// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DEVICE_KEY_STORAGE, DEVICE_NOTICE_VERSIONS, deviceField, deviceKey, newDeviceKey } from './deviceKey'
import { NETWORK_NOTICE_VERSION } from './networkNotice'

// Beta D6: the checkout page's device code is a remembered random value (nothing read from the device), made and sent
// only for a shop that checks devices and under a notice that names it, and never invented anew when it cannot be
// remembered.

describe('the device code', () => {
  beforeEach(() => localStorage.clear())
  afterEach(() => vi.restoreAllMocks())

  it('is 128 random bits as 32 lowercase hex characters', () => {
    const a = newDeviceKey()
    expect(a).toMatch(/^[0-9a-f]{32}$/)
    expect(newDeviceKey()).not.toBe(a)
  })

  it('is made once and then remembered on this browser', () => {
    const k = deviceKey()
    expect(k).toMatch(/^[0-9a-f]{32}$/)
    expect(localStorage.getItem(DEVICE_KEY_STORAGE)).toBe(k)
    expect(deviceKey()).toBe(k)
    expect(deviceField(true)).toEqual({ device_key: k })
  })

  it('is neither made nor read nor sent for a shop that does not check devices', () => {
    const get = vi.spyOn(Storage.prototype, 'getItem')
    const set = vi.spyOn(Storage.prototype, 'setItem')
    expect(deviceField(false)).toEqual({})
    expect(deviceField(undefined)).toEqual({})
    expect(get).not.toHaveBeenCalled()
    expect(set).not.toHaveBeenCalled()
    expect(localStorage.getItem(DEVICE_KEY_STORAGE)).toBeNull()
  })

  it('replaces a stored value of another shape', () => {
    localStorage.setItem(DEVICE_KEY_STORAGE, 'not-a-code')
    expect(deviceKey()).toMatch(/^[0-9a-f]{32}$/)
  })

  it('is sent only under a notice that names it: the page’s current notice does', () => {
    expect(DEVICE_NOTICE_VERSIONS).toContain(NETWORK_NOTICE_VERSION)
    expect(deviceKey('2026-12-07')).toBeNull()
  })

  it('is not sent when storage is blocked', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    expect(deviceKey()).toBeNull()
    expect(deviceField(true)).toEqual({})
  })

  it('is not sent when it cannot be remembered', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => undefined)
    expect(deviceKey()).toBeNull()
  })
})
