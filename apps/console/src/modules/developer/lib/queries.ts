import { useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import type { ID } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys } from '@owletly/sdk/modules/connect'
import { developer, developerKeys, type DeliveryStatus, type WebhookDelivery } from '@owletly/sdk/modules/developer'
import { useCursorList } from '../../crm/shared/paging'
import { isActive, isMcpKey } from './scopes'

/** Every API key of the workspace (revoked ones included: they stay listed for the record). */
export function useKeys(enabled = true) {
  const q = useOwletlyQuery(developerKeys.keys(), (c, { signal }) => developer.listKeys(c, { signal }), { staleTime: 15_000, enabled })
  const rows = useMemo(() => q.data?.data ?? [], [q.data])
  return {
    ...q,
    active: useMemo(() => rows.filter(isActive), [rows]),
    revoked: useMemo(() => rows.filter((k) => !isActive(k)), [rows]),
    mcp: useMemo(() => rows.filter((k) => isActive(k) && isMcpKey(k)), [rows]),
  }
}

export function useEventTypes(enabled = true) {
  return useOwletlyQuery(['developer', 'webhook-events'], (c, { signal }) => developer.listEventTypes(c, { signal }), { staleTime: 10 * 60_000, enabled })
}

export function useEndpoints(enabled = true) {
  return useOwletlyQuery(developerKeys.endpoints(), (c, { signal }) => developer.listEndpoints(c, { signal }), { staleTime: 10_000, enabled })
}

export function useEndpoint(id: ID | undefined) {
  return useOwletlyQuery([...developerKeys.endpoints(), id ?? ''], (c, { signal }) => developer.getEndpoint(c, id!, { signal }), {
    enabled: Boolean(id),
    staleTime: 5_000,
  })
}

/** An endpoint's delivery log, newest first; re-read every 5 s while something is still on its way. */
export function useDeliveries(endpointId: ID, status: DeliveryStatus | '') {
  const params = status ? { status, limit: 25 } : { limit: 25 }
  const [poll, setPoll] = useState(false)
  const list = useCursorList<WebhookDelivery>(
    developerKeys.deliveries(endpointId, params),
    (c, cursor, signal) => developer.listDeliveries(c, endpointId, { ...params, cursor }, { signal }),
    { staleTime: 5_000, refetchInterval: poll ? 5_000 : undefined },
  )
  const anyPending = Boolean(list.rows?.some((d) => d.status === 'pending'))
  // adjust during render (no effect round trip): poll only while a delivery is on its way
  if (anyPending !== poll) setPoll(anyPending)
  return list
}

export function useMcpTools(enabled = true) {
  return useOwletlyQuery(developerKeys.tools(), (c, { signal }) => developer.listMcpTools(c, { signal }), { staleTime: 10 * 60_000, enabled })
}

/** Whether the workspace's integrations run in test (simulator) mode: webhooks then accept http and local receivers. */
export function useIntegrationsMode(enabled = true) {
  const q = useOwletlyQuery(connectKeys.platforms(), (c, { signal }) => connect.listPlatforms(c, { signal }), { staleTime: 60_000, enabled, retry: false })
  return q.data?.mode
}

export function useRefreshDeveloper() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: developerKeys.all })
}
