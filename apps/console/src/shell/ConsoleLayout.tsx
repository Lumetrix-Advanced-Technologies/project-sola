import { useState, type CSSProperties } from 'react'
import { Link, Outlet, useLocation, useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { House, LogOut, Moon, Receipt, Search, Settings, Sun } from 'lucide-react'
import { identity, identityKeys } from '@sola/sdk'
import { useAuthStore, useSession, useSolaClient, useSolaQuery } from '@sola/sdk/react'
import {
  AppShell,
  Avatar,
  CommandPalette,
  IconButton,
  Kbd,
  Menu,
  PRODUCTS,
  SidebarFooter,
  SidebarHeader,
  SidebarItem,
  SidebarNav,
  SidebarSection,
  SolaDot,
  Tooltip,
  Wordmark,
  useCommandShortcut,
  useRail,
  productOf,
  useTheme,
  type CommandItem,
} from '@sola/ui'
import { MODULES } from '../modules'
import { THEME_KEY } from '../app/sola'
import { allNavEntries, buildNavGroups, isActivePath, platformNavEntries } from './nav'
import { PaletteContext } from './palette'
import { TenantSwitcher } from './TenantSwitcher'
import { BillingBanner } from '../modules/billing/components/BillingBanner'
import { canReadBilling } from '../modules/payments/lib/access'

const NAV_GROUPS = buildNavGroups(MODULES)
const NAV_ENTRIES = allNavEntries(MODULES)
const PLATFORM_ENTRIES = platformNavEntries(MODULES)

function Brand() {
  const rail = useRail()
  return (
    <Link to="/" className="flex items-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-accent/40" aria-label="sola home">
      {rail ? <SolaDot size={14} /> : <Wordmark size="md" />}
    </Link>
  )
}

function Sidebar() {
  const { pathname } = useLocation()
  return (
    <>
      <SidebarHeader>
        <Brand />
      </SidebarHeader>
      <SidebarNav>
        <SidebarSection>
          <SidebarItem as={Link} to="/" icon={<House />} label="Home" active={pathname === '/'} />
        </SidebarSection>
        {NAV_GROUPS.map((g) => (
          <SidebarSection key={g.product} color={PRODUCTS[g.product].color} title={<Wordmark product={g.product} size="xs" />}>
            {g.items.map((item) => {
              const Icon = item.icon
              return <SidebarItem key={item.to} as={Link} to={item.to} icon={<Icon />} label={item.label} active={isActivePath(pathname, item.to)} />
            })}
          </SidebarSection>
        ))}
      </SidebarNav>
      <SidebarFooter>
        {PLATFORM_ENTRIES.map((item) => {
          const Icon = item.icon
          return <SidebarItem key={item.to} as={Link} to={item.to} icon={<Icon />} label={item.label} active={isActivePath(pathname, item.to)} />
        })}
        <SidebarItem as={Link} to="/settings" icon={<Settings />} label="Workspace settings" active={isActivePath(pathname, '/settings')} />
      </SidebarFooter>
    </>
  )
}

function UserMenu({ onSignOut }: { onSignOut: () => void }) {
  const session = useSession()
  const navigate = useNavigate()
  const me = useSolaQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session) })
  const [theme, setTheme] = useTheme(THEME_KEY)
  const name = me.data?.user.name ?? session?.claims.name ?? 'You'
  const email = me.data?.user.email
  return (
    <Menu
      align="end"
      width={248}
      items={[
        { type: 'label', id: 'who', label: email ? `${name} (${email})` : name },
        { type: 'separator', id: 's1' },
        ...(canReadBilling(me.data?.roles ?? session?.claims.roles, me.data?.permissions)
          ? [{ id: 'billing', label: 'Plan & billing', icon: <Receipt />, onSelect: () => navigate('/billing') }, { type: 'separator' as const, id: 's1b' }]
          : []),
        { id: 'light', label: 'Light theme', icon: <Sun />, checked: theme === 'light', onSelect: () => setTheme('light') },
        { id: 'dark', label: 'Dark theme', icon: <Moon />, checked: theme === 'dark', onSelect: () => setTheme('dark') },
        { type: 'separator', id: 's2' },
        { id: 'out', label: 'Sign out', icon: <LogOut />, onSelect: onSignOut },
      ]}
      trigger={(p) => (
        <button type="button" {...p} className="rounded-full outline-none focus-visible:ring-2 focus-visible:ring-accent/40" aria-label={`Account: ${name}`}>
          <Avatar name={name} size={30} />
        </button>
      )}
    />
  )
}

/** Signed-in frame: product-grouped sidebar, topbar (workspace, search, theme, account), ⌘K palette. */
export function ConsoleLayout() {
  const navigate = useNavigate()
  const client = useSolaClient()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [theme, , toggleTheme] = useTheme(THEME_KEY)
  useCommandShortcut(() => setPaletteOpen((o) => !o))

  const signOut = () => {
    // Best effort server-side revoke; the local session is cleared regardless.
    void identity.logout(client).catch(() => undefined)
    auth.clear()
    qc.clear()
    navigate('/login', { replace: true })
  }

  const commands: CommandItem[] = [
      { id: 'home', label: 'Home', group: 'Go to', icon: <House />, onSelect: () => navigate('/') },
      ...NAV_ENTRIES.map<CommandItem>((n) => {
        const product = productOf(n.moduleId)
        const Icon = n.icon
        return {
          id: `nav:${n.to}`,
          label: n.label,
          group: 'Go to',
          keywords: [...(n.keywords ?? []), product.name, n.moduleId],
          icon: <Icon style={{ color: product.color } as CSSProperties} />,
          hint: product.name,
          onSelect: () => navigate(n.to),
        }
      }),
      { id: 'settings', label: 'Workspace settings', group: 'Go to', icon: <Settings />, keywords: ['team', 'users', 'api keys', 'companies'], onSelect: () => navigate('/settings') },
      { id: 'theme', label: 'Switch theme', group: 'Actions', icon: <Moon />, keywords: ['dark', 'light', 'appearance'], onSelect: toggleTheme },
      { id: 'signout', label: 'Sign out', group: 'Actions', icon: <LogOut />, onSelect: signOut },
  ]

  return (
    <PaletteContext.Provider value={{ open: () => setPaletteOpen(true) }}>
      <AppShell
        storageKey="sola.console.sidebar"
        sidebar={<Sidebar />}
        topbar={
          <>
            {/* min-w-0 lets a long workspace name truncate instead of pushing the account button off a 375 px screen */}
            <div className="flex min-w-0 shrink [&>div]:max-w-full">
              <TenantSwitcher />
            </div>
            <div className="flex flex-1 justify-center px-2">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                className="hidden h-8.5 w-full max-w-[420px] items-center gap-2 rounded-md border border-line bg-surface px-3 text-sm text-fg-subtle shadow-xs outline-none transition-colors hover:border-line-strong hover:text-fg-muted focus-visible:ring-2 focus-visible:ring-accent/40 md:flex"
              >
                <Search className="size-4" aria-hidden="true" />
                <span className="flex-1 text-left">Search pages and actions</span>
                <Kbd>Ctrl K</Kbd>
              </button>
            </div>
            <IconButton aria-label="Search" className="md:hidden" onClick={() => setPaletteOpen(true)}>
              <Search />
            </IconButton>
            <Tooltip content={theme === 'dark' ? 'Light theme' : 'Dark theme'}>
              <IconButton aria-label="Switch theme" onClick={toggleTheme}>
                {theme === 'dark' ? <Sun /> : <Moon />}
              </IconButton>
            </Tooltip>
            <UserMenu onSignOut={signOut} />
          </>
        }
      >
        <BillingBanner />
        <Outlet />
      </AppShell>
      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} items={commands} placeholder="Where to?" />
    </PaletteContext.Provider>
  )
}
