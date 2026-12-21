/**
 * What the static host adds to the demo's pages (kb/runbooks/demo.md §4.3, §8). On its own hosts (*.netlify.app)
 * Netlify injects its toolbar into every HTML page, `<script async src="/.netlify/scripts/hud?…">`, which our Content
 * Security Policy blocks, as it should. The smoke checks (scripts/smoke.ts) tell that violation from one of our own:
 * pure functions, unit tested (hosted.test.ts).
 */

/** Netlify's toolbar script, as a tag's src or a loader's text refers to it. */
const HUD = /\/\.netlify\/scripts\/hud(?=[?#"'\s]|$)/
const HUD_PATH = '/.netlify/scripts/hud'

/** What a served page's HTML holds: the injected toolbar tag, and an inline script of its own (the tag removed). */
export interface PageHtml {
  hud: boolean
  ownInline: boolean
}

export function inspectHtml(html: string): PageHtml {
  const scripts = [...html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script\s*>/gi)].map(([, attrs = '', body = '']) => ({ attrs, body }))
  const injected = (s: { attrs: string; body: string }) => HUD.test(s.attrs) || HUD.test(s.body)
  // data blocks (JSON) never run; any other script without a src is inline
  const inline = (s: { attrs: string; body: string }) => !/\bsrc\s*=/i.test(s.attrs) && !/\btype\s*=\s*["']?application\/(?:ld\+)?json/i.test(s.attrs)
  return { hud: scripts.some(injected), ownInline: scripts.some((s) => !injected(s) && inline(s)) }
}

/**
 * Whether a CSP violation (the browser's console message) on the page at `pageUrl` is the host's and not ours: the
 * toolbar script itself, served by that page's own host (the same origin: a script of that path anywhere else is not
 * the host's), or an inline script on a page that carries the toolbar tag; and only when the page's own HTML (`html`,
 * the injected tag removed) has no inline script, so the inline one can only be the host's. Chromium words it "Refused
 * to load the script '…'" or, newer, "Loading the script '…' violates …"; likewise for inline scripts.
 */
export function hostInjected(text: string, html: PageHtml | null, pageUrl: string): boolean {
  if (!html || html.ownInline) return false
  const blocked = /(?:Refused to load the script|Loading the script) '([^']+)'/.exec(text)?.[1]
  if (blocked) {
    try {
      const page = new URL(pageUrl)
      const script = new URL(blocked, page)
      return script.origin === page.origin && script.pathname === HUD_PATH
    } catch {
      return false
    }
  }
  return html.hud && /Refused to execute inline script|Executing inline script violates/.test(text)
}
