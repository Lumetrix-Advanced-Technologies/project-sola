import { NavLink } from 'react-router'
import { cn } from '@owletly/ui'
import { ACTIVITY, type PilotLang } from '../lib/copy'

/** Bangla / English for the Autopilot pages (the owner's pick, kept in this browser). */
export function LangSwitch({ lang, onChange, label }: { lang: PilotLang; onChange: (l: PilotLang) => void; label: string }) {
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
            lang === l ? 'bg-product-soft font-medium text-[var(--product-ink)]' : 'text-fg-muted hover:text-fg',
          )}
        >
          {l === 'bn' ? 'বাংলা' : 'English'}
        </button>
      ))}
    </div>
  )
}

/** The Autopilot pages: Policies, Approvals and Activity. */
export function PilotTabs({ lang }: { lang: PilotLang }) {
  const t = ACTIVITY[lang]
  return (
    <nav aria-label="Autopilot" className="inline-flex h-8.5 items-center rounded-full border border-line bg-surface p-0.5 shadow-xs">
      {[
        { to: '/pilot/policies', label: t.policies },
        { to: '/pilot/approvals', label: t.approvals },
        { to: '/pilot/activity', label: t.activity },
      ].map((l) => (
        <NavLink
          key={l.to}
          to={l.to}
          className={({ isActive }) =>
            cn(
              'owl-press inline-flex h-7 items-center rounded-full px-3 text-sm outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
              lang === 'bn' && 'font-bengali',
              isActive ? 'bg-product-soft font-medium text-[var(--product-ink)]' : 'text-fg-muted hover:text-fg',
            )
          }
        >
          {l.label}
        </NavLink>
      ))}
    </nav>
  )
}
