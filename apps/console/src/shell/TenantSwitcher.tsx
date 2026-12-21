import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronsUpDown } from 'lucide-react'
import { identity, identityKeys, describeError, type TenantMembership } from '@owletly/sdk'
import { useAuthStore, useSession, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Menu, Skeleton, cn, initials, useToast, type MenuEntry } from '@owletly/ui'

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
 */
export function TenantSwitcher() {
  const session = useSession()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const toast = useToast()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session) })

  const switchTenant = useOwletlyMutation((c, t: TenantMembership) => identity.switchTenant(c, t.id), {
    onSuccess: (res, t) => {
      auth.setToken(res.token)
      qc.clear()
      navigate('/')
      toast.toast({ tone: 'ok', title: `Switched to ${t.name}` })
    },
    onError: (err) => toast.toast({ tone: 'down', title: 'Could not switch workspace', description: describeError(err) }),
  })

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
      disabled: t.id === currentId || switchTenant.isPending,
      onSelect: () => switchTenant.mutate(t),
    })),
  ]
  if (tenants.length === 0) items.push({ id: 'none', label: me.isError ? 'Workspaces unavailable right now' : 'No other workspaces', disabled: true, onSelect: () => {} })

  return (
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
  )
}
