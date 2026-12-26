import { useId, useState, type KeyboardEvent, type MouseEvent } from 'react'

/**
 * The search-as-you-type picker of live's product search, stock's product picker and the supplier picker
 * (compaction R3): the list opens on focus and typing, the arrow keys move within it (stopping at its ends), Enter
 * picks, Esc closes it without closing a dialog around it, and a mouse-down picks before the input loses focus.
 * Each picker keeps its own markup and its search (which may wait for `open`); `bind` wires the options it found.
 */
export function useCombobox() {
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const listId = useId()
  function bind<T extends { id: string }>(items: readonly T[], onPick: (item: T, index: number) => void) {
    const optionId = (item: T) => `${listId}-${item.id}`
    const current = items[active]
    function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        setOpen(true)
        setActive((a) => Math.min(items.length - 1, a + 1))
      } else if (e.key === 'ArrowUp') {
        e.preventDefault()
        setActive((a) => Math.max(0, a - 1))
      } else if (e.key === 'Enter') {
        if (open && current) {
          e.preventDefault()
          onPick(current, active)
        }
      } else if (e.key === 'Escape' && open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }
    return {
      /** The text box's role and state; the picker adds its value, its onChange (calling `typed`) and its looks. */
      input: {
        role: 'combobox' as const,
        'aria-expanded': open,
        'aria-controls': listId,
        'aria-autocomplete': 'list' as const,
        'aria-activedescendant': open && current ? optionId(current) : undefined,
        autoComplete: 'off',
        onFocus: () => setOpen(true),
        onBlur: () => setTimeout(() => setOpen(false), 120),
        onKeyDown,
      },
      option: (item: T, i: number) => ({
        id: optionId(item),
        role: 'option' as const,
        'aria-selected': i === active,
        onMouseDown: (e: MouseEvent) => {
          e.preventDefault()
          onPick(item, i)
        },
        onMouseEnter: () => setActive(i),
      }),
    }
  }
  return {
    open,
    setOpen,
    active,
    listId,
    bind,
    /** After the text changes: the list opens at its first option. */
    typed: () => {
      setActive(0)
      setOpen(true)
    },
  }
}
