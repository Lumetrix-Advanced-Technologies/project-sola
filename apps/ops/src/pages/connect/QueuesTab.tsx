import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowRightLeft, Ban, CheckCircle2, Hand, Landmark, RefreshCw, XCircle } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, DataTable, DateTime, Field, IconButton, Select, Tooltip, useToast, type Column } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { deskKeys, runAction, useReadAction } from '../../lib/actions'
import { platformLook } from '../../lib/connect'
import { shortId } from '../../lib/format'
import { listOf } from '../../lib/monthEnd'
import { TenantRef, useTenantLookup } from '../../lib/tenants'
import {
  ASSIST_LOOK,
  ASSIST_NEXT,
  accountMoves,
  dismissRequests,
  settlementActivity,
  type AssistRow,
  type DismissRequest,
  type MoveEntry,
  type SettlementEvent,
} from '../../lib/connectQueues'
import { useAuditByAction } from './data'
import { PrivacyReviews } from './MetaTab'
import { ReasonDialog, problemSentence } from './shared'

const connLink = (tenantId: string, connectionId: string) => `/connect?tab=connections&tenant=${tenantId}&conn=${connectionId}`

/**
 * ops → Connect → Queues: the decisions the founders left with a person (alpha Phase 2). Meta deletion reviews with
 * their deadline (P2i), merchants' "assist me" requests (P2k), dismissals of failed imports the channel may already have
 * paid out (NEW-33), account moves (NEW-35) and the gateways' settlement bookings and reconciliation decisions (P2h).
 * Every decision is an audited connect action in the workspace.
 */
export function QueuesTab() {
  return (
    <div className="flex flex-col gap-10">
      <PrivacyReviews />
      <AssistRequests />
      <DismissRequests />
      <AccountMoves />
      <Settlements />
    </div>
  )
}

// ── "assist me" (P2k, NEW-22) ─────────────────────────────────────────────────────────────────

const ASSIST_FILTERS = [
  { value: 'open', label: 'Open' },
  { value: 'in_progress', label: 'In progress' },
  { value: 'done', label: 'Done' },
  { value: 'cancelled', label: 'Cancelled' },
  { value: '', label: 'Every status' },
]

function AssistRequests() {
  const can = useCan()
  const canRun = can('ops.action.run')
  const { byId } = useTenantLookup()
  const [status, setStatus] = useState('open')
  const [working, setWorking] = useState<{ row: AssistRow; next: 'in_progress' | 'done' | 'cancelled' } | null>(null)
  const q = useReadAction<unknown>(deskKeys.assist(status), 'connect', 'connect.list_assist_requests', status ? { status } : {}, { enabled: canRun })
  const rows = listOf<AssistRow>(q.data)
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const cols: Column<AssistRow>[] = [
    { id: 'ws', header: 'Workspace', cell: (r) => <TenantRef id={r.tenant_id} byId={byId} /> },
    { id: 'platform', header: 'Platform', cell: (r) => platformLook(r.platform).short },
    { id: 'status', header: 'Status', cell: (r) => <Badge tone={(ASSIST_LOOK[r.status] ?? { tone: 'neutral' }).tone}>{ASSIST_LOOK[r.status]?.label ?? r.status}</Badge> },
    {
      id: 'at',
      header: 'Asked',
      hideOnMobile: true,
      cell: (r) => (
        <span className="text-xs">
          <DateTime value={r.created_at} format="relative" />
        </span>
      ),
    },
    {
      id: 'act',
      header: <span className="sr-only">Work it</span>,
      align: 'right',
      cell: (r) => (
        <span className="flex flex-wrap justify-end gap-1.5">
          {(ASSIST_NEXT[r.status] ?? []).map((next) => (
            <Button key={next} size="sm" variant={next === 'cancelled' ? 'ghost' : next === 'done' ? 'primary' : 'secondary'} icon={next === 'done' ? <CheckCircle2 /> : next === 'cancelled' ? <XCircle /> : <Hand />} onClick={() => setWorking({ row: r, next })}>
              {next === 'in_progress' ? 'Take it' : next === 'done' ? 'Done' : 'Cancel'}
            </Button>
          ))}
        </span>
      ),
    },
  ]
  return (
    <section aria-labelledby="q-assist-h" id="cx-assist" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="q-assist-h"
        description="Merchants who asked the team to help connect a shop (WooCommerce self-serve first, NEW-22). Contact the owner, connect with them, then mark it done with a note the merchant reads. To connect a WooCommerce shop for them by hand, switch the workspace’s woocommerce_shop_code setting off for that session."
        aside={
          <div className="flex items-end gap-2">
            <Field label="Show" className="w-36">
              <Select size="sm" value={status} onChange={(e) => setStatus(e.target.value)} options={ASSIST_FILTERS} />
            </Field>
            <Tooltip content="Read the requests again (an audited action)">
              <IconButton aria-label="Refresh the assist requests" loading={q.isFetching} disabled={!canRun} onClick={() => void q.refetch()}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
          </div>
        }
      >
        Assist me requests
      </SectionTitle>
      {!canRun ? (
        <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={q.isPending} getRowId={(r) => r.id} density="compact" caption="Assist me requests" empty={status === 'open' ? 'No merchant is waiting for help.' : 'No request here.'} />
      )}
      <ReasonDialog
        open={working !== null}
        onClose={() => setWorking(null)}
        title={working ? (working.next === 'in_progress' ? 'Take this request?' : working.next === 'done' ? 'Mark the request done?' : 'Cancel the request?') : ''}
        description={working ? `${byId.get(working.row.tenant_id)?.name ?? shortId(working.row.tenant_id)}, ${platformLook(working.row.platform).short}. The merchant sees your note and is told.` : undefined}
        reasonRequired
        reasonHelp="The merchant reads this note in the console; it is also recorded in the audit log."
        reasonPlaceholder={working?.next === 'done' ? 'Connected together on a call; your shop is live.' : 'We will call you today between 3 and 5 pm.'}
        confirmLabel={working?.next === 'in_progress' ? 'Take it' : working?.next === 'done' ? 'Mark done' : 'Cancel request'}
        onConfirm={async (note) => {
          if (!working) return
          await runAction(client, 'connect', 'connect.handle_assist_request', { request_id: working.row.id, status: working.next, note }, { tenantId: working.row.tenant_id, reason: note })
          void qc.invalidateQueries({ queryKey: ['ops', 'desk', 'assist'] })
          toast({ tone: 'ok', title: 'Request updated', description: 'The merchant was told.' })
          setWorking(null)
        }}
      />
    </section>
  )
}

// ── dismissals the channel may have paid out (NEW-33) ───────────────────────────────────────────

function DismissRequests() {
  const can = useCan()
  const canRun = can('ops.action.run')
  const { byId } = useTenantLookup()
  const asked = useAuditByAction('connect.order.dismiss_requested', null, { limit: 100 })
  const done = useAuditByAction('connect.order.import_dismissed', null, { limit: 200 })
  const rows = useMemo(() => dismissRequests(asked.data?.data ?? [], done.data?.data ?? []), [asked.data, done.data])
  const [deciding, setDeciding] = useState<DismissRequest | null>(null)
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const cols: Column<DismissRequest>[] = [
    { id: 'ws', header: 'Workspace', cell: (r) => <TenantRef id={r.tenant_id} byId={byId} /> },
    {
      id: 'order',
      header: 'Channel order',
      cell: (r) => (
        <Link to={connLink(r.tenant_id, r.connection_id)} className="font-mono text-xs text-fg hover:underline">
          {r.external_order_id || shortId(r.order_link_id)}
        </Link>
      ),
    },
    { id: 'reason', header: 'Owner’s reason', cell: (r) => <span className="text-sm">{r.reason || '—'}</span> },
    { id: 'at', header: 'Asked', hideOnMobile: true, cell: (r) => <DateTime value={r.at} format="relative" /> },
    {
      id: 'act',
      header: <span className="sr-only">Decide</span>,
      align: 'right',
      cell: (r) => (
        <Tooltip content={canRun ? 'Check the connection’s payouts first: money the channel paid out for it stays unexplained in clearing.' : NO_PERMISSION}>
          <span className="inline-flex">
            <Button size="sm" variant="secondary" icon={<Ban />} disabled={!canRun} onClick={() => setDeciding(r)}>
              Dismiss…
            </Button>
          </span>
        </Tooltip>
      ),
    },
  ]
  const error = asked.error ?? done.error
  return (
    <section aria-labelledby="q-dismiss-h" id="cx-dismissals" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="q-dismiss-h"
        description="Owners dismiss failed imports themselves, except when the channel may already have paid the order out (it collected the buyer’s money, or a payout names the order): then their dismissal is a request and you decide (NEW-33). Open the connection, check its payouts, and dismiss only when no money is left unexplained; otherwise leave it and tell the owner."
      >
        Dismissals waiting for you
      </SectionTitle>
      {error ? (
        <ProblemNotice error={error} onRetry={() => void Promise.all([asked.refetch(), done.refetch()])} retrying={asked.isFetching || done.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={asked.isPending || done.isPending} getRowId={(r) => r.order_link_id} density="compact" caption="Dismissal requests" empty="No owner is waiting for a dismissal decision." />
      )}
      <ReasonDialog
        open={deciding !== null}
        onClose={() => setDeciding(null)}
        tone="danger"
        title={deciding ? `Dismiss order ${deciding.external_order_id || shortId(deciding.order_link_id)}?` : ''}
        description="It leaves the failed list and is never imported later. Nothing is booked or reversed: money a payout already paid out for it stays unexplained in the clearing view. The owner sees it as dismissed by the Owletly team, with your reason."
        reasonRequired
        reasonHelp="Shown to the owner and recorded in the audit log."
        reasonPlaceholder="Checked: no payout includes it (owner’s request of …)"
        confirmLabel="Dismiss import"
        onConfirm={async (reason) => {
          if (!deciding) return
          try {
            await runAction(client, 'connect', 'connect.dismiss_import', { order_link_id: deciding.order_link_id, reason }, { tenantId: deciding.tenant_id, confirm: true, reason })
          } catch (e) {
            throw e instanceof ProblemError ? new Error(problemSentence(e), { cause: e }) : e
          }
          void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
          toast({ tone: 'ok', title: 'Import dismissed', description: 'The owner sees your reason.' })
          setDeciding(null)
        }}
      />
    </section>
  )
}

// ── account moves (NEW-35) ───────────────────────────────────────────────────────────────────────

function AccountMoves() {
  const { byId } = useTenantLookup()
  const q = useAuditByAction('connect.connection.account_move', null, { limit: 50 })
  const rows = accountMoves(q.data?.data ?? [])
  const cols: Column<MoveEntry>[] = [
    { id: 'at', header: 'When', cell: (r) => <DateTime value={r.at} format="relative" /> },
    { id: 'ws', header: 'Workspace', cell: (r) => <TenantRef id={r.tenant_id} byId={byId} /> },
    {
      id: 'what',
      header: 'What happened',
      cell: (r) => (
        <span className="flex flex-col text-sm">
          <span className="text-fg">{r.kind === 'allowed' ? `Move allowed until ${r.until ? new Date(r.until).toUTCString().slice(5, 22) : '—'} UTC` : `Moved ${r.from ?? '?'} → ${r.to ?? '?'}`}</span>
          {r.reason ? <span className="text-xs text-fg-subtle">{r.reason}</span> : null}
        </span>
      ),
    },
    { id: 'by', header: 'By', hideOnMobile: true, cell: (r) => <span className="text-xs text-fg-muted">{r.actor}</span> },
    {
      id: 'conn',
      header: <span className="sr-only">Connection</span>,
      align: 'right',
      cell: (r) =>
        r.tenant_id ? (
          <Link to={connLink(r.tenant_id, r.connection_id)} className="text-xs underline">
            Open connection
          </Link>
        ) : null,
    },
  ]
  return (
    <section aria-labelledby="q-moves-h" id="cx-moves" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="q-moves-h"
        description="A connection keeps its platform account. When a shop is sold or registered again, open the connection (Connections tab) and choose Allow account move: for up to 72 hours the owner’s reconnect may sign in to another account, and the connection keeps its listings, orders, payouts and books (NEW-35)."
      >
        <span className="inline-flex items-center gap-2">
          <ArrowRightLeft className="size-4 text-fg-subtle" aria-hidden="true" />
          Account moves
        </span>
      </SectionTitle>
      {q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={q.isPending} getRowId={(r) => r.id} density="compact" caption="Account moves" empty="No account move yet." />
      )}
    </section>
  )
}

// ── settlements and reconciliation (P2h, NEW-12) ────────────────────────────────────────────────────

function Settlements() {
  const { byId } = useTenantLookup()
  const booked = useAuditByAction('connect.settlement.', null, { limit: 50 })
  const decided = useAuditByAction('connect.reconciliation.', null, { limit: 50 })
  const rows = useMemo(() => settlementActivity(booked.data?.data ?? [], decided.data?.data ?? []), [booked.data, decided.data])
  const cols: Column<SettlementEvent>[] = [
    { id: 'at', header: 'When', cell: (r) => <DateTime value={r.at} format="relative" /> },
    { id: 'ws', header: 'Workspace', cell: (r) => <TenantRef id={r.tenant_id} byId={byId} /> },
    {
      id: 'what',
      header: 'What happened',
      cell: (r) => (
        <span className="flex flex-col text-sm">
          <span className="text-fg">{r.summary}</span>
          {r.detail ? <span className="text-xs text-fg-subtle">{r.detail}</span> : null}
        </span>
      ),
    },
    { id: 'by', header: 'By', hideOnMobile: true, cell: (r) => <span className="text-xs text-fg-muted">{r.actor}</span> },
  ]
  const error = booked.error ?? decided.error
  return (
    <section aria-labelledby="q-settle-h" id="cx-settlements" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="q-settle-h"
        description="Gateways’ settlement reports are matched and booked automatically, fees kept on refunds included (NEW-12). Lines that do not match wait in the merchant’s reconciliation queue (console: the connection’s Money tab), where the owner or accountant accepts, ignores or retries them. Here: every booking and every decision, across workspaces."
      >
        <span className="inline-flex items-center gap-2">
          <Landmark className="size-4 text-fg-subtle" aria-hidden="true" />
          Settlements and reconciliation
        </span>
      </SectionTitle>
      {error ? (
        <ProblemNotice error={error} onRetry={() => void Promise.all([booked.refetch(), decided.refetch()])} retrying={booked.isFetching || decided.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={booked.isPending || decided.isPending} getRowId={(r) => r.id} density="compact" caption="Settlement bookings and reconciliation decisions" empty="No settlement booked yet." />
      )}
    </section>
  )
}

