import { describe, expect, it } from 'vitest'
import { hostInjected, inspectHtml } from './hosted'

const HUD_TAG =
  '<script async src="/.netlify/scripts/hud?variant=public" data-nf-variant="public" data-netlify-site-id="00000000-0000-0000-0000-000000000000" data-app-host="app.netlify.com"></script>'
const APP = (extra = '') => `<!doctype html><html><head><script type="module" crossorigin src="/app/assets/index-x.js"></script>${extra}</head><body><div id="root"></div></body></html>`
const BLOCKED_HUD =
  "Refused to load the script 'https://owletly-demo.netlify.app/.netlify/scripts/hud?variant=public' because it violates the following Content Security Policy directive: \"script-src 'self'\"."
const INLINE = "Refused to execute inline script because it violates the following Content Security Policy directive: \"script-src 'self'\"."

describe('inspectHtml', () => {
  it('finds the injected toolbar tag and tells it from the page’s own inline scripts', () => {
    expect(inspectHtml(APP(HUD_TAG))).toEqual({ hud: true, ownInline: false })
    expect(inspectHtml(APP())).toEqual({ hud: false, ownInline: false })
    expect(inspectHtml(APP(`${HUD_TAG}<script>window.x = 1</script>`))).toEqual({ hud: true, ownInline: true })
    expect(inspectHtml(APP('<script>\n</script>'))).toMatchObject({ ownInline: true })
    // data blocks never run
    expect(inspectHtml(APP('<script type="application/ld+json">{"@type":"Organization"}</script>'))).toMatchObject({ ownInline: false })
    // an inline loader of the toolbar is the toolbar's tag
    expect(inspectHtml(APP('<script>var s=document.createElement("script");s.src="/.netlify/scripts/hud";document.head.append(s)</script>'))).toEqual({ hud: true, ownInline: false })
  })
})

describe('hostInjected', () => {
  const page = inspectHtml(APP(HUD_TAG))

  const at = 'https://owletly-demo.netlify.app/app/sales/orders'

  it('is the toolbar script, or an inline script on a page that has the toolbar and no inline script of its own', () => {
    expect(hostInjected(BLOCKED_HUD, page, at)).toBe(true)
    expect(hostInjected("Loading the script 'https://owletly-demo.netlify.app/.netlify/scripts/hud' violates the following Content Security Policy directive", page, at)).toBe(true)
    expect(hostInjected("Refused to load the script '/.netlify/scripts/hud?variant=public' because …", page, at)).toBe(true)
    expect(hostInjected(INLINE, page, at)).toBe(true)
    expect(hostInjected('Executing inline script violates the following Content Security Policy directive', page, at)).toBe(true)
  })

  it('is never anything else', () => {
    // an inline script of the page's own: every violation counts
    const own = inspectHtml(APP(`${HUD_TAG}<script>boot()</script>`))
    expect(hostInjected(BLOCKED_HUD, own, at)).toBe(false)
    expect(hostInjected(INLINE, own, at)).toBe(false)
    // no toolbar on the page: an inline-script violation is ours
    expect(hostInjected(INLINE, inspectHtml(APP()), at)).toBe(false)
    // the toolbar's path on another host is not this host's toolbar
    expect(hostInjected("Refused to load the script 'https://evil.example/.netlify/scripts/hud' because …", page, at)).toBe(false)
    expect(hostInjected(BLOCKED_HUD, page, 'https://other-site.netlify.app/app/')).toBe(false)
    // another script, a font, a connection, an inline handler
    expect(hostInjected("Refused to load the script 'https://connect.facebook.net/en_US/sdk.js' because it violates …", page, at)).toBe(false)
    expect(hostInjected("Refused to load the script 'https://owletly-demo.netlify.app/.netlify/scripts/hud.js.map/x' because …", page, at)).toBe(false)
    expect(hostInjected("Refused to connect to 'https://api.example/v1' because it violates …", page, at)).toBe(false)
    expect(hostInjected('Refused to execute inline event handler because it violates …', page, at)).toBe(false)
    expect(hostInjected(BLOCKED_HUD, null, at)).toBe(false)
    expect(hostInjected(BLOCKED_HUD, page, 'not a url')).toBe(false)
  })
})
