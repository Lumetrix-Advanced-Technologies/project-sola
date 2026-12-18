import type { DemoApp } from '../fixtures'
import { BANNER_SHORT, BANNER_TEXT, DEMO_PARTS, RESET_LABEL } from './parts'
import './demo.css'

const BAR_ID = 'owl-demo-bar'
const RESET_ID = 'owl-demo-reset'
const TOASTS_ID = 'owl-demo-toasts'

/**
 * The persistent top banner (built with the DOM: it lives outside the app's React tree and survives its re-renders),
 * with the "Reset demo" button that forgets this tab's changes (`onReset`).
 */
export function showBanner(app: DemoApp, opts: { onReset?: () => void } = {}): void {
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
  const long = document.createElement('span')
  long.className = 'owl-demo-bar__long'
  long.textContent = BANNER_TEXT
  const short = document.createElement('span')
  short.className = 'owl-demo-bar__short'
  short.textContent = BANNER_SHORT
  text.append(long, short)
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
  bar.append(dot, text)
  if (opts.onReset) {
    const reset = document.createElement('button')
    reset.id = RESET_ID
    reset.type = 'button'
    reset.className = 'owl-demo-bar__reset'
    reset.textContent = RESET_LABEL
    reset.title = 'Forget what you created, edited or deleted in this tab and show the sample data again'
    const onReset = opts.onReset
    reset.addEventListener('click', () => onReset())
    bar.append(reset)
  }
  bar.append(nav)
  document.body.prepend(bar)
}

/** Marks the banner's "Reset demo" button while this tab holds changes of its own. */
export function markChanged(changed: boolean): void {
  const reset = document.getElementById(RESET_ID)
  if (!reset) return
  if (changed) reset.dataset.changed = ''
  else delete reset.dataset.changed
}

const recent = new Map<string, number>()

/**
 * A short notice from the mock layer (a change kept in this tab, an action that is only accepted, a screen outside the
 * recording). The same message shows at most once every 4 seconds, so a page firing several requests raises one toast.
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
