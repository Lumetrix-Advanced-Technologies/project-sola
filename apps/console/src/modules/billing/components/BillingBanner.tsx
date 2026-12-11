import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { CalendarClock, Lock, TriangleAlert, X } from 'lucide-react'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type Banner } from '@owletly/sdk/modules/billing'
import { IconButton, buttonClass, cn } from '@owletly/ui'
import { canReadBilling, useWorkspace } from '../../payments/lib/access'
import { formatWhen } from '../../payments/lib/time'
import { bannerDismissible, bannerKey, bannerText, bannerTone, showGlobalBanner } from '../lib/state'

function readDismissed(key: string): boolean {
  try {
    return window.sessionStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

function writeDismissed(key: string) {
  try {
    window.sessionStorage.setItem(key, '1')
  } catch {
    /* storage blocked: the banner just comes back on the next page */
  }
}

/**
 * The console-wide billing notice (trial ending, invoice due, overdue, final notice, suspended). Rendered by the
 * shell above every page for the people who can see billing (owner, admin, accountant). Hidden on the billing
 * pages, which show the full state. The pay link is public and keeps working while the workspace is suspended.
 */
export function BillingBanner() {
  const ws = useWorkspace()
  const session = useSession()
  const { pathname } = useLocation()
  // /me itself answers 403 for a suspended workspace: fall back to the roles in the session token
  const roles = ws.roles.length ? ws.roles : (session?.claims.roles ?? [])
  const allowed = canReadBilling(roles, ws.me?.permissions)
  const q = useOwletlyQuery(billingKeys.subscription(), (c, { signal }) => billing.getSubscription(c, { signal }), {
    enabled: allowed,
    staleTime: 5 * 60_000,
    refetchInterval: 15 * 60_000,
    retry: false,
  })
  const [, bump] = useState(0)

  // A suspended workspace answers 403 tenant_suspended; keep the last pay link the page knew about.
  const suspended = q.error?.code === 'tenant_suspended'
  const banner: Banner | undefined = suspended ? { ...(q.data?.banner ?? { state: 'suspended' }), state: 'suspended', severity: 'critical' } : q.data?.banner

  if (!allowed || !showGlobalBanner(banner, pathname, readDismissed) || !banner) return null

  const tone = bannerTone(banner)
  const Icon = banner.state === 'suspended' ? Lock : tone === 'info' ? CalendarClock : TriangleAlert
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const dismissible = bannerDismissible(banner)
  const payUrl = banner.pay_url ?? q.data?.open_invoice?.pay_url
  const trial = banner.state === 'trial_ending'

  return (
    <div
      role={tone === 'down' ? 'alert' : 'status'}
      className={cn(
        'flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-4 py-2.5 text-sm sm:px-6 lg:px-8',
        tone === 'down' && 'border-down/25 bg-down/8',
        tone === 'degraded' && 'border-degraded/25 bg-degraded/8',
        tone === 'info' && 'border-line bg-accent-soft/60',
      )}
    >
      <Icon className={cn('size-4 shrink-0', tone === 'down' ? 'text-down' : tone === 'degraded' ? 'text-degraded' : 'text-accent-strong')} aria-hidden="true" />
      <p className="min-w-0 flex-1 basis-56 text-fg">{bannerText(banner, fmt)}</p>
      <div className="flex shrink-0 items-center gap-2">
        {trial ? (
          <Link to="/billing/modules" className={buttonClass({ size: 'sm', variant: 'primary' })}>
            Choose modules
          </Link>
        ) : payUrl ? (
          <a href={payUrl} className={buttonClass({ size: 'sm', variant: tone === 'down' ? 'danger' : 'primary' })}>
            Pay now
          </a>
        ) : null}
        {!suspended ? (
          <Link to="/billing" className={buttonClass({ size: 'sm', variant: 'ghost' })}>
            Plan &amp; billing
          </Link>
        ) : null}
        {dismissible ? (
          <IconButton
            size="sm"
            aria-label="Hide this notice for now"
            onClick={() => {
              writeDismissed(bannerKey(banner))
              bump((n) => n + 1)
            }}
          >
            <X />
          </IconButton>
        ) : null}
      </div>
    </div>
  )
}
