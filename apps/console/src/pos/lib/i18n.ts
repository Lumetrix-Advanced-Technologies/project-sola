/**
 * The POS app in Bangla and English (track B4: "mobile-first, Bangla and English"). The cashier picks the language on
 * the till (the register picker and the till's bar: বাংলা / English); it is remembered in this browser, like the
 * academy's (a per-device convenience: a till is one counter's device). The receipt follows it: a Bangla receipt
 * prints its labels in Bangla, product names as the catalogue holds them.
 *
 * Money and dates keep the console's formatting (Latin digits, as BD receipts and bank slips print them); counts in
 * Bangla sentences use Bangla digits (brand §8.4). The server's own messages (a refusal's detail) arrive in English;
 * the app shows its own text for every code it knows.
 */
import { useCallback, useSyncExternalStore } from 'react'
import { type PosCopy, en } from './copyEn'
import { bn } from './copyBn'

export type PosLang = 'en' | 'bn'

const KEY = 'owletly.pos.lang'
const listeners = new Set<() => void>()
let memory: PosLang | null = null

function read(): PosLang | null {
  try {
    const v = window.localStorage.getItem(KEY)
    if (v === 'en' || v === 'bn') return v
  } catch {
    // blocked site data: the choice lasts while the page is open
  }
  return memory
}

/** Sets the till's language (every screen re-renders in it). */
export function setPosLang(lang: PosLang): void {
  memory = lang
  try {
    window.localStorage.setItem(KEY, lang)
  } catch {
    // kept in memory only
  }
  for (const l of listeners) l()
}

function subscribe(cb: () => void): () => void {
  listeners.add(cb)
  const onStorage = (e: StorageEvent) => {
    if (e.key === KEY) cb()
  }
  window.addEventListener('storage', onStorage)
  return () => {
    listeners.delete(cb)
    window.removeEventListener('storage', onStorage)
  }
}

/** [language, setLanguage]: English until the cashier picks Bangla. */
export function usePosLang(): [PosLang, (l: PosLang) => void] {
  const lang = useSyncExternalStore<PosLang>(subscribe, () => read() ?? 'en', () => 'en')
  const set = useCallback((l: PosLang) => setPosLang(l), [])
  return [lang, set]
}

/** The copy of the till's language. */
export function usePosCopy(): PosCopy {
  return POS_COPY[usePosLang()[0]]
}

export const POS_COPY: Record<PosLang, PosCopy> = { en, bn }
