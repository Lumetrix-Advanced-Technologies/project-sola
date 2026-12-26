import { cn } from '@owletly/ui'

/**
 * Bangla / English for a page that speaks both (the person's pick, kept in this browser): Settings → Notifications in
 * the accent colour, the Autopilot pages in the product's.
 */
export function LangSwitch({ lang, onChange, label, selected = 'bg-product-soft font-medium text-[var(--product-ink)]' }: { lang: 'bn' | 'en'; onChange: (l: 'bn' | 'en') => void; label: string; selected?: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex h-8.5 items-center rounded-full border border-line bg-surface p-0.5 shadow-xs">
      {(['bn', 'en'] as const).map((l) => (
        <button
          key={l}
          type="button"
          role="radio"
          aria-checked={lang === l}
          lang={l}
          onClick={() => onChange(l)}
          className={cn(
            'owl-press h-7 rounded-full px-3 text-sm outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
            l === 'bn' && 'font-bengali',
            lang === l ? selected : 'text-fg-muted hover:text-fg',
          )}
        >
          {l === 'bn' ? 'বাংলা' : 'English'}
        </button>
      ))}
    </div>
  )
}
