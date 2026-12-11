import { metaLoginOptions, type MetaStart } from '@owletly/sdk/modules/connectMeta'

/**
 * Live Meta consent (kb/architecture/integrations/meta.md §4-§5): Facebook Login for Business and WhatsApp Embedded
 * Signup v4 both run in Meta's own popup through the Facebook JS SDK. owletly never sees a password: the SDK hands
 * back a short-lived `code` that the console posts to `/complete`; the server swaps it for a token and seals it.
 *
 * Only used in live mode. In simulator mode `start` returns a TEST consent page URL instead.
 */

interface FBLoginResponse {
  status?: string
  authResponse?: { code?: string } | null
}

interface FBApi {
  init: (o: { appId: string; version: string; xfbml?: boolean; cookie?: boolean; autoLogAppEvents?: boolean }) => void
  login: (cb: (r: FBLoginResponse) => void, options: Record<string, unknown>) => void
}

declare global {
  interface Window {
    FB?: FBApi
    fbAsyncInit?: () => void
  }
}

export const FB_SDK_URL = 'https://connect.facebook.net/en_US/sdk.js'
/** Origins Meta's Embedded Signup posts its session messages from. */
export const META_ORIGINS = ['https://www.facebook.com', 'https://web.facebook.com', 'https://business.facebook.com']

let loading: Promise<FBApi> | null = null

/**
 * Load the Facebook JS SDK script once, without initialising it. The console calls this as soon as a page with the Meta
 * buttons renders in live mode, so that the click on "Connect" can open Meta's window at once (see openLiveConsent).
 */
export function preloadFacebookSdk(doc: Document = document): Promise<FBApi> {
  if (typeof window !== 'undefined' && window.FB) return Promise.resolve(window.FB)
  if (loading) return loading
  loading = new Promise<FBApi>((resolve, reject) => {
    window.fbAsyncInit = () => {
      if (!window.FB) {
        loading = null
        return reject(new Error('Facebook’s sign-in did not load.'))
      }
      resolve(window.FB)
    }
    const s = doc.createElement('script')
    s.src = FB_SDK_URL
    s.async = true
    s.defer = true
    s.crossOrigin = 'anonymous'
    s.onerror = () => {
      loading = null
      reject(new Error('Facebook’s sign-in could not load. Check that nothing blocks facebook.net, then try again.'))
    }
    doc.body.appendChild(s)
  })
  return loading
}

/** The SDK if it has loaded already: synchronous, for use inside a click handler. */
export function loadedFacebookSdk(): FBApi | null {
  return typeof window !== 'undefined' ? (window.FB ?? null) : null
}

/** Load the Facebook JS SDK once and initialise it with owletly's app id and the pinned Graph version. */
export async function loadFacebookSdk(appId: string, version: string, doc: Document = document): Promise<FBApi> {
  const FB = await preloadFacebookSdk(doc)
  FB.init({ appId, version, xfbml: false, cookie: false })
  return FB
}

/**
 * Whether a popup opened right now would be allowed: the click's transient activation has not expired yet (about 1 s
 * in Safari, 5 s in Chrome and Firefox). Browsers without `navigator.userActivation` answer false, so the console asks
 * for one more click rather than risk a blocked window.
 */
export function canOpenPopupNow(nav: Navigator | undefined = typeof navigator !== 'undefined' ? navigator : undefined): boolean {
  const ua = (nav as (Navigator & { userActivation?: { isActive?: boolean } }) | undefined)?.userActivation
  return Boolean(ua?.isActive)
}

/** What Embedded Signup reports through `window.postMessage` (type WA_EMBEDDED_SIGNUP). */
export type SignupEvent =
  | { event: 'FINISH'; waba_id: string; phone_number_id: string; business_id: string }
  | { event: 'CANCEL'; current_step?: string }
  | { event: 'ERROR'; error_message?: string }

/** Parse one message event from Meta; anything else (other origins, other types) returns null. */
export function parseSignupMessage(e: Pick<MessageEvent, 'origin' | 'data'>): SignupEvent | null {
  if (!META_ORIGINS.includes(e.origin)) return null
  let data: unknown = e.data
  if (typeof data === 'string') {
    try {
      data = JSON.parse(data)
    } catch {
      return null
    }
  }
  const d = data as { type?: string; event?: string; data?: Record<string, string> }
  if (!d || d.type !== 'WA_EMBEDDED_SIGNUP') return null
  const p = d.data ?? {}
  if (d.event === 'FINISH' || d.event === 'FINISH_ONLY_WABA' || d.event === 'FINISH_WHATSAPP_BUSINESS_APP_ONBOARDING') {
    return { event: 'FINISH', waba_id: p.waba_id ?? '', phone_number_id: p.phone_number_id ?? '', business_id: p.business_id ?? '' }
  }
  if (d.event === 'CANCEL') return { event: 'CANCEL', current_step: p.current_step }
  if (d.event === 'ERROR') return { event: 'ERROR', error_message: p.error_message }
  return null
}

export interface LiveConsent {
  code: string
  signup?: { waba_id: string; phone_number_id: string; business_id: string }
}

/** A login callback without a code this soon after FB.login means the browser blocked Meta's window: nobody closes it that fast. */
export const POPUP_BLOCKED_MS = 1500
export const POPUP_BLOCKED_TEXT = 'Your browser blocked Meta’s window, so nothing was connected. Allow pop-ups for this site, then try again.'
export const CONSENT_CLOSED_TEXT = 'You closed Meta’s window before finishing, so nothing was connected.'

/**
 * Open Meta's consent popup and wait for the owner. Resolves with the code (and, for WhatsApp, the ids Embedded Signup
 * reported; the server checks them against the token, it never trusts the browser). Rejects when the owner closes the
 * popup or the browser blocks it.
 *
 * Call it synchronously from a click handler, with the SDK already loaded (`loadedFacebookSdk`): FB.login opens the
 * window at once, and a window opened after an API round trip or a script download is blocked by Safari and iOS.
 */
export function openLiveConsent(start: MetaStart, FB: FBApi, now: () => number = Date.now): Promise<LiveConsent> {
  if (!start.app_id) return Promise.reject(new Error('Owletly’s Meta app is not set up yet, so live connect is not available.'))
  FB.init({ appId: start.app_id, version: start.graph_version || 'v26.0', xfbml: false, cookie: false })
  let signup: LiveConsent['signup']
  const onMessage = (e: MessageEvent) => {
    const ev = parseSignupMessage(e)
    if (ev?.event === 'FINISH') signup = { waba_id: ev.waba_id, phone_number_id: ev.phone_number_id, business_id: ev.business_id }
  }
  if (start.kind === 'whatsapp') window.addEventListener('message', onMessage)
  const opened = now()
  const login = new Promise<string>((resolve, reject) => {
    FB.login((r) => {
      const c = r.authResponse?.code
      if (c) resolve(c)
      else reject(new Error(now() - opened < POPUP_BLOCKED_MS ? POPUP_BLOCKED_TEXT : CONSENT_CLOSED_TEXT))
    }, metaLoginOptions(start))
  })
  return (async () => {
    try {
      const code = await login
      if (start.kind === 'whatsapp') {
        // the FINISH message can arrive just after the login callback
        for (let i = 0; i < 20 && !signup; i++) await new Promise((r) => setTimeout(r, 100))
        if (!signup) throw new Error('WhatsApp sign-up did not report which number you chose. Start again and finish every step.')
      }
      return { code, signup }
    } finally {
      if (start.kind === 'whatsapp') window.removeEventListener('message', onMessage)
    }
  })()
}
