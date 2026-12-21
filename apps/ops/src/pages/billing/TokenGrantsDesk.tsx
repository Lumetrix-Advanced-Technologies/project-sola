import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Check, X } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DateTime, Field, Select, Textarea, useToast } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { runAction, useReadAction } from '../../lib/actions'
import { count, shortId } from '../../lib/format'
import { GRANT_KIND_LABEL, TOKEN_ACTION, type GrantRequest, type GrantResult } from '../../lib/tokens'

const STATUS = [
  { value: 'pending', label: 'Waiting' },
  { value: 'approved', label: 'Approved' },
  { value: 'rejected', label: 'Rejected' },
]

export const grantsKey = (status: string) => ['ops', 'desk', 'token-grants', status] as const

/**
 * Billing desk → Token grants (ADR-0027 §11): grants of free action tokens above the second-approver threshold wait
 * here for another operator, across workspaces. Approving adds the tokens (no value, never invoiced); the operator who
 * asked cannot decide (billing answers 403 second_approver_required). The list runs billing.list_token_grants on demand.
 */
export function TokenGrantsDesk() {
  const can = useCan()
  const canRun = can('ops.action.run')
  const [status, setStatus] = useState('pending')
  const q = useReadAction<GrantRequest[]>(grantsKey(status), 'billing', TOKEN_ACTION.listGrants, { status }, { enabled: canRun })
  const [decide, setDecide] = useState<{ g: GrantRequest; approve: boolean } | null>(null)
  if (!canRun) return <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
  const rows = q.data ?? []
  return (
    <section aria-labelledby="grants-h" className="flex flex-col gap-3">
      <SectionTitle
        id="grants-h"
        description="Free tokens above the threshold wait for a second operator. Tokens are never money: a grant has no value and is never invoiced."
        aside={<Select size="sm" aria-label="Show" value={status} onChange={(e) => setStatus(e.target.value)} options={STATUS} />}
      >
        Token grants
      </SectionTitle>
      {q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : q.isPending ? (
        <p className="text-sm text-fg-subtle">Reading…</p>
      ) : rows.length ? (
        <ul className="flex flex-col divide-y divide-line rounded-lg border border-line bg-surface" aria-label="Token grants">
          {rows.map((g) => (
            <li key={g.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-sm">
              <div className="min-w-0">
                <p className="text-fg">
                  <span className="font-medium tabular-nums">{count(g.tokens)} tokens</span> · {GRANT_KIND_LABEL[g.kind as keyof typeof GRANT_KIND_LABEL] ?? g.kind} ·{' '}
                  <Link to={`/tenants/${g.tenant_id}`} className="underline underline-offset-4">
                    workspace {shortId(g.tenant_id)}
                  </Link>
                </p>
                <p className="text-fg-muted">“{g.reason}”</p>
                <p className="text-xs text-fg-subtle">
                  Asked by {g.requested_by}, <DateTime value={g.requested_at} format="relative" />
                  {g.decided_by ? ` · decided by ${g.decided_by}` : ''}
                </p>
              </div>
              {g.status === 'pending' ? (
                <span className="flex gap-2">
                  <Button size="sm" icon={<Check />} onClick={() => setDecide({ g, approve: true })}>
                    Approve
                  </Button>
                  <Button size="sm" variant="ghost" icon={<X />} onClick={() => setDecide({ g, approve: false })}>
                    Reject
                  </Button>
                </span>
              ) : (
                <Badge tone={g.status === 'approved' ? 'ok' : 'neutral'}>{g.status === 'approved' ? 'Approved' : 'Rejected'}</Badge>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <p className="rounded-lg border border-dashed border-line px-4 py-6 text-sm text-fg-muted">{status === 'pending' ? 'No grant is waiting.' : 'None.'}</p>
      )}
      <DecideGrant decision={decide} onClose={() => setDecide(null)} />
    </section>
  )
}

function DecideGrant({ decision, onClose }: { decision: { g: GrantRequest; approve: boolean } | null; onClose: () => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const g = decision?.g
  return (
    <ConfirmDialog
      open={decision !== null}
      onClose={() => {
        setNote('')
        onClose()
      }}
      tone={decision?.approve ? 'default' : 'danger'}
      title={decision?.approve ? 'Approve this grant?' : 'Reject this grant?'}
      description={g ? `${count(g.tokens)} tokens (${GRANT_KIND_LABEL[g.kind as keyof typeof GRANT_KIND_LABEL] ?? g.kind}): “${g.reason}”, asked by ${g.requested_by}.` : undefined}
      confirmLabel={decision?.approve ? 'Approve' : 'Reject'}
      onConfirm={async () => {
        if (!g || !decision) return
        let r: GrantResult
        try {
          r = await runAction<GrantResult>(client, 'billing', TOKEN_ACTION.approve, { request_id: g.id, decision: decision.approve ? 'approve' : 'reject', ...(note.trim() ? { note: note.trim() } : {}) }, { tenantId: g.tenant_id, reason: note.trim() || undefined })
        } catch (e) {
          if (e instanceof ProblemError && e.code === 'second_approver_required') throw new Error('You asked for this grant: another operator decides it.', { cause: e })
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        await Promise.all([qc.invalidateQueries({ queryKey: ['ops', 'desk', 'token-grants'] }), qc.invalidateQueries({ queryKey: ['ops', 'audit'] })])
        toast({ tone: 'ok', title: r.status === 'granted' ? 'Grant approved: tokens added' : 'Grant rejected' })
        setNote('')
        onClose()
      }}
    >
      <Field label="Note" help="Optional, kept with the decision.">
        <Textarea rows={2} maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
      </Field>
    </ConfirmDialog>
  )
}
