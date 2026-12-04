import { useState, type ReactNode } from 'react'
import { describeError } from '@owletly/sdk'
import type { FlagState } from '@owletly/sdk/modules/ops'
import { Badge, Button, Card, CardHeader, EmptyState, Spinner, Switch, useToast } from '@owletly/ui'

export interface FlagsPanelProps {
  flags: FlagState[]
  /** Which layer a toggle writes: global overrides or one tenant's. */
  layer: 'global' | 'tenant'
  scopeLabel: ReactNode
  /** PUT /ops/v1/flags. `null` removes this layer's override (back to the inherited value). */
  onChange: (key: string, value: boolean | null) => Promise<void>
  readOnly?: boolean
  /** Extra content under a flag (e.g. its tenant overrides). */
  extra?: (flag: FlagState) => ReactNode
  /** Content between the header and the list (e.g. a reason field). */
  toolbar?: ReactNode
}

function source(f: FlagState, layer: 'global' | 'tenant'): { label: string; overridden: boolean } {
  if (layer === 'tenant' && f.tenant !== null) return { label: 'Tenant override', overridden: true }
  if (f.global !== null) return { label: layer === 'tenant' ? 'From global override' : 'Global override', overridden: layer === 'global' }
  return { label: 'Default', overridden: false }
}

/** One switch per manifest flag, showing where the effective value comes from and a reset per row. */
export function FlagsPanel({ flags, layer, scopeLabel, onChange, readOnly = false, extra, toolbar }: FlagsPanelProps) {
  const [busy, setBusy] = useState<string | null>(null)
  const { toast } = useToast()

  async function apply(key: string, value: boolean | null) {
    setBusy(key)
    try {
      await onChange(key, value)
      toast({ tone: 'ok', title: value === null ? `Reset ${key}` : `${key} turned ${value ? 'on' : 'off'}` })
    } catch (e) {
      toast({ tone: 'down', title: `Could not change ${key}`, description: describeError(e) })
    } finally {
      setBusy(null)
    }
  }

  return (
    <Card>
      <CardHeader title="Feature flags" description={<>Toggles apply to {scopeLabel} immediately and are audited.</>} />
      {toolbar ? <div className="border-t border-line px-5 py-3">{toolbar}</div> : null}
      {flags.length === 0 ? (
        <EmptyState size="sm" title="No flags" description="This module's manifest declares no feature flags." />
      ) : (
        <ul className="divide-y divide-line border-t border-line">
          {flags.map((f) => {
            const src = source(f, layer)
            const id = `flag-${f.key}`
            return (
              <li key={f.key} className="flex items-start gap-4 px-5 py-3.5">
                <div className="min-w-0 flex-1">
                  <label htmlFor={id} className="font-mono text-xs font-medium text-fg">
                    {f.key}
                  </label>
                  <p id={`${id}-d`} className="mt-0.5 text-sm text-fg-muted">
                    {f.description}
                  </p>
                  <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                    <Badge tone={src.overridden ? 'accent' : 'neutral'}>{src.label}</Badge>
                    <span className="text-xs text-fg-subtle">Default {f.default ? 'on' : 'off'}</span>
                    {src.overridden && !readOnly ? (
                      <Button variant="link" size="sm" className="text-xs" disabled={busy !== null} onClick={() => apply(f.key, null)}>
                        Reset
                      </Button>
                    ) : null}
                  </div>
                  {extra ? extra(f) : null}
                </div>
                <div className="flex shrink-0 items-center gap-2 pt-0.5">
                  {busy === f.key ? <Spinner label="Saving" /> : null}
                  <Switch
                    id={id}
                    aria-describedby={`${id}-d`}
                    checked={f.effective}
                    disabled={readOnly || busy !== null}
                    onCheckedChange={(v) => apply(f.key, v)}
                  />
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </Card>
  )
}
