import { useQueries } from '@tanstack/react-query'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { useOwletlyClient } from '@owletly/sdk/react'

/**
 * Customer names for the ids on screen. Plays and vouchers carry only `contact_id` and crm has no batch lookup,
 * so this reads each distinct customer once (cached for five minutes, shared with the crm screens' key) and caps
 * the fan-out at the first 60 distinct ids. Missing names fall back to the short id.
 */
export function useContactNames(ids: Array<string | undefined | null>): Map<string, string> {
  const client = useOwletlyClient()
  const unique = [...new Set(ids.filter((x): x is string => Boolean(x)))].slice(0, 60)
  const results = useQueries({
    queries: unique.map((id) => ({
      queryKey: crmKeys.contact(id),
      queryFn: ({ signal }: { signal: AbortSignal }) => crm.getContact(client, id, { signal }),
      staleTime: 5 * 60_000,
      retry: false,
    })),
  })
  const out = new Map<string, string>()
  unique.forEach((id, i) => {
    const name = results[i]?.data?.name
    if (name) out.set(id, name)
  })
  return out
}
