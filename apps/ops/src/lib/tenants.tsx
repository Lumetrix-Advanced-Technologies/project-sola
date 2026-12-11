import { useMemo } from 'react'
import { Link } from 'react-router'
import type { ID, OwletlyClient, Page } from '@owletly/sdk'
import { ops, opsKeys, type TenantRow } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { shortId } from './format'

/** GET /ops/v1/tenants answers at most 200 a page (ops http.go). */
const PAGE = 200
/** The lookup stops after this many pages (5,000 workspaces) and says there are more (`truncated`). */
export const LOOKUP_MAX_PAGES = 25
export const LOOKUP_MAX = PAGE * LOOKUP_MAX_PAGES

/**
 * Every workspace for the lookup: page after page of GET /ops/v1/tenants (keyset cursor) until the last, at most
 * LOOKUP_MAX_PAGES pages; `next_cursor` is left set when it stopped early (review 2 gap: only the first 200 were read,
 * so later workspaces showed as short ids and pickers could not offer them). Exported for tests.
 */
export async function fetchTenantLookup(c: OwletlyClient, signal?: AbortSignal): Promise<Page<TenantRow>> {
  const data: TenantRow[] = []
  let cursor: string | undefined
  for (let i = 0; i < LOOKUP_MAX_PAGES; i++) {
    const page = await ops.listTenants(c, { limit: PAGE, cursor }, { signal })
    data.push(...page.data)
    if (!page.next_cursor) return { data, next_cursor: null }
    cursor = page.next_cursor
  }
  return { data, next_cursor: cursor ?? null }
}

/**
 * Every tenant (up to LOOKUP_MAX, keyset order) for pickers and for turning tenant ids into names in tables.
 * GET /ops/v1/tenants is not a tenant-data read, so this is not audited.
 */
export function useTenantLookup() {
  const q = useOwletlyQuery(opsKeys.tenants({ lookup: 'all' }), (c, { signal }) => fetchTenantLookup(c, signal), { staleTime: 60_000 })
  const byId = useMemo(() => new Map<ID, TenantRow>((q.data?.data ?? []).map((t) => [t.id, t])), [q.data])
  return { ...q, tenants: q.data?.data ?? [], byId, truncated: Boolean(q.data?.next_cursor) }
}

/** A tenant id as a link to its page, named when known. `null` reads as the platform scope. */
export function TenantRef({ id, byId, globalLabel = 'All tenants' }: { id: ID | null | undefined; byId: Map<ID, TenantRow>; globalLabel?: string }) {
  if (!id) return <span className="text-fg-subtle">{globalLabel}</span>
  const t = byId.get(id)
  return (
    <Link to={`/tenants/${id}`} className="text-fg underline-offset-2 hover:underline" title={id}>
      {t ? t.name : <span className="font-mono text-xs">{shortId(id)}</span>}
    </Link>
  )
}
