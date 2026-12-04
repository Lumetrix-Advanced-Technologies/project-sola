import type { ReactNode } from 'react'
import { TriangleAlert } from 'lucide-react'
import { Button } from '@owletly/ui'
import { Notice } from './bits'
import type { CheckoutCopy } from './copy'

/** The summary column beside the form on wide screens, with its own "Place order" / "Continue to payment" (the phone bar is hidden there). */
export default function DesktopSummary({
  t,
  summary,
  banner,
  errorText,
  pending,
  disabled,
  online = false,
  expires,
}: {
  t: CheckoutCopy
  summary: ReactNode
  banner: string | null
  errorText: string | null
  pending: boolean
  disabled: boolean
  /** A pay-now choice is selected: the button leads to the payment page. */
  online?: boolean
  expires: ReactNode
}) {
  return (
    <aside className="sticky top-6 hidden lg:block" aria-label={t.summary}>
      <div className="rounded-xl border border-line bg-surface p-5 shadow-sm">
        <h2 className="mb-4 font-display text-md font-medium text-fg">{t.summary}</h2>
        {summary}
        {banner ? (
          <Notice tone="error" className="mt-4">
            {banner}
          </Notice>
        ) : errorText ? (
          <p role="alert" className="mt-4 flex items-start gap-1.5 text-sm font-medium text-down">
            <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
            {errorText}
          </p>
        ) : null}
        <Button type="submit" variant="accent" size="xl" fullWidth className="mt-5" loading={pending} disabled={disabled}>
          {pending ? (online ? t.placingPay : t.placing) : online ? t.ctaPay : t.ctaPlace}
        </Button>
      </div>
      {expires}
    </aside>
  )
}
