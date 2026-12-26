import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Store } from 'lucide-react'
import { hasRole, identity, identityKeys, type Member, type Role } from '@owletly/sdk'
import { useAuthStore, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, DataTable, Dialog, EmptyState, PageContainer, PageHeader, buttonClass, useToast, type Column } from '@owletly/ui'
import { branchLabel } from '../../modules/stock/components/BranchSelect'
import { useBranches } from '../../modules/stock/lib/queries'
import { useBranchScope } from '../../shell/branch'

/** The roles in the order the server lists them, with the words a merchant reads. */
export const ROLE_LABELS: Record<Role, string> = {
  owner: 'Owner',
  admin: 'Admin',
  branch_manager: 'Branch manager',
  accountant: 'Accountant',
  sales: 'Sales',
  warehouse: 'Warehouse',
  marketer: 'Marketer',
  cashier: 'Cashier',
  viewer: 'Viewer',
}

/** Owners and admins see every branch, whatever is assigned (the server refuses branches on them). */
export function neverScoped(roles: Role[]): boolean {
  return roles.includes('owner') || roles.includes('admin')
}

/**
 * Settings → Team (public beta, track B2): the workspace's members with their roles and, once the workspace has a
 * second outlet, the branches each one is narrowed to. A cashier or branch manager assigned to branches sees and
 * writes only those branches; a member without branches sees every branch; owners and admins always do. A branch
 * manager opening this page sees the staff of their own branches only and assigns within them (the server enforces
 * both). Inviting people and changing roles keep their existing flows; this page assigns branches.
 */
export function Component() {
  const auth = useAuthStore()
  const manager = hasRole(auth.getSession(), 'owner', 'admin', 'branch_manager')
  const members = useOwletlyQuery(identityKeys.users({ limit: 200 }), (c, { signal }) => identity.listUsers(c, { limit: 200 }, { signal }), { enabled: manager })
  const branches = useBranches({ includeArchived: true, enabled: manager })
  const [editing, setEditing] = useState<Member | null>(null)
  const rows = members.data?.data ?? []
  const names = useMemo(() => new Map(branches.list.map((b) => [b.id, b.name])), [branches.list])

  const columns: Column<Member>[] = [
    {
      id: 'who',
      header: 'Member',
      cell: (m) => (
        <div className="min-w-0">
          <p className="truncate font-medium text-fg">{m.name || m.email}</p>
          <p className="truncate text-xs text-fg-muted">{m.email}</p>
        </div>
      ),
    },
    {
      id: 'roles',
      header: 'Roles',
      cell: (m) => (
        <span className="flex flex-wrap gap-1">
          {m.roles.map((r) => (
            <Badge key={r} tone="neutral">
              {ROLE_LABELS[r as Role] ?? r}
            </Badge>
          ))}
          {m.disabled_at ? <Badge tone="degraded">Disabled</Badge> : null}
        </span>
      ),
    },
    ...(branches.multi
      ? [
          {
            id: 'branches',
            header: 'Branches',
            cell: (m: Member) => <BranchCell member={m} names={names} />,
          } satisfies Column<Member>,
        ]
      : []),
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (m) =>
        branches.multi && !neverScoped(m.roles as Role[]) ? (
          <Button variant="ghost" size="sm" onClick={() => setEditing(m)} aria-label={`Assign branches to ${m.name || m.email}`}>
            <Store aria-hidden="true" />
            Branches
          </Button>
        ) : null,
    },
  ]

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Team"
        description={
          branches.multi
            ? 'Who can sign in, what each role lets them do, and which branches each person works in. People without branches see every branch; owners and admins always do.'
            : 'Who can sign in and what each role lets them do. Branch assignment appears once the workspace has a second branch.'
        }
        actions={
          <Link to="/settings" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <ArrowLeft aria-hidden="true" />
            Settings
          </Link>
        }
      />
      {!manager ? (
        <EmptyState title="For owners, admins and branch managers" description="Ask an owner or admin to change who is on the team." />
      ) : members.isError ? (
        <EmptyState title="The team could not be loaded" description={members.error.message} />
      ) : (
        <DataTable<Member> columns={columns} rows={rows} getRowId={(m) => m.user_id} loading={members.isPending} empty="No members yet." />
      )}
      {editing ? <AssignBranchesDialog member={editing} onClose={() => setEditing(null)} /> : null}
    </PageContainer>
  )
}

function BranchCell({ member, names }: { member: Member; names: Map<string, string> }) {
  if (neverScoped(member.roles as Role[]) || member.branch_ids === null || member.branch_ids === undefined) {
    return <span className="text-sm text-fg-muted">Every branch</span>
  }
  return (
    <span className="flex flex-wrap gap-1">
      {member.branch_ids.map((id) => (
        <Badge key={id} tone="info">
          {names.get(id) ?? 'Unknown branch'}
        </Badge>
      ))}
    </span>
  )
}

/** Tick the branches the member works in; none ticked = every branch. A branch manager may tick only their own. */
function AssignBranchesDialog({ member, onClose }: { member: Member; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const branches = useBranches({ includeArchived: false })
  const scope = useBranchScope()
  const [picked, setPicked] = useState<string[]>(member.branch_ids ?? [])
  const save = useOwletlyMutation((c) => identity.updateUser(c, member.user_id, { branch_ids: picked }), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: identityKeys.all })
      toast({ tone: 'ok', title: 'Branches saved', description: picked.length ? `${member.name || member.email} works in ${picked.length} ${picked.length === 1 ? 'branch' : 'branches'}.` : `${member.name || member.email} sees every branch.` })
      onClose()
    },
  })
  const toggle = (id: string, on: boolean) => setPicked((cur) => (on ? [...cur, id] : cur.filter((x) => x !== id)))
  const mustPick = scope.scoped && picked.length === 0
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Branches for ${member.name || member.email}`}
      description={scope.scoped ? 'Tick the branches they work in. You can assign your own branches only.' : 'Tick the branches they work in. Leave every box clear for every branch.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button onClick={() => save.mutate()} loading={save.isPending} disabled={mustPick}>
            Save branches
          </Button>
        </>
      }
    >
      <ul className="flex flex-col gap-2">
        {branches.live.map((b) => (
          <li key={b.id}>
            <Checkbox
              label={branchLabel(b)}
              description={b.is_default ? 'Default branch' : undefined}
              checked={picked.includes(b.id)}
              disabled={scope.scoped && !(scope.ids ?? []).includes(b.id)}
              onChange={(e) => toggle(b.id, e.target.checked)}
            />
          </li>
        ))}
      </ul>
      {save.isError ? <p className="mt-3 text-sm text-down">{save.error.message}</p> : null}
      {mustPick ? <p className="mt-3 text-sm text-fg-muted">A branch manager assigns at least one branch.</p> : null}
    </Dialog>
  )
}
