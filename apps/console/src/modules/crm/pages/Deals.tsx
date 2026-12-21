import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { Plus, Search } from 'lucide-react'
import { crm, crmKeys, type Deal, type DealListParams, type DealStatus } from '@owletly/sdk/modules/crm'
import { Button, DataTable, DateTime, EmptyState, Input, Money, PageContainer, PageHeader, Select, TabList, Tabs, type Column } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CrmNav } from '../components/CrmNav'
import { DealDialog, DealDrawer, DealStatusBadge } from '../components/DealParts'
import { formatPhone, shortDay } from '../shared/format'
import { useDebounced, useParamState } from '../shared/hooks'
import { useCursorList } from '../shared/paging'
import { NO_PERMISSION, PERM, usePermissions, useTeam, useUserName } from '../shared/permissions'
import { ProblemNotice } from '../shared/problem'
import { Bn } from '../shared/ui'

export function Component() {
  const perms = usePermissions()
  const userName = useUserName()
  const team = useTeam()
  const [status, setStatus] = useParamState('status', 'open')
  const [owner, setOwner] = useParamState('owner')
  const [open, setOpen] = useParamState('deal')
  const [qParam, setQParam] = useParamState('q')
  const [q, setQ] = useState(qParam)
  const [creating, setCreating] = useState(false)
  const dq = useDebounced(q.trim(), 300)
  useEffect(() => {
    if (dq !== qParam) setQParam(dq)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- sync the debounced box into the URL only
  }, [dq])

  const st = (['open', 'won', 'lost', 'all'].includes(status) ? status : 'open') as DealStatus | 'all'
  const ownerId = owner === 'me' ? (perms.userId ?? '') : owner
  const params: DealListParams = { limit: 50, ...(st !== 'all' ? { status: st } : {}), ...(ownerId ? { owner_id: ownerId } : {}), ...(qParam ? { q: qParam } : {}) }
  const list = useCursorList(crmKeys.deals(params), (c, cursor, signal) => crm.listDeals(c, { ...params, cursor }, { signal }), { enabled: owner !== 'me' || Boolean(perms.userId) })
  const canDeal = perms.can(PERM.dealManage)

  const columns: Column<Deal>[] = [
    { id: 'title', header: 'Deal', cell: (d) => <Bn className="block max-w-[260px] truncate font-medium text-fg">{d.title}</Bn> },
    {
      id: 'contact',
      header: 'Contact',
      cell: (d) =>
        d.contact ? (
          <Link to={`/crm/contacts/${d.contact_id}`} onClick={(e) => e.stopPropagation()} className="block max-w-[200px] truncate text-fg-muted underline-offset-4 hover:text-fg hover:underline">
            <Bn>{d.contact.name || formatPhone(d.contact.phone)}</Bn>
          </Link>
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
    { id: 'stage', header: 'Stage', hideOnMobile: true, cell: (d) => <span className="whitespace-nowrap text-fg-muted">{d.stage_name} <span className="text-fg-subtle">({d.probability}%)</span></span> },
    { id: 'status', header: 'Status', cell: (d) => <DealStatusBadge deal={d} /> },
    { id: 'value', header: 'Value', align: 'right', cell: (d) => <Money fraction="auto" minor={d.value_minor} currency={d.currency} className="text-fg" /> },
    { id: 'close', header: 'Expected close', align: 'right', hideOnMobile: true, cell: (d) => <span className="whitespace-nowrap tabular-nums text-fg-muted">{d.expected_close ? shortDay(d.expected_close) : '—'}</span> },
    { id: 'owner', header: 'Owner', hideOnMobile: true, cell: (d) => <span className="whitespace-nowrap text-fg-muted">{userName(d.owner_user_id)}</span> },
    {
      id: 'activity',
      header: 'Last touch',
      align: 'right',
      hideOnMobile: true,
      cell: (d) => <DateTime value={d.last_activity_at ?? d.stage_entered_at} format="relative" className="whitespace-nowrap text-fg-muted" />,
    },
  ]

  return (
    <div style={productStyle('keeper')}>
      <PageContainer width="wide">
        <PageHeader
          title="Deals"
          description="Every deal across pipelines. Open the board to move them stage by stage."
          actions={
            <Button variant="primary" icon={<Plus />} onClick={() => setCreating(true)} disabled={!canDeal} title={canDeal ? undefined : NO_PERMISSION}>
              New deal
            </Button>
          }
        />
        <CrmNav />
        <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
          <Tabs value={st} onValueChange={setStatus}>
            <TabList
              aria-label="Deal status"
              items={[
                { value: 'open', label: 'Open' },
                { value: 'won', label: 'Won' },
                { value: 'lost', label: 'Lost' },
                { value: 'all', label: 'All' },
              ]}
            />
          </Tabs>
          <div className="flex flex-1 flex-wrap justify-end gap-2">
            <div className="min-w-0 flex-1 basis-56 sm:max-w-xs">
              <label htmlFor="deals-q" className="sr-only">
                Search deals
              </label>
              <Input id="deals-q" type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search titles" leading={<Search className="size-4" aria-hidden="true" />} />
            </div>
            <Select
              aria-label="Owner"
              value={owner}
              onChange={(e) => setOwner(e.target.value)}
              className="w-44"
              options={[{ value: '', label: 'Anyone' }, { value: 'me', label: 'Mine' }, ...(team.data ?? []).filter((u) => u.id !== perms.userId).map((u) => ({ value: u.id, label: u.name }))]}
            />
          </div>
        </div>
        {list.isError ? (
          <ProblemNotice error={list.error} title="Deals could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={columns}
            rows={list.rows}
            loading={list.isPending}
            getRowId={(d) => d.id}
            onRowClick={(d) => setOpen(d.id)}
            selectedId={open || undefined}
            hasMore={list.hasMore}
            onLoadMore={list.loadMore}
            loadingMore={list.loadingMore}
            density="compact"
            caption="Deals"
            empty={<EmptyState size="sm" title={st === 'open' ? 'No open deals' : 'No deals here'} description={owner === 'me' ? 'None of these deals are yours.' : undefined} action={canDeal && st === 'open' ? <Button variant="secondary" onClick={() => setCreating(true)}>New deal</Button> : undefined} />}
          />
        )}
      </PageContainer>
      <DealDialog open={creating} onClose={() => setCreating(false)} onSaved={(d) => setOpen(d.id)} />
      <DealDrawer dealId={open || null} onClose={() => setOpen('')} />
    </div>
  )
}
