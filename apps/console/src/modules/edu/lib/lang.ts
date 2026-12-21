import { useCallback, useSyncExternalStore } from 'react'
import { safeStorage } from '@owletly/ui'
import type { EduLanguage } from '@owletly/sdk/modules/edu'

/**
 * The reader's academy language (bn / en). A per-viewer convenience kept in this browser: the workspace's
 * `settings.default_language` decides until the reader picks one, then their pick wins on every lesson.
 */
const KEY = 'owletly.console.edu.lang'
const listeners = new Set<() => void>()

export function isEduLanguage(v: unknown): v is EduLanguage {
  return v === 'bn' || v === 'en'
}

export function storedLanguage(): EduLanguage | null {
  const v = safeStorage.get(KEY)
  return isEduLanguage(v) ? v : null
}

export function setStoredLanguage(lang: EduLanguage): void {
  safeStorage.set(KEY, lang)
  for (const l of listeners) l()
}

function subscribe(cb: () => void): () => void {
  listeners.add(cb)
  const onStorage = (e: StorageEvent) => {
    if (e.key === KEY) cb()
  }
  if (typeof window !== 'undefined') window.addEventListener('storage', onStorage)
  return () => {
    listeners.delete(cb)
    if (typeof window !== 'undefined') window.removeEventListener('storage', onStorage)
  }
}

/** [language, setLanguage]. `fallback` is the workspace default (English until the settings load). */
export function useEduLanguage(fallback: EduLanguage = 'en'): [EduLanguage, (l: EduLanguage) => void] {
  const stored = useSyncExternalStore(subscribe, storedLanguage, () => null)
  const set = useCallback((l: EduLanguage) => setStoredLanguage(l), [])
  return [stored ?? fallback, set]
}

const BN_DIGITS = '০১২৩৪৫৬৭৮৯'

/** Latin digits → Bengali digits (brand §8.4: amounts, quantities and durations in Bangla copy). */
export function bnDigits(v: number | string): string {
  return String(v).replace(/[0-9]/g, (d) => BN_DIGITS[Number(d)]!)
}

/** "4 min" / "৪ মিনিট"; an hour or more as "1 h 15 min" / "১ ঘণ্টা ১৫ মিনিট". */
export function minutesLabel(minutes: number, lang: EduLanguage): string {
  const m = Math.max(0, Math.round(minutes))
  const h = Math.floor(m / 60)
  const rest = m % 60
  if (lang === 'bn') {
    if (h === 0) return `${bnDigits(m)} মিনিট`
    return rest ? `${bnDigits(h)} ঘণ্টা ${bnDigits(rest)} মিনিট` : `${bnDigits(h)} ঘণ্টা`
  }
  if (h === 0) return `${m} min`
  return rest ? `${h} h ${rest} min` : `${h} h`
}

/** Words the academy shows in both languages (the content itself comes from the API in both). */
export const EDU_COPY = {
  en: {
    lessons: (n: number) => `${n} ${n === 1 ? 'lesson' : 'lessons'}`,
    done: (d: number, n: number) => `${d} of ${n} done`,
    notStarted: 'Not started',
    completed: 'Completed',
    started: 'In progress',
    quiz: 'Quiz',
    read: 'read',
    beginner: 'Beginner',
    intermediate: 'Intermediate',
    advanced: 'Advanced',
  },
  bn: {
    lessons: (n: number) => `${bnDigits(n)}টি পাঠ`,
    done: (d: number, n: number) => `${bnDigits(n)}টির মধ্যে ${bnDigits(d)}টি শেষ`,
    notStarted: 'শুরু হয়নি',
    completed: 'শেষ',
    started: 'চলছে',
    quiz: 'কুইজ',
    read: 'পড়া',
    beginner: 'শুরুর',
    intermediate: 'মাঝারি',
    advanced: 'উন্নত',
  },
} as const

/**
 * The text of a bilingual field pair (`title_en` / `title_bn`) in a language, falling back to the other language
 * when it is empty. Same rule as `pick` in @owletly/sdk/modules/edu, typed for the SDK's interfaces (the SDK's
 * signature wants an index signature, which interfaces do not have).
 */
export function pick(obj: object, field: string, lang: EduLanguage): string {
  const rec = obj as Record<string, unknown>
  const want = rec[`${field}_${lang}`]
  const other = rec[`${field}_${lang === 'bn' ? 'en' : 'bn'}`]
  return typeof want === 'string' && want !== '' ? want : typeof other === 'string' ? other : ''
}
