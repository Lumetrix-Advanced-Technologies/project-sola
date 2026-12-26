import { cn } from '@owletly/ui'
import { usePosLang, usePosCopy, type PosLang } from '../lib/i18n'

/** বাংলা / English for the till (lib/i18n.ts): a two-option radio group, the change instant. */
export function LanguageSwitch({ className }: { className?: string }) {
  const [lang, setLang] = usePosLang()
  const c = usePosCopy()
  const options: { id: PosLang; label: string }[] = [
    { id: 'bn', label: c.lang.bn },
    { id: 'en', label: c.lang.en },
  ]
  return (
    <div role="radiogroup" aria-label={c.lang.label} className={cn('inline-flex h-8 items-center rounded-full border border-line bg-surface p-0.5', className)}>
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          role="radio"
          lang={o.id}
          aria-checked={lang === o.id}
          onClick={() => setLang(o.id)}
          className={cn(
            'h-7 rounded-full px-2.5 text-xs font-medium',
            o.id === 'bn' && 'font-bengali',
            lang === o.id ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}
