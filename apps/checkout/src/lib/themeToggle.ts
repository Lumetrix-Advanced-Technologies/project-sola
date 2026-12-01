import { useSyncExternalStore } from 'react'
import { applyTheme, THEME_KEY, themeListeners, type ThemeName } from './theme'

/** The manual light / dark override (footer button). Loaded with the footer, after the page. */
export function toggleTheme(): void {
  const next: ThemeName = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'
  try {
    localStorage.setItem(THEME_KEY, next)
  } catch {
    /* storage blocked: the override lasts for this visit */
  }
  applyTheme(next)
}

export function useThemeName(): ThemeName {
  return useSyncExternalStore(
    (cb) => {
      themeListeners.add(cb)
      return () => themeListeners.delete(cb)
    },
    () => (document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light'),
    () => 'light',
  )
}
