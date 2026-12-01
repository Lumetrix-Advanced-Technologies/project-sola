import { useState } from 'react'
import { Link, Outlet, useLocation, useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Construction, FileKey2, LogOut, Moon, Search, Sun } from 'lucide-react'
import { ops, opsKeys } from '@sola/sdk/modules/ops'
import { useAuthStore, useSession, useSolaQuery } from '@sola/sdk/react'
import {
  AppShell,
  Avatar,
  Badge,
  Button,
  CommandPalette,
  DateTime,
  Dialog,
  Field,
  IconButton,
  Input,
  Kbd,
  Menu,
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
  useTheme,
  type CommandItem,
} from '@sola/ui'
import { THEME_KEY } from '../app/sola'
import { useAccessReason, useOpsMe } from '../lib/access'
import { OPS_NAV, isActivePath } from './nav'

function Brand() {
  const rail = useRail()
  return (
    <Link to="/" className="flex items-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-accent/40" aria-label="sola ops home">
      {rail ? <SolaDot size={14} /> : <Wordmark product="ops" size="md" />}
    </Link>
  )
}

function Sidebar() {
  const { pathname } = useLocation()
  const rail = useRail()
  return (
    <>
      <SidebarHeader>
        <Brand />
      </SidebarHeader>
      <SidebarNav label="Control plane">
        <SidebarSection color="var(--color-dot)">
          {OPS_NAV.map((n) => {
            const Icon = n.icon
            return <SidebarItem key={n.to} as={Link} to={n.to} icon={<Icon />} label={n.label} active={isActivePath(pathname, n.to)} />
          })}
        </SidebarSection>
      </SidebarNav>
      <SidebarFooter>
        {rail ? null : <p className="px-2.5 pb-1 text-xs leading-5 text-fg-subtle">Every change here is audited and reaches merchants within seconds.</p>}
      </SidebarFooter>
    </>
  )
}

/** Global maintenance notice: when sola is in maintenance, every operator sees it on every page. */
function MaintenanceBanner() {
  const q = useSolaQuery(opsKeys.maintenance(), (c, { signal }) => ops.getMaintenance(c, { signal }), { refetchInterval: 30_000, staleTime: 15_000 })
  const m = q.data
  if (!m?.active) return null
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-degraded/30 bg-degraded/10 px-4 py-2 text-sm text-fg sm:px-6 lg:px-8">
      <Construction className="size-4 shrink-0 text-degraded" aria-hidden="true" />
      <span className="font-medium">Maintenance mode is on.</span>
      <span className="text-fg-muted">
        Merchant requests answer 503{m.until ? (
          <>
            {' '}until <DateTime value={m.until} format="datetime" />
          </>
        ) : ' until someone switches it off'}
        .
      </span>
      <Link to="/system#maintenance" className="font-medium text-fg underline underline-offset-2">
        Manage
      </Link>
    </div>
  )
}

/** The reason sent with every audited read of tenant data (ops.tenant_data.viewed). */
function AccessReasonButton() {
  const { reason, setReason } = useAccessReason()
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState(reason)
  return (
    <>
      <Tooltip content={reason ? `Tenant-data reads are logged with “${reason}”` : 'Say why you are reading tenant data'}>
        <button
          type="button"
          onClick={() => {
            setDraft(reason)
            setOpen(true)
          }}
          className="hidden h-8 max-w-56 items-center gap-1.5 rounded-md border border-line px-2.5 text-xs text-fg-muted outline-none hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-accent/40 lg:inline-flex"
        >
          <FileKey2 className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="truncate">{reason ? reason : 'No access reason'}</span>
        </button>
      </Tooltip>
      <Dialog
        open={open}
        onClose={() => setOpen(false)}
        title="Reason for reading tenant data"
        description="Opening a tenant, its settings, jobs, events or audit log is recorded in that tenant's audit log. This reason goes with each of those reads until you close the tab."
        footer={
          <>
            {reason ? (
              <Button
                variant="ghost"
                onClick={() => {
                  setReason('')
                  setOpen(false)
                }}
              >
                Clear
              </Button>
            ) : null}
            <Button
              variant="primary"
              onClick={() => {
                setReason(draft)
                setOpen(false)
              }}
            >
              Use this reason
            </Button>
          </>
        }
      >
        <form
          onSubmit={(e) => {
            e.preventDefault()
            setReason(draft)
            setOpen(false)
          }}
        >
          <Field label="Reason" help="An incident code (INC-0007) or a support ticket works best.">
            <Input value={draft} maxLength={200} autoFocus onChange={(e) => setDraft(e.target.value)} placeholder="INC-0003: checking Meta spend sync" />
          </Field>
        </form>
      </Dialog>
    </>
  )
}

/** Control-plane frame: ink by default, orange only where an operator's attention belongs. */
export function OpsLayout() {
  const navigate = useNavigate()
  const auth = useAuthStore()
  const session = useSession()
  const me = useOpsMe()
  const qc = useQueryClient()
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [theme, setTheme, toggleTheme] = useTheme(THEME_KEY)
  useCommandShortcut(() => setPaletteOpen((o) => !o))
  const name = me.data?.name ?? session?.claims.name ?? 'Operator'

  // sola-core has no logout route (tokens expire on their own), so signing out is local.
  const signOut = () => {
    auth.clear()
    qc.clear()
    navigate('/login', { replace: true })
  }

  const commands: CommandItem[] = [
    ...OPS_NAV.map<CommandItem>((n) => {
      const Icon = n.icon
      return { id: n.to, label: n.label, group: 'Go to', keywords: n.keywords, icon: <Icon />, onSelect: () => navigate(n.to) }
    }),
    { id: 'theme', label: 'Switch theme', group: 'Actions', icon: <Moon />, keywords: ['dark', 'light'], onSelect: toggleTheme },
    { id: 'signout', label: 'Sign out', group: 'Actions', icon: <LogOut />, onSelect: signOut },
  ]

  return (
    <>
      <AppShell
        storageKey="sola.ops.sidebar"
        sidebar={<Sidebar />}
        topbar={
          <>
            {me.data?.read_only ? (
              <Badge tone="degraded" className="hidden sm:inline-flex">
                Read-only operator
              </Badge>
            ) : (
              <Badge tone="accent" className="hidden sm:inline-flex">
                Platform admin
              </Badge>
            )}
            <div className="flex flex-1 justify-center px-2">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                className="hidden h-8.5 w-full max-w-[420px] items-center gap-2 rounded-md border border-line bg-surface px-3 text-sm text-fg-subtle shadow-xs outline-none transition-colors hover:border-line-strong hover:text-fg-muted focus-visible:ring-2 focus-visible:ring-accent/40 md:flex"
              >
                <Search className="size-4" aria-hidden="true" />
                <span className="flex-1 text-left">Jump to a section</span>
                <Kbd>Ctrl K</Kbd>
              </button>
            </div>
            <AccessReasonButton />
            <IconButton aria-label="Search" className="md:hidden" onClick={() => setPaletteOpen(true)}>
              <Search />
            </IconButton>
            <Tooltip content={theme === 'dark' ? 'Light theme' : 'Dark theme'}>
              <IconButton aria-label="Switch theme" onClick={toggleTheme}>
                {theme === 'dark' ? <Sun /> : <Moon />}
              </IconButton>
            </Tooltip>
            <Menu
              align="end"
              width={248}
              items={[
                { type: 'label', id: 'who', label: me.data?.email ? `${name} (${me.data.email})` : name },
                { type: 'separator', id: 's1' },
                { id: 'dark', label: 'Dark theme', icon: <Moon />, checked: theme === 'dark', onSelect: () => setTheme('dark') },
                { id: 'light', label: 'Light theme', icon: <Sun />, checked: theme === 'light', onSelect: () => setTheme('light') },
                { type: 'separator', id: 's2' },
                { id: 'out', label: 'Sign out', icon: <LogOut />, onSelect: signOut },
              ]}
              trigger={(p) => (
                <button type="button" {...p} className="rounded-full outline-none focus-visible:ring-2 focus-visible:ring-accent/40" aria-label={`Account: ${name}`}>
                  <Avatar name={name} size={30} />
                </button>
              )}
            />
          </>
        }
      >
        <MaintenanceBanner />
        <Outlet />
      </AppShell>
      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} items={commands} placeholder="Jump to a section" />
    </>
  )
}
