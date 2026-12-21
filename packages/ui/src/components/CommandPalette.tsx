import { useEffect, useEffectEvent, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { CornerDownLeft, Search } from 'lucide-react'
import { cn } from '../lib/cn'
import { useModal } from './Dialog'
import { Kbd } from './misc'

export interface CommandItem {
  id: string
  label: string
  group?: string
  keywords?: string[]
  icon?: ReactNode
  /** Right-aligned hint (shortcut, product). */
  hint?: ReactNode
  onSelect: () => void
}

export interface CommandPaletteProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  items: CommandItem[]
  placeholder?: string
}

/** Score a command against a query. 0 = no match. Exported for tests. */
export function scoreCommand(item: Pick<CommandItem, 'label' | 'keywords' | 'group'>, query: string): number {
  const q = query.trim().toLowerCase()
  if (!q) return 1
  const label = item.label.toLowerCase()
  if (label.startsWith(q)) return 100 - label.length / 100
  if (label.split(/[\s/›-]+/).some((w) => w.startsWith(q))) return 60
  if (label.includes(q)) return 40
  const hay = [label, ...(item.keywords ?? []), item.group ?? ''].join(' ').toLowerCase()
  if (hay.includes(q)) return 25
  // subsequence match ("stk" → "stock")
  let i = 0
  for (const ch of label) if (ch === q[i]) i++
  return i === q.length ? 10 : 0
}

export function CommandPalette(props: CommandPaletteProps) {
  // Mounted only while open, so the query and highlight start fresh every time.
  return props.open ? <PaletteDialog {...props} /> : null
}

function PaletteDialog({ onOpenChange, items, placeholder = 'Search pages and actions…' }: CommandPaletteProps) {
  const ref = useModal(true, () => onOpenChange(false))
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const listId = useId()
  const listRef = useRef<HTMLDivElement>(null)

  const results = useMemo(
    () =>
      items
        .map((it, idx) => ({ it, idx, s: scoreCommand(it, query) }))
        .filter((r) => r.s > 0)
        .sort((a, b) => (query ? b.s - a.s : a.idx - b.idx))
        .map((r) => r.it)
        .slice(0, 50),
    [items, query],
  )

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [active])

  function run(item: CommandItem | undefined) {
    if (!item) return
    onOpenChange(false)
    item.onSelect()
  }

  // Groups keep result order: a header renders wherever the group changes.
  return (
    <dialog
      ref={ref}
      aria-label="Command palette"
      onMouseDown={(e) => e.target === e.currentTarget && onOpenChange(false)}
      className="owletly-dialog mx-auto mt-[12vh] w-[min(620px,calc(100vw-24px))] max-w-none overflow-hidden rounded-xl border border-line bg-surface p-0 text-fg shadow-dialog"
    >
      <div className="flex items-center gap-3 border-b border-line px-4">
        <Search className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
        <input
          autoFocus
          role="combobox"
          aria-expanded="true"
          aria-controls={listId}
          aria-activedescendant={results[active] ? `${listId}-${results[active].id}` : undefined}
          value={query}
          placeholder={placeholder}
          onChange={(e) => {
            setQuery(e.target.value)
            setActive(0)
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault()
              setActive((a) => Math.min(a + 1, results.length - 1))
            } else if (e.key === 'ArrowUp') {
              e.preventDefault()
              setActive((a) => Math.max(a - 1, 0))
            } else if (e.key === 'Enter') {
              e.preventDefault()
              run(results[active])
            }
          }}
          className="h-13 min-w-0 flex-1 bg-transparent text-md text-fg outline-none placeholder:text-fg-faint"
        />
        <Kbd>Esc</Kbd>
      </div>
      <div ref={listRef} id={listId} role="listbox" aria-label="Results" className="owletly-scroll max-h-[min(420px,60vh)] overflow-y-auto p-2">
        {results.length === 0 ? <p className="px-3 py-8 text-center text-sm text-fg-subtle">No matches for “{query}”.</p> : null}
        {results.map((item, i) => {
          const header = item.group && item.group !== results[i - 1]?.group ? item.group : null
          return (
            <div key={item.id}>
              {header ? <div className="px-3 pb-1 pt-2.5 text-xs text-fg-subtle">{header}</div> : null}
              <div
                id={`${listId}-${item.id}`}
                role="option"
                aria-selected={i === active}
                data-index={i}
                onMouseMove={() => setActive(i)}
                onClick={() => run(item)}
                className={cn(
                  'flex h-10 cursor-pointer items-center gap-3 rounded-md px-3 text-sm',
                  i === active ? 'bg-surface-2 text-fg' : 'text-fg-muted',
                )}
              >
                {item.icon ? <span className="flex shrink-0 items-center text-fg-subtle [&_svg]:size-4">{item.icon}</span> : null}
                <span className="min-w-0 flex-1 truncate">{item.label}</span>
                {item.hint ? <span className="shrink-0 text-xs text-fg-subtle">{item.hint}</span> : null}
                {i === active ? <CornerDownLeft className="size-3.5 shrink-0 text-fg-faint" aria-hidden="true" /> : null}
              </div>
            </div>
          )
        })}
      </div>
    </dialog>
  )
}

/** Register Cmd/Ctrl+K (or another key with the platform modifier). */
export function useCommandShortcut(onTrigger: () => void, key = 'k') {
  const trigger = useEffectEvent(onTrigger)
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && !e.altKey && e.key.toLowerCase() === key) {
        e.preventDefault()
        trigger()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [key])
}
