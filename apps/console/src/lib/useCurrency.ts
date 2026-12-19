import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'

/**
 * The currency a screen types and shows money in (BUG-1024): the record's own currency when it has one (a product, a
 * price event, a purchase order, an order or a return), else the workspace's operating currency (/me tenant.currency,
 * from its country pack: AUD for an Australian workspace), the one the server gives a new record (BUG-0490). BDT only
 * until /me has answered (the console shell already fetches it, so this is a cache hit).
 */
export function useMoneyCurrency(record?: string | null): string {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  return (record || me.data?.tenant?.currency || 'BDT').toUpperCase()
}
