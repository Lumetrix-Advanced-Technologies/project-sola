import type { Lang } from './lang'

/** Copy of the frame every public page shares. Route copy lives next to each route; failure pages in ../components/Fallbacks. */
const en = {
  langName: 'English',
  langGroup: 'Language',
  themeToDark: 'Switch to dark',
  themeToLight: 'Switch to light',
  /** "Powered by owletly": the words around the wordmark (Bangla puts the name first). */
  poweredBefore: 'Powered by',
  poweredAfter: '',
  loading: 'Loading',
  /** Tab title before the shop is known. */
  docTitle: 'Checkout',
}

export type SharedCopy = typeof en

const bn: SharedCopy = {
  langName: 'বাংলা',
  langGroup: 'ভাষা',
  themeToDark: 'ডার্ক মোড',
  themeToLight: 'লাইট মোড',
  poweredBefore: '',
  poweredAfter: 'দ্বারা চালিত',
  loading: 'লোড হচ্ছে',
  docTitle: 'চেকআউট',
}

export const SHARED: Record<Lang, SharedCopy> = { en, bn }
