import { useQueryClient } from '@tanstack/react-query'
import type { ID } from '@owletly/sdk'
import { crmKeys } from '@owletly/sdk/modules/crm'
import { sales, salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { useOwletlyQuery } from '@owletly/sdk/react'

/** Statuses, transitions, delivery charges and feature switches (rarely changes). */
export function useSalesMeta() {
  return useOwletlyQuery(salesKeys.meta(), (c, { signal }) => sales.meta(c, { signal }), { staleTime: 10 * 60_000 })
}

/** The sales dashboard: the workspace's, or one branch's when `branchId` is set (the shell's active branch, B2). */
export function useSalesStats(branchId?: string) {
  const params = branchId ? { branch_id: branchId } : undefined
  return useOwletlyQuery(salesKeys.stats(params), (c, { signal }) => sales.stats(c, params, { signal }), { staleTime: 30_000, refetchInterval: 60_000 })
}

const SETTLED = new Set(['delivered', 'refused', 'returned', 'cancelled', 'draft'])

/**
 * One order. While it is moving (verification, shield's call or advance, courier booking happen in the
 * background), it is re-read every 10 s so the screen follows without a reload.
 */
export function useOrder(id: ID | undefined) {
  return useOwletlyQuery(salesKeys.order(id ?? ''), (c, { signal }) => sales.getOrder(c, id!, { signal }), {
    enabled: Boolean(id),
    refetchInterval: (q) => (q.state.data && !SETTLED.has(q.state.data.status) ? 10_000 : false),
  })
}

/**
 * After any order write: store the fresh order and refresh lists, stats, and the contact's crm projection
 * (stats and timeline follow sales events asynchronously, so they are invalidated, not patched).
 */
export function useOrderWritten() {
  const qc = useQueryClient()
  return (o: Order) => {
    qc.setQueryData(salesKeys.order(o.id), o)
    void qc.invalidateQueries({ queryKey: ['sales', 'orders'] })
    void qc.invalidateQueries({ queryKey: salesKeys.stats() })
    void qc.invalidateQueries({ queryKey: ['sales', 'returns'] })
    if (o.contact_id) void qc.invalidateQueries({ queryKey: crmKeys.contact(o.contact_id) })
  }
}
