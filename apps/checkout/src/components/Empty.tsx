import type { ReactNode } from 'react'
import { ShopperFace } from './ShopperFace'

/**
 * Nothing to show (a dead link, a failed load, an unavailable product): the quiet shop-neutral face, what happened
 * and the next step. The shopper pages' stand-in for @owletly/ui's EmptyState, whose owl is owletly's mascot and never
 * appears to shoppers (brand §9, D-587).
 */
export function Empty({ title, description, icon, action }: { title: ReactNode; description?: ReactNode; icon?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center px-6 py-16 text-center">
      <div className="relative mb-5">
        <ShopperFace mood="still" size={64} className="text-fg-faint" />
        {icon ? (
          <span className="absolute -right-3 -top-1 flex size-7 items-center justify-center rounded-full border border-line bg-surface text-fg-muted shadow-xs [&_svg]:size-3.5" aria-hidden="true">
            {icon}
          </span>
        ) : null}
      </div>
      <h1 className="font-display text-lg font-medium text-fg">{title}</h1>
      {description ? <p className="mt-1.5 max-w-md text-sm text-fg-muted">{description}</p> : null}
      {action ? <div className="mt-5 flex flex-wrap items-center justify-center gap-2">{action}</div> : null}
    </div>
  )
}
