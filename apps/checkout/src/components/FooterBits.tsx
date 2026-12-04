import { lazy, Suspense } from 'react'
import { Moon, Sun } from 'lucide-react'
import { SHARED } from '../lib/copy'
import type { Lang } from '../lib/lang'
import { toggleTheme, useThemeName } from '../lib/themeToggle'

const PoweredBy = lazy(() => import('./PoweredBy'))

/**
 * The footer's light / dark switch and, when the shop allows it (checkout setting show_powered_by, D-587), the small
 * "Powered by owletly" line. Loaded after the page (it sits below the fold), so it never delays the first paint.
 */
export default function FooterBits({ lang, poweredBy }: { lang: Lang; poweredBy: boolean }) {
  return (
    <>
      {poweredBy ? (
        <Suspense fallback={null}>
          <PoweredBy lang={lang} />
        </Suspense>
      ) : null}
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
      className="owl-press order-last ml-auto flex size-11 shrink-0 items-center justify-center rounded-full text-fg-subtle hover:bg-surface-2 hover:text-fg [&_svg]:size-4"
    >
      {theme === 'dark' ? <Sun strokeWidth={1.75} /> : <Moon strokeWidth={1.75} />}
    </button>
  )
}
