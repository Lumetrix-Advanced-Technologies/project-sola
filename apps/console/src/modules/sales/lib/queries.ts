import { useQueryClient } from '@tanstack/react-query'
import type { ID } from '@sola/sdk'
import { crmKeys } from '@sola/sdk/modules/crm'
import { sales, salesKeys, type Order } from '@sola/sdk/modules/sales'
import { useSolaQuery } from '@sola/sdk/react'

/** Statuses, transitions, delivery charges and feature switches (rarely changes). */
export function useSalesMeta() {
  return useSolaQuery(salesKeys.meta(), (c, { signal }) => sales.meta(c, { signal }), { staleTime: 10 * 60_000 })
}

export function useSalesStats() {
  return useSolaQuery(salesKeys.stats(), (c, { signal }) => sales.stats(c, { signal }), { staleTime: 30_000, refetchInterval: 60_000 })
}

const SETTLED = new Set(['delivered', 'refused', 'returned', 'cancelled', 'draft'])

/**
 * One order. While it is moving (verification, shield's call or advance, courier booking happen in the
 * background), it is re-read every 10 s so the screen follows without a reload.
 */
export function useOrder(id: ID | undefined) {
  return useSolaQuery(salesKeys.order(id ?? ''), (c, { signal }) => sales.getOrder(c, id!, { signal }), {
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
