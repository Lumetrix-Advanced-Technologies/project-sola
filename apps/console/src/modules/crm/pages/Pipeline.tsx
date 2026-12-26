import { useState, type DragEvent } from 'react'
import { ArrowRightLeft, CalendarDays, Plus, Trophy } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type Board, type BoardColumn, type Deal, type Stage } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Avatar, Badge, Button, EmptyState, Menu, Money, PageContainer, PageHeader, Select, Skeleton, cn, formatMoneyCompact } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CrmNav } from '../components/CrmNav'
import { DealDialog, DealDrawer, useMoveDeal, usePipelines } from '../components/DealParts'
import { shortDay } from '../shared/format'
import { useWorkspaceToday } from '../../pulse/lib/range'
import { useParamState } from '../../../lib/hooks'
import { NO_PERMISSION, PERM, usePermissions, useUserName } from '../shared/permissions'
import { ProblemNotice } from '../shared/problem'
import { Bn } from '../shared/ui'

/** Moves a deal between columns in the cached board (optimistic drop). */
function moveInBoard(board: Board, deal: Deal, to: Stage): Board {
  const columns = board.columns.map((col) => {
    const has = col.deals.some((d) => d.id === deal.id)
    if (col.stage.id === to.id) {
      if (has) return col
      const moved: Deal = { ...deal, stage_id: to.id, stage_name: to.name, probability: to.probability, status: to.is_won ? 'won' : to.is_lost ? 'lost' : 'open' }
      return { ...col, deals: [moved, ...col.deals], count: col.count + 1, value_minor: col.value_minor + deal.value_minor, weighted_value_minor: col.weighted_value_minor + Math.round((deal.value_minor * to.probability) / 100) }
    }
    if (has)
      return {
        ...col,
        deals: col.deals.filter((d) => d.id !== deal.id),
        count: col.count - 1,
        value_minor: col.value_minor - deal.value_minor,
        weighted_value_minor: col.weighted_value_minor - Math.round((deal.value_minor * col.stage.probability) / 100),
      }
    return col
  })
  return { ...board, columns }
}

export function Component() {
  const perms = usePermissions()
  const qc = useQueryClient()
  const pipelines = usePipelines()
  const [pidParam, setPid] = useParamState('pipeline')
  const def = pipelines.data?.data.find((p) => p.is_default) ?? pipelines.data?.data[0]
  const pid = pidParam || def?.id || ''
  const board = useOwletlyQuery(crmKeys.board(pid), (c, { signal }) => crm.board(c, pid, { per_stage: 100 }, { signal }), { enabled: Boolean(pid), staleTime: 15_000 })
  const [creating, setCreating] = useState<string | null>(null)
  const [openDeal, setOpenDeal] = useState<string | null>(null)
  const [dragging, setDragging] = useState<Deal | null>(null)
  const [over, setOver] = useState<string | null>(null)
  const canDeal = perms.can(PERM.dealManage)

  const mover = useMoveDeal({
    onFailed: () => void qc.invalidateQueries({ queryKey: crmKeys.board(pid) }),
  })
  const drop = (deal: Deal, stage: Stage) => {
    if (deal.stage_id === stage.id) return
    if (!stage.is_lost) qc.setQueryData<Board>(crmKeys.board(pid), (b) => (b ? moveInBoard(b, deal, stage) : b))
    mover.request(deal, stage)
  }

  const cols = board.data?.columns ?? []
  const openCols = cols.filter((c) => !c.stage.is_won && !c.stage.is_lost)
  const openValue = openCols.reduce((n, c) => n + c.value_minor, 0)
  const weighted = openCols.reduce((n, c) => n + c.weighted_value_minor, 0)
  const openCount = openCols.reduce((n, c) => n + c.count, 0)
  const cur = board.data?.currency ?? 'BDT'

  return (
    <div style={productStyle('keeper')}>
      <PageContainer width="wide">
        <PageHeader
          title="Pipeline"
          description={
            board.data
              ? `${openCount} open ${openCount === 1 ? 'deal' : 'deals'} worth ${formatMoneyCompact(openValue, { currency: cur })}, ${formatMoneyCompact(weighted, { currency: cur })} weighted by stage.`
              : 'Wholesale and bulk deals, stage by stage. Drag a card to move it.'
          }
          actions={
            <>
              {(pipelines.data?.data.length ?? 0) > 1 ? (
                <Select aria-label="Pipeline" value={pid} onChange={(e) => setPid(e.target.value)} options={pipelines.data!.data.map((p) => ({ value: p.id, label: p.name }))} className="w-48" />
              ) : null}
              <Button variant="primary" icon={<Plus />} onClick={() => setCreating('')} disabled={!canDeal} title={canDeal ? undefined : NO_PERMISSION}>
                New deal
              </Button>
            </>
          }
        />
        <CrmNav />

        {pipelines.isError ? (
          <ProblemNotice error={pipelines.error} title="Pipelines could not be loaded" onRetry={() => void pipelines.refetch()} />
        ) : board.isError ? (
          <ProblemNotice error={board.error} title="The board could not be loaded" onRetry={() => void board.refetch()} />
        ) : !board.data ? (
          <div className="flex gap-3 overflow-hidden">
            {[1, 2, 3, 4].map((i) => (
              <div key={i} className="w-72 shrink-0 rounded-lg border border-line bg-surface-2/50 p-3">
                <Skeleton className="h-5 w-24" />
                <Skeleton className="mt-3 h-20" />
                <Skeleton className="mt-2 h-20" />
              </div>
            ))}
          </div>
        ) : cols.every((c) => c.count === 0) ? (
          <EmptyState title="No deals yet" description="Add the first wholesale enquiry or bulk pre-order. Deals also open from conversations when that setting is on." action={canDeal ? <Button variant="primary" onClick={() => setCreating('')}>New deal</Button> : null} />
        ) : (
          <>
            <p className="mb-2 text-xs text-fg-subtle">Drag cards between stages, or use a card's move button. Moving to Lost asks for a reason.</p>
            <div className="owletly-scroll -mx-4 overflow-x-auto px-4 pb-4 sm:mx-0 sm:px-0" role="list" aria-label={`${board.data.pipeline.name} stages`}>
              <div className="flex min-w-max items-start gap-3">
                {cols.map((col) => (
                  <StageColumn
                    key={col.stage.id}
                    col={col}
                    stages={cols.map((c) => c.stage)}
                    currency={cur}
                    canDeal={canDeal}
                    isOver={over === col.stage.id && dragging?.stage_id !== col.stage.id}
                    onDragOver={(e) => {
                      if (!dragging || !canDeal) return
                      e.preventDefault()
                      e.dataTransfer.dropEffect = 'move'
                      if (over !== col.stage.id) setOver(col.stage.id)
                    }}
                    onDragLeave={() => setOver((o) => (o === col.stage.id ? null : o))}
                    onDrop={(e) => {
                      e.preventDefault()
                      setOver(null)
                      if (dragging) drop(dragging, col.stage)
                      setDragging(null)
                    }}
                    onDragStart={(d) => setDragging(d)}
                    onDragEnd={() => {
                      setDragging(null)
                      setOver(null)
                    }}
                    draggingId={dragging?.id ?? null}
                    onOpen={setOpenDeal}
                    onMove={drop}
                    onAdd={() => setCreating(col.stage.id)}
                  />
                ))}
              </div>
            </div>
          </>
        )}
      </PageContainer>
      <DealDialog open={creating !== null} onClose={() => setCreating(null)} pipelineId={pid} stageId={creating || undefined} onSaved={(d) => setOpenDeal(d.id)} />
      <DealDrawer dealId={openDeal} onClose={() => setOpenDeal(null)} />
      {mover.dialog}
    </div>
  )
}

function StageColumn({
  col,
  stages,
  currency,
  canDeal,
  isOver,
  onDragOver,
  onDragLeave,
  onDrop,
  onDragStart,
  onDragEnd,
  draggingId,
  onOpen,
  onMove,
  onAdd,
}: {
  col: BoardColumn
  stages: Stage[]
  currency: string
  canDeal: boolean
  isOver: boolean
  onDragOver: (e: DragEvent) => void
  onDragLeave: () => void
  onDrop: (e: DragEvent) => void
  onDragStart: (d: Deal) => void
  onDragEnd: () => void
  draggingId: string | null
  onOpen: (id: string) => void
  onMove: (d: Deal, s: Stage) => void
  onAdd: () => void
}) {
  const s = col.stage
  const closed = s.is_won || s.is_lost
  return (
    <section
      role="listitem"
      aria-label={`${s.name}: ${col.count} ${col.count === 1 ? 'deal' : 'deals'}`}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
      className={cn(
        'flex w-72 shrink-0 flex-col rounded-lg border bg-surface-2/50 transition-colors duration-150',
        closed ? 'w-64 border-dashed border-line-strong' : 'border-line',
        isOver && 'border-fg-faint bg-surface-2',
      )}
    >
      <header className="flex flex-col gap-1 border-b border-line px-3 pb-2.5 pt-3">
        <div className="flex items-center justify-between gap-2">
          <h2 className="flex items-center gap-1.5 text-sm font-medium text-fg">
            {s.is_won ? <Trophy className="size-3.5 text-ok" aria-hidden="true" /> : null}
            {s.name}
            <span className="rounded-sm bg-fg/6 px-1.5 text-xs font-normal tabular-nums text-fg-muted">{col.count}</span>
          </h2>
          <span className="text-xs tabular-nums text-fg-subtle">{s.probability}%</span>
        </div>
        <p className="flex items-baseline justify-between text-xs text-fg-subtle">
          <Money fraction="auto" minor={col.value_minor} currency={currency} compact className="text-sm font-medium text-fg" />
          {!closed && s.probability < 100 && col.value_minor > 0 ? (
            <span>
              <Money fraction="auto" minor={col.weighted_value_minor} currency={currency} compact /> weighted
            </span>
          ) : null}
        </p>
        <div aria-hidden="true" className="mt-1 h-0.5 rounded-full bg-fg/6">
          <div className="h-full rounded-full bg-fg-faint" style={{ width: `${s.probability}%` }} />
        </div>
      </header>
      <ul className="flex min-h-24 flex-col gap-2 p-2" aria-label={`Deals in ${s.name}`}>
        {col.deals.map((d) => (
          <DealCard key={d.id} deal={d} stages={stages} canDeal={canDeal} dragging={draggingId === d.id} onDragStart={onDragStart} onDragEnd={onDragEnd} onOpen={onOpen} onMove={onMove} />
        ))}
        {col.deals.length === 0 ? <li className="flex h-16 items-center justify-center rounded-md border border-dashed border-line text-xs text-fg-faint">{isOver ? 'Drop here' : 'No deals'}</li> : null}
        {col.truncated ? <li className="px-1 text-xs text-fg-subtle">Showing the first {col.deals.length} of {col.count}. Use Deals to see the rest.</li> : null}
      </ul>
      {!closed && canDeal ? (
        <button type="button" onClick={onAdd} className="mx-2 mb-2 flex h-8 items-center gap-1.5 rounded-md px-2 text-xs text-fg-subtle outline-none hover:bg-surface hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
          <Plus className="size-3.5" aria-hidden="true" />
          Add a deal here
        </button>
      ) : null}
    </section>
  )
}

function DealCard({
  deal: d,
  stages,
  canDeal,
  dragging,
  onDragStart,
  onDragEnd,
  onOpen,
  onMove,
}: {
  deal: Deal
  stages: Stage[]
  canDeal: boolean
  dragging: boolean
  onDragStart: (d: Deal) => void
  onDragEnd: () => void
  onOpen: (id: string) => void
  onMove: (d: Deal, s: Stage) => void
}) {
  const userName = useUserName()
  const owner = d.owner_user_id ? userName(d.owner_user_id) : null
  const today = useWorkspaceToday() // the workspace's day (BUG-1043)
  const overdueClose = d.status === 'open' && d.expected_close && d.expected_close < today
  return (
    <li
      draggable={canDeal}
      onDragStart={(e) => {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', d.id)
        onDragStart(d)
      }}
      onDragEnd={onDragEnd}
      className={cn(
        'group relative rounded-md border border-line bg-surface p-2.5 shadow-xs transition-[opacity,box-shadow] duration-150',
        canDeal && 'cursor-grab active:cursor-grabbing',
        dragging && 'opacity-40',
        'hover:shadow-sm',
      )}
    >
      <button type="button" onClick={() => onOpen(d.id)} className="block w-full rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-focus">
        <Bn className="line-clamp-2 text-sm font-medium text-fg">{d.title}</Bn>
        <Bn className="mt-0.5 block truncate text-xs text-fg-subtle">{d.contact?.name || 'No contact'}</Bn>
      </button>
      <div className="mt-2 flex items-center justify-between gap-2">
        <Money fraction="auto" minor={d.value_minor} currency={d.currency} className="text-sm text-fg" />
        <div className="flex items-center gap-1.5">
          {d.is_stale ? <Badge tone="degraded">Follow up</Badge> : null}
          {d.expected_close && d.status === 'open' ? (
            <span className={cn('inline-flex items-center gap-1 text-xs tabular-nums', overdueClose ? 'font-medium text-down' : 'text-fg-subtle')} title={overdueClose ? 'Expected close date has passed' : 'Expected close'}>
              <CalendarDays className="size-3" aria-hidden="true" />
              {shortDay(d.expected_close)}
            </span>
          ) : null}
          {owner ? (
            <span title={`Owner: ${owner}`}>
              <Avatar name={owner} size={20} />
            </span>
          ) : null}
          {canDeal ? (
            <Menu
              align="end"
              width={200}
              items={[
                { type: 'label', id: 'l', label: 'Move to' },
                ...stages.map((s) => ({ id: s.id, label: s.name, checked: s.id === d.stage_id, disabled: s.id === d.stage_id, onSelect: () => onMove(d, s) })),
              ]}
              trigger={(p) => (
                <button {...p} type="button" aria-label={`Move ${d.title}`} className="inline-flex size-6 items-center justify-center rounded-sm text-fg-subtle outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
                  <ArrowRightLeft className="size-3.5" aria-hidden="true" />
                </button>
              )}
            />
          ) : null}
        </div>
      </div>
    </li>
  )
}
