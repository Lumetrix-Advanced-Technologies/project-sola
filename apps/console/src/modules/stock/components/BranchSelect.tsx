import { Select, type SelectProps } from '@owletly/ui'
import { useBranches } from '../lib/queries'

/**
 * The branch filter every branch-aware list shares (orders, moves, order economics, the P&L; public beta, track B1).
 * It renders nothing while the workspace has one branch and nothing is selected, so single-outlet workspaces keep
 * their screens unchanged; a stale `value` (an archived branch in a bookmarked link) stays selectable so it can be
 * cleared. The `allLabel` option carries the empty value.
 */
export function BranchSelect({
  value,
  onChange,
  allLabel = 'Every branch',
  ...rest
}: { value: string; onChange: (id: string) => void; allLabel?: string } & Omit<SelectProps, 'value' | 'onChange' | 'options' | 'children'>) {
  const branches = useBranches({ includeArchived: true })
  if (!branches.multi && !value) return null
  const options = branches.live.map((b) => ({ value: b.id, label: branchLabel(b) }))
  if (value && !options.some((o) => o.value === value)) {
    const b = branches.byId.get(value)
    options.push({ value, label: b ? `${branchLabel(b)} (archived)` : 'Unknown branch' })
  }
  return <Select aria-label="Branch" {...rest} value={value} onChange={(e) => onChange(e.target.value)} options={[{ value: '', label: allLabel }, ...options]} />
}

export function branchLabel(b: { code: string; name: string }): string {
  return b.name === b.code ? b.name : `${b.code} · ${b.name}`
}

/** `name` of a branch id for table cells (the code when the name is long); undefined until the branches load. */
export function useBranchName(): { multi: boolean; name: (id: string) => string | undefined } {
  const branches = useBranches({ includeArchived: true })
  return { multi: branches.multi, name: (id) => branches.byId.get(id)?.name }
}
