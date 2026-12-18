import { describe, expect, it } from 'vitest'
import { FB_SDK_URL, META_ORIGINS } from './modules/connect/lib/metaSdk'
import { META_MEDIA_SOURCES, META_SCRIPT_SOURCE, consoleDirectives, consolePolicy } from './csp'

/** The directives as a map (name → sources). */
const parse = (policy: string) => new Map(policy.split(';').map((d) => d.trim().split(/\s+/)).map(([n, ...s]) => [n!, s]))

/**
 * CSP Level 3 host-source matching, enough for this policy: scheme and host must be equal, or the host a subdomain of a
 * "*." source (never the bare domain itself); a path ending in "/" is a prefix, any other path must be equal; the query
 * string is ignored. Keywords ('self', 'none', …) never match here.
 */
function allows(sources: readonly string[], url: string): boolean {
  const u = new URL(url)
  return sources.some((s) => {
    if (s.startsWith("'") || s.endsWith(':')) return false
    const src = new URL(s)
    const wild = src.host.startsWith('*.') ? src.host.slice(1) : ''
    if (src.protocol !== u.protocol || (wild ? !u.host.endsWith(wild) : src.host !== u.host)) return false
    if (src.pathname === '/' && !s.endsWith('/')) return true // a bare origin
    return src.pathname.endsWith('/') ? u.pathname.startsWith(src.pathname) : u.pathname === src.pathname
  })
}

describe('console Content-Security-Policy', () => {
  const policy = parse(consolePolicy())

  it('stays strict: no inline script, no eval, no plugins, no foreign base or form targets', () => {
    expect(policy.get('default-src')).toEqual(["'self'"])
    for (const s of policy.get('script-src')!) expect(s).not.toMatch(/unsafe|data:|blob:|\*|^https:$/)
    expect(policy.get('object-src')).toEqual(["'none'"])
    expect(policy.get('base-uri')).toEqual(["'self'"])
    expect(policy.get('form-action')).toEqual(["'self'"])
    expect(policy.get('img-src')).toEqual(["'self'", 'data:', 'blob:', ...META_MEDIA_SOURCES])
    // only Meta is third party, apart from Google Fonts styles and font files
    const foreign = [...policy.values()].flat().filter((s) => s.startsWith('https://'))
    for (const s of foreign) expect(s).toMatch(/^https:\/\/(([a-z]+\.)?facebook\.com|connect\.facebook\.net\/en_US\/|connect\.facebook\.net|\*\.(fbcdn\.net|fbsbx\.com|cdninstagram\.com)|fonts\.(googleapis|gstatic)\.com)$/)
    // Meta's media CDN is for images and nothing else: no script, frame or XHR from it
    for (const [name, sources] of policy) if (name !== 'img-src') for (const m of META_MEDIA_SOURCES) expect(sources).not.toContain(m)
  })

  it('lets the Facebook JS SDK load from connect.facebook.net/en_US/ only', () => {
    const script = policy.get('script-src')!
    expect(allows(script, FB_SDK_URL)).toBe(true)
    // the loader then injects its hashed bundle from the same path
    expect(allows(script, `${FB_SDK_URL}?hash=abc123&ua=modern_es6`)).toBe(true)
    expect(allows(script, 'https://connect.facebook.net/signals/config/123')).toBe(false)
    expect(allows(script, 'https://www.facebook.com/x.js')).toBe(false)
    expect(META_SCRIPT_SOURCE.endsWith('/')).toBe(true)
  })

  it('allows the Login for Business / Embedded Signup frames and the SDK calls, on Meta origins only', () => {
    const frames = policy.get('frame-src')!
    for (const o of META_ORIGINS) expect(allows(frames, `${o}/v26.0/dialog/oauth?display=popup`)).toBe(true)
    expect(allows(frames, 'https://evil.example/')).toBe(false)
    const connect = policy.get('connect-src')!
    expect(connect[0]).toBe("'self'")
    for (const o of META_ORIGINS) expect(allows(connect, `${o}/x/oauth/status`)).toBe(true)
    expect(allows(connect, 'https://graph.facebook.com/v26.0/me')).toBe(true)
    expect(allows(connect, 'https://connect.facebook.net/log/error')).toBe(true)
    expect(allows(connect, 'https://example.com/')).toBe(false)
  })

  // BUG-0269: img-src 'self' data: blob: blocked every Messenger / Instagram photo, so the inbox only ever showed a chip
  it("lets customer photos from Meta's CDN load in the inbox, and no other image host", () => {
    const img = policy.get('img-src')!
    expect(allows(img, 'https://scontent.xx.fbcdn.net/v/t1.15752-9/p.jpg?_nc_cat=1&oh=x')).toBe(true)
    expect(allows(img, 'https://scontent-sin6-2.xx.fbcdn.net/v/t1/p.jpg')).toBe(true)
    expect(allows(img, 'https://lookaside.fbsbx.com/ig_messaging_cdn/?asset_id=1&signature=x')).toBe(true)
    expect(allows(img, 'https://cdn.fbsbx.com/v/t59/photo.jpg')).toBe(true)
    expect(allows(img, 'https://scontent.cdninstagram.com/x.jpg')).toBe(true)
    expect(allows(img, 'https://evil.example/x.png')).toBe(false)
    expect(allows(img, 'https://fbcdn.net.evil.example/x.png')).toBe(false)
    expect(allows(img, 'https://evilfbcdn.net/x.png')).toBe(false)
    expect(allows(img, 'http://scontent.xx.fbcdn.net/p.jpg')).toBe(false)
  })

  it('adds a cross-origin API to connect-src and nowhere else', () => {
    const p = parse(consolePolicy({ apiOrigin: 'https://api.owletly.com' }))
    expect(p.get('connect-src')).toContain('https://api.owletly.com')
    expect(p.get('script-src')).not.toContain('https://api.owletly.com')
    expect(p.get('frame-src')).not.toContain('https://api.owletly.com')
  })

  it('drops every Meta source when live Meta connect is not wanted', () => {
    const p = consolePolicy({ meta: false })
    expect(p).not.toMatch(/facebook/)
    expect(parse(p).get('frame-src')).toEqual(["'self'"])
    expect(parse(p).get('img-src')).toEqual(["'self'", 'data:', 'blob:'])
    expect(p).not.toMatch(/fbcdn|fbsbx|cdninstagram/)
    expect(consoleDirectives({ meta: false }).map(([n]) => n)).toEqual(consoleDirectives().map(([n]) => n))
  })
})
