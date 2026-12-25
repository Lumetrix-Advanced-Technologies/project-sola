import { Store } from 'lucide-react'
import { Select } from '@owletly/ui'
import { useBranches } from '../modules/stock/lib/queries'
import { branchLabel } from '../modules/stock/components/BranchSelect'
import { useActiveBranch, useBranchScope } from './branch'

/**
 * The shell's branch switcher (public beta, track B2). For a member narrowed to branches it is how they move
 * between their outlets (one branch: a plain label, nothing to switch); for everyone else it is the workspace-wide
 * branch filter the branch-aware pages follow. Hidden while the workspace has one branch and nothing is selected,
 * so single-outlet workspaces see no change.
 */
export function BranchSwitcher() {
  const [active, setActive] = useActiveBranch()
  const scope = useBranchScope()
  const branches = useBranches({ includeArchived: false, enabled: !scope.loading })
  if (branches.isPending || branches.isError) return null
  const live = branches.live
  if (live.length === 0) return null
  if (live.length === 1) {
    if (!scope.scoped && !active) return null
    const only = live[0]!
    return (
      <span className="hidden items-center gap-1.5 truncate text-sm text-fg-muted md:inline-flex" title={`Branch: ${branchLabel(only)}`}>
        <Store className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
        <span className="truncate">{only.name}</span>
      </span>
    )
  }
  const options = live.map((b) => ({ value: b.id, label: branchLabel(b) }))
  if (active && !options.some((o) => o.value === active)) options.push({ value: active, label: 'Unknown branch' })
  return (
    <Select
      aria-label="Branch"
      size="sm"
      className="hidden w-44 md:block"
      value={active}
      onChange={(e) => setActive(e.target.value)}
      options={[{ value: '', label: scope.scoped ? 'All my branches' : 'Every branch' }, ...options]}
    />
  )
}
