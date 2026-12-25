import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { pilot, pilotKeys, type PilotMode, type PilotPolicies, type PilotPolicyView } from '@owletly/sdk/modules/pilot'
import { Button, Checkbox, Dialog, Field, Input, Select, Textarea, useToast } from '@owletly/ui'
import { ACTION_TITLE_BN, COPY, MODE_HELP, MODE_LABEL, PROBLEM_TEXT, digits, formatMoney, fromMinor, toMinor, type PilotLang } from '../lib/copy'

const MODES: PilotMode[] = ['off', 'dry_run', 'suggest', 'approve', 'act']

export interface PolicyTarget {
  action: string
  title: string
  moneyOut: boolean
  /** The policy being changed; undefined for a new branch policy. */
  current?: PilotPolicyView
  /** Fixed branch (null = the workspace); undefined = pick one of `branches`. */
  branchId?: string | null
  branches?: { id: string; name: string }[]
}

/**
 * Change one owner policy (PUT /v1/pilot/policies/{action}): the mode, the limits and the quiet hours. "Act on its
 * own" is offered only on a plan that has it, and before seven dry-run days only to an owner, with a reason that goes to
 * the audit log. The two-step rule for money out is shown, never editable: it is the server's, not a setting.
 */
export function PolicyDialog({ target, meta, lang, onClose }: { target: PolicyTarget; meta: PilotPolicies; lang: PilotLang; onClose: () => void }) {
  const t = COPY[lang]
  const qc = useQueryClient()
  const { toast } = useToast()
  const cur = target.current
  const [mode, setMode] = useState<PilotMode>(cur?.mode ?? 'off')
  const [branch, setBranch] = useState<string>(target.branchId ?? target.branches?.[0]?.id ?? '')
  const [maxAmount, setMaxAmount] = useState(fromMinor(cur?.max_amount_minor))
  const [dailyCount, setDailyCount] = useState(cur?.daily_count ? String(cur.daily_count) : '')
  const [dailyAmount, setDailyAmount] = useState(fromMinor(cur?.daily_amount_minor))
  const [quietStart, setQuietStart] = useState(cur?.quiet_hours?.start ?? '')
  const [quietEnd, setQuietEnd] = useState(cur?.quiet_hours?.end ?? '')
  const [override, setOverride] = useState(false)
  const [reason, setReason] = useState('')
  const [error, setError] = useState<string | null>(null)

  const alreadyActs = cur?.mode === 'act'
  const max = toMinor(maxAmount)
  const dayAmount = toMinor(dailyAmount)
  const count = dailyCount.trim() ? Number(dailyCount) : null
  // lifting a limit (removing or raising it) needs a new dry run, even for a policy that already acts: as the server
  const lifted =
    cur?.id != null && (looser(cur.max_amount_minor, max) || looser(cur.daily_count, count) || looser(cur.daily_amount_minor, dayAmount))
  const ready = !lifted && (alreadyActs || Boolean(cur?.act_ready))
  const needsOverride = mode === 'act' && !ready
  const quiet = quietStart && quietEnd ? { start: quietStart, end: quietEnd } : null
  const invalid =
    Number.isNaN(max) ||
    Number.isNaN(dayAmount) ||
    (count !== null && (!Number.isInteger(count) || count < 1)) ||
    Boolean(quietStart) !== Boolean(quietEnd) ||
    (needsOverride && (!meta.can_override_dry_run || !override || reason.trim().length < 3)) ||
    (target.branchId === undefined && !branch)

  const save = useOwletlyMutation(
    (c) =>
      pilot.setPolicy(c, target.action, {
        branch_id: target.branchId === undefined ? branch : target.branchId,
        mode,
        max_amount_minor: max,
        daily_count: count,
        daily_amount_minor: dayAmount,
        quiet_hours: quiet,
        override_dry_run: needsOverride ? override : undefined,
        override_reason: needsOverride ? reason.trim() : undefined,
        version: cur?.version ?? 0,
      }),
    {
      onSuccess: () => {
        void qc.invalidateQueries({ queryKey: pilotKeys.all })
        toast({ tone: 'ok', title: t.saved })
        onClose()
      },
      onError: (e) => {
        if (e.code === 'version_conflict') void qc.invalidateQueries({ queryKey: pilotKeys.policies() })
        setError(PROBLEM_TEXT[lang][e.code] ?? e.message)
      },
    },
  )

  const title = lang === 'bn' ? (ACTION_TITLE_BN[target.action] ?? target.title) : target.title
  return (
    <Dialog
      open
      onClose={onClose}
      title={<span lang={lang}>{t.dialogTitle(title)}</span>}
      description={
        target.moneyOut ? (
          <span lang={lang}>
            {t.threshold(formatMoney(meta.two_step_threshold_minor, meta.currency, lang))}
          </span>
        ) : undefined
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            <span lang={lang}>{t.cancel}</span>
          </Button>
          <Button variant="primary" onClick={() => save.mutate()} disabled={invalid || save.isPending} loading={save.isPending}>
            <span lang={lang}>{t.save}</span>
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4" lang={lang}>
        {target.branchId === undefined && target.branches ? (
          <Field label={t.branchPick}>
            <Select value={branch} onChange={(e) => setBranch(e.target.value)} options={target.branches.map((b) => ({ value: b.id, label: b.name }))} />
          </Field>
        ) : null}
        <Field label={t.mode} help={MODE_HELP[lang][mode]}>
          <Select
            value={mode}
            onChange={(e) => setMode(e.target.value as PilotMode)}
            options={MODES.map((m) => ({
              value: m,
              label: m === 'act' && !meta.act_available && !alreadyActs ? `${MODE_LABEL[lang][m]} (${t.actLocked})` : MODE_LABEL[lang][m],
              disabled: m === 'act' && !meta.act_available && !alreadyActs,
            }))}
          />
        </Field>
        {mode === 'act' && alreadyActs && !meta.act_available ? <p className="text-sm text-fg-muted">{t.actPlanAsks}</p> : null}
        {target.branchId !== null ? <p className="text-sm text-fg-muted">{t.branchHelp}</p> : null}
        {cur?.caller_held ? <p className="text-sm text-fg-muted">{t.held}</p> : null}
        {needsOverride ? (
          <div className="rounded-lg border border-line bg-surface-2 p-3 text-sm">
            <p className="text-fg-muted">{lifted ? t.actLimitsLifted : t.actNotReady(digits(cur?.dry_run_days ?? 0, lang))}</p>
            {meta.can_override_dry_run ? (
              <div className="mt-3 flex flex-col gap-3">
                <Checkbox label={t.override} checked={override} onChange={(e) => setOverride(e.target.checked)} />
                {override ? (
                  <Field label={t.overrideReason} required>
                    <Textarea rows={2} value={reason} maxLength={500} onChange={(e) => setReason(e.target.value)} />
                  </Field>
                ) : null}
              </div>
            ) : (
              <p className="mt-2 text-fg-muted">{t.overrideOwner}</p>
            )}
          </div>
        ) : null}
        <fieldset className="grid gap-3 sm:grid-cols-3">
          <legend className="mb-2 text-sm font-medium text-fg">{t.limits}</legend>
          <Field label={`${t.maxAmount} (${meta.currency})`} error={Number.isNaN(max) ? ' ' : undefined}>
            <Input inputMode="decimal" value={maxAmount} onChange={(e) => setMaxAmount(e.target.value)} />
          </Field>
          <Field label={t.dailyCount}>
            <Input inputMode="numeric" value={dailyCount} onChange={(e) => setDailyCount(e.target.value)} />
          </Field>
          <Field label={`${t.dailyAmount} (${meta.currency})`} error={Number.isNaN(dayAmount) ? ' ' : undefined}>
            <Input inputMode="decimal" value={dailyAmount} onChange={(e) => setDailyAmount(e.target.value)} />
          </Field>
          <p className="text-xs text-fg-subtle sm:col-span-3">{t.amountHelp}</p>
        </fieldset>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t.quietStart}>
            <Input type="time" value={quietStart} onChange={(e) => setQuietStart(e.target.value)} />
          </Field>
          <Field label={t.quietEnd}>
            <Input type="time" value={quietEnd} onChange={(e) => setQuietEnd(e.target.value)} />
          </Field>
          <p className="text-xs text-fg-subtle sm:col-span-2">
            {t.quietHelp} ({meta.zone})
          </p>
        </div>
        {error ? (
          <p role="alert" className="text-sm text-down">
            {error}
          </p>
        ) : null}
      </div>
    </Dialog>
  )
}

/** A limit is lifted when it was set and is now removed or raised (pilot's looser). */
function looser(prev: number | null | undefined, next: number | null): boolean {
  return prev != null && (next === null || next > prev)
}
