import type { ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { Megaphone, MessagesSquare, Sparkles } from 'lucide-react'
import { cn } from '@owletly/ui'

const ITEMS = [
  { to: '/closer', label: 'Inbox', icon: MessagesSquare, match: (p: string) => p === '/closer' || p.startsWith('/closer/c/') },
  { to: '/closer/try', label: 'Try the agent', icon: Sparkles, match: (p: string) => p.startsWith('/closer/try') },
  { to: '/closer/broadcasts', label: 'Broadcasts', icon: Megaphone, match: (p: string) => p.startsWith('/closer/broadcasts') },
]

/**
 * The closer area's own navigation. The sidebar lists one entry ("Inbox") per the shell's product grouping;
 * the sandbox and broadcasts are one tab away here (and in the command palette).
 */
export function CloserNav({ aside, className }: { aside?: ReactNode; className?: string }) {
  const { pathname } = useLocation()
  return (
    <div className={cn('flex min-w-0 items-center justify-between gap-3 border-b border-line', className)}>
      <nav aria-label="owlKEEPER" className="owletly-scroll -mb-px flex min-w-0 gap-5 overflow-x-auto">
        {ITEMS.map((it) => {
          const Icon = it.icon
          const active = it.match(pathname)
          return (
            <Link
              key={it.to}
              to={it.to}
              aria-current={active ? 'page' : undefined}
              className={cn(
                'flex h-11 shrink-0 items-center gap-1.5 border-b-2 text-sm focus-visible:-outline-offset-2 transition-colors duration-150 focus-visible:text-fg',
                active ? 'border-product font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
              )}
            >
              <Icon className="size-4" aria-hidden="true" />
              {it.label}
            </Link>
          )
        })}
      </nav>
      {aside ? <div className="flex shrink-0 items-center gap-2">{aside}</div> : null}
    </div>
  )
}
