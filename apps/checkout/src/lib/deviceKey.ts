import { NETWORK_NOTICE_VERSION } from './networkNotice'

/**
 * The device code (public beta D6; shield's DEVICE_REUSE, kb/architecture/fraud-scoring.md §3.8): one random code per
 * browser, kept in this origin's localStorage and sent with an order so shield can tell when one device places orders
 * with many different phone numbers. Only for a shop that scores it: the link's `rules.device_check` (shield.device_reuse
 * on for the workspace); for any other shop the page neither makes nor sends a code. It is 128 random bits and nothing else: no screen size, model, fonts or any other
 * property of the device is read. The server keeps only a keyed pseudonym of it, for 30 days, and only because the
 * notice at the foot of the page (version 2026-12-25 and later) says so. Storage blocked (a private window, cleared site
 * data): no code is sent and the order is scored without it.
 */

export const DEVICE_KEY_STORAGE = 'owletly.checkout.device'

/** The versions of the notice that name the device code (core: contracts.ShopperNoticeCoversDevice). */
export const DEVICE_NOTICE_VERSIONS: readonly string[] = ['2026-12-25']

const SHAPE = /^[0-9a-f]{32}$/

/** 32 lowercase hex characters from the browser's cryptographic random source; null without one. */
export function newDeviceKey(): string | null {
  const c = globalThis.crypto
  if (!c?.getRandomValues) return null
  const b = new Uint8Array(16)
  c.getRandomValues(b)
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}

/**
 * The browser's device code, made once and remembered; null when this page's notice does not name it or storage is
 * blocked (never a code that cannot be remembered: a new one per order would make every order look like a new device).
 */
export function deviceKey(noticeVersion: string = NETWORK_NOTICE_VERSION): string | null {
  if (!DEVICE_NOTICE_VERSIONS.includes(noticeVersion)) return null
  try {
    const kept = localStorage.getItem(DEVICE_KEY_STORAGE)
    if (kept && SHAPE.test(kept)) return kept
    const k = newDeviceKey()
    if (!k) return null
    localStorage.setItem(DEVICE_KEY_STORAGE, k)
    return localStorage.getItem(DEVICE_KEY_STORAGE) === k ? k : null
  } catch {
    return null // storage blocked
  }
}

/**
 * The submit body's device field: `{ device_key }` when the shop checks devices (`rules.device_check`), else nothing,
 * and then no code is made or read either.
 */
export function deviceField(deviceCheck: boolean | undefined): { device_key?: string } {
  if (!deviceCheck) return {}
  const k = deviceKey()
  return k ? { device_key: k } : {}
}
