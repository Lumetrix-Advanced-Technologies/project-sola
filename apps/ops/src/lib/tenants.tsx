import { useMemo } from 'react'
import { Link } from 'react-router'
import type { ID } from '@owletly/sdk'
import { ops, opsKeys, type TenantRow } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { shortId } from './format'

const LOOKUP = { limit: 200 } as const

/**
 * Every tenant (first 200, keyset order) for pickers and for turning tenant ids into names in tables.
 * GET /ops/v1/tenants is not a tenant-data read, so this is not audited.
 */
export function useTenantLookup() {
  const q = useOwletlyQuery(opsKeys.tenants(LOOKUP), (c, { signal }) => ops.listTenants(c, LOOKUP, { signal }), { staleTime: 60_000 })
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
