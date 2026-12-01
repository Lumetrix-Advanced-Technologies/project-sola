import type { Lang } from './lang'

/** Copy of the frame every public page shares. Route copy lives next to each route; failure pages in ../components/Fallbacks. */
const en = {
  langName: 'English',
  langGroup: 'Language',
  themeToDark: 'Switch to dark',
  themeToLight: 'Switch to light',
  poweredBy: 'Powered by',
  loading: 'Loading',
}

export type SharedCopy = typeof en

const bn: SharedCopy = {
  langName: 'বাংলা',
  langGroup: 'ভাষা',
  themeToDark: 'ডার্ক মোড',
  themeToLight: 'লাইট মোড',
  poweredBy: 'চালিত',
  loading: 'লোড হচ্ছে',
}

export const SHARED: Record<Lang, SharedCopy> = { en, bn }
