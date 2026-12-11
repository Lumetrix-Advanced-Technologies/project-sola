import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, Flag, Undo2 } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { shield, shieldKeys, type BlacklistReport, type ReportStatus } from '@owletly/sdk/modules/shield'
import { Button, ConfirmDialog, DataTable, DateTime, EmptyState, TabList, Tabs, Tooltip, useToast, type Column } from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { Bn, Gate, LabelPill, OrderCell, Phone } from '../components/bits'
import { ReportDialog } from '../components/ReportDialog'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { REPORT_REASON, REPORT_STATUS } from '../lib/labels'
import { actorLabel, useCursorList, useOrderLookup, useShieldSettings, useTeamNames } from '../lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'

const TABS: { value: ReportStatus | 'all'; label: string }[] = [
  { value: 'active', label: 'Active' },
  { value: 'withdrawn', label: 'Withdrawn' },
  { value: 'expired', label: 'Expired' },
  { value: 'rejected', label: 'Not accepted' },
  { value: 'all', label: 'All' },
]

function ContactName({ id }: { id: string }) {
  const q = useOwletlyQuery(crmKeys.contact(id), (c, { signal }) => crm.getContact(c, id, { signal }), { staleTime: 5 * 60_000, retry: false })
  if (q.isPending) return <span className="text-sm text-fg-subtle">Loading…</span>
  if (!q.data) return <span className="text-sm text-fg-subtle">Contact not available</span>
  return (
    <span className="flex flex-col">
      <Bn className="text-sm text-fg">{q.data.name || 'Unnamed contact'}</Bn>
      {q.data.phone ? <Phone value={q.data.phone} /> : null}
    </span>
  )
}

export function Component() {
  const [params, setParams] = useSearchParams()
  const tab = (TABS.find((t) => t.value === params.get('status'))?.value ?? 'active') as ReportStatus | 'all'
  const status = tab === 'all' ? undefined : tab
  const perms = usePermissions()
  const canManage = perms.can(PERM.blacklist)
  const settings = useShieldSettings()
  const names = useTeamNames()
  const [reporting, setReporting] = useState(false)
  const [withdraw, setWithdraw] = useState<BlacklistReport | null>(null)
  const qc = useQueryClient()
  const { toast } = useToast()

  const list = useCursorList<BlacklistReport>(shieldKeys.reports(status), (c, cursor, signal) =>
    shield.listReports(c, { status, cursor, limit: 50 }, { signal }),
  )
  const orders = useOrderLookup(list.rows?.map((r) => r.order_id) ?? [])
  const withdrawal = useOwletlyMutation((c, id: string) => shield.withdrawReport(c, id), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['shield', 'blacklist'] })
      toast({ tone: 'ok', title: 'Report withdrawn', description: 'It no longer counts at your shop or on the network.' })
    },
  })

  const columns: Column<BlacklistReport>[] = [
    {
      id: 'who',
      header: 'Customer',
      cell: (r) =>
        r.order_id ? (
          <OrderCell orderId={r.order_id} order={orders.get(r.order_id)} loading={orders.loading} />
        ) : r.contact_id ? (
          <ContactName id={r.contact_id} />
        ) : (
          <span className="text-sm text-fg-subtle">Reported by phone</span>
        ),
    },
    {
      id: 'reason',
      header: 'What happened',
      cell: (r) => (
        <span className="flex max-w-[24rem] flex-col">
          <span className="text-sm text-fg">{REPORT_REASON[r.reason_code] ?? r.reason_code}</span>
          {r.note ? <Bn className="line-clamp-2 text-xs text-fg-muted">{r.note}</Bn> : null}
        </span>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      cell: (r) => (
        <span className="flex flex-col items-start gap-1">
          <LabelPill label={REPORT_STATUS[r.status]} />
          {r.verified ? (
            <Tooltip
              content={
                r.verified_by === 'evidence'
                  ? 'The cited order was refused or returned, so this report counts for other shops.'
                  : 'Checked by Owletly trust & safety.'
              }
            >
              <span
                tabIndex={0}
                className="inline-flex items-center gap-1 rounded-xs text-2xs text-fg-muted outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
              >
                <BadgeCheck className="size-3" aria-hidden="true" />
                {r.verified_by === 'evidence' ? 'Verified by the order' : 'Verified by Owletly'}
              </span>
            </Tooltip>
          ) : r.status === 'active' ? (
            <span className="text-2xs text-fg-subtle">Counts for you only until verified</span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'reported',
      header: 'Reported',
      accessor: (r) => new Date(r.created_at),
      sortable: true,
      hideOnMobile: true,
      cell: (r) => (
        <span className="flex flex-col">
          <DateTime value={r.created_at} format="date" />
          <span className="text-2xs text-fg-subtle">by {actorLabel(r.created_by, names)}</span>
        </span>
      ),
    },
    {
      id: 'expires',
      header: 'Counts until',
      hideOnMobile: true,
      cell: (r) =>
        r.status === 'withdrawn' ? (
          <span className="text-xs text-fg-subtle">
            Withdrawn <DateTime value={r.withdrawn_at} format="date" />
          </span>
        ) : (
          <DateTime value={r.expires_at} format="date" />
        ),
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (r) =>
        r.status === 'active' ? (
          <Gate allowed={canManage} reason={NO_PERMISSION}>
            <Button size="sm" variant="ghost" icon={<Undo2 />} disabled={!canManage} onClick={() => setWithdraw(r)}>
              Withdraw
            </Button>
          </Gate>
        ) : null,
    },
  ]

  return (
    <ShieldPage
      title="Customer reports"
      description={`Numbers your shop reported to the Owletly network. A verified report adds points to that number's score at every shop for ${settings.data?.settings.blacklist_report_ttl_days ?? 365} days; reporters stay anonymous.`}
      actions={
        <Gate allowed={canManage} reason={NO_PERMISSION}>
          <Button variant="primary" icon={<Flag />} disabled={!canManage} onClick={() => setReporting(true)}>
            Report a customer
          </Button>
        </Gate>
      }
    >
      <Tabs
        value={tab}
        onValueChange={(v) =>
          setParams(
            (p) => {
              const n = new URLSearchParams(p)
              if (v === 'active') n.delete('status')
              else n.set('status', v)
              return n
            },
            { replace: true },
          )
        }
      >
        <TabList aria-label="Report status" items={TABS.map((t) => ({ value: t.value, label: t.label }))} />
      </Tabs>

      {list.error ? <ProblemNotice error={list.error} title="Reports did not load" onRetry={() => void list.refetch()} /> : null}

      <DataTable
        caption="Customer reports"
        columns={columns}
        rows={list.error ? [] : list.rows}
        loading={list.isPending}
        getRowId={(r) => r.id}
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={tab === 'active' ? 'You have not reported anyone' : 'Nothing here'}
            description={
              tab === 'active'
                ? 'When a customer refuses a parcel, report the order. Other shops then see a higher score for that number, and you see theirs.'
                : 'Reports move here when they are withdrawn, expire or are not accepted.'
            }
            action={
              tab === 'active' && canManage ? (
                <Button size="sm" variant="primary" icon={<Flag />} onClick={() => setReporting(true)}>
                  Report a customer
                </Button>
              ) : undefined
            }
          />
        }
      />

      {reporting ? <ReportDialog onClose={() => setReporting(false)} /> : null}
      <ConfirmDialog
        open={Boolean(withdraw)}
        onClose={() => setWithdraw(null)}
        title={(() => {
          const o = withdraw?.order_id ? orders.get(withdraw.order_id) : undefined
          return o ? `Withdraw the report on ${o.number}?` : 'Withdraw this report?'
        })()}
        description="It stops counting at your shop and on the network straight away. You can report the customer again later."
        confirmLabel="Withdraw report"
        onConfirm={async () => {
          if (!withdraw) return
          try {
            await withdrawal.mutateAsync(withdraw.id)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </ShieldPage>
  )
}
