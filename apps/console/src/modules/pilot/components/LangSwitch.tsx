import { NavLink } from 'react-router'
import { cn } from '@owletly/ui'
import { ACTIVITY, type PilotLang } from '../lib/copy'

export { LangSwitch } from '../../../shell/LangSwitch'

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
