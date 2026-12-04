import { formatDateTime, formatMoney, toBengaliDigits } from '@owletly/ui'
import { useCallback, useEffect, useState, useTransition } from 'react'

export type Lang = 'en' | 'bn'

const KEY = 'owletly.checkout.lang'

/** Remembered choice, else Bengali when the phone is set to Bengali, else English. */
export function initialLang(): Lang {
  try {
    const stored = localStorage.getItem(KEY)
    if (stored === 'en' || stored === 'bn') return stored
  } catch {
    /* storage blocked */
  }
  return typeof navigator !== 'undefined' && navigator.language?.toLowerCase().startsWith('bn') ? 'bn' : 'en'
}

const intents = new Set<(l: Lang) => void>()

/** Register a loader to warm up when the shopper reaches for a language (hover, focus, touch). */
export function onLangIntent(fn: (l: Lang) => void): void {
  intents.add(fn)
}

export function langIntent(l: Lang): void {
  intents.forEach((f) => f(l))
}

/**
 * The page language. Switching runs in a transition: copy that still has to load keeps the current screen
 * (and everything typed into it) on display until the new language is ready.
 */
export function useLang(): [Lang, (l: Lang) => void] {
  const [lang, setLangState] = useState<Lang>(initialLang)
  const [, startTransition] = useTransition()
  const set = useCallback((l: Lang) => {
    try {
      localStorage.setItem(KEY, l)
    } catch {
      /* storage blocked: the choice lasts for this visit */
    }
    langIntent(l)
    startTransition(() => setLangState(l))
  }, [])
  useEffect(() => {
    document.documentElement.lang = lang
  }, [lang])
  return [lang, set]
}

/** Shoppers' formatting rules (brand §10.5): Bengali digits for amounts, counts and dates; Latin for IDs and phones. */
export interface Fmt {
  lang: Lang
  money: (minor: number, currency?: string) => string
  num: (n: number | string) => string
  date: (iso: string | Date, style?: 'date' | 'datetime' | 'time') => string
  /** Pick the Bengali text when it exists and the page is in Bengali. */
  pick: (en: string | undefined, bn: string | undefined) => string
}

export function fmtFor(lang: Lang): Fmt {
  const bn = lang === 'bn'
  return {
    lang,
    money: (minor, currency = 'BDT') => formatMoney(minor, { currency, fraction: 'auto', numerals: bn ? 'beng' : 'latn' }),
    num: (n) => (bn ? toBengaliDigits(String(n)) : String(n)),
    date: (iso, style = 'datetime') => formatDateTime(iso, style, { locale: bn ? 'bn-BD' : 'en-GB' }),
    pick: (en, bnText) => (bn && bnText?.trim() ? bnText : (en ?? bnText ?? '')),
  }
}
