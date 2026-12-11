/**
 * Manifest actions from the ops pages (POST /ops/v1/modules/{module}/actions/{key}): audited by owletly-core with the
 * operator, the input and the reason. A dangerous action carries the operator's confirmation. Read-type actions (lists
 * and queues) are read on demand only, never polled: each run is an audited action.
 */
import type { QueryKey } from '@tanstack/react-query'
import type { OwletlyClient } from '@owletly/sdk'
import { ops } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'

export interface RunOptions {
  tenantId?: string | null
  reason?: string
  /** Dangerous actions are refused without it (the operator confirmed in a dialog). */
  confirm?: boolean
}

export async function runAction<T>(c: OwletlyClient, module: string, key: string, input: unknown, opts: RunOptions = {}): Promise<T> {
  const res = await ops.runAction(c, module, key, {
    input,
    tenant_id: opts.tenantId ?? null,
    confirm: opts.confirm || undefined,
    reason: opts.reason?.trim() || undefined,
  })
  return res.result as T
}

/** A read-type action as a query (run when the view opens or the operator refreshes; never on a timer or on focus). */
export function useReadAction<T>(queryKey: QueryKey, module: string, key: string, input: unknown, opts: { enabled?: boolean; tenantId?: string | null } = {}) {
  return useOwletlyQuery<T>(queryKey, (c) => runAction<T>(c, module, key, input, { tenantId: opts.tenantId }), {
    enabled: opts.enabled ?? true,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
}

/** Query keys of the Phase 2 ops desks (one root, so a write can refresh them together). */
export const deskKeys = {
  all: ['ops', 'desk'] as const,
  fx: (month: string) => ['ops', 'desk', 'fx', month] as const,
  months: () => ['ops', 'desk', 'revenue-months'] as const,
  withholding: () => ['ops', 'desk', 'withholding'] as const,
  refunds: (status: string) => ['ops', 'desk', 'refunds', status] as const,
  assist: (status: string) => ['ops', 'desk', 'assist', status] as const,
  oauthClients: () => ['ops', 'desk', 'oauth-clients'] as const,
  taxChanges: () => ['ops', 'desk', 'tax-rate-changes'] as const,
  feedback: (params: object) => ['ops', 'desk', 'feedback', params] as const,
  feedbackItem: (id: string, reason: string) => ['ops', 'desk', 'feedback', 'item', id, reason] as const,
}
