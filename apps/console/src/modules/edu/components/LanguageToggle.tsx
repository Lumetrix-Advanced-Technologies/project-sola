import type { EduLanguage } from '@owletly/sdk/modules/edu'
import { cn } from '@owletly/ui'

/**
 * বাংলা / English switch for lesson text. A two-option radio group: arrow keys move between the options, the change
 * is instant (no animation on a control people flip back and forth while reading).
 */
export function LanguageToggle({ value, onChange, className }: { value: EduLanguage; onChange: (l: EduLanguage) => void; className?: string }) {
  const options: { id: EduLanguage; label: string; lang: string }[] = [
    { id: 'bn', label: 'বাংলা', lang: 'bn' },
    { id: 'en', label: 'English', lang: 'en' },
  ]
  return (
    <div role="radiogroup" aria-label="Lesson language" className={cn('inline-flex h-8.5 items-center rounded-full border border-line bg-surface p-0.5 shadow-xs', className)}>
      {options.map((o) => {
        const on = o.id === value
        return (
          <button
            key={o.id}
            type="button"
            role="radio"
            aria-checked={on}
            lang={o.lang}
            tabIndex={on ? 0 : -1}
            onClick={() => onChange(o.id)}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowRight' || e.key === 'ArrowUp' || e.key === 'ArrowDown') {
                e.preventDefault()
                const next = o.id === 'bn' ? 'en' : 'bn'
                onChange(next)
                const sib = (e.currentTarget.parentElement?.querySelector(`[lang="${next}"]`) as HTMLButtonElement | null) ?? null
                sib?.focus()
              }
            }}
            className={cn(
              'owl-press h-7 rounded-full px-3 text-sm outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
              o.id === 'bn' && 'font-bengali',
              on ? 'bg-[var(--color-p-edu-text)] font-medium text-white dark:text-[var(--color-bg)]' : 'text-fg-muted hover:text-fg',
            )}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}
