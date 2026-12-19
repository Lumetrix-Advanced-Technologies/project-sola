import type { PolicyKind } from '@owletly/sdk/modules/checkout'
import { checkout, checkoutKeys } from '@owletly/sdk/modules/checkout'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Dialog, Skeleton } from '@owletly/ui'
import { isBangla, paragraphsOf } from '../checkout/consent'
import { fmtFor, type Lang } from '../lib/lang'
import { SITE } from '../lib/siteCopy'

/**
 * One of the shop's published policies, read over the page (BUG-0600): a sheet, so a shopper half way through the form
 * keeps what they typed. The text is the shop's own, as it published it. Its own chunk: fetched only when opened.
 * `version` is the one the page lists: when the page learns of a newer one (the shop changed it meanwhile), the sheet
 * reads the text again instead of showing the cached one.
 */
export default function PolicySheet({ token, kind, version, lang, onClose }: { token: string; kind: PolicyKind; version?: number; lang: Lang; onClose: () => void }) {
  const s = SITE[lang]
  const f = fmtFor(lang)
  const q = useOwletlyQuery([...checkoutKeys.policy(token, kind), version ?? 0], (c, { signal }) => checkout.policy(c, token, kind, { signal }), {
    staleTime: 5 * 60_000,
    retry: false,
  })
  return (
    <Dialog
      open
      onClose={onClose}
      title={s.policy[kind]}
      description={q.data ? s.updated(f.date(q.data.published_at, 'date')) : undefined}
      size="lg"
      footer={
        <Button variant="secondary" onClick={onClose}>
          {s.close}
        </Button>
      }
    >
      {q.data ? (
        <PolicyText body={q.data.body} />
      ) : q.isError ? (
        <div role="alert" className="flex flex-col items-start gap-3 py-2 text-sm text-fg">
          <p>{s.policyFailed}</p>
          <Button size="sm" variant="secondary" onClick={() => void q.refetch()}>
            {s.retry}
          </Button>
        </div>
      ) : (
        <div role="status" aria-label={s.loadingPolicy} className="flex flex-col gap-2.5 py-2">
          <Skeleton className="h-4" />
          <Skeleton className="h-4 w-11/12" />
          <Skeleton className="h-4 w-4/5" />
        </div>
      )}
    </Dialog>
  )
}

/** The policy as the shop wrote it, paragraph by paragraph (line breaks kept). */
export function PolicyText({ body }: { body: string }) {
  return (
    <div className="flex max-w-[68ch] flex-col gap-3 pb-2 text-sm leading-6 text-fg" lang={isBangla(body) ? 'bn' : undefined}>
      {paragraphsOf(body).map((p, i) => (
        <p key={i} className="whitespace-pre-line">
          {p}
        </p>
      ))}
    </div>
  )
}
