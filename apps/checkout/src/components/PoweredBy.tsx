import { Wordmark } from '@owletly/ui'
import { SHARED } from '../lib/copy'
import type { Lang } from '../lib/lang'

/**
 * "Powered by owletly" (D-587): a small muted line with the wordmark at its minimum size, only when the shop allows
 * it. A line, not a link: the shopper is never sent away from the shop's page. Its own chunk (the generated wordmark
 * table is ≈6 KB gzipped), fetched only when the line is shown.
 */
export default function PoweredBy({ lang }: { lang: Lang }) {
  const t = SHARED[lang]
  return (
    <span className="inline-flex items-center gap-1.5 text-fg-subtle">
      {t.poweredBefore ? <span>{t.poweredBefore}</span> : null}
      <Wordmark size={11} title="owletly" className="shrink-0 opacity-80" />
      {t.poweredAfter ? <span>{t.poweredAfter}</span> : null}
    </span>
  )
}
