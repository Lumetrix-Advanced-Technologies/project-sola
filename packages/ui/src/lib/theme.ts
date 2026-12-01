import { useCallback, useSyncExternalStore } from 'react'
import { safeStorage } from './storage'

export type Theme = 'light' | 'dark'

const listeners = new Set<() => void>()

function read(): Theme {
  if (typeof document === 'undefined') return 'light'
  return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light'
}

/**
 * Apply the stored theme (or the app default) to <html data-theme>. Call once before render.
 * Each app passes its own storage key so console (cream) and ops (ink) remember separately.
 */
export function initTheme(storageKey: string, fallback: Theme): Theme {
  const stored = safeStorage.get(storageKey)
  const theme: Theme = stored === 'dark' || stored === 'light' ? stored : fallback
  document.documentElement.dataset.theme = theme
  return theme
}

export function setTheme(storageKey: string, theme: Theme): void {
  document.documentElement.dataset.theme = theme
  safeStorage.set(storageKey, theme)
  listeners.forEach((l) => l())
}

function subscribe(cb: () => void): () => void {
  listeners.add(cb)
  return () => listeners.delete(cb)
}

export function useTheme(storageKey: string): [Theme, (t: Theme) => void, () => void] {
  const theme = useSyncExternalStore(subscribe, read, () => 'light' as Theme)
  const set = useCallback((t: Theme) => setTheme(storageKey, t), [storageKey])
  const toggle = useCallback(() => setTheme(storageKey, read() === 'dark' ? 'light' : 'dark'), [storageKey])
  return [theme, set, toggle]
}

/** Read-only view of the active theme (re-renders when any app toggles it). */
export function useCurrentTheme(): Theme {
  return useSyncExternalStore(subscribe, read, () => 'light' as Theme)
}
