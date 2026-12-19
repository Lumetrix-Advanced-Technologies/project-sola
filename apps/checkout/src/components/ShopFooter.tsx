import { lazy, Suspense, useState } from 'react'
import type { PolicyKind } from '@owletly/sdk/modules/checkout'
import type { Lang } from '../lib/lang'
import { SITE } from '../lib/siteCopy'
import type { ShopSite } from './Shell'

const PolicySheet = lazy(() => import('./PolicySheet'))

/** The dialable number of a phone as the shop wrote it ("০১৭১২-৩৪৫৬৭৮" → tel:01712345678). */
export function telHref(phone: string): string {
  const ascii = phone.replace(/[০-৯]/g, (c) => String(c.charCodeAt(0) - 0x09e6))
  return `tel:${ascii.replace(/[^\d+]/g, '')}`
}

/**
 * The shop's own content at the foot of its pages (BUG-0600; SSLCommerz's website review): the policies it published
 * (each opens over the page) and who the seller is — legal name, business identity number, address, phone, e-mail —
 * exactly as the shop entered them. Only what the shop gave is shown; nothing stands in for what it did not.
 */
export default function ShopFooter({ site, lang }: { site: ShopSite; lang: Lang }) {
  const s = SITE[lang]
  const [open, setOpen] = useState<PolicyKind | null>(null)
  const id = site.identity
  const seller = Boolean(site.legal_name || id || site.address || site.phone || site.email)
  return (
    <div className="flex flex-col gap-3 border-t border-line pb-2 pt-5">
      {site.policies.length ? (
        <nav aria-label={s.footerPolicies}>
          <ul className="-mx-1 flex flex-wrap gap-x-3 gap-y-0.5">
            {site.policies.map((p) => (
              <li key={p.kind}>
                <button
                  type="button"
                  onClick={() => setOpen(p.kind)}
                  className="h-9 rounded-sm px-1 text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg hover:decoration-fg"
                >
                  {s.policy[p.kind]}
                </button>
              </li>
            ))}
          </ul>
        </nav>
      ) : null}
      {seller ? (
        <address className="flex flex-col gap-0.5 not-italic leading-5">
          {site.legal_name ? (
            <span>
              {s.soldBy}: <span className="text-fg-muted">{site.legal_name}</span>
            </span>
          ) : null}
          {id ? (
            <span>
              {lang === 'bn' ? id.label_bn : id.label}: <span className="text-fg-muted">{id.number}</span>
            </span>
          ) : null}
          {site.address ? <span>{site.address}</span> : null}
          {site.phone || site.email ? (
            <span className="flex flex-wrap gap-x-3">
              {site.phone ? (
                <span>
                  {s.phone}:{' '}
                  <a href={telHref(site.phone)} className="text-fg-muted underline-offset-4 hover:underline">
                    {site.phone}
                  </a>
                </span>
              ) : null}
              {site.email ? (
                <span>
                  {s.email}:{' '}
                  <a href={`mailto:${site.email}`} className="text-fg-muted underline-offset-4 hover:underline">
                    {site.email}
                  </a>
                </span>
              ) : null}
            </span>
          ) : null}
        </address>
      ) : null}
      {open ? (
        <Suspense fallback={null}>
          <PolicySheet token={site.token} kind={open} version={site.policies.find((p) => p.kind === open)?.version} lang={lang} onClose={() => setOpen(null)} />
        </Suspense>
      ) : null}
    </div>
  )
}
