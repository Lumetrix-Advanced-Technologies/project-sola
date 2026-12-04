import { lazy, Suspense } from 'react'
import { Skeleton } from '@owletly/ui'
import { CheckoutRoute } from './checkout/CheckoutRoute'
import { Shell } from './components/Shell'
import { NoLink, PageSkeleton } from './components/States'
import { SHARED } from './lib/copy'
import { useDocTitle } from './lib/hooks'
import { useLang } from './lib/lang'
import { parseRoute, usePathname } from './lib/route'

// try (model-viewer + three.js), play and the payment simulator's TEST page are separate chunks: a checkout visit
// never downloads them.
const TryRoute = lazy(() => import('./try/TryRoute'))
const PlayRoute = lazy(() => import('./play/PlayRoute'))
const SimRoute = lazy(() => import('./sim/SimRoute'))

export function App() {
  const [lang, setLang] = useLang()
  const route = parseRoute(usePathname())

  if (route.name === 'order') {
    return (
      <Suspense
        fallback={
          <Shell merchant={null} pending lang={lang} onLang={setLang}>
            <PageSkeleton lang={lang} />
          </Shell>
        }
      >
        <CheckoutRoute token={route.token} lang={lang} onLang={setLang} />
      </Suspense>
    )
  }
  if (route.name === 'sim') {
    return (
      <Suspense fallback={<div className="min-h-dvh" aria-busy="true" />}>
        <SimRoute token={route.token} lang={lang} onLang={setLang} />
      </Suspense>
    )
  }
  if (route.name === 'try' || route.name === 'play') {
    // The route chunk brings its own skeleton; until it arrives, a neutral one (title and a large block).
    const fallback = (
      <Shell merchant={null} pending lang={lang} onLang={setLang}>
        <div className="flex min-h-[70svh] flex-col items-center gap-3 pt-2" aria-busy="true">
          <Skeleton className="h-7 w-2/3" />
          <Skeleton className="h-4 w-1/2" />
          <Skeleton className="mt-6 aspect-square w-full max-w-[340px] rounded-2xl" />
        </div>
      </Shell>
    )
    return (
      <Suspense fallback={fallback}>
        {route.name === 'try' ? <TryRoute token={route.token} lang={lang} onLang={setLang} /> : <PlayRoute token={route.token} lang={lang} onLang={setLang} />}
      </Suspense>
    )
  }
  return <Nowhere lang={lang} onLang={setLang} />
}

function Nowhere({ lang, onLang }: { lang: 'en' | 'bn'; onLang: (l: 'en' | 'bn') => void }) {
  useDocTitle(SHARED[lang].docTitle)
  return (
    <Shell merchant={null} lang={lang} onLang={onLang}>
      <NoLink lang={lang} />
    </Shell>
  )
}
