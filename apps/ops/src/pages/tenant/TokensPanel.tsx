import { useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Check, Gift, SlidersHorizontal, X } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { opsKeys, type TenantDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DateTime, Field, Input, Select, Skeleton, StatTile, Textarea, Tooltip, cn, useToast } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { RefreshRead } from '../../components/RefreshRead'
import { runAction } from '../../lib/actions'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { useAuditedQuery } from '../../lib/audited'
import { count } from '../../lib/format'
import {
  GRANT_KINDS,
  GRANT_KIND_LABEL,
  LEDGER_LABEL,
  SECOND_APPROVER_ABOVE,
  TOKEN_ACTION,
  adjustInput,
  adjustable,
  bucketLabel,
  conversationOf,
  grantInput,
  type GrantDraft,
  type GrantRequest,
  type GrantResult,
  type TokenStatementResult,
} from '../../lib/tokens'

export const tokensKey = (tid: string) => [...opsKeys.tenant(tid), 'tokens'] as const
const pendingKey = ['ops', 'desk', 'token-grants', 'pending'] as const

const MODE: Record<string, { label: string; tone: 'neutral' | 'info' | 'ok' }> = {
  off: { label: 'Not metered', tone: 'neutral' },
  shadow: { label: 'Shadow (counted, never refused)', tone: 'info' },
  enforce: { label: 'Enforced', tone: 'ok' },
}

/**
 * The workspace's action tokens (ADR-0027): balance, the tiers it holds, its buckets, the ledger of the last 30 days,
 * and the operator levers: grant tokens (goodwill, compensation, alpha, pilot, correction; a second operator approves a
 * grant above the threshold), adjust a zero-value bucket, approve or reject a grant waiting for this workspace. The
 * ledger is billing's own audited action (billing.token_statement), read when the tenant is opened or on Refresh.
 * Tokens are never money: a grant has no value and is never invoiced; a paid pack is corrected by refunding its invoice.
 */
export function TokensPanel({ t }: { t: TenantDetail }) {
  const { reason } = useAccessReason()
  const can = useCan()
  const runner = can('ops.action.run')
  const q = useAuditedQuery([...tokensKey(t.id), reason], (c) => runAction<TokenStatementResult>(c, 'billing', TOKEN_ACTION.statement, { limit: 200 }, { tenantId: t.id, reason }), {
    retry: false,
  })
  // the grants waiting across workspaces (a platform list, not this workspace's data): the ones for this workspace
  const pending = useOwletlyQuery(pendingKey, (c) => runAction<GrantRequest[]>(c, 'billing', TOKEN_ACTION.listGrants, { status: 'pending' }), {
    staleTime: 60_000,
    refetchOnWindowFocus: false,
    retry: false,
    enabled: runner,
  })
  const waiting = (pending.data ?? []).filter((g) => g.tenant_id === t.id)
  const [dialog, setDialog] = useState<null | { kind: 'grant' } | { kind: 'adjust'; bucketId: string } | { kind: 'decide'; request: GrantRequest; approve: boolean }>(null)
  const d = q.data
  const balance = d?.statement.balance
  const openBuckets = useMemo(() => (d?.buckets ?? []).filter((b) => b.state === 'open'), [d])

  const header = (
    <SectionTitle
      id="tokens-h"
      description="This workspace’s prepaid action tokens: what it holds, what it used, and grants or corrections by Owletly. Tokens are never money: a grant has no value and is never invoiced."
      aside={
        <>
          {q.isSuccess ? <RefreshRead label="Refresh tokens" onRefresh={() => Promise.all([q.refetch(), pending.refetch()])} refreshing={q.isFetching} readAt={q.dataUpdatedAt} /> : null}
          <Tooltip content={runner ? `Give free tokens with a reason. Above ${count(SECOND_APPROVER_ABOVE)} a second operator approves.` : NO_PERMISSION}>
            <span className="inline-flex">
              <Button size="sm" icon={<Gift />} disabled={!runner} onClick={() => setDialog({ kind: 'grant' })}>
                Grant tokens
              </Button>
            </span>
          </Tooltip>
        </>
      }
    >
      Action tokens
    </SectionTitle>
  )

  return (
    <section aria-labelledby="tokens-h">
      {header}
      {q.isPending ? (
        <Skeleton className="h-48 w-full rounded-lg" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : d && balance ? (
        <div className="flex flex-col gap-4">
          <div className="grid grid-cols-2 gap-3 2xl:grid-cols-4">
            <StatTile label="Available" value={count(balance.available)} hint={balance.empty ? 'used up' : balance.low ? 'low' : `low below ${count(balance.low_at)}`} />
            <StatTile label="Allowance this period" value={count(balance.allowance)} hint="plans and packs" />
            <StatTile label="Held for actions in progress" value={count(balance.held)} />
            <StatTile label="Owed (overdraft)" value={count(balance.debt)} />
          </div>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <Badge tone={MODE[balance.mode]?.tone ?? 'neutral'}>{MODE[balance.mode]?.label ?? balance.mode}</Badge>
            {d.tiers.length ? (
              d.tiers.map((x) => (
                <Badge key={x.tier} tone="neutral">
                  {x.product_name ?? x.product} · {x.tier_name ?? x.tier}
                  {x.tokens_per_period ? ` (${count(x.tokens_per_period)} a month)` : ''}
                </Badge>
              ))
            ) : (
              <span className="text-fg-muted">No tiers yet (they follow the subscription, or billing.set_tiers).</span>
            )}
          </div>

          {waiting.length ? (
            <div className="rounded-lg border border-degraded/30 bg-degraded/6 px-4 py-3" role="region" aria-label="Grants waiting for a second operator">
              <p className="text-sm font-medium text-fg">Grants waiting for a second operator</p>
              <ul className="mt-2 flex flex-col gap-2">
                {waiting.map((g) => (
                  <li key={g.id} className="flex flex-wrap items-center justify-between gap-2 text-sm">
                    <span className="text-fg">
                      {count(g.tokens)} tokens · {GRANT_KIND_LABEL[g.kind as keyof typeof GRANT_KIND_LABEL] ?? g.kind} · “{g.reason}”{' '}
                      <span className="text-fg-subtle">
                        asked by {g.requested_by}, <DateTime value={g.requested_at} format="relative" />
                      </span>
                    </span>
                    <span className="flex gap-2">
                      <Button size="sm" icon={<Check />} disabled={!runner} onClick={() => setDialog({ kind: 'decide', request: g, approve: true })}>
                        Approve
                      </Button>
                      <Button size="sm" variant="ghost" icon={<X />} disabled={!runner} onClick={() => setDialog({ kind: 'decide', request: g, approve: false })}>
                        Reject
                      </Button>
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          <div className="relative overflow-x-auto rounded-lg border border-line bg-surface">
            <table className="w-full min-w-[40rem] text-sm" aria-label="Token buckets">
              <thead>
                <tr className="border-b border-line text-left text-xs text-fg-subtle">
                  <th scope="col" className="px-4 py-2 font-medium">Bucket</th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">Left</th>
                  <th scope="col" className="px-3 py-2 text-right font-medium">Granted</th>
                  <th scope="col" className="px-3 py-2 font-medium">Expires</th>
                  <th scope="col" className="px-3 py-2 font-medium"><span className="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody>
                {openBuckets.length ? (
                  openBuckets.map((b) => (
                    <tr key={b.id} className="border-b border-line last:border-0">
                      <th scope="row" className="px-4 py-2 text-left font-normal">
                        <span className="text-fg">{bucketLabel(b)}</span>
                        {b.value_minor > 0 ? <Badge tone="accent" className="ml-2">Paid</Badge> : null}
                        {b.reason ? <span className="block text-xs text-fg-subtle">{b.reason}</span> : null}
                      </th>
                      <td className="px-3 py-2 text-right tabular-nums text-fg">{count(b.tokens_left)}</td>
                      <td className="px-3 py-2 text-right tabular-nums text-fg-muted">{count(b.tokens_granted)}</td>
                      <td className="px-3 py-2 text-fg-muted">
                        <DateTime value={b.expires_at} format="date" />
                      </td>
                      <td className="px-3 py-2 text-right">
                        <Tooltip content={!runner ? NO_PERMISSION : adjustable(b) ? 'Correct this bucket (audited, never below zero).' : 'A paid pack is corrected by refunding its invoice.'}>
                          <span className="inline-flex">
                            <Button size="sm" variant="ghost" icon={<SlidersHorizontal />} aria-label={`Adjust ${bucketLabel(b)}`} disabled={!runner || !adjustable(b)} onClick={() => setDialog({ kind: 'adjust', bucketId: b.id })}>
                              Adjust
                            </Button>
                          </span>
                        </Tooltip>
                      </td>
                    </tr>
                  ))
                ) : (
                  <tr>
                    <td colSpan={5} className="px-4 py-4 text-fg-muted">
                      No open buckets: the workspace has no tokens.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>

          <details className="rounded-lg border border-line bg-surface">
            <summary className="cursor-pointer px-4 py-2.5 text-sm font-medium text-fg">Ledger, last 30 days ({count(d.statement.rows.length)} rows)</summary>
            <div className="max-h-96 overflow-auto border-t border-line">
              <table className="w-full min-w-[44rem] text-sm" aria-label="Token ledger">
                <thead className="sticky top-0 bg-surface-2">
                  <tr className="text-left text-xs text-fg-subtle">
                    <th scope="col" className="px-4 py-2 font-medium">When</th>
                    <th scope="col" className="px-3 py-2 font-medium">Entry</th>
                    <th scope="col" className="px-3 py-2 text-right font-medium">Tokens</th>
                    <th scope="col" className="px-3 py-2 font-medium">By</th>
                    <th scope="col" className="px-3 py-2 font-medium">Reason</th>
                  </tr>
                </thead>
                <tbody>
                  {d.statement.rows.map((r) => (
                    <tr key={r.id} className="border-t border-line">
                      <td className="whitespace-nowrap px-4 py-1.5 text-fg-muted">
                        <DateTime value={r.at} />
                      </td>
                      <td className="px-3 py-1.5 text-fg">
                        {LEDGER_LABEL[r.kind] ?? r.kind}
                        {r.action ? <code className="ml-1.5 text-2xs text-fg-subtle">{r.action}</code> : null}
                        <ConversationBadges r={r} />
                      </td>
                      <td className={cn('px-3 py-1.5 text-right tabular-nums', r.tokens > 0 ? 'text-ok' : 'text-fg')}>
                        {r.tokens > 0 ? '+' : ''}
                        {count(r.tokens)}
                      </td>
                      <td className="px-3 py-1.5 text-xs text-fg-muted">{r.actor}</td>
                      <td className="px-3 py-1.5 text-xs text-fg-muted">{r.reason ?? ''}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </details>
        </div>
      ) : null}

      <GrantDialog open={dialog?.kind === 'grant'} tenant={t} onClose={() => setDialog(null)} />
      <AdjustDialog bucket={dialog?.kind === 'adjust' ? (openBuckets.find((b) => b.id === dialog.bucketId) ?? null) : null} tenant={t} onClose={() => setDialog(null)} />
      <DecideDialog decision={dialog?.kind === 'decide' ? dialog : null} tenant={t} onClose={() => setDialog(null)} />
    </section>
  )
}

/** A customer conversation's row: what the conversation is billed as, and an upgrade's difference (2026-12-12). */
function ConversationBadges({ r }: { r: Parameters<typeof conversationOf>[0] }) {
  const c = conversationOf(r)
  if (!c) return null
  return (
    <>
      <Badge tone={c.label === 'AI chat' ? 'accent' : 'neutral'} className="ml-1.5" title="What the customer conversation is billed as (the label the seller sees)">
        <span className="sr-only">Billed as </span>
        {c.label}
      </Badge>
      {c.upgrade ? (
        <Badge tone="info" className="ml-1" title="An AI reply in a conversation that began as an auto-reply: only the difference is charged, never both.">
          Upgrade: difference only
        </Badge>
      ) : null}
    </>
  )
}

/** Runs a billing token action for the tenant and refreshes what it changed. */
function useRun(tenant: TenantDetail) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  return async <T,>(key: string, input: Record<string, unknown>, opts: { confirm?: boolean; reason?: string } = {}) => {
    let out: T
    try {
      out = await runAction<T>(client, 'billing', key, input, { tenantId: tenant.id, ...opts })
    } catch (e) {
      throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
    }
    await Promise.all([
      qc.invalidateQueries({ queryKey: tokensKey(tenant.id) }),
      qc.invalidateQueries({ queryKey: pendingKey }),
      qc.invalidateQueries({ queryKey: ['ops', 'audit'] }),
    ])
    return out
  }
}

function GrantDialog({ open, tenant, onClose }: { open: boolean; tenant: TenantDetail; onClose: () => void }) {
  const run = useRun(tenant)
  const { toast } = useToast()
  const empty: GrantDraft = { tokens: '', kind: '', reason: '', expires: '' }
  const [d, setD] = useState<GrantDraft>(empty)
  const close = () => {
    setD(empty)
    onClose()
  }
  const n = Number(d.tokens.replace(/[,\s]/g, ''))
  return (
    <ConfirmDialog
      open={open}
      onClose={close}
      title={`Grant action tokens to ${tenant.name}`}
      description="Free tokens for Owletly's own services, with no value and never invoiced. They are spent after the welcome grant and before plan tokens and packs, and expire as you set (default 90 days)."
      confirmLabel="Grant tokens"
      onConfirm={async () => {
        const v = grantInput(d, new Date().toISOString().slice(0, 10))
        if ('error' in v) throw new Error(v.error)
        const r = await run<GrantResult>(TOKEN_ACTION.grant, v.input, { reason: v.input.reason })
        toast(
          r.status === 'pending_approval'
            ? { tone: 'ok', title: 'Waiting for a second operator', description: `${count(v.input.tokens)} tokens: another operator approves the grant before it is added.` }
            : { tone: 'ok', title: `${count(v.input.tokens)} tokens granted`, description: `${tenant.name} can use them now.` },
        )
        close()
      }}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Field
          label="Tokens"
          required
          help={Number.isFinite(n) && n > SECOND_APPROVER_ABOVE ? `Above ${count(SECOND_APPROVER_ABOVE)}: a second operator approves it.` : 'An AI chat is 15 tokens per customer conversation, an auto-reply 3.'}
        >
          <Input inputMode="numeric" value={d.tokens} onChange={(e) => setD({ ...d, tokens: e.target.value })} placeholder="10000" />
        </Field>
        <Field label="Why" required>
          <Select value={d.kind} onChange={(e) => setD({ ...d, kind: e.target.value as GrantDraft['kind'] })} placeholder="Choose…" options={GRANT_KINDS.map((k) => ({ value: k, label: GRANT_KIND_LABEL[k] }))} />
        </Field>
        <Field label="Expires on" help="Optional; default 90 days.">
          <Input type="date" value={d.expires} onChange={(e) => setD({ ...d, expires: e.target.value })} />
        </Field>
        <Field label="Reason" required className="sm:col-span-2" help="Kept with the grant, shown to the workspace on its statement, and in the audit log.">
          <Textarea rows={2} maxLength={300} value={d.reason} onChange={(e) => setD({ ...d, reason: e.target.value })} />
        </Field>
      </div>
    </ConfirmDialog>
  )
}

function AdjustDialog({ bucket, tenant, onClose }: { bucket: TokenStatementResult['buckets'][number] | null; tenant: TenantDetail; onClose: () => void }) {
  const run = useRun(tenant)
  const { toast } = useToast()
  const [tokens, setTokens] = useState('')
  const [why, setWhy] = useState('')
  const close = () => {
    setTokens('')
    setWhy('')
    onClose()
  }
  return (
    <ConfirmDialog
      open={bucket !== null}
      onClose={close}
      tone="danger"
      title={bucket ? `Adjust ${bucketLabel(bucket)}` : 'Adjust a bucket'}
      description={bucket ? `It has ${count(bucket.tokens_left)} of ${count(bucket.tokens_granted)} tokens left. A correction adds or removes tokens, never below zero, and is recorded in the ledger and the audit log.` : undefined}
      confirmLabel="Adjust"
      onConfirm={async () => {
        if (!bucket) return
        const v = adjustInput(tokens, why, bucket.tokens_left)
        if ('error' in v) throw new Error(v.error)
        await run(TOKEN_ACTION.adjust, { bucket_id: bucket.id, ...v.input }, { confirm: true, reason: v.input.reason })
        toast({ tone: 'ok', title: 'Bucket adjusted', description: `${v.input.tokens > 0 ? '+' : ''}${count(v.input.tokens)} tokens.` })
        close()
      }}
    >
      <div className="grid gap-3">
        <Field label="Tokens" required help="Negative to remove, e.g. -500.">
          <Input inputMode="numeric" value={tokens} onChange={(e) => setTokens(e.target.value)} />
        </Field>
        <Field label="Reason" required>
          <Textarea rows={2} maxLength={300} value={why} onChange={(e) => setWhy(e.target.value)} />
        </Field>
      </div>
    </ConfirmDialog>
  )
}

function DecideDialog({ decision, tenant, onClose }: { decision: { request: GrantRequest; approve: boolean } | null; tenant: TenantDetail; onClose: () => void }) {
  const run = useRun(tenant)
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const g = decision?.request
  return (
    <ConfirmDialog
      open={decision !== null}
      onClose={() => {
        setNote('')
        onClose()
      }}
      tone={decision?.approve ? 'default' : 'danger'}
      title={decision?.approve ? 'Approve this grant?' : 'Reject this grant?'}
      description={g ? `${count(g.tokens)} tokens for ${tenant.name} (${GRANT_KIND_LABEL[g.kind as keyof typeof GRANT_KIND_LABEL] ?? g.kind}): “${g.reason}”. Asked by ${g.requested_by}; the operator who asked cannot decide it.` : undefined}
      confirmLabel={decision?.approve ? 'Approve' : 'Reject'}
      onConfirm={async () => {
        if (!g || !decision) return
        const r = await run<GrantResult>(TOKEN_ACTION.approve, { request_id: g.id, decision: decision.approve ? 'approve' : 'reject', ...(note.trim() ? { note: note.trim() } : {}) }, { reason: note.trim() || undefined })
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

