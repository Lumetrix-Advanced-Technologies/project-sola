import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ComponentPropsWithoutRef,
  type CSSProperties,
  type ElementType,
  type ReactNode,
} from 'react'
import { Menu as MenuIcon, PanelLeftClose, PanelLeftOpen, X } from 'lucide-react'
import { cn } from '../lib/cn'
import { safeStorage } from '../lib/storage'
import { IconButton } from './Button'
import { useModal } from './Dialog'
import { Tooltip } from './Tooltip'
import { OwlMark } from '../brand/OwlMark'
import { Wordmark, type WordmarkProduct } from '../brand/Wordmark'

interface ShellState {
  collapsed: boolean
  setCollapsed: (v: boolean) => void
  toggleCollapsed: () => void
  mobileOpen: boolean
  setMobileOpen: (v: boolean) => void
}

const ShellContext = createContext<ShellState | null>(null)
/** True inside the collapsed desktop rail (false inside the mobile drawer). */
const RailContext = createContext(false)

export function useShell(): ShellState {
  const ctx = useContext(ShellContext)
  if (!ctx) throw new Error('useShell must be used inside <AppShell>')
  return ctx
}

export interface AppShellProps {
  sidebar: ReactNode
  /** Topbar content (breadcrumbs, search, tenant switcher, user menu). */
  topbar?: ReactNode
  children: ReactNode
  /** localStorage key for the collapsed state. */
  storageKey?: string
  className?: string
}

/**
 * Application frame: collapsible sidebar (lg+), sticky topbar, content area.
 * Below lg the sidebar becomes a modal drawer opened from the topbar.
 */
export function AppShell({ sidebar, topbar, children, storageKey = 'owletly.sidebar', className }: AppShellProps) {
  const [collapsed, setCollapsedState] = useState(() => safeStorage.get(storageKey) === 'collapsed')
  const [mobileOpen, setMobileOpen] = useState(false)
  const setCollapsed = useCallback(
    (v: boolean) => {
      setCollapsedState(v)
      safeStorage.set(storageKey, v ? 'collapsed' : 'expanded')
    },
    [storageKey],
  )
  const state = useMemo<ShellState>(
    () => ({ collapsed, setCollapsed, toggleCollapsed: () => setCollapsed(!collapsed), mobileOpen, setMobileOpen }),
    [collapsed, setCollapsed, mobileOpen],
  )
  // "[" toggles the rail, like Linear.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      if (e.key !== '[' || e.metaKey || e.ctrlKey || e.altKey) return
      if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return
      setCollapsed(!collapsed)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [collapsed, setCollapsed])

  return (
    <ShellContext.Provider value={state}>
      <a
        href="#main"
        className="sr-only z-[200] rounded-md bg-inverse px-3 py-2 text-sm text-on-inverse focus:not-sr-only focus:fixed focus:left-3 focus:top-3"
      >
        Skip to content
      </a>
      <div className={cn('flex min-h-dvh bg-bg text-fg', className)}>
        <aside
          className="sticky top-0 hidden h-dvh shrink-0 flex-col border-r border-line bg-bg transition-[width] duration-200 ease-standard lg:flex"
          style={{ width: collapsed ? 'var(--sidebar-w-collapsed)' : 'var(--sidebar-w)' }}
        >
          <RailContext.Provider value={collapsed}>{sidebar}</RailContext.Provider>
        </aside>
        <div className="flex min-w-0 flex-1 flex-col">
          <header className="sticky top-0 z-30 flex h-[var(--topbar-h)] shrink-0 items-center gap-2 border-b border-line bg-bg/85 px-3 backdrop-blur-md sm:px-4 lg:px-6">
            <IconButton aria-label="Open navigation" className="lg:hidden" onClick={() => setMobileOpen(true)}>
              <MenuIcon />
            </IconButton>
            {topbar}
          </header>
          <main id="main" tabIndex={-1} className="min-w-0 flex-1 outline-none">
            {children}
          </main>
        </div>
      </div>
      <MobileNav open={mobileOpen} onClose={() => setMobileOpen(false)}>
        {sidebar}
      </MobileNav>
    </ShellContext.Provider>
  )
}

function MobileNav({ open, onClose, children }: { open: boolean; onClose: () => void; children: ReactNode }) {
  const ref = useModal(open, onClose)
  if (!open) return null
  return (
    <dialog
      ref={ref}
      aria-label="Navigation"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
      className="owletly-drawer-left m-0 mr-auto h-dvh max-h-none w-[min(300px,88vw)] max-w-none border-r border-line bg-bg p-0 text-fg shadow-dialog"
    >
      <div className="relative flex h-full flex-col">
        <IconButton aria-label="Close navigation" size="sm" onClick={onClose} className="absolute right-3 top-3.5 z-10">
          <X />
        </IconButton>
        <RailContext.Provider value={false}>{children}</RailContext.Provider>
      </div>
    </dialog>
  )
}

// ───────────────────────────── Sidebar parts ─────────────────────────────

export function SidebarHeader({ children, className }: { children: ReactNode; className?: string }) {
  const rail = useContext(RailContext)
  return <div className={cn('flex h-[var(--topbar-h)] shrink-0 items-center', rail ? 'justify-center px-2' : 'px-5', className)}>{children}</div>
}

export interface SidebarBrandProps<E extends ElementType = 'a'> {
  /** Which mark: "platform" (owletly), "ops" (owletly ops) or a product. Default "platform". */
  product?: WordmarkProduct
  /** Render as a router link: as={Link} to="/". Default an <a>. */
  as?: E
  /** Accessible name of the home link. Default "owletly home". */
  label?: string
  className?: string
}

/**
 * The brand slot at the top of the sidebar: the wordmark whose owl blinks now and then (and winks when you hover
 * it), collapsing to the owl head alone in the rail. Put it inside <SidebarHeader>.
 */
export function SidebarBrand<E extends ElementType = 'a'>({
  product = 'platform',
  as,
  label = 'Owletly home',
  className,
  ...rest
}: SidebarBrandProps<E> & Omit<ComponentPropsWithoutRef<E>, keyof SidebarBrandProps<E>>) {
  const Comp: ElementType = as ?? 'a'
  const rail = useContext(RailContext)
  return (
    <Comp
      aria-label={label}
      {...(rest as Record<string, unknown>)}
      className={cn('owl-hover-wink owl-press flex items-center rounded-md text-fg outline-none focus-visible:ring-2 focus-visible:ring-focus', className)}
    >
      {rail ? <OwlMark size={30} state="idle-blink" product={product} /> : <Wordmark product={product} size="md" owl="idle-blink" aria-hidden="true" />}
    </Comp>
  )
}

export function SidebarNav({ children, className, label = 'Main' }: { children: ReactNode; className?: string; label?: string }) {
  return (
    <nav aria-label={label} className={cn('owletly-scroll flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto overflow-x-hidden px-3 py-3', className)}>
      {children}
    </nav>
  )
}

export function SidebarFooter({ children, className }: { children?: ReactNode; className?: string }) {
  const shell = useContext(ShellContext)
  const rail = useContext(RailContext)
  return (
    <div className={cn('flex shrink-0 flex-col gap-1 border-t border-line p-3', className)}>
      {children}
      {shell ? (
        <div className={cn('hidden lg:flex', rail ? 'justify-center' : 'justify-end')}>
          <Tooltip content={rail ? 'Expand sidebar  [' : 'Collapse sidebar  ['} side="right">
            <IconButton aria-label={rail ? 'Expand sidebar' : 'Collapse sidebar'} size="sm" onClick={shell.toggleCollapsed}>
              {rail ? <PanelLeftOpen /> : <PanelLeftClose />}
            </IconButton>
          </Tooltip>
        </div>
      ) : null}
    </div>
  )
}

export interface SidebarSectionProps {
  /** Section heading — typically a product <Wordmark/>. Hidden in the collapsed rail. */
  title?: ReactNode
  /** Product colour for item accents in this section. */
  color?: string
  children: ReactNode
  className?: string
}

export function SidebarSection({ title, color, children, className }: SidebarSectionProps) {
  const rail = useContext(RailContext)
  return (
    <div className={cn('flex flex-col gap-0.5', className)} style={color ? ({ '--product': color } as CSSProperties) : undefined}>
      {title && !rail ? <div className="mb-1 flex h-6 items-center px-2.5">{title}</div> : null}
      {title && rail ? <div className="mx-auto mb-1 mt-1 h-px w-6 bg-line" aria-hidden="true" /> : null}
      {children}
    </div>
  )
}

type SidebarItemOwnProps<E extends ElementType> = {
  as?: E
  icon?: ReactNode
  label: ReactNode
  active?: boolean
  badge?: ReactNode
  className?: string
}

export type SidebarItemProps<E extends ElementType = 'a'> = SidebarItemOwnProps<E> &
  Omit<ComponentPropsWithoutRef<E>, keyof SidebarItemOwnProps<E> | 'children'>

/** Nav item. Pass `as={Link}` (react-router) plus `to`. The active item sits on a raised paper chip. */
export function SidebarItem<E extends ElementType = 'a'>({ as, icon, label, active, badge, className, ...rest }: SidebarItemProps<E>) {
  const Comp: ElementType = as ?? 'a'
  const rail = useContext(RailContext)
  const shell = useContext(ShellContext)
  const restProps = rest as Record<string, unknown> & { onClick?: (e: unknown) => void }
  const item = (
    <Comp
      aria-current={active ? 'page' : undefined}
      {...restProps}
      onClick={(e: unknown) => {
        restProps.onClick?.(e)
        shell?.setMobileOpen(false)
      }}
      className={cn(
        'group relative flex h-8 shrink-0 items-center gap-2.5 rounded-md text-sm outline-none transition-colors duration-100',
        'focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus',
        rail ? 'mx-auto w-9 justify-center' : 'px-2.5',
        active
          ? 'bg-surface font-medium text-fg shadow-sm'
          : 'text-fg-muted hover:bg-surface-2/80 hover:text-fg',
        className,
      )}
    >
      {icon ? (
        <span
          className={cn(
            'flex shrink-0 items-center [&_svg]:size-4',
            active ? 'text-product' : 'text-fg-subtle group-hover:text-fg-muted',
          )}
          aria-hidden="true"
        >
          {icon}
        </span>
      ) : null}
      {rail ? <span className="sr-only">{label}</span> : <span className="min-w-0 flex-1 truncate">{label}</span>}
      {badge && !rail ? <span className="shrink-0">{badge}</span> : null}
      {badge && rail ? <span className="absolute right-1 top-1 size-1.5 rounded-full bg-product" aria-hidden="true" /> : null}
    </Comp>
  )
  if (!rail) return item
  return (
    <Tooltip content={label} side="right">
      {item}
    </Tooltip>
  )
}

/** Is the desktop rail collapsed? (false in the mobile drawer) */
export function useRail(): boolean {
  return useContext(RailContext)
}
