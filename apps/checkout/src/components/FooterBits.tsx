import { Moon, Sun } from 'lucide-react'
import { Wordmark, type WordmarkProduct } from '@sola/ui'
import { SHARED } from '../lib/copy'
import type { Lang } from '../lib/lang'
import { toggleTheme, useThemeName } from '../lib/themeToggle'

/**
 * The footer's wordmark and the light / dark override. Loaded after the page (it sits below the fold, and the
 * generated wordmark table covers every product), so it never delays the first paint.
 */
export default function FooterBits({ product, lang }: { product: WordmarkProduct; lang: Lang }) {
  return (
    <>
      <Wordmark product={product} size={11} className="shrink-0 text-fg" />
      <ThemeToggle lang={lang} />
    </>
  )
}

function ThemeToggle({ lang }: { lang: Lang }) {
  const theme = useThemeName()
  const t = SHARED[lang]
  const label = theme === 'dark' ? t.themeToLight : t.themeToDark
  return (
    <button
      type="button"
      onClick={toggleTheme}
      aria-label={label}
      title={label}
      className="order-last ml-auto flex size-11 shrink-0 items-center justify-center rounded-full text-fg-subtle transition-colors hover:bg-surface-2 hover:text-fg [&_svg]:size-4"
    >
      {theme === 'dark' ? <Sun strokeWidth={1.75} /> : <Moon strokeWidth={1.75} />}
    </button>
  )
}
