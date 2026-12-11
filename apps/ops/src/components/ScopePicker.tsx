import { useId } from 'react'
import { Building2, Globe2 } from 'lucide-react'
import type { ID } from '@owletly/sdk'
import { Select, cn } from '@owletly/ui'
import { LOOKUP_MAX, useTenantLookup } from '../lib/tenants'

export interface ScopePickerProps {
  /** null = global (all tenants). */
  value: ID | null
  onChange: (tenantId: ID | null) => void
  /** Hide the global option (tenant-scoped actions). */
  tenantOnly?: boolean
  /** Hide the tenant options (module refuses a tenant layer, e.g. ops itself). */
  globalOnly?: boolean
  label?: string
  className?: string
}

/**
 * Which layer a control writes: every tenant (global) or one tenant. The choice is always visible in
 * the control's heading so an operator never edits the wrong layer by accident.
 */
export function ScopePicker({ value, onChange, tenantOnly = false, globalOnly = false, label = 'Scope', className }: ScopePickerProps) {
  const { tenants, isPending, truncated } = useTenantLookup()
  const labelId = useId()
  const options = [
    ...(tenantOnly ? [] : [{ value: '', label: 'All tenants (global)' }]),
    ...(globalOnly ? [] : tenants.map((t) => ({ value: t.id, label: `${t.name} (${t.slug})${t.status !== 'active' ? `, ${t.status}` : ''}` }))),
  ]
  return (
    <div className={cn('flex items-center gap-2', className)}>
      <span className="flex items-center gap-1.5 text-sm text-fg-subtle">
        {value ? <Building2 className="size-4" aria-hidden="true" /> : <Globe2 className="size-4" aria-hidden="true" />}
        <span id={labelId}>{label}</span>
      </span>
      <Select
        aria-labelledby={labelId}
        size="sm"
        className="min-w-0 sm:min-w-56"
        value={value ?? ''}
        disabled={globalOnly || (isPending && !tenantOnly)}
        placeholder={tenantOnly ? (isPending ? 'Loading tenants…' : 'Choose a tenant') : undefined}
        options={options}
        onChange={(e) => onChange(e.target.value || null)}
      />
      {truncated ? <span className="text-xs text-fg-subtle">First {LOOKUP_MAX.toLocaleString('en')} tenants</span> : null}
    </div>
  )
}

/** Label for a scope in headings and confirmations. */
export function useScopeLabel(tenantId: ID | null): string {
  const { byId } = useTenantLookup()
  if (!tenantId) return 'all tenants'
  const t = byId.get(tenantId)
  return t ? t.name : 'this tenant'
}
