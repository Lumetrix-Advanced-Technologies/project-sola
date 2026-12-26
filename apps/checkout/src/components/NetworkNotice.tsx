import type { Lang } from '../lib/lang'
import { NETWORK_NOTICE, NETWORK_NOTICE_VERSION, NOTICE_PRIVACY_URL, noticeParts } from '../lib/networkNotice'

/**
 * "How your information is used" (D-1686): the shopper fraud-check notice at the foot of every shopper page, in the
 * page's language, the shop's name in bold. It is the `#privacy` the shop's footer points to. The version it shows is
 * what the checkout page sends with the order (`NETWORK_NOTICE_VERSION`).
 */
export function NetworkNotice({ lang, shop }: { lang: Lang; shop: string | undefined }) {
  const copy = NETWORK_NOTICE[lang]
  return (
    <section id="privacy" aria-labelledby="privacy-heading" data-notice-version={NETWORK_NOTICE_VERSION} lang={lang} className="flex flex-col gap-1 pb-3 leading-5">
      <h2 id="privacy-heading" className="text-xs font-medium text-fg-muted">
        {copy.heading}
      </h2>
      <p className="max-w-[68ch]">
        {noticeParts(lang, shop).map((p, i) =>
          p.kind === 'shop' ? (
            <strong key={i} className="font-medium text-fg-muted">
              {p.text}
            </strong>
          ) : (
            <span key={i}>{p.text}</span>
          ),
        )}{' '}
        <a href={NOTICE_PRIVACY_URL} target="_blank" rel="noopener noreferrer" className="text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
          {copy.link}
        </a>
      </p>
    </section>
  )
}
