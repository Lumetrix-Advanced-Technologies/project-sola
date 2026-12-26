import { ops, opsKeys } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { useAccessReason } from '../../lib/access'
import { connectKeys, connectReads, type InboxQuery, type RunsQuery } from '../../lib/connectReads'
import { type OrderLinkFilter } from '../../lib/connectRuns'
import { useAuditedQuery } from '../../lib/audited'
import { useAuditedPaged, usePaged } from '../../lib/paged'

/**
 * The connect pages' reads. Global ones (platforms, app credentials, data deletion requests, privacy reviews) need
 * ops.integration.read and are not audited. Everything under one workspace is an audited tenant-data read: it sends the
 * operator's access reason, and the reason is part of the cache key so a new reason reads (and is recorded) again. They
 * go through useAuditedQuery / useAuditedPaged: one operator action is one audited read, StrictMode's dev remount too.
 */

/**
 * Audit entries by action prefix (newest first, at most 200). With a tenant this is a read of that tenant's data, so it
 * is itself audited with the operator's access reason. Since run 4 only the assistants' MCP write calls are read this
 * way: they are an audit trail by nature, not state rebuilt from it.
 */
export function useAuditByAction(action: string, tenantId?: string | null, opts?: { enabled?: boolean; limit?: number }) {
  const { reason } = useAccessReason()
  const params = { action, tenant_id: tenantId ?? undefined, limit: opts?.limit ?? 200 }
  return useAuditedQuery(
    [...opsKeys.audit({ ...params, view: 'connect' }), tenantId ? reason : ''],
    (c) => ops.listAudit(c, { ...params, reason: tenantId ? reason || undefined : undefined }),
    { staleTime: 15_000, enabled: opts?.enabled ?? true },
  )
}

/** Every platform profile: pinned API version, live gate, live adapter registered, app configured, flag, counts. */
export function usePlatforms() {
  return useOwletlyQuery(connectKeys.platforms(), (c, { signal }) => connectReads.platforms(c, { signal }), { staleTime: 30_000 })
}

/** owletly's app at each platform: client id, masked hints, the variable each secret came from. */
export function useAppCredentials() {
  return useOwletlyQuery(connectKeys.appCredentials(), (c, { signal }) => connectReads.appCredentials(c, { signal }), { staleTime: 30_000 })
}

/** Connections waiting for an operator's privacy review, across workspaces. */
export function usePrivacyReviews() {
  return useOwletlyQuery(connectKeys.privacyReviews(), (c, { signal }) => connectReads.privacyReviews(c, {}, { signal }), { staleTime: 15_000, refetchInterval: 60_000 })
}

/** Meta data deletion requests, newest first, keyset-paged by requested_at. */
export function useDataDeletions(status: string | null) {
  return usePaged(connectKeys.dataDeletions({ status }), (c, before, signal) => connectReads.dataDeletions(c, { status, before, limit: 25 }, { signal }), { staleTime: 15_000 })
}

/** One workspace's connections, disconnected ones included (audited). */
export function useTenantConnections(tenantId: string | null) {
  const { reason } = useAccessReason()
  return useAuditedQuery(
    [...connectKeys.tenant(tenantId ?? ''), 'connections', reason],
    (c) => connectReads.connections(c, tenantId as string, { reason: reason || undefined }),
    { staleTime: 15_000, enabled: Boolean(tenantId) },
  )
}

/** One connection with its credentials view (hints), settings, privacy review and counts (audited). */
export function useConnectionDetail(tenantId: string, connectionId: string) {
  const { reason } = useAccessReason()
  return useAuditedQuery(
    [...connectKeys.tenant(tenantId), 'connection', connectionId, reason],
    (c) => connectReads.connection(c, tenantId, connectionId, { reason: reason || undefined }),
    { staleTime: 10_000 },
  )
}

/** A connection's sync runs with their error text, newest first, 25 a page (audited). */
export function useSyncRuns(tenantId: string, connectionId: string, f: Pick<RunsQuery, 'status' | 'kind'>) {
  const { reason } = useAccessReason()
  return useAuditedPaged(
    [...connectKeys.tenant(tenantId), 'runs', connectionId, { status: f.status ?? null, kind: f.kind ?? null }, reason],
    (c, cursor) => connectReads.runs(c, tenantId, connectionId, { reason: reason || undefined, status: f.status, kind: f.kind, limit: 25, cursor }),
    { staleTime: 10_000 },
  )
}

/** A connection's webhook inbox with replay eligibility, newest first, 25 a page (audited). */
export function useInbox(tenantId: string, connectionId: string, f: Pick<InboxQuery, 'status' | 'topic'>) {
  const { reason } = useAccessReason()
  return useAuditedPaged(
    [...connectKeys.tenant(tenantId), 'webhooks', connectionId, { status: f.status ?? null, topic: f.topic ?? null }, reason],
    (c, cursor) => connectReads.webhooks(c, tenantId, connectionId, { reason: reason || undefined, status: f.status, topic: f.topic, limit: 25, cursor }),
    { staleTime: 10_000 },
  )
}

/** What a connection gave up on: dead webhooks and its dead connect.* jobs (audited). */
export function useDeadLetters(tenantId: string, connectionId: string) {
  const { reason } = useAccessReason()
  return useAuditedQuery(
    [...connectKeys.tenant(tenantId), 'dead-letters', connectionId, reason],
    (c) => connectReads.deadLetters(c, tenantId, connectionId, { reason: reason || undefined }),
    { staleTime: 10_000 },
  )
}

/**
 * A connection's order imports: failed ones by default, with the import error, attempts and any dismissal; 25 a page
 * (audited, resource connect.order_links). Ops dismisses a failed one at the owner's request (connect.dismiss_import).
 */
export function useOrderLinks(tenantId: string, connectionId: string, status: OrderLinkFilter) {
  const { reason } = useAccessReason()
  return useAuditedPaged(
    [...connectKeys.tenant(tenantId), 'order-links', connectionId, { status }, reason],
    (c, cursor) => connectReads.orderLinks(c, tenantId, connectionId, { reason: reason || undefined, status, limit: 25, cursor }),
    { staleTime: 10_000 },
  )
}

/**
 * Connections of every workspace, disconnected ones included: ids, states and failed-import counts, no names (not a
 * read of any workspace's data, so not audited). The health check lists only live connections.
 */
export function useAllConnections(enabled = true) {
  return useOwletlyQuery(connectKeys.allConnections({ limit: 500 }), (c, { signal }) => connectReads.allConnections(c, { limit: 500 }, { signal }), { staleTime: 30_000, enabled })
}

/** One workspace's Meta logins (no name, a masked id), assets, Conversions API and catalog connections (audited). */
export function useTenantMeta(tenantId: string) {
  const { reason } = useAccessReason()
  return useAuditedQuery([...connectKeys.tenant(tenantId), 'meta', reason], (c) => connectReads.meta(c, tenantId, { reason: reason || undefined }), { staleTime: 15_000 })
}

/** One workspace's API keys: prefix, scopes, roles, created, last used, revoked (audited). */
export function useTenantApiKeys(tenantId: string) {
  const { reason } = useAccessReason()
  return useAuditedQuery([...connectKeys.tenant(tenantId), 'api-keys', reason], (c) => connectReads.apiKeys(c, tenantId, { reason: reason || undefined }), { staleTime: 15_000 })
}
