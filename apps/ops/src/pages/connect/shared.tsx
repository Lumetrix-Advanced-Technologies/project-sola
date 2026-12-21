import { useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError, describeError } from '@owletly/sdk'
import { ops, opsKeys, type ActionResult, type ModuleDetail, type RunActionInput } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, ConfirmDialog, Field, StatusPill, Textarea, Tooltip, cn } from '@owletly/ui'
import { LEVEL_LOOK, platformLook, type ConnLevel, type ConnVerdict, type ConnectHealth, type VerdictedRow } from '../../lib/connect'
import { ProblemNotice } from '../../components/QueryState'
import { connectKeys, type Tone } from '../../lib/connectReads'

/** What every connect tab reads: the module (manifest, health, flags, actions) and what was derived from it. */
export interface ConnectCtx {
  module: ModuleDetail
  health: ConnectHealth
  /** When the health was read (relative times and rate-limit checks use it, so a render is stable). */
  now: number
  /** Seconds without a successful sync after which a connection reads as lagging. */
  lagLimit: number
  rows: VerdictedRow[]
  /** connect's effective global settings (callback origin, poll intervals, open platform limits). */
  settings: Record<string, unknown> | null
}

/** The connect module (refreshed every 30 s; the module page shares this cache entry). */
export function useModule(id: string, enabled = true) {
  return useOwletlyQuery(opsKeys.module(id), (c, { signal }) => ops.getModule(c, id, { signal }), { refetchInterval: 30_000, enabled })
}

/**
 * Run a manifest action and refresh what it may have changed: the module (health, last runs), its jobs and the audit
 * log. Errors are thrown as they came (problem+json) for the caller to show where the operator acted.
 */
export function useRunAction(moduleId: string) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  return async (key: string, input: RunActionInput): Promise<ActionResult> => {
    const res = await ops.runAction(client, moduleId, key, input)
    void qc.invalidateQueries({ queryKey: opsKeys.module(moduleId), exact: true })
    void qc.invalidateQueries({ queryKey: ['ops', 'modules', moduleId, 'jobs'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'jobs'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
    void qc.invalidateQueries({ queryKey: connectKeys.all })
    return res
  }
}

/** The platform's monogram tile: plain letters on a colour, never a logo; the name is always written beside it. */
export function PlatformTile({ platform, size = 28, className }: { platform: string; size?: number; className?: string }) {
  const look = platformLook(platform)
  return (
    <span
      aria-hidden="true"
      className={cn('inline-flex shrink-0 items-center justify-center rounded-md font-semibold', className)}
      style={{ width: size, height: size, background: look.bg, color: look.fg, fontSize: Math.round(size * 0.4) }}
    >
      {look.monogram}
    </span>
  )
}

export function PlatformName({ platform, name, showKey = false }: { platform: string; name?: string | null; showKey?: boolean }) {
  return (
    <span className="inline-flex min-w-0 items-center gap-2">
      <PlatformTile platform={platform} size={22} />
      <span className="truncate font-medium text-fg">{name ?? platformLook(platform).short}</span>
      {showKey ? <span className="shrink-0 font-mono text-2xs text-fg-subtle">{platform}</span> : null}
    </span>
  )
}

/** Health of one connection: pill with the label, the reasons on hover (and for screen readers). */
export function LevelPill({ verdict }: { verdict: ConnVerdict }) {
  const look = LEVEL_LOOK[verdict.level]
  const pill = <StatusPill status={look.pill} label={look.label} aria-label={verdict.reasons.length ? `${look.label}: ${verdict.reasons.join(' ')}` : look.label} />
  return verdict.reasons.length ? <Tooltip content={verdict.reasons.join(' ')}>{pill}</Tooltip> : pill
}

export const LEVEL_OPTIONS: { value: ConnLevel; label: string }[] = [
  { value: 'down', label: 'Down' },
  { value: 'degraded', label: 'Degraded' },
  { value: 'paused', label: 'Paused' },
  { value: 'ok', label: 'Healthy' },
]

/**
 * A consequential change with its reason: an optional typed confirmation (dangerous actions), the reason recorded in
 * the audit log (required when `reasonRequired`), and any failure shown inside the dialog so the operator can retry.
 */
export function ReasonDialog({
  open,
  onClose,
  title,
  description,
  confirmLabel,
  tone = 'default',
  requireText,
  reasonRequired = false,
  reasonPlaceholder,
  reasonHelp = 'Recorded in the audit log. An incident code or ticket works best.',
  onConfirm,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  confirmLabel: string
  tone?: 'default' | 'danger'
  requireText?: string
  reasonRequired?: boolean
  reasonPlaceholder?: string
  /** Where the reason goes (the audit log by default; say so when someone else will read it too). */
  reasonHelp?: string
  onConfirm: (reason: string) => Promise<void>
  children?: ReactNode
}) {
  const [reason, setReason] = useState('')
  return (
    <ConfirmDialog
      open={open}
      onClose={() => {
        setReason('')
        onClose()
      }}
      tone={tone}
      size="md"
      title={title}
      description={description}
      requireText={requireText}
      confirmLabel={confirmLabel}
      onConfirm={async () => {
        if (reasonRequired && reason.trim().length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this change.')
        try {
          await onConfirm(reason.trim())
          setReason('')
        } catch (e) {
          // ConfirmDialog shows a thrown Error's message inline; say what the server refused in plain words.
          throw e instanceof ProblemError ? new Error(problemSentence(e), { cause: e }) : e
        }
      }}
    >
      <div className="flex flex-col gap-4">
        {children}
        <Field label="Reason" required={reasonRequired} help={reasonHelp}>
          <Textarea rows={2} value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} placeholder={reasonPlaceholder} />
        </Field>
      </div>
    </ConfirmDialog>
  )
}

/** One line for a refused request: the server's detail and its code. */
export function problemSentence(e: ProblemError): string {
  const detail = e.detail || e.title || 'The request was refused.'
  return `${detail} (${e.status} ${e.code})`
}

/** The outcome of the last control an operator used, announced politely to screen readers. */
export type Outcome = { tone: 'ok' | 'down'; text: ReactNode; error?: unknown } | null

export function OutcomeLine({ outcome, className }: { outcome: Outcome; className?: string }) {
  return (
    <div aria-live="polite" className={className}>
      {outcome ? (
        outcome.error instanceof ProblemError ? (
          <ProblemNotice error={outcome.error} compact />
        ) : (
          <p className={cn('rounded-md border px-3 py-2 text-sm', outcome.tone === 'ok' ? 'border-ok/30 bg-ok/6 text-fg' : 'border-down/30 bg-down/6 text-fg')}>
            {outcome.text}
            {outcome.error && !(outcome.error instanceof ProblemError) ? <span className="text-fg-muted"> {describeError(outcome.error)}</span> : null}
          </p>
        )
      ) : null}
    </div>
  )
}

/** Small fact box used in dense cards. */
export function Fact({ label, value, className }: { label: ReactNode; value: ReactNode; className?: string }) {
  return (
    <div className={cn('min-w-0', className)}>
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="mt-0.5 break-words text-sm text-fg">{value}</dd>
    </div>
  )
}

/** A provenance line under a view: where it comes from and whether reading it was recorded. */
export function Provenance({ children }: { children: ReactNode }) {
  return <p className="text-xs text-fg-subtle">{children}</p>
}

/** A state badge from a read-API tone. */
export function ToneBadge({ tone, children, className }: { tone: Tone | 'info'; children: ReactNode; className?: string }) {
  return (
    <Badge tone={tone} className={className}>
      {children}
    </Badge>
  )
}

/**
 * A visually hidden table header. The sr-only span is absolutely positioned: wrapped in a relative span its containing
 * block stays inside the table's scroll container, so it cannot widen the page on a phone.
 */
export function SrOnlyHeader({ children }: { children: ReactNode }) {
  return (
    <span className="relative">
      <span className="sr-only">{children}</span>
    </span>
  )
}
