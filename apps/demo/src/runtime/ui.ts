import type { DemoApp } from '../fixtures'
import { BANNER_TEXT, DEMO_PARTS } from './parts'
import './demo.css'

const BAR_ID = 'owl-demo-bar'
const TOASTS_ID = 'owl-demo-toasts'

/** The persistent top banner (built with the DOM: it lives outside the app's React tree and survives its re-renders). */
export function showBanner(app: DemoApp): void {
  document.documentElement.classList.add('owl-demo')
  if (document.getElementById(BAR_ID)) return
  const bar = document.createElement('div')
  bar.id = BAR_ID
  bar.className = 'owl-demo-bar'
  bar.setAttribute('role', 'region')
  bar.setAttribute('aria-label', 'Demo notice')
  const dot = document.createElement('span')
  dot.className = 'owl-demo-bar__dot'
  dot.setAttribute('aria-hidden', 'true')
  const text = document.createElement('span')
  text.className = 'owl-demo-bar__text'
  text.textContent = BANNER_TEXT
  const nav = document.createElement('nav')
  nav.className = 'owl-demo-bar__nav'
  nav.setAttribute('aria-label', 'Demo parts')
  for (const part of DEMO_PARTS) {
    const a = document.createElement('a')
    a.href = part.href
    a.textContent = part.label
    if (part.app === app) a.setAttribute('aria-current', 'page')
    nav.append(a)
  }
  bar.append(dot, text, nav)
  document.body.prepend(bar)
}

const recent = new Map<string, number>()

/**
 * A short notice from the mock layer (a write that is not saved, a screen outside the recording). The same message
 * shows at most once every 4 seconds, so a page firing several requests raises one toast.
 */
export function toast(message: string, opts: { tone?: 'info' | 'warn'; title?: string } = {}): void {
  const key = `${opts.title ?? ''}|${message}`
  const now = Date.now()
  if ((recent.get(key) ?? 0) > now - 4000) return
  recent.set(key, now)
  let host = document.getElementById(TOASTS_ID)
  if (!host) {
    host = document.createElement('div')
    host.id = TOASTS_ID
    host.className = 'owl-demo-toasts'
    host.setAttribute('role', 'status')
    host.setAttribute('aria-live', 'polite')
    document.body.append(host)
  }
  const el = document.createElement('div')
  el.className = 'owl-demo-toast'
  el.dataset.tone = opts.tone ?? 'warn'
  const dot = document.createElement('span')
  dot.className = 'owl-demo-toast__dot'
  dot.setAttribute('aria-hidden', 'true')
  const body = document.createElement('span')
  if (opts.title) {
    const strong = document.createElement('strong')
    strong.textContent = `${opts.title} `
    body.append(strong)
  }
  body.append(document.createTextNode(message))
  el.append(dot, body)
  host.append(el)
  while (host.children.length > 3) host.firstElementChild?.remove()
  window.setTimeout(() => {
    el.dataset.leaving = ''
    window.setTimeout(() => el.remove(), 200)
  }, 4200)
}
