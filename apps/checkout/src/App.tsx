import { useEffect, useMemo, useState } from 'react'
import { CheckoutPage, Frame } from './CheckoutPage'
import { fixtureOrder } from './fixture'
import { COPY, initialLang, rememberLang, type Lang } from './i18n'
import { matchOrderToken } from './route'

export function App() {
  const [lang, setLang] = useState<Lang>(initialLang)
  const token = matchOrderToken(window.location.pathname)
  const order = useMemo(() => (token ? fixtureOrder(token) : null), [token])

  useEffect(() => {
    document.documentElement.lang = lang
    document.title = order ? `${order.merchant.name} – ${COPY[lang].title}` : 'sola'
  }, [lang, order])

  const onLang = (l: Lang) => {
    setLang(l)
    rememberLang(l)
  }

  if (!order) {
    const t = COPY[lang]
    return (
      <Frame order={null} lang={lang} onLang={onLang}>
        <section className="py-20 text-center">
          <h1 className="font-display text-xl font-semibold text-fg">{t.badLinkTitle}</h1>
          <p className="mx-auto mt-2 max-w-[34ch] text-fg-muted">{t.badLinkText}</p>
        </section>
      </Frame>
    )
  }
  return <CheckoutPage order={order} lang={lang} onLang={onLang} />
}
