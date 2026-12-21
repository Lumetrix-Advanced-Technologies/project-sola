/**
 * The shopper's page follows the phone's light / dark setting (brand §7.3) with a manual override that is
 * remembered on this device. Tokens switch on <html data-theme>.
 */
export type ThemeName = 'light' | 'dark'

export const THEME_KEY = 'owletly.checkout.theme'
/** Re-render hooks for the theme toggle (lib/themeToggle). */
export const themeListeners = new Set<() => void>()

function stored(): ThemeName | null {
  try {
    const v = localStorage.getItem(THEME_KEY)
    return v === 'light' || v === 'dark' ? v : null
  } catch {
    return null
  }
}

function system(): ThemeName {
  return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

export function applyTheme(t: ThemeName) {
  const root = document.documentElement
  root.dataset.theme = t
  // Browser chrome (address bar) follows the page background token.
  const bg = getComputedStyle(root).getPropertyValue('--color-bg').trim()
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', bg || (t === 'dark' ? 'black' : 'white'))
  themeListeners.forEach((f) => f())
}

/** Call once before the first render. */
export function initTheme(): void {
  applyTheme(stored() ?? system())
  if (typeof matchMedia === 'function') {
    matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
      if (!stored()) applyTheme(system())
    })
  }
}
