import { useRef, useState, type KeyboardEvent } from 'react'
import { X } from 'lucide-react'
import { cn } from '../lib/cn'
import { useFieldControl } from '../components/form'

export type TagValue = string | number | boolean

export interface TagInputProps {
  value: readonly TagValue[] | undefined
  onChange: (next: TagValue[]) => void
  /** Turn typed text into an item (e.g. parse numbers). Return the raw string to let validation flag it. */
  parse?: (raw: string) => TagValue
  placeholder?: string
  disabled?: boolean
  id?: string
  onBlur?: () => void
  'aria-describedby'?: string
  'aria-invalid'?: boolean
  className?: string
}

const SPLIT = /[,\n\t]+/

/**
 * Free-form list of primitives as removable chips. Enter, comma or Tab commits; pasting a
 * comma/newline separated list adds every item; Backspace in the empty input removes the last chip.
 */
export function TagInput({ value, onChange, parse = (s) => s, placeholder = 'Type and press Enter', disabled, className, onBlur, ...props }: TagInputProps) {
  const p = useFieldControl({ ...props, disabled })
  const [draft, setDraft] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)
  const items = value ?? []

  function commit(raw: string): boolean {
    const parts = raw
      .split(SPLIT)
      .map((s) => s.trim())
      .filter(Boolean)
    if (parts.length === 0) return false
    onChange([...items, ...parts.map(parse)])
    setDraft('')
    return true
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'Enter' || e.key === ',' || (e.key === 'Tab' && draft.trim())) {
      if (commit(draft) || e.key !== 'Tab') e.preventDefault()
    } else if (e.key === 'Backspace' && draft === '' && items.length > 0) {
      e.preventDefault()
      onChange(items.slice(0, -1))
    }
  }

  return (
    <div
      onClick={() => inputRef.current?.focus()}
      aria-disabled={p.disabled || undefined}
      className={cn(
        'flex min-h-8.5 w-full flex-wrap items-center gap-1.5 rounded-md border bg-surface px-1.5 py-1 shadow-xs transition-[border-color,box-shadow] duration-150',
        // The Input's focus cue (form.tsx): a border in the focus colour, or a solid ring round the red border of an invalid
        // field, never a faint ring alone (BUG-0271). One border colour per state: cn() does not merge classes, and the
        // invalid border-down lost to border-line-strong in the CSS order.
        p['aria-invalid']
          ? 'border-down focus-within:ring-2 focus-within:ring-down'
          : 'border-line-strong focus-within:border-focus focus-within:ring-3 focus-within:ring-focus/20',
        p.disabled && 'cursor-not-allowed bg-surface-2 opacity-70',
        className,
      )}
    >
      {items.map((item, i) => (
        <span
          key={`${i}:${String(item)}`}
          className="inline-flex h-6 max-w-full items-center gap-1 rounded-sm border border-line bg-surface-2 pl-2 pr-0.5 text-xs text-fg"
        >
          <span className="truncate">{String(item)}</span>
          <button
            type="button"
            disabled={p.disabled}
            aria-label={`Remove ${String(item)}`}
            onClick={(e) => {
              e.stopPropagation()
              onChange(items.filter((_, j) => j !== i))
            }}
            className="inline-flex size-5 items-center justify-center rounded-xs text-fg-subtle outline-none hover:bg-fg/8 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
          >
            <X className="size-3" aria-hidden="true" />
          </button>
        </span>
      ))}
      <input
        ref={inputRef}
        id={p.id}
        aria-describedby={p['aria-describedby']}
        aria-invalid={p['aria-invalid']}
        disabled={p.disabled}
        value={draft}
        placeholder={items.length ? '' : placeholder}
        onChange={(e) => {
          const v = e.target.value
          if (SPLIT.test(v)) commit(v)
          else setDraft(v)
        }}
        onKeyDown={onKeyDown}
        onBlur={() => {
          commit(draft)
          onBlur?.()
        }}
        className="h-6 min-w-24 flex-1 bg-transparent px-1 text-sm text-fg outline-none placeholder:text-fg-faint disabled:cursor-not-allowed"
      />
    </div>
  )
}
