import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Ban, Search } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { play, type Voucher, type VoucherStatus } from '@owletly/sdk/modules/play'
import { useOwletlyClient } from '@owletly/sdk/react'
import { ConfirmDialog, CopyButton, DataTable, DateTime, EmptyState, Field, IconButton, Input, Money, Select, TabList, Tabs, Tooltip, type Column, useToast } from '@owletly/ui'
import { PlayPage } from '../components/PlayPage'
import { Bn, VoucherBadge } from '../components/bits'
import { prizeValue, shortId } from '../lib/format'
import { useContactNames } from '../lib/contacts'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useCampaignNames, useVouchers } from '../lib/queries'

type Filter = 'all' | VoucherStatus

export function Component() {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const [search, setSearch] = useSearchParams()
  const campaignId = search.get('campaign') ?? ''
  const status = (search.get('status') ?? 'all') as Filter
  // a voucher code is a bearer secret: kept in memory, never in the page URL (history, shared links)
  const [code, setCode] = useState('')
  const [codeInput, setCodeInput] = useState('')
  const params = useMemo(
    () => ({ campaign_id: campaignId || undefined, status: status === 'all' ? undefined : status, code: code || undefined }),
    [campaignId, status, code],
  )
  const vouchers = useVouchers(params)
  const names = useCampaignNames()
  const rows = vouchers.data?.pages.flatMap((p) => p.data)
  const customers = useContactNames(rows?.map((v) => v.contact_id) ?? [])
  const [voiding, setVoiding] = useState<Voucher | null>(null)
  const [reason, setReason] = useState('')

  const setParam = (k: string, v: string) => {
    const next = new URLSearchParams(search)
    if (v && v !== 'all') next.set(k, v)
    else next.delete(k)
    setSearch(next, { replace: true })
  }

  const columns: Column<Voucher>[] = [
    {
      id: 'code',
      header: 'Code',
      cell: (v) => (
        <span className="inline-flex items-center gap-1">
          <span className="font-mono text-[12px] font-semibold tracking-wide text-fg">{v.display_code}</span>
          {canManage && !v.code.includes('•') ? (
            <span onClick={(e) => e.stopPropagation()}>
              <CopyButton text={v.code} label={`Copy voucher code ${v.display_code}`} size="xs" />
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'prize',
      header: 'Prize',
      cell: (v) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-fg">{v.prize_label ?? prizeValue(v, v.currency)}</span>
          <span className="truncate text-xs text-fg-subtle">{prizeValue(v, v.currency, { withMinimum: true })}</span>
        </span>
      ),
    },
    { id: 'status', header: 'Status', cell: (v) => <VoucherBadge status={v.status} /> },
    {
      id: 'customer',
      header: 'Customer',
      cell: (v) =>
        v.contact_id ? (
          <Link to={`/crm/contacts/${v.contact_id}`} className="truncate text-fg hover:underline" onClick={(e) => e.stopPropagation()}>
            <Bn>{customers.get(v.contact_id) ?? shortId(v.contact_id)}</Bn>
          </Link>
        ) : (
          <span className="text-fg-subtle">Anyone with the code</span>
        ),
      hideOnMobile: true,
    },
    {
      id: 'campaign',
      header: 'Campaign',
      cell: (v) => (
        <Link to={`/play/campaigns/${v.campaign_id}`} className="truncate text-fg-muted hover:text-fg hover:underline" onClick={(e) => e.stopPropagation()}>
          {names.map.get(v.campaign_id)?.name ?? shortId(v.campaign_id)}
        </Link>
      ),
      hideOnMobile: true,
    },
    {
      id: 'dates',
      header: 'Won / expires',
      cell: (v) => (
        <span className="flex flex-col text-xs">
          <span className="text-fg-muted">
            <DateTime value={v.issued_at} format="date" />
          </span>
          <span className={v.status === 'active' ? 'text-fg' : 'text-fg-subtle'}>
            until <DateTime value={v.expires_at} format="date" />
          </span>
        </span>
      ),
      hideOnMobile: true,
    },
    {
      id: 'used',
      header: 'Used on',
      align: 'right',
      cell: (v) =>
        v.order_id ? (
          <span className="flex flex-col items-end">
            <Link to={`/sales/orders/${v.order_id}`} className="font-mono text-[12px] text-fg hover:underline" onClick={(e) => e.stopPropagation()}>
              Order {shortId(v.order_id)}
            </Link>
            {v.discount_minor !== null ? <Money minor={v.discount_minor} currency={v.currency} fraction="auto" className="text-xs text-fg-muted" /> : null}
          </span>
        ) : v.voided_at ? (
          <span className="text-xs text-fg-subtle">{v.void_reason || 'Cancelled'}</span>
        ) : (
          <span className="text-fg-subtle">—</span>
        ),
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (v) =>
        canManage && v.status === 'active' ? (
          <Tooltip content="Cancel this voucher so it cannot be used">
            <IconButton
              aria-label={`Cancel voucher ${v.display_code}`}
              size="sm"
              onClick={(e) => {
                e.stopPropagation()
                setReason('')
                setVoiding(v)
              }}
            >
              <Ban />
            </IconButton>
          </Tooltip>
        ) : null,
    },
  ]

  const campaignOptions = [{ value: '', label: 'All campaigns' }, ...[...names.map.values()].map((c) => ({ value: c.id, label: c.name }))]
  const codeForbidden = vouchers.error?.code === 'code_search_forbidden'
  return (
    <PlayPage title="Vouchers" description="Prizes customers won, and whether they used them. Codes are secrets: people without the marketer role see them masked.">
      <Tabs value={status} onValueChange={(v) => setParam('status', v)}>
        <TabList
          aria-label="Filter vouchers by status"
          items={[
            { value: 'all', label: 'All' },
            { value: 'active', label: 'Unused' },
            { value: 'redeemed', label: 'Used' },
            { value: 'expired', label: 'Expired' },
            { value: 'voided', label: 'Cancelled' },
          ]}
        />
      </Tabs>
      <div className="flex flex-wrap items-end gap-3">
        <Select aria-label="Campaign" value={campaignId} onChange={(e) => setParam('campaign', e.target.value)} options={campaignOptions} className="w-full sm:w-64" />
        {canManage ? (
          <form
            role="search"
            className="w-full sm:w-64"
            onSubmit={(e) => {
              e.preventDefault()
              setCode(codeInput.trim())
            }}
          >
            <Input
              aria-label="Find a voucher by its code"
              placeholder="Find by code, like K7M2-9QXT"
              leading={<Search />}
              value={codeInput}
              onChange={(e) => {
                setCodeInput(e.target.value)
                if (!e.target.value) setCode('')
              }}
              className="font-mono uppercase"
              spellCheck={false}
              autoComplete="off"
            />
          </form>
        ) : null}
      </div>
      {vouchers.isError && !codeForbidden ? (
        <ProblemNotice error={vouchers.error} onRetry={() => void vouchers.refetch()} />
      ) : codeForbidden ? (
        <ProblemNotice error={vouchers.error} compact />
      ) : (
        <DataTable
          caption="Vouchers"
          columns={columns}
          rows={rows}
          getRowId={(v) => v.id}
          loading={vouchers.isPending}
          hasMore={vouchers.hasNextPage}
          onLoadMore={() => void vouchers.fetchNextPage()}
          loadingMore={vouchers.isFetchingNextPage}
          empty={
            <EmptyState
              size="sm"
              title={code ? `No voucher with the code ${code.toUpperCase()}` : 'No vouchers here'}
              description={code ? 'Check the code with the customer: letters O, I, L, U and the digits 0 and 1 are never used.' : 'Vouchers appear when customers win a prize.'}
            />
          }
        />
      )}
      <ConfirmDialog
        open={Boolean(voiding)}
        onClose={() => setVoiding(null)}
        title={voiding ? `Cancel voucher ${voiding.display_code}?` : 'Cancel voucher?'}
        description="The customer can no longer use it. This cannot be undone; a voucher already used on an order cannot be cancelled."
        confirmLabel="Cancel voucher"
        cancelLabel="Keep it"
        tone="danger"
        onConfirm={async () => {
          if (!voiding) return
          try {
            await play.voidVoucher(client, voiding.id, reason.trim() || undefined)
            void qc.invalidateQueries({ queryKey: ['play'] })
            toast({ title: `Voucher ${voiding.display_code} cancelled`, tone: 'ok' })
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      >
        <Field label="Reason" help="Kept with the voucher for your team.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Customer asked to cancel" maxLength={200} />
        </Field>
      </ConfirmDialog>
    </PlayPage>
  )
}
