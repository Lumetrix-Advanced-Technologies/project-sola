import { ChevronsUpDown, Lock, LogIn } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { Menu, Skeleton, cn, initials, type MenuEntry } from '@owletly/ui'
import { useSignInAgain, useSwitchWorkspace } from './SuspendedWorkspace'

/** Square workspace monogram: ink tile with the first letters of the business. */
function TenantMark({ name, className }: { name: string; className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        'inline-flex size-6 shrink-0 items-center justify-center rounded-sm bg-inverse font-display text-[10px] font-semibold text-on-inverse',
        className,
      )}
    >
      {initials(name)}
    </span>
  )
}

/**
 * Workspace switcher. Lists the tenants from /me; switching exchanges the token for one scoped to the
 * new tenant (the tenant always comes from the credential, contract §10) and drops every cached query.
 * The suspended workspaces the person owns are listed apart: choosing one shows why it is suspended and
 * where to pay (BUG-0438), since no session reaches it. When this session's own workspace was suspended, /me and the
 * switch are refused too: the way out is a new sign-in (the owner's answers with where to pay).
 */
export function TenantSwitcher() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session) })
  const { switchTo, switching, dialog } = useSwitchWorkspace()
  const signInAgain = useSignInAgain()

  if (me.isPending && session) {
    return (
      <div className="flex items-center gap-2 px-1.5" aria-label="Loading workspace">
        <Skeleton className="size-6 rounded-sm" />
        <Skeleton className="h-3.5 w-28" />
      </div>
    )
  }

  const tenants = me.data?.tenants ?? []
  const currentId = me.data?.tenant?.id ?? session?.claims.tid
  const current = me.data?.tenant?.name ?? tenants.find((t) => t.id === currentId)?.name ?? 'Workspace'

  const items: MenuEntry[] = [
    { type: 'label', id: 'h', label: 'Workspaces' },
    ...tenants.map<MenuEntry>((t) => ({
      id: t.id,
      label: t.name,
      description: t.slug,
      icon: <TenantMark name={t.name} className="size-5 text-[9px]" />,
      checked: t.id === currentId,
      disabled: t.id === currentId || switching,
      onSelect: () => switchTo(t),
    })),
  ]
  if (tenants.length === 0 && me.error?.code === 'tenant_suspended') {
    items.push({ id: 'sign-in-again', label: 'Sign in again', description: 'This workspace is suspended', icon: <LogIn className="size-4 text-down" aria-hidden="true" />, onSelect: signInAgain })
  } else if (tenants.length === 0) {
    items.push({ id: 'none', label: me.isError ? 'Workspaces unavailable right now' : 'No other workspaces', disabled: true, onSelect: () => {} })
  }
  const suspended = me.data?.suspended_workspaces ?? []
  if (suspended.length > 0) {
    items.push(
      { type: 'separator', id: 'suspended-sep' },
      { type: 'label', id: 'suspended-h', label: 'Suspended' },
      ...suspended.map<MenuEntry>((t) => ({
        id: `suspended:${t.id}`,
        label: t.name,
        description: 'Suspended: see how to reactivate it',
        icon: <Lock className="size-4 text-down" aria-hidden="true" />,
        disabled: switching,
        onSelect: () => switchTo(t),
      })),
    )
  }

  return (
    <>
      <Menu
        width={280}
        items={items}
        trigger={(p) => (
          <button
            type="button"
            {...p}
            className="flex h-8.5 min-w-0 max-w-[240px] items-center gap-2 rounded-md px-1.5 text-sm font-medium text-fg outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
          >
            <TenantMark name={current} />
            <span className="min-w-0 truncate">{current}</span>
            <ChevronsUpDown className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span className="sr-only">Switch workspace</span>
          </button>
        )}
      />
      {dialog}
    </>
  )
}
