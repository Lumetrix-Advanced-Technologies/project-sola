import { Link, useLocation } from 'react-router'
import { X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { eduKeys, type Summary } from '@owletly/sdk/modules/edu'
import { IconButton, OwlDot, Tooltip } from '@owletly/ui'
import { minutesLabel, useEduLanguage, pick } from '../lib/lang'
import { tipPlaceFor } from '../lib/tips'
import { useDismissTip, useTips } from '../lib/queries'

/**
 * One contextual owlEDU tip on a product area's main screen (GET /v1/edu/tips for the screen's product and
 * context): the most relevant lesson the person has not opened, with its length, a link and "Not now" (which tells
 * the server, so the tip does not come back). Renders nothing when tips are off, none are left, or the request
 * fails: learning never gets in the way of work. It appears without motion: it is part of the page, not an alert.
 */
export function LearnTip() {
  const { pathname } = useLocation()
  const place = tipPlaceFor(pathname)
  const tips = useTips(place ? { product: place.product, context: place.context, limit: 1 } : null)
  const dismiss = useDismissTip()
  // the reader's academy language; before they pick one, the workspace default if the academy already told us
  const qc = useQueryClient()
  const [lang] = useEduLanguage(qc.getQueryData<Summary>(eduKeys.progress())?.settings.default_language ?? 'en')
  const tip = tips.data?.enabled ? tips.data.data[0] : undefined
  if (!place || !tip) return null
  const title = pick(tip, 'title', lang)
  return (
    <aside aria-label="Learn" className="flex items-center gap-3 border-b border-line bg-surface/70 py-1.5 pl-4 pr-2 text-sm sm:pl-6 lg:pl-8 lg:pr-6">
      <OwlDot product="edu" size={16} />
      <p className="min-w-0 flex-1 truncate text-fg-muted">
        <span className="font-medium text-[var(--color-p-edu-text)]">Learn</span>{' '}
        <Link
          to={`/edu/lessons/${encodeURIComponent(tip.slug)}`}
          lang={lang}
          className={`rounded-sm text-fg underline decoration-line-strong underline-offset-4 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-focus ${lang === 'bn' ? 'font-bengali' : ''}`}
        >
          {title}
        </Link>{' '}
        <span className="whitespace-nowrap text-fg-subtle">({minutesLabel(tip.minutes, 'en')})</span>
      </p>
      <Tooltip content="Not now">
        <IconButton size="sm" aria-label={`Not now: hide the tip “${title}”`} loading={dismiss.isPending} onClick={() => dismiss.mutate(tip.id)}>
          <X />
        </IconButton>
      </Tooltip>
    </aside>
  )
}
