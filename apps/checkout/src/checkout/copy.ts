import { use, useEffect, useState } from 'react'
import { initialLang, onLangIntent, type Lang } from '../lib/lang'
import type { CheckoutCopy } from './copy.en'

export type { CheckoutCopy }

/**
 * Checkout copy is split per language (Bengali text is three bytes a character): the visitor's language starts
 * loading as soon as the app boots, the other one when they reach for the language switch.
 */
const cache: Partial<Record<Lang, CheckoutCopy>> = {}
const pending: Partial<Record<Lang, Promise<CheckoutCopy>>> = {}

export function loadCheckoutCopy(lang: Lang): Promise<CheckoutCopy> {
  pending[lang] ??= (lang === 'bn' ? import('./copy.bn') : import('./copy.en')).then((m) => (cache[lang] = m.default))
  return pending[lang]
}

/** The copy for `lang`; suspends until it has loaded (the language switch runs in a transition, so no flash). */
export function useCheckoutCopy(lang: Lang): CheckoutCopy {
  return cache[lang] ?? use(loadCheckoutCopy(lang))
}

/** The copy if it has loaded, else undefined and a re-render once it has (never suspends). */
export function useLoadedCheckoutCopy(lang: Lang): CheckoutCopy | undefined {
  const [, loaded] = useState(0)
  const copy = cache[lang]
  useEffect(() => {
    if (copy) return
    let alive = true
    void loadCheckoutCopy(lang).then(() => alive && loaded((n) => n + 1))
    return () => {
      alive = false
    }
  }, [copy, lang])
  return copy
}

void loadCheckoutCopy(initialLang())
onLangIntent((l) => void loadCheckoutCopy(l))
