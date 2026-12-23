import { useEffect, useState } from 'react'
import { Link, Outlet, useLocation, useMatches, useNavigate, useNavigation } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { House, Lock, LogOut, Moon, Receipt, Search, Settings, Sun } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import { useAuthStore, useSession, useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import {
  AppShell,
  Avatar,
  CommandPalette,
  FeedbackButton,
  IconButton,
  Kbd,
  Menu,
  PageTransition,
  SidebarBrand,
  SidebarFooter,
  SidebarHeader,
  SidebarItem,
  SidebarNav,
  SidebarSection,
  Tooltip,
  Wordmark,
  markColor,
  useCommandShortcut,
  productOf,
  useTheme,
  useToast,
  feedbackSender,
  type CommandItem,
} from '@owletly/ui'
import { notifyKeys, type FeedbackCreated } from '@owletly/sdk/modules/notify'
import { MODULES } from '../modules'
import { THEME_KEY } from '../app/owletly'
import { BUILD } from '../app/alpha'
import { errorTrail } from '../app/errorTrail'
import { FeedbackUpdates } from './FeedbackUpdates'
import { activeOf, allNavEntries, buildNavGroups, isActivePath, platformNavEntries } from './nav'
import { PaletteContext } from './palette'
import { productClass } from './productStyle'
import { pageTitle } from './title'
import { TenantSwitcher } from './TenantSwitcher'
import { BranchSwitcher } from './BranchSwitcher'
import { SuspendedWorkspacesBanner } from './SuspendedWorkspace'
import { OwnerTwoStepBanner, OwnerTwoStepGate, TermsBanner } from './PolicyBanners'
import { lockedModules, moduleOfPath, unlocksOf } from './locked'
import { ModuleLocked } from './ModuleLocked'
import { BillingBanner } from '../modules/billing/components/BillingBanner'
import { TokenBanner } from '../modules/billing/components/TokenBanner'
import { LearnTip } from '../modules/edu/components/LearnTip'
import { canReadBilling } from '../modules/payments/lib/access'

const NAV_GROUPS = buildNavGroups(MODULES)
const NAV_ENTRIES = allNavEntries(MODULES)
const PLATFORM_ENTRIES = platformNavEntries(MODULES)

/** The signed-in user's roles and permissions (cached /me), for nav entries only some roles see. */
function useMe() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const billing = canReadBilling(me.data?.roles ?? session?.claims.roles, me.data?.permissions)
  // modules the workspace does not have (plan entitlements, owlEDU switched off): locked in the nav (P2b)
  const locked = lockedModules(me.data?.modules)
  return { me, session, billing, locked }
}

/** A lock on a sidebar entry whose module is not in the plan; its pages show what it unlocks. */
function LockBadge({ moduleId }: { moduleId: string }) {
  const u = unlocksOf(moduleId)
  return (
    <span className="flex items-center text-fg-subtle" title={u.free ? 'Switched off: free to switch on' : 'Not in your plan: see what it unlocks'}>
      <Lock className="size-3.5" aria-hidden="true" />
      <span className="sr-only">{u.free ? '(switched off)' : '(not in your plan)'}</span>
    </span>
  )
}

function Sidebar() {
  const { pathname } = useLocation()
  const { billing, locked } = useMe()
  const parent = PLATFORM_ENTRIES.filter((e) => e.moduleId !== 'billing' || billing)
  const parentTos = parent.map((e) => e.to)
  return (
    <>
      <SidebarHeader>
        {/* the wordmark's owl blinks now and then and winks on hover; the rail shows the owl head alone */}
        <SidebarBrand as={Link} to="/" />
      </SidebarHeader>
      {/* tighter section rhythm than the default so the five products fit a 900 px laptop screen */}
      <SidebarNav className="gap-3.5!">
        <SidebarSection>
          <SidebarItem as={Link} to="/" icon={<House />} label="Home" active={pathname === '/'} />
        </SidebarSection>
        {NAV_GROUPS.map((g) => (
          <SidebarSection key={g.product} className={productClass(g.product)} title={<Wordmark product={g.product} size="xs" className="text-fg" />}>
            {g.items.map((item) => {
              const Icon = item.icon
              return (
                <SidebarItem
                  key={item.to}
                  as={Link}
                  to={item.to}
                  icon={<Icon />}
                  label={item.label}
                  active={isActivePath(pathname, item.to)}
                  badge={locked.has(item.moduleId) ? <LockBadge moduleId={item.moduleId} /> : undefined}
                  className={locked.has(item.moduleId) ? 'opacity-70' : undefined}
                />
              )
            })}
          </SidebarSection>
        ))}
      </SidebarNav>
      {/* the owletly parent (identity, payments, billing): always in view at the foot of the sidebar */}
      <SidebarFooter>
        <SidebarSection className={productClass('platform')} title={<Wordmark product="platform" size="xs" className="text-fg" />}>
          {parent.map((item) => {
            const Icon = item.icon
            return (
              <SidebarItem
                key={item.to}
                as={Link}
                to={item.to}
                icon={<Icon />}
                label={item.label}
                active={activeOf(pathname, parentTos) === item.to}
                badge={locked.has(item.moduleId) ? <LockBadge moduleId={item.moduleId} /> : undefined}
              />
            )
          })}
          <SidebarItem as={Link} to="/settings" icon={<Settings />} label="Workspace settings" active={isActivePath(pathname, '/settings')} />
        </SidebarSection>
      </SidebarFooter>
    </>
  )
}

function UserMenu({ onSignOut }: { onSignOut: () => void }) {
  const navigate = useNavigate()
  const { me, session, billing } = useMe()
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
        ...(billing
          ? [{ id: 'billing', label: 'Plan & billing', icon: <Receipt />, onSelect: () => navigate('/billing') }, { type: 'separator' as const, id: 's1b' }]
          : []),
        { id: 'light', label: 'Light theme', icon: <Sun />, checked: theme === 'light', onSelect: () => setTheme('light') },
        { id: 'dark', label: 'Dark theme', icon: <Moon />, checked: theme === 'dark', onSelect: () => setTheme('dark') },
        { type: 'separator', id: 's2' },
        { id: 'out', label: 'Sign out', icon: <LogOut />, onSelect: onSignOut },
      ]}
      trigger={(p) => (
        <button type="button" {...p} className="owl-press rounded-full outline-none focus-visible:ring-2 focus-visible:ring-focus" aria-label={`Account: ${name}`}>
          <Avatar name={name} size={30} />
        </button>
      )}
    />
  )
}

/**
 * While the next page's code downloads, a thin owl-teal line fills along the top edge. It fades in only after
 * 150 ms (a CSS delay), so cached pages never flash it, and it is announced once for screen readers.
 */
function RouteProgress() {
  const navigation = useNavigation()
  if (navigation.state !== 'loading') return null
  return (
    <div role="status" aria-live="polite" aria-busy="true" className="console-route pointer-events-none fixed inset-x-0 top-0 z-[60] h-0.5">
      <span className="sr-only">Opening the page…</span>
      <div className="console-route-bar h-full w-full rounded-r-full bg-accent" aria-hidden="true" />
    </div>
  )
}

/** "<page> – owletly" in the browser tab. */
function useDocumentTitle() {
  const { pathname } = useLocation()
  useEffect(() => {
    document.title = pageTitle(pathname, NAV_ENTRIES)
  }, [pathname])
}

/**
 * The page entrance key: the leaf route's id, so moving between pages fades the new one up 4 px (PageTransition),
 * while a change inside the same page ("/sales/orders/1" → "/sales/orders/2", a filter in the query string) keeps it
 * mounted and still.
 */
function usePageKey(): string {
  const matches = useMatches()
  return matches[matches.length - 1]?.id ?? 'root'
}

/** Signed-in frame: owletly product-grouped sidebar, topbar (workspace, search, theme, account), ⌘K palette. */
export function ConsoleLayout() {
  const navigate = useNavigate()
  const client = useOwletlyClient()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const session = useSession()
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [theme, , toggleTheme] = useTheme(THEME_KEY)
  const { toast } = useToast()
  // A-19: testers report from where they are (POST /v1/notify/feedback; email and copy when it fails). D-1127: the
  // report carries the console's recent errors, Owletly sorts it at once and the acknowledgement shows here and in
  // "Your reports"
  const sendFeedback = feedbackSender({
    post: async (path, body) => {
      const recent = errorTrail.recent()
      const res = await client.post<FeedbackCreated>(path, recent.length ? { ...body, context: { recent_errors: recent } } : body, { idempotencyKey: true })
      void qc.invalidateQueries({ queryKey: notifyKeys.myFeedback() })
      if (res?.ack?.message) toast({ tone: 'ok', title: 'Report sorted', description: res.ack.message })
      return res
    },
    putImage: (path, image) => client.put(path, image, { headers: { 'Content-Type': image.type } }),
  })
  const pageKey = usePageKey()
  const { locked } = useMe()
  const { pathname } = useLocation()
  const here = moduleOfPath(pathname, MODULES)
  const lockedHere = here && locked.has(here) ? here : null
  useDocumentTitle()
  useCommandShortcut(() => setPaletteOpen((o) => !o))

  const signOut = () => {
    // Best effort server-side revoke; the local session is cleared regardless.
    void identity.logout(client).catch(() => undefined)
    auth.clear()
    qc.clear()
    navigate('/login', { replace: true })
  }

  // The palette opens and closes instantly (keyboard, many times a day: motion.md §5).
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
        icon: <Icon style={{ color: markColor(product.id) }} />,
        hint: product.name,
        onSelect: () => navigate(n.to),
      }
    }),
    { id: 'settings', label: 'Workspace settings', group: 'Go to', icon: <Settings />, keywords: ['team', 'users', 'api keys', 'companies'], hint: 'Owletly', onSelect: () => navigate('/settings') },
    { id: 'theme', label: 'Switch theme', group: 'Actions', icon: <Moon />, keywords: ['dark', 'light', 'appearance'], onSelect: toggleTheme },
    { id: 'signout', label: 'Sign out', group: 'Actions', icon: <LogOut />, onSelect: signOut },
  ]

  return (
    <PaletteContext.Provider value={{ open: () => setPaletteOpen(true) }}>
      <RouteProgress />
      <AppShell
        storageKey="owletly.console.sidebar"
        sidebar={<Sidebar />}
        topbar={
          <>
            {/* min-w-0 lets a long workspace name truncate instead of pushing the account button off a 375 px screen */}
            <div className="flex min-w-0 shrink items-center gap-2 [&>div]:max-w-full">
              <TenantSwitcher />
              {/* the branch a scoped member works in, or the workspace-wide branch filter (B2) */}
              <BranchSwitcher />
            </div>
            <div className="flex flex-1 justify-center px-2">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                className="hidden h-8.5 w-full max-w-[420px] items-center gap-2 rounded-md border border-line bg-surface px-3 text-sm text-fg-subtle shadow-xs outline-none transition-colors hover:border-line-strong hover:text-fg-muted focus-visible:ring-2 focus-visible:ring-focus md:flex"
              >
                <Search className="size-4" aria-hidden="true" />
                <span className="flex-1 text-left">Search pages and actions</span>
                <Kbd>Ctrl K</Kbd>
              </button>
            </div>
            <IconButton aria-label="Search" className="md:hidden" onClick={() => setPaletteOpen(true)}>
              <Search />
            </IconButton>
            <FeedbackButton app="console" build={BUILD} workspaceId={session?.claims.tid ?? null} send={sendFeedback} />
            <FeedbackUpdates />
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
        <TokenBanner />
        <SuspendedWorkspacesBanner />
        {/* beta E3, E4: the terms after a change, and the owner two-step policy (a prompt, the grace, then the gate) */}
        <TermsBanner />
        <OwnerTwoStepBanner />
        <LearnTip />
        <OwnerTwoStepGate>
          <PageTransition transitionKey={lockedHere ? `locked:${lockedHere}` : pageKey}>{lockedHere ? <ModuleLocked moduleId={lockedHere} /> : <Outlet />}</PageTransition>
        </OwnerTwoStepGate>
      </AppShell>
      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} items={commands} placeholder="Where to? Try “orders”, “stock” or “lessons”" />
    </PaletteContext.Provider>
  )
}
