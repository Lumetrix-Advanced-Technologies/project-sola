import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Skeleton, cn } from '@owletly/ui'
import { formatBdPhone, langOf } from '../lib/text'

/**
 * A contact's name, fetched lazily and cached (rows in a page share one request per contact).
 * Falls back to a short id when crm is unavailable, so a table never breaks on it.
 */
export function ContactName({
  id,
  withPhone,
  markTest,
  className,
}: {
  id: string | null | undefined
  withPhone?: boolean
  /** Say so when the contact is a "Try the agent" customer (crm tag `sandbox`), so test traffic is not mistaken for sales. */
  markTest?: boolean
  className?: string
}) {
  const q = useOwletlyQuery(crmKeys.contact(id ?? ''), (c, { signal }) => crm.getContact(c, id!, { signal }), {
    enabled: Boolean(id),
    staleTime: 5 * 60_000,
  })
  if (!id) return <span className={cn('text-fg-faint', className)}>No contact</span>
  if (q.isPending) return <Skeleton className="h-3.5 w-24" />
  if (!q.data) return <span className={cn('font-mono text-xs text-fg-subtle', className)} title={id}>{id.slice(0, 8)}</span>
  const name = q.data.name || 'Unnamed contact'
  const test = markTest && (q.data.tags ?? []).includes('sandbox')
  return (
    <span className={cn('flex min-w-0 flex-col', className)}>
      <span lang={langOf(name)} className="truncate text-fg">
        {name}
      </span>
      {test ? (
        <span className="text-xs text-fg-subtle">Test customer, from Try the agent</span>
      ) : withPhone && q.data.phone ? (
        <span className="text-xs tabular-nums text-fg-subtle">{formatBdPhone(q.data.phone)}</span>
      ) : null}
    </span>
  )
}
