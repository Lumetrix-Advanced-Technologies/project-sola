import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { Coins, TriangleAlert, X } from 'lucide-react'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { billing, billingKeys } from '@owletly/sdk/modules/billing'
import { IconButton, buttonClass, cn } from '@owletly/ui'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { showTokenBanner, tokenBanner, tokenBannerKey } from '../lib/tokens'

function hidden(key: string): boolean {
  try {
    return window.sessionStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

function hide(key: string) {
  try {
    window.sessionStorage.setItem(key, '1')
  } catch {
    /* storage blocked: the notice comes back on the next page */
  }
}

/**
 * The console-wide action-token notice (ADR-0027 §6): the balance is running low, or used up. Shown above every page to
 * the people who can see billing (owner, admin, accountant), never while tokens are not counted (`off`), and kept off the
 * billing pages, which show the balance themselves. A low balance can be hidden for the day; a used-up balance in
 * `enforce` cannot (the AI has handed chats to people). Orders never stop, and the notice says so.
 */
export function TokenBanner() {
  const ws = useWorkspace()
  const session = useSession()
  const { pathname } = useLocation()
  const roles = ws.roles.length ? ws.roles : (session?.claims.roles ?? [])
  const allowed = canReadBilling(roles, ws.me?.permissions)
  const owner = canManageBilling(roles, ws.me?.permissions)
  const q = useOwletlyQuery(billingKeys.tokens(), (c, { signal }) => billing.getTokens(c, { signal }), {
    enabled: allowed,
    staleTime: 5 * 60_000,
    refetchInterval: 15 * 60_000,
    retry: false,
  })
  const [, bump] = useState(0)
  const copy = tokenBanner(q.data)
  if (!allowed || !copy || !showTokenBanner(pathname)) return null
  const key = tokenBannerKey(copy.level)
  if (copy.dismissible && hidden(key)) return null

  return (
    <div
      role={copy.tone === 'down' ? 'alert' : 'status'}
      className={cn(
        'flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-4 py-2.5 text-sm sm:px-6 lg:px-8',
        copy.tone === 'down' ? 'border-down/25 bg-down/8' : 'border-degraded/25 bg-degraded/8',
      )}
    >
      {copy.tone === 'down' ? (
        <TriangleAlert className="size-4 shrink-0 text-down" aria-hidden="true" />
      ) : (
        <Coins className="size-4 shrink-0 text-degraded" aria-hidden="true" />
      )}
      <p className="min-w-0 flex-1 basis-56 text-fg">
        <span className="font-medium">{copy.title}.</span> {copy.text}
      </p>
      <div className="flex shrink-0 items-center gap-2">
        <Link to="/billing/tokens#packs" className={buttonClass({ size: 'sm', variant: copy.tone === 'down' ? 'danger' : 'primary' })}>
          {owner ? 'Top up' : 'See tokens'}
        </Link>
        {copy.dismissible ? (
          <IconButton
            size="sm"
            aria-label="Hide this notice for today"
            onClick={() => {
              hide(key)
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
