import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { CalendarClock, Lock, LogIn, TriangleAlert, X } from 'lucide-react'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type Banner } from '@owletly/sdk/modules/billing'
import { Button, IconButton, buttonClass, cn } from '@owletly/ui'
import { canReadBilling, useWorkspace } from '../../payments/lib/access'
import { formatWhen } from '../../payments/lib/time'
import { useSignInAgain } from '../../../shell/SuspendedWorkspace'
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
 * BUG-0438: a session that was open when the workspace was suspended, and never saw its pay link (a reload, a new tab),
 * gets "Sign in again to pay" instead: the owner's new sign-in answers with the link. On the billing pages too, whose
 * every read is refused then.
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
  const signInAgain = useSignInAgain()

  // A suspended workspace answers 403 tenant_suspended; keep the last pay link the page knew about (not its message,
  // which described the state before the suspension, such as the final notice)
  const suspended = q.error?.code === 'tenant_suspended'
  const banner: Banner | undefined = suspended ? { ...(q.data?.banner ?? { state: 'suspended' }), state: 'suspended', severity: 'critical', message: undefined } : q.data?.banner
  const payUrl = banner?.pay_url ?? q.data?.open_invoice?.pay_url
  // no pay link known and no way to read one in this session: only signing in again shows it (to the owner)
  const stuck = suspended && !payUrl

  if (!allowed || !banner || !(stuck || showGlobalBanner(banner, pathname, readDismissed))) return null

  const tone = bannerTone(banner)
  const Icon = banner.state === 'suspended' ? Lock : tone === 'info' ? CalendarClock : TriangleAlert
  const fmt = (iso: string) => formatWhen(iso, 'date', ws.timeZone)
  const dismissible = bannerDismissible(banner)
  const trial = banner.state === 'trial_ending'
  const owner = roles.includes('owner')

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
      <p className="min-w-0 flex-1 basis-56 text-fg">
        {bannerText(banner, fmt)}
        {stuck ? (owner ? ' Sign in again to get the link to pay it.' : ' Ask the workspace owner to pay it: signing in again shows them the link.') : null}
      </p>
      <div className="flex shrink-0 items-center gap-2">
        {trial ? (
          <Link to="/billing/modules" className={buttonClass({ size: 'sm', variant: 'primary' })}>
            Choose modules
          </Link>
        ) : payUrl ? (
          <a href={payUrl} className={buttonClass({ size: 'sm', variant: tone === 'down' ? 'danger' : 'primary' })}>
            Pay now
          </a>
        ) : stuck && owner ? (
          <Button size="sm" variant="danger" icon={<LogIn aria-hidden="true" />} onClick={signInAgain}>
            Sign in again to pay
          </Button>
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
