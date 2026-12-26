import { useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { BadgeCheck, RotateCcw, Save, Tags } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, SectionCard, TextField, TextareaField, Tooltip, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { isIsoDate, type Approval } from '../../lib/catalog'

/** What the v1 catalogue (PricingPage) and pricing v2 (PricingV2Editor) share: the founders' approval and its record. */

export type SaveMode = null | 'prices' | 'approve' | 'proposal'

/** Whether the prices are the founders' (who and when), or a proposal, and the button that changes that. */
export function ApprovalStatusCard({
  approved,
  by,
  on,
  pendingBadge,
  pendingMeta,
  text,
  note,
  canWrite,
  onApprove,
  onProposal,
}: {
  approved: boolean
  by: string | null | undefined
  on: string | null | undefined
  pendingBadge: string
  pendingMeta?: ReactNode
  text: string
  note: string | null | undefined
  canWrite: boolean
  onApprove: () => void
  onProposal: () => void
}) {
  return (
    <SectionCard bodyClassName="flex flex-wrap items-start justify-between gap-4">
      <div className="flex min-w-0 flex-col gap-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <Tags className="size-4 text-fg-subtle" aria-hidden="true" />
          {approved ? (
            <Badge tone="ok" icon={<BadgeCheck />}>
              Approved by the founders
            </Badge>
          ) : (
            <Badge tone="degraded">{pendingBadge}</Badge>
          )}
          {approved ? (
            <span className="text-sm text-fg-muted">
              {by}, {on}
            </span>
          ) : (
            (pendingMeta ?? null)
          )}
        </div>
        <p className="max-w-3xl text-sm text-fg-muted">{text}</p>
        {note ? <p className="max-w-3xl text-xs text-fg-subtle">{note}</p> : null}
      </div>
      <Tooltip content={canWrite ? (approved ? 'Back to a proposal, for example while the founders reconsider.' : 'Record that the founders approved these prices: who and when.') : NO_PERMISSION}>
        <span className="inline-flex">
          {approved ? (
            <Button variant="secondary" size="sm" disabled={!canWrite} onClick={onProposal}>
              Mark as a proposal…
            </Button>
          ) : (
            <Button size="sm" icon={<BadgeCheck />} disabled={!canWrite} onClick={onApprove}>
              Record the founders’ approval…
            </Button>
          )}
        </span>
      </Tooltip>
    </SectionCard>
  )
}

interface ApprovalDialogProps {
  mode: SaveMode
  view: SettingsView
  /** Whether the saved prices were approved (the checkbox asks whether the new ones are too). */
  approved: boolean
  title: string
  description: string
  confirmLabel: string
  /** The billing settings to write: the edited prices with the approval, or back to a proposal. */
  values: (approval: Approval | null) => Record<string, unknown>
  /** The toast after the save; the approval's own is said here. */
  savedTitle: string
  /** The changed prices (mode `prices`). */
  changes: ReactNode
  approveAgain: string
  approveNow: string
  noteHelp: string
  notePlaceholder: string
  onClose: () => void
  onSaved: () => void
}

/**
 * Save prices, record the founders' approval or mark the prices as a proposal again: one audited write of billing's
 * global settings, with a reason, at the version the page read.
 */
export function ApprovalDialog(p: ApprovalDialogProps) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [reason, setReason] = useState('')
  const [approve, setApprove] = useState(false)
  const [by, setBy] = useState('')
  const [on, setOn] = useState(() => new Date().toISOString().slice(0, 10))
  const [note, setNote] = useState('')
  const { mode } = p
  const recording = mode === 'approve' || (mode === 'prices' && approve)

  const reset = () => {
    setReason('')
    setApprove(false)
    setBy('')
    setNote('')
  }

  return (
    <ConfirmDialog
      open={mode !== null}
      onClose={() => {
        reset()
        p.onClose()
      }}
      size="lg"
      title={p.title}
      description={p.description}
      confirmLabel={p.confirmLabel}
      onConfirm={async () => {
        if (reason.trim().length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this change.')
        let approval: Approval | null = null
        if (recording) {
          if (!by.trim()) throw new Error('Name who approved the prices (the founders, and who recorded it).')
          if (!isIsoDate(on)) throw new Error('The approval date is YYYY-MM-DD.')
          approval = { by, on, note }
        }
        try {
          await ops.patchSettings(client, 'billing', { values: p.values(approval), reason: reason.trim(), expected_version: p.view.global_meta?.version })
        } catch (e) {
          if (e instanceof ProblemError && e.code === 'settings_version_conflict') throw new Error('Someone saved billing settings meanwhile. Close this, reload the page and make your change again.', { cause: e })
          throw e instanceof ProblemError ? new Error(`${e.detail || e.title} (${e.status} ${e.code})`, { cause: e }) : e
        }
        void qc.invalidateQueries({ queryKey: opsKeys.settings('billing', null) })
        void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
        toast({ tone: 'ok', title: approval ? 'Founders’ approval recorded' : p.savedTitle, description: 'Audited with your reason.' })
        reset()
        p.onSaved()
      }}
    >
      <div className="flex flex-col gap-4">
        {mode === 'prices' ? p.changes : null}
        {mode === 'prices' ? (
          <label className="flex items-start gap-2 text-sm text-fg">
            <input type="checkbox" className="mt-1" checked={approve} onChange={(e) => setApprove(e.target.checked)} />
            <span>{p.approved ? p.approveAgain : p.approveNow}</span>
          </label>
        ) : null}
        {recording ? (
          <div className="grid gap-3 sm:grid-cols-2">
            <TextField label="Approved by" required help="The founders who approved, as the decision log names them." value={by} maxLength={200} onChange={(e) => setBy(e.target.value)} placeholder="Founders (names)" />
            <TextField label="Approved on" required type="date" value={on} onChange={(e) => setOn(e.target.value)} />
            <TextField label="Note" fieldClassName="sm:col-span-2" help={p.noteHelp} value={note} maxLength={1000} onChange={(e) => setNote(e.target.value)} placeholder={p.notePlaceholder} />
          </div>
        ) : null}
        <TextareaField label="Reason" required help="Recorded in the audit log. A decision-log row or ticket works best." rows={2} value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />
      </div>
    </ConfirmDialog>
  )
}

/** The bar under an edited price table while it has unsaved changes: Discard, and Save that opens the save dialog. */
export function UnsavedBar({ count, invalid, approved, noun, approvedNote, saveLabel, canWrite, onDiscard, onSave }: {
  count: number
  invalid: boolean
  approved: boolean
  /** "price" or "value": the words for what changed. */
  noun: string
  approvedNote: string
  saveLabel: string
  canWrite: boolean
  onDiscard: () => void
  onSave: () => void
}) {
  if (count === 0 && !invalid) return null
  return (
    <div className="sticky bottom-0 z-10 -mx-4 flex flex-wrap items-center justify-between gap-3 border-t border-line bg-surface/95 px-4 py-3 backdrop-blur sm:mx-0 sm:rounded-lg sm:border">
      <p className="text-sm text-fg" aria-live="polite">
        {invalid ? `Fix the marked ${noun}s to save.` : `${count} ${count === 1 ? noun : `${noun}s`} changed, not saved.`}
        {approved && count ? <span className="text-fg-muted"> {approvedNote}</span> : null}
      </p>
      <div className="flex gap-2">
        <Button variant="ghost" size="sm" icon={<RotateCcw />} onClick={onDiscard}>
          Discard
        </Button>
        <Button size="sm" icon={<Save />} disabled={invalid || !canWrite} onClick={onSave}>
          {saveLabel}
        </Button>
      </div>
    </div>
  )
}
