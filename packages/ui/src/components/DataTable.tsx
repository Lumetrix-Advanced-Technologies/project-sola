import { useMemo, useState, type KeyboardEvent, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import { cn } from '../lib/cn'
import { Button } from './Button'
import { Skeleton } from './Skeleton'

export interface Column<T> {
  id: string
  header: ReactNode
  /** Cell renderer. Defaults to String(accessor(row)). */
  cell?: (row: T, index: number) => ReactNode
  /** Value used for default rendering and client-side sorting. */
  accessor?: (row: T) => string | number | bigint | boolean | Date | null | undefined
  sortable?: boolean
  align?: 'left' | 'right' | 'center'
  /** CSS width, e.g. 120 or "20%". */
  width?: number | string
  className?: string
  /** Hide below the md breakpoint. */
  hideOnMobile?: boolean
}

export interface SortState {
  id: string
  dir: 'asc' | 'desc'
}

export interface DataTableProps<T> {
  columns: Column<T>[]
  rows: T[] | undefined
  getRowId: (row: T) => string
  onRowClick?: (row: T) => void
  /** Highlight a row (e.g. the one open in a drawer). */
  selectedId?: string
  loading?: boolean
  /** Shown when rows is empty and not loading. */
  empty?: ReactNode
  /** Controlled sort. When onSortChange is set, sorting is left to the caller (server-side). */
  sort?: SortState | null
  defaultSort?: SortState | null
  onSortChange?: (sort: SortState | null) => void
  /** Cursor pagination: show "Load more" when true. */
  hasMore?: boolean
  onLoadMore?: () => void
  loadingMore?: boolean
  density?: 'compact' | 'comfortable'
  caption?: string
  className?: string
  /** Sticky header inside a scroll container. */
  stickyHeader?: boolean
}

function compare(a: unknown, b: unknown): number {
  if (a === b) return 0
  if (a === null || a === undefined) return 1
  if (b === null || b === undefined) return -1
  if (a instanceof Date && b instanceof Date) return a.getTime() - b.getTime()
  if (typeof a === 'number' && typeof b === 'number') return a - b
  if (typeof a === 'bigint' && typeof b === 'bigint') return a < b ? -1 : 1
  if (typeof a === 'boolean' && typeof b === 'boolean') return a ? -1 : 1
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' })
}

export function DataTable<T>({
  columns,
  rows,
  getRowId,
  onRowClick,
  selectedId,
  loading,
  empty,
  sort: sortProp,
  defaultSort = null,
  onSortChange,
  hasMore,
  onLoadMore,
  loadingMore,
  density = 'comfortable',
  caption,
  className,
  stickyHeader,
}: DataTableProps<T>) {
  const [innerSort, setInnerSort] = useState<SortState | null>(defaultSort)
  const sort = sortProp !== undefined ? sortProp : innerSort
  const serverSorted = Boolean(onSortChange)

  const sorted = useMemo(() => {
    if (!rows) return []
    if (!sort || serverSorted) return rows
    const col = columns.find((c) => c.id === sort.id)
    if (!col?.accessor) return rows
    const acc = col.accessor
    const sign = sort.dir === 'desc' ? -1 : 1
    const isNil = (v: unknown) => v === null || v === undefined
    return [...rows].sort((a, b) => {
      const va = acc(a)
      const vb = acc(b)
      // Missing values sink to the bottom in both directions.
      if (isNil(va) || isNil(vb)) return isNil(va) === isNil(vb) ? 0 : isNil(va) ? 1 : -1
      return sign * compare(va, vb)
    })
  }, [rows, sort, columns, serverSorted])

  function toggleSort(id: string) {
    const next: SortState | null = !sort || sort.id !== id ? { id, dir: 'asc' } : sort.dir === 'asc' ? { id, dir: 'desc' } : null
    if (sortProp === undefined) setInnerSort(next)
    onSortChange?.(next)
  }

  const cellPad = density === 'compact' ? 'px-3 py-1.5' : 'px-4 py-2.5'
  const alignCls = (a?: Column<T>['align']) => (a === 'right' ? 'text-right' : a === 'center' ? 'text-center' : 'text-left')
  const showSkeleton = loading && (!rows || rows.length === 0)
  const isEmpty = !loading && rows !== undefined && rows.length === 0

  return (
    <div className={cn('overflow-hidden rounded-lg border border-line bg-surface', className)}>
      {/* relative: the scroller is the containing block of sr-only (absolutely positioned) header and cell text, so that
          text is clipped here instead of stretching the page sideways on phones */}
      <div className="owletly-scroll relative overflow-x-auto">
        <table className="w-full border-collapse text-sm">
          {caption ? <caption className="sr-only">{caption}</caption> : null}
          <thead className={cn(stickyHeader && 'sticky top-0 z-10')}>
            <tr className="border-b border-line bg-surface-2/60">
              {columns.map((c) => {
                const active = sort?.id === c.id
                return (
                  <th
                    key={c.id}
                    scope="col"
                    style={{ width: c.width }}
                    aria-sort={active ? (sort?.dir === 'asc' ? 'ascending' : 'descending') : undefined}
                    className={cn(
                      'h-9 whitespace-nowrap font-medium text-fg-subtle',
                      density === 'compact' ? 'px-3' : 'px-4',
                      alignCls(c.align),
                      c.hideOnMobile && 'hidden md:table-cell',
                    )}
                  >
                    {c.sortable ? (
                      <button
                        type="button"
                        onClick={() => toggleSort(c.id)}
                        className={cn(
                          'group -mx-1 inline-flex items-center gap-1 rounded-sm px-1 text-xs outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus',
                          c.align === 'right' && 'flex-row-reverse',
                          active && 'text-fg',
                        )}
                      >
                        {c.header}
                        {active ? (
                          sort?.dir === 'asc' ? (
                            <ArrowUp className="size-3" aria-hidden="true" />
                          ) : (
                            <ArrowDown className="size-3" aria-hidden="true" />
                          )
                        ) : (
                          <ChevronsUpDown className="size-3 opacity-0 transition-opacity group-hover:opacity-60" aria-hidden="true" />
                        )}
                      </button>
                    ) : (
                      <span className="text-xs">{c.header}</span>
                    )}
                  </th>
                )
              })}
            </tr>
          </thead>
          <tbody>
            {showSkeleton
              ? Array.from({ length: 6 }, (_, i) => (
                  <tr key={`sk${i}`} className="border-b border-line last:border-0">
                    {columns.map((c, j) => (
                      <td key={c.id} className={cn(cellPad, c.hideOnMobile && 'hidden md:table-cell')}>
                        <Skeleton className={cn('h-3.5', j === 0 ? 'w-3/4' : 'w-1/2', c.align === 'right' && 'ml-auto')} />
                      </td>
                    ))}
                  </tr>
                ))
              : sorted.map((row, i) => {
                  const id = getRowId(row)
                  const clickable = Boolean(onRowClick)
                  return (
                    <tr
                      key={id}
                      data-selected={selectedId === id || undefined}
                      tabIndex={clickable ? 0 : undefined}
                      onClick={clickable ? () => onRowClick?.(row) : undefined}
                      onKeyDown={
                        clickable
                          ? (e: KeyboardEvent) => {
                              if (e.key === 'Enter' || e.key === ' ') {
                                e.preventDefault()
                                onRowClick?.(row)
                              }
                            }
                          : undefined
                      }
                      className={cn(
                        'border-b border-line transition-colors duration-100 last:border-0',
                        clickable && 'cursor-pointer outline-none hover:bg-surface-2/70 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--color-accent)]',
                        'data-[selected]:bg-accent-soft/60',
                      )}
                    >
                      {columns.map((c) => (
                        <td
                          key={c.id}
                          className={cn(cellPad, 'align-middle text-fg', alignCls(c.align), c.hideOnMobile && 'hidden md:table-cell', c.className)}
                        >
                          {c.cell ? c.cell(row, i) : formatCell(c.accessor?.(row))}
                        </td>
                      ))}
                    </tr>
                  )
                })}
          </tbody>
        </table>
      </div>
      {isEmpty ? <div className="border-t border-line px-6 py-10">{empty ?? <p className="text-center text-sm text-fg-subtle">Nothing here yet.</p>}</div> : null}
      {hasMore && onLoadMore ? (
        <div className="flex justify-center border-t border-line bg-surface-2/40 px-4 py-2.5">
          <Button size="sm" variant="ghost" onClick={onLoadMore} loading={loadingMore}>
            Load more
          </Button>
        </div>
      ) : null}
    </div>
  )
}

function formatCell(v: unknown): ReactNode {
  if (v === null || v === undefined || v === '') return <span className="text-fg-faint">—</span>
  if (v instanceof Date) return v.toISOString()
  if (typeof v === 'boolean') return v ? 'Yes' : 'No'
  return String(v)
}
