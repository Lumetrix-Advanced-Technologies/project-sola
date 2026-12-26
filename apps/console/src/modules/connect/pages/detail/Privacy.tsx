import { Download, ShieldAlert } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type PrivacyRequest } from '@owletly/sdk/modules/connect'
import { Badge, Button, DataTable, DateTime, formatRelative, useToast, type Column } from '@owletly/ui'
import { infoOf } from '../../lib/platforms'
import { problemMessage, ProblemNotice } from '../../lib/problem'
import { Notice } from '../../components/bits'
import type { DetailProps } from './types'
import { useNow } from '../../../../lib/hooks'

const KIND: Record<PrivacyRequest['kind'], { label: string; text: string }> = {
  customer_data_request: { label: 'Customer data request', text: 'A buyer asked for their data. Download the package and send it to them.' },
  customer_redact: { label: 'Erase a customer', text: 'The buyer’s details are erased from orders and your CRM (orders still in progress are erased when they finish).' },
  shop_redact: { label: 'Erase the shop’s buyers', text: 'Sent after the store removed Owletly: every buyer from this channel is erased.' },
  disconnect_erasure: {
    label: 'Disconnect erasure',
    text: 'You disconnected the channel: buyers who came only from it are erased. Connecting the same account again before it runs cancels it.',
  },
}

const STATUS: Record<PrivacyRequest['status'], { label: string; tone: 'ok' | 'info' | 'down' | 'neutral' }> = {
  received: { label: 'Being handled', tone: 'info' },
  export_ready: { label: 'Export ready', tone: 'info' },
  completed: { label: 'Done', tone: 'ok' },
  failed: { label: 'Failed', tone: 'down' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
}

/**
 * Why a request is not done, in words: a disconnect erasure the owner overtook by connecting the same account again
 * (`cancelled`, migration 0013: nothing was erased), or the failure. null when there is nothing to say.
 */
export function privacyNote(r: Pick<PrivacyRequest, 'status' | 'kind' | 'error'>, channel: string): { text: string; tone: 'down' | 'muted' } | null {
  if (r.status === 'cancelled')
    return { text: `Not run: you connected this ${channel} account again before it ran, so nothing was erased.`, tone: 'muted' }
  const error = r.error?.trim()
  return error ? { text: error, tone: 'down' } : null
}

/** Save the export as a file the owner can send on (the response is never cached; see Cache-Control no-store). */
export function downloadJson(name: string, data: unknown) {
  const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

/** Privacy requests (Shopify's compliance requests, the disconnect erasure): status, counts and the data export. */
export default function PrivacyTab({ connection: c }: DetailProps) {
  const name = infoOf(c.platform).short
  const now = useNow(60_000)
  const qc = useQueryClient()
  const { toast } = useToast()
  const list = useOwletlyQuery(connectKeys.privacy({ connection_id: c.id }), (cl, { signal }) => connect.listPrivacy(cl, { connection_id: c.id }, { signal }), { staleTime: 15_000 })
  const exp = useOwletlyMutation((cl, r: PrivacyRequest) => connect.exportPrivacy(cl, r.id), {
    onSuccess: (data, r) => {
      downloadJson(`owletly-privacy-export-${r.customer_ref || r.id}.json`, data)
      toast({ tone: 'ok', title: 'Export downloaded', description: 'The request is now marked done. Send the file to the customer, then delete your copy.' })
      void qc.invalidateQueries({ queryKey: connectKeys.privacy() })
    },
    onError: (e) => toast({ tone: 'down', title: 'Export not downloaded', description: problemMessage(e) }),
  })

  const columns: Column<PrivacyRequest>[] = [
    {
      id: 'kind',
      header: 'Request',
      cell: (r) => (
        <div className="min-w-0">
          <p className="font-medium text-fg">{KIND[r.kind]?.label ?? r.kind}</p>
          <p className="text-xs text-fg-subtle">{r.customer_ref ? `Customer ${r.customer_ref} · ` : ''}received <DateTime value={r.created_at} format="date" /></p>
          {(() => {
            const note = privacyNote(r, name)
            return note ? <p className={note.tone === 'down' ? 'text-xs text-down' : 'text-xs text-fg-muted'}>{note.text}</p> : null
          })()}
        </div>
      ),
    },
    { id: 'status', header: 'Status', cell: (r) => <Badge tone={STATUS[r.status]?.tone ?? 'neutral'}>{STATUS[r.status]?.label ?? r.status}</Badge> },
    {
      id: 'due',
      header: 'Due',
      cell: (r) => {
        if (r.status === 'completed') return <span className="text-xs text-fg-subtle">Done <DateTime value={r.completed_at} format="date" /></span>
        if (r.status === 'cancelled')
          return <span className="text-xs text-fg-subtle">Cancelled {r.cancelled_at ? <DateTime value={r.cancelled_at} format="date" /> : null}</span>
        const overdue = new Date(r.due_at).getTime() < now
        return <span className={overdue ? 'text-down' : 'text-fg-muted'}>{overdue ? `Overdue (${formatRelative(r.due_at)})` : formatRelative(r.due_at)}</span>
      },
      hideOnMobile: true,
    },
    {
      id: 'what',
      header: 'What Owletly did',
      cell: (r) =>
        r.status === 'cancelled' ? (
          <span className="text-xs text-fg-muted">Nothing erased</span>
        ) : (
          <span className="text-xs text-fg-muted">
            {r.orders_found} {r.orders_found === 1 ? 'order' : 'orders'} found, {r.orders_redacted} erased · {r.contacts_erased} {r.contacts_erased === 1 ? 'contact' : 'contacts'} erased
            {r.contacts_kept ? `, ${r.contacts_kept} kept (they also came from elsewhere)` : ''}
          </span>
        ),
      hideOnMobile: true,
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (r) =>
        r.kind === 'customer_data_request' && r.status !== 'failed' ? (
          <Button size="sm" variant={r.status === 'completed' ? 'ghost' : 'secondary'} icon={<Download />} loading={exp.isPending && exp.variables?.id === r.id} onClick={() => exp.mutate(r)}>
            {r.status === 'completed' ? 'Download again' : 'Download export'}
          </Button>
        ) : null,
    },
  ]

  return (
    <div className="flex flex-col gap-4">
      <Notice icon={<ShieldAlert />} title="Buyers’ privacy">
        {c.platform === 'shopify'
          ? `${name} asks Owletly to hand over or erase a buyer’s data; Owletly does it and records it here. Platforms give 30 days. A data export contains the customer’s personal data: only managers can download it, and downloading it marks the request done.`
          : `When you disconnect ${name}, Owletly erases the buyers who came only from it and records that here.`}
      </Notice>
      {list.isError ? (
        <ProblemNotice error={list.error} title="Privacy requests could not be loaded" onRetry={() => void list.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={list.data?.data}
          getRowId={(r) => r.id}
          loading={list.isPending}
          caption={`Privacy requests from ${name}`}
          empty={<p className="py-8 text-center text-sm text-fg-muted">No privacy requests. When {name} sends one, it appears here with its deadline.</p>}
        />
      )}
      <ul className="grid gap-2 text-xs text-fg-subtle sm:grid-cols-2">
        {Object.values(KIND).map((k) => (
          <li key={k.label}>
            <span className="font-medium text-fg-muted">{k.label}:</span> {k.text}
          </li>
        ))}
      </ul>
    </div>
  )
}
