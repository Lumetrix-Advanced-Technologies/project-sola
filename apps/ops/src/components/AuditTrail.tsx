import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronDown, History } from 'lucide-react'
import { ops, opsKeys, type AuditEntry } from '@owletly/sdk/modules/ops'
import { Badge, DateTime, DiffPreview, JsonViewer, Skeleton, buttonClass, cn, diffValues, type JSONSchema } from '@owletly/ui'
import { ProblemNotice } from './QueryState'
import { auditedKey, useAuditedQuery } from '../lib/audited'
import { useAccessReason } from '../lib/access'

export interface AuditFilter {
  /** One tenant's entries. This read is itself audited (ops.tenant_data.viewed) with the access reason. */
  tenant_id?: string
  resource?: string
  resource_id?: string
  action?: string
  module?: string
  actor?: string
}

const EMPTY_SCHEMA: JSONSchema = { type: 'object' }

/** "ops.kill_switch.engaged" → "kill switch engaged" (the module prefix shows separately). */
export function actionLabel(action: string): string {
  const parts = action.split('.')
  const rest = parts.length > 1 ? parts.slice(1) : parts
  return rest.join(' ').replace(/_/g, ' ')
}

export function actorLabel(a: AuditEntry['actor']): string {
  if (!a) return 'Unknown'
  return a.name || a.id || a.type
}

function isObj(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}

/** Reason recorded with the change, wherever ops put it (before.reason, after.reason, after.request.reason). */
export function auditReason(e: AuditEntry): string | null {
  for (const doc of [e.after, e.before]) {
    if (!isObj(doc)) continue
    if (typeof doc.reason === 'string' && doc.reason) return doc.reason
    const req = doc.request
    if (isObj(req) && typeof req.reason === 'string' && req.reason) return req.reason
  }
  return null
}

/** Before → after for one audit entry: a field diff when both sides are documents, raw JSON otherwise. */
export function AuditDiff({ entry }: { entry: AuditEntry }) {
  const { before, after } = entry
  if (isObj(before) && isObj(after)) {
    const changes = diffValues(before, after)
    if (changes.length) return <DiffPreview schema={EMPTY_SCHEMA} changes={changes} />
  }
  if (before === undefined && after === undefined) return <p className="text-sm text-fg-subtle">No document was recorded with this entry.</p>
  return (
    <div className="grid gap-3 md:grid-cols-2">
      <div>
        <p className="mb-1.5 text-xs font-medium text-fg-subtle">Before</p>
        {before === undefined ? <p className="text-sm text-fg-subtle">Nothing</p> : <JsonViewer value={before} maxHeight={260} expandDepth={2} />}
      </div>
      <div>
        <p className="mb-1.5 text-xs font-medium text-fg-subtle">After</p>
        {after === undefined ? <p className="text-sm text-fg-subtle">Nothing</p> : <JsonViewer value={after} maxHeight={260} expandDepth={2} />}
      </div>
    </div>
  )
}

function auditHref(f: AuditFilter): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(f)) if (v) sp.set(k, v)
  return `/audit?${sp.toString()}`
}

/**
 * "Who changed this, and when": the latest audit entries for one resource, newest first, each
 * expandable to its before/after. Used beside every control that writes.
 */
export function AuditTrail({
  filter,
  title = 'Change history',
  limit = 5,
  match,
  className,
}: {
  filter: AuditFilter
  title?: string
  limit?: number
  /** Client-side narrowing when the API filter is broader than the resource (e.g. one module's kill switches). */
  match?: (e: AuditEntry) => boolean
  className?: string
}) {
  const fetchLimit = match ? Math.max(limit * 6, 30) : limit
  const { reason } = useAccessReason()
  // one tenant's trail is an audited read: the reason it sends is in the key, so another reason reads (and is recorded) again
  const sentReason = filter.tenant_id ? reason : undefined
  const q = useAuditedQuery(
    auditedKey(opsKeys.audit({ ...filter, limit: fetchLimit, trail: true }), sentReason),
    (c) => ops.listAudit(c, { ...filter, limit: fetchLimit, reason: sentReason || undefined }),
    { staleTime: 10_000 },
  )
  const [open, setOpen] = useState<string | null>(null)
  const rows = (q.data?.data ?? []).filter((e) => (match ? match(e) : true)).slice(0, limit)

  return (
    <section className={cn('rounded-lg border border-line bg-surface', className)} aria-label={title}>
      <header className="flex items-center justify-between gap-3 border-b border-line px-4 py-2.5">
        <h3 className="flex items-center gap-2 text-sm font-medium text-fg">
          <History className="size-4 text-fg-subtle" aria-hidden="true" />
          {title}
        </h3>
        <Link to={auditHref(filter)} className={buttonClass({ variant: 'link', size: 'sm' })}>
          Full audit log
        </Link>
      </header>
      {q.isPending ? (
        <div className="flex flex-col gap-2 p-4">
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-4 w-1/2" />
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} compact className="m-3" />
      ) : rows.length === 0 ? (
        <p className="px-4 py-3.5 text-sm text-fg-subtle">No changes recorded yet.</p>
      ) : (
        <ol className="divide-y divide-line">
          {rows.map((e) => {
            const expanded = open === e.id
            const reason = auditReason(e)
            return (
              <li key={e.id}>
                <button
                  type="button"
                  aria-expanded={expanded}
                  onClick={() => setOpen(expanded ? null : e.id)}
                  className="flex w-full items-start gap-3 px-4 py-2.5 text-left outline-none hover:bg-fg/3 focus-visible:bg-fg/4"
                >
                  <div className="min-w-0 flex-1">
                    <p className="text-sm text-fg">
                      <span className="font-medium">{actorLabel(e.actor)}</span> <span className="text-fg-muted">{actionLabel(e.action)}</span>
                    </p>
                    <p className="mt-0.5 flex flex-wrap items-center gap-x-2 text-xs text-fg-subtle">
                      <DateTime value={e.at} format="relative" />
                      {reason ? <span className="truncate">“{reason}”</span> : null}
                    </p>
                  </div>
                  {e.actor?.type === 'system' ? <Badge>system</Badge> : null}
                  <ChevronDown className={cn('mt-0.5 size-4 shrink-0 text-fg-subtle transition-transform', expanded && 'rotate-180')} aria-hidden="true" />
                </button>
                {expanded ? (
                  <div className="px-4 pb-4">
                    <p className="mb-2 text-xs text-fg-subtle">
                      <DateTime value={e.at} format="datetime" /> · <span className="font-mono">{e.action}</span>
                    </p>
                    <AuditDiff entry={e} />
                  </div>
                ) : null}
              </li>
            )
          })}
        </ol>
      )}
    </section>
  )
}
