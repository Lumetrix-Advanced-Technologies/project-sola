import type { QueryClient } from '@tanstack/react-query'
import type { OwletlyClient } from '@owletly/sdk'
import { ops } from '@owletly/sdk/modules/ops'
import type { PlannedWrite } from '../../lib/contingency'

/**
 * Send one planned flag write through the generic, audited flag endpoints: PUT /ops/v1/flags for on / off, DELETE
 * /ops/v1/flags/{key} to remove the override at that scope. The reason goes into the audit record of every write.
 */
export function sendWrite(c: OwletlyClient, w: Pick<PlannedWrite, 'key' | 'value'>, tenantId: string | null, reason: string) {
  return w.value === null ? ops.clearFlag(c, w.key, tenantId, reason) : ops.putFlag(c, { key: w.key, value: w.value, tenant_id: tenantId, reason })
}

/** Everything the contingency panel and the flag screens show after a switch moved. */
export async function refreshAfterWrite(qc: QueryClient) {
  await qc.invalidateQueries({ queryKey: ['ops', 'payments', 'contingency'] })
  void qc.invalidateQueries({ queryKey: ['ops', 'flags'] })
  void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
}
