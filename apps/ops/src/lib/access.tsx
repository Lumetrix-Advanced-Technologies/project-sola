import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import { ops, opsKeys, type OpsMe } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'

/** Ops permission keys (services/core/internal/modules/ops, GET /ops/v1/me). */
export type OpsPermission =
  | 'ops.overview.read'
  | 'ops.maintenance.manage'
  | 'ops.module.read'
  | 'ops.settings.read'
  | 'ops.settings.write'
  | 'ops.flag.read'
  | 'ops.flag.write'
  | 'ops.action.run'
  | 'ops.kill_switch.manage'
  | 'ops.event.read'
  | 'ops.event.replay'
  | 'ops.job.read'
  | 'ops.job.manage'
  | 'ops.tenant.read'
  | 'ops.tenant.manage'
  | 'ops.billing.read'
  | 'ops.audit.read'
  | 'ops.incident.read'
  | 'ops.incident.manage'
  | 'ops.kb.read'
  | 'ops.system.read'
  | 'ops.integration.read'
  | 'ops.edu.read'
  | 'ops.edu.manage'
  | 'ops.training_export.run'

/** The signed-in operator: identity, read-only flag and effective ops permissions. */
export function useOpsMe() {
  return useOwletlyQuery(opsKeys.me(), (c, { signal }) => ops.me(c, { signal }), { staleTime: 60_000 })
}

/**
 * Permission check for hiding or disabling controls. While /me is loading nothing is allowed (fail
 * closed); the server enforces every permission anyway.
 */
export function useCan(): (perm: OpsPermission) => boolean {
  const me = useOpsMe()
  const perms = me.data?.permissions
  return useCallback((perm: OpsPermission) => Boolean(perms?.includes(perm)), [perms])
}

export function isReadOnly(me: OpsMe | undefined): boolean {
  return Boolean(me?.read_only)
}

/** Shown as a tooltip / help on controls an operator cannot use. */
export const NO_PERMISSION = 'Your operator account is read-only for this. Ask a platform owner to change read_only_operators.'

// ─────────────────────────── access reason ───────────────────────────

/**
 * Reads of one tenant's data are audited (ops.tenant_data.viewed). Operators state why once per
 * session (an incident code or ticket); every audited read sends it as `reason`.
 */
interface ReasonCtx {
  reason: string
  setReason: (r: string) => void
}

const ReasonContext = createContext<ReasonCtx | null>(null)
const REASON_KEY = 'owletly.ops.access-reason'

/** sessionStorage that never throws (private mode, blocked storage): the reason lasts for this tab only. */
const session = {
  get(): string {
    try {
      return window.sessionStorage.getItem(REASON_KEY) ?? ''
    } catch {
      return ''
    }
  },
  set(v: string) {
    try {
      if (v) window.sessionStorage.setItem(REASON_KEY, v)
      else window.sessionStorage.removeItem(REASON_KEY)
    } catch {
      /* ignore */
    }
  },
}

export function AccessReasonProvider({ children }: { children: ReactNode }) {
  const [reason, setReasonState] = useState(session.get)
  const setReason = useCallback((r: string) => {
    const v = r.trim().slice(0, 200)
    setReasonState(v)
    session.set(v)
  }, [])
  const value = useMemo(() => ({ reason, setReason }), [reason, setReason])
  return <ReasonContext.Provider value={value}>{children}</ReasonContext.Provider>
}

/** The operator's stated reason for tenant-data reads ('' when none was given). */
export function useAccessReason(): ReasonCtx {
  return useContext(ReasonContext) ?? { reason: '', setReason: () => undefined }
}
