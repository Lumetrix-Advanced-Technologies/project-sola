/**
 * privacy — the privacy requests of a workspace and their operators' view (beta E7, 2026-12-23).
 * Server: services/core/internal/modules/identity (export.go, close.go) and ops (privacy.go);
 * docs: kb/architecture/security.md §6.7, kb/runbooks/privacy.md.
 *
 * Three surfaces, one module:
 *
 *  1. OWNER (`/v1/identity/privacy…`, bearer token of a signed-in OWNER; API keys and connected assistants are
 *     refused with 403 `user_required` / `owner_required`). "Export my workspace" queues one archive a day
 *     (409 `export_too_soon` carries `next_allowed_at`); the console shows the signed `download_url` while it works
 *     (24 hours from `finished_at`). "Close workspace" asks for an emailed confirmation, then deletes everything 30
 *     days later (`scheduled_for`); any owner cancels until then (409 `closure_not_cancellable` once the purge
 *     started). `kept` names what stays: Owletly's own invoices to the merchant, for the statutory period.
 *  2. PUBLIC (`/public/v1/identity/privacy/…`, no credentials). `confirmClosure` takes the token of the emailed
 *     link (`/settings/privacy?closure=<token>`); every refusal is 401 `invalid_token`. The export link itself is a
 *     plain GET the browser follows (`download_url`), never called through the client.
 *  3. OPS (`/ops/v1/privacy/…`, platform operators). Every workspace closure with the reason a purge is waiting,
 *     the recent exports (never a link), and a cancel on the owner's request to privacy@ (`reason` = the ticket).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID } from '../types'
import type { ClosureInput, ClosureListParams, PrivacyView, WorkspaceClosure, WorkspaceClosureView, WorkspaceExport, WorkspaceExportView } from '../generated/privacy.generated'
export type * from '../generated/privacy.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const OWNER = '/v1/identity/privacy'
const PUB = '/public/v1/identity/privacy'
const OPS = '/ops/v1/privacy'

export const privacy = {
  // owner
  get: (c: OwletlyClient, opts?: Opts) => c.get<PrivacyView>(OWNER, opts),
  requestExport: (c: OwletlyClient, opts?: Opts) => c.post<WorkspaceExport>(`${OWNER}/exports`, undefined, opts),
  requestClosure: (c: OwletlyClient, input?: ClosureInput, opts?: Opts) => c.post<WorkspaceClosure>(`${OWNER}/closure`, input ?? {}, opts),
  cancelClosure: (c: OwletlyClient, opts?: Opts) => c.delete<WorkspaceClosure>(`${OWNER}/closure`, opts),

  // public (the emailed link)
  confirmClosure: (c: OwletlyClient, token: string, opts?: Omit<Opts, 'auth'>) =>
    c.post<WorkspaceClosure>(`${PUB}/closure/confirm`, { token }, { ...opts, auth: false }),

  // ops
  listClosures: (c: OwletlyClient, params?: ClosureListParams, opts?: Opts) =>
    c.get<{ data: WorkspaceClosureView[] }>(`${OPS}/closures`, {
      ...opts,
      query: { status: params?.status?.length ? params.status.join(',') : undefined, limit: params?.limit },
    }),
  listExports: (c: OwletlyClient, params?: { limit?: number }, opts?: Opts) =>
    c.get<{ data: WorkspaceExportView[] }>(`${OPS}/exports`, { ...opts, query: { limit: params?.limit } }),
  opsCancelClosure: (c: OwletlyClient, workspaceId: ID, reason: string, opts?: Opts) =>
    c.post<WorkspaceClosureView>(`${OPS}/closures/${encodeURIComponent(workspaceId)}/cancel`, { reason }, opts),
}

/** Query keys (TanStack Query) — owner view per tenant, ops lists. */
export const privacyKeys = {
  all: ['privacy'] as const,
  view: () => ['privacy', 'view'] as const,
  opsClosures: (params?: ClosureListParams) => ['privacy', 'ops', 'closures', params ?? {}] as const,
  opsExports: (limit?: number) => ['privacy', 'ops', 'exports', limit ?? 0] as const,
}

/** The token of a confirmation link (`/settings/privacy?closure=<token>`), or null. */
export function closureTokenFromSearch(search: string): string | null {
  const t = new URLSearchParams(search).get('closure')
  return t && t.length >= 40 ? t : null
}

/** Whether an export can be downloaded right now (ready, link not past). */
export function exportDownloadable(x: WorkspaceExport | null | undefined, now: Date = new Date()): boolean {
  return Boolean(x && x.status === 'ready' && x.download_url && (!x.expires_at || new Date(x.expires_at).getTime() > now.getTime()))
}

/** Whether a closure is still cancellable by an owner (before the purge). */
export function closureCancellable(c: WorkspaceClosure | WorkspaceClosureView | null | undefined): boolean {
  return Boolean(c && (c.status === 'pending_confirmation' || c.status === 'scheduled'))
}
