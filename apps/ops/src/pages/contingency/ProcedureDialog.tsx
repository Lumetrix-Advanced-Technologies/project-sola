import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowRight, Check, CircleDashed, Lock, Minus, X } from 'lucide-react'
import type { ContingencyPanel } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, Dialog, Field, Input, Textarea, cn, useToast } from '@owletly/ui'
import {
  WALLETS,
  WALLET_NAME,
  confirmWord,
  endSentence,
  effectiveAt,
  rejectionPlan,
  sendable,
  standDownPlan,
  switchName,
  valueWord,
  type PlannedWrite,
  type Wallet,
} from '../../lib/contingency'
import { CounselNote, WriteProblem } from './SwitchDialog'
import { refreshAfterWrite, sendWrite } from './writes'

export type ProcedureKind = 'rejection' | 'stand_down'

interface Scope {
  id: string
  slug: string
  name: string
}

type Outcome = { state: 'pending' | 'sending' | 'done' | 'failed' | 'skipped'; error?: unknown }

/**
 * The runbook's procedures (kb/runbooks/payments.md §3.3) as a guided dialog: say what happened, review every flag write
 * it implies at the panel's scope, give a reason and type the scope, then the writes go out one by one in the
 * runbook's order through the audited flag endpoints. The first refusal stops the rest, so the operator always knows
 * exactly which switches moved.
 */
export function ProcedureDialog({ kind, panel, tenant, onClose }: { kind: ProcedureKind; panel: ContingencyPanel; tenant: Scope | null; onClose: () => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const atTenant = tenant !== null
  const [step, setStep] = useState<1 | 2 | 3>(kind === 'rejection' ? 1 : 2)
  const [rejected, setRejected] = useState<Wallet[]>(['bkash'])
  const [shopperCard, setShopperCard] = useState(true)
  const [subscriptionCard, setSubscriptionCard] = useState(true)
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [outcomes, setOutcomes] = useState<Record<string, Outcome>>({})
  const [running, setRunning] = useState(false)
  // Once applying starts, the plan and the "from" values are frozen: the panel is read again after each write, and
  // the review must keep showing what was sent (on → off), not the new state (off → off, "already set").
  const [frozen, setFrozen] = useState<{ plan: PlannedWrite[]; panel: ContingencyPanel } | null>(null)

  const livePlan: PlannedWrite[] =
    kind === 'rejection' ? rejectionPlan(panel, { rejected, shopperCard, subscriptionCard, tenantId: tenant?.id ?? null }) : standDownPlan(panel, tenant?.id ?? null)
  const plan = frozen?.plan ?? livePlan
  const toSend = sendable(plan)
  const word = confirmWord(tenant?.slug)
  const scope = tenant ? tenant.name : 'every Bangladeshi workspace'
  const finished = step === 3 && !running
  const failed = Object.values(outcomes).some((o) => o.state === 'failed')
  const canApply = toSend.length > 0 && reason.trim().length >= 5 && typed.trim() === word && !running

  async function run() {
    if (!canApply) return
    setFrozen({ plan, panel })
    setStep(3)
    setRunning(true)
    const state: Record<string, Outcome> = Object.fromEntries(toSend.map((w) => [w.key, { state: 'pending' } as Outcome]))
    setOutcomes({ ...state })
    let stopped = false
    for (const w of toSend) {
      if (stopped) {
        state[w.key] = { state: 'skipped' }
        continue
      }
      state[w.key] = { state: 'sending' }
      setOutcomes({ ...state })
      try {
        await sendWrite(client, w, tenant?.id ?? null, reason.trim())
        state[w.key] = { state: 'done' }
      } catch (error) {
        state[w.key] = { state: 'failed', error }
        stopped = true
      }
      setOutcomes({ ...state })
    }
    setOutcomes({ ...state })
    setRunning(false)
    await refreshAfterWrite(qc)
    const done = Object.values(state).filter((o) => o.state === 'done').length
    toast({
      tone: stopped ? 'down' : 'ok',
      title: stopped ? `Stopped after ${done} of ${toSend.length} switches` : kind === 'rejection' ? 'Contingency engaged' : 'Stood down',
      description: stopped ? 'The rest were not sent. Read the refusal, then decide.' : `Every switch moved for ${scope} and was audited.`,
    })
  }

  const title = kind === 'rejection' ? 'A wallet rejected Owletly' : 'Stand down the contingency'
  const description =
    kind === 'rejection'
      ? `${endSentence(`Switch the wallet off on both sides and open card payments, for ${scope}`)} Each step is an audited flag write.`
      : `Return every contingency switch set for ${scope} to its default: wallets on, card contingencies off, suspensions on.`

  return (
    <Dialog
      open
      size="lg"
      onClose={() => !running && onClose()}
      title={title}
      description={description}
      footer={
        step === 1 ? (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" iconEnd={<ArrowRight />} disabled={rejected.length === 0} onClick={() => setStep(2)}>
              Review the switches
            </Button>
          </>
        ) : step === 2 ? (
          <>
            {kind === 'rejection' ? (
              <Button variant="ghost" onClick={() => setStep(1)}>
                Back
              </Button>
            ) : (
              <Button variant="ghost" onClick={onClose}>
                Cancel
              </Button>
            )}
            <Button variant={kind === 'rejection' ? 'danger' : 'primary'} disabled={!canApply} onClick={() => void run()}>
              {toSend.length ? `Apply ${toSend.length} ${toSend.length === 1 ? 'switch' : 'switches'}` : 'Nothing to change'}
            </Button>
          </>
        ) : (
          <Button variant="primary" disabled={!finished} onClick={onClose}>
            {failed ? 'Close and review' : 'Done'}
          </Button>
        )
      }
    >
      <ol className="mb-5 flex flex-wrap gap-x-5 gap-y-1 text-xs text-fg-subtle" aria-label="Steps">
        {(kind === 'rejection' ? ['What happened', 'Review and confirm', 'Apply'] : ['Review and confirm', 'Apply']).map((label, i) => {
          const n = kind === 'rejection' ? i + 1 : i + 2
          const current = n === step
          return (
            <li key={label} aria-current={current ? 'step' : undefined} className={cn('flex items-center gap-1.5', current && 'font-medium text-fg')}>
              <span aria-hidden="true" className={cn('flex size-5 items-center justify-center rounded-full border text-2xs tabular-nums', current ? 'border-fg bg-fg text-bg' : n < step ? 'border-fg/40 text-fg' : 'border-line-strong')}>
                {n < step ? <Check className="size-3" /> : kind === 'rejection' ? n : n - 1}
              </span>
              {label}
            </li>
          )
        })}
      </ol>

      {step === 1 ? (
        <div className="flex flex-col gap-5">
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1.5 text-sm font-medium text-fg">Which wallet rejected Owletly?</legend>
            {WALLETS.map((w) => {
              const on = (k: string) => {
                const sw = panel.switches.find((s) => s.key === k)
                return sw ? effectiveAt(sw, atTenant) : true
              }
              const off = !on(`payments.provider.${w}.enabled`) && !on(`billing.provider.${w}.enabled`)
              return (
                <Checkbox
                  key={w}
                  checked={rejected.includes(w)}
                  onChange={(e) => setRejected((r) => (e.target.checked ? [...r, w] : r.filter((x) => x !== w)))}
                  label={`${WALLET_NAME[w]} rejected Owletly`}
                  description={endSentence(off ? `Already switched off on both sides for ${scope}` : `Shoppers and business owners stop paying by ${WALLET_NAME[w]} for ${scope}`)}
                />
              )
            })}
          </fieldset>
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1.5 text-sm font-medium text-fg">Open card payments instead</legend>
            <Checkbox
              checked={shopperCard}
              onChange={(e) => setShopperCard(e.target.checked)}
              label="Shoppers pay business owners by card, through SSLCommerz"
              description="Each business owner connects their own SSLCommerz store; the money goes straight to them. Owletly only runs the pages and the records. The card appears on a shop’s pages once its owner has completed Checkout → Shop details and policies (SSLCommerz’s website review)."
            />
            <Checkbox
              checked={subscriptionCard}
              onChange={(e) => setSubscriptionCard(e.target.checked)}
              label="Business owners may pay their Owletly subscription by card, through Stripe"
              description="Their subscription moves to the card rail: billed by Lumetrix · Owletly team in USD and renewed on the card."
            />
          </fieldset>
          {subscriptionCard ? <CounselNote counsel={panel.counsel} engaging /> : null}
        </div>
      ) : (
        <div className="flex flex-col gap-5">
          <PlanList plan={plan} outcomes={step === 3 ? outcomes : null} atTenant={atTenant} panel={frozen?.panel ?? panel} />
          {step === 2 ? (
            <>
              {kind === 'rejection' && plan.some((w) => w.key === 'billing.bd_card_contingency') ? <CounselNote counsel={panel.counsel} engaging /> : null}
              {kind === 'stand_down' ? (
                <p className="rounded-md bg-surface-2/70 px-3 py-2.5 text-sm text-fg-muted">
                  Card payments already started finish and stay refundable. Business owners already paying Owletly by card keep that subscription until they cancel it. Each business
                  owner’s SSLCommerz setup is kept.
                </p>
              ) : null}
              {toSend.length ? (
                <>
                  <Field label="Reason" required help="Recorded with every switch in the audit log.">
                    <Textarea
                      rows={2}
                      maxLength={300}
                      value={reason}
                      onChange={(e) => setReason(e.target.value)}
                      placeholder={kind === 'rejection' ? 'bKash declined Owletly’s merchant application, letter of 3 Dec (INC-0012)' : 'bKash approved Owletly again (INC-0012 closed)'}
                    />
                  </Field>
                  <Field label={<>Type <span className="font-mono">{word}</span> to confirm the scope</>} required>
                    <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
                  </Field>
                </>
              ) : (
                <p className="text-sm text-fg-muted">{endSentence(`Every switch is already where this procedure puts it for ${scope}`)}</p>
              )}
            </>
          ) : null}
          {step === 3
            ? Object.entries(outcomes)
                .filter(([, o]) => o.state === 'failed')
                .map(([k, o]) => <WriteProblem key={k} error={o.error} />)
            : null}
        </div>
      )}
    </Dialog>
  )
}

const OUTCOME_LOOK: Record<Outcome['state'], { icon: typeof Check; label: string; className: string }> = {
  pending: { icon: CircleDashed, label: 'Waiting', className: 'text-fg-subtle' },
  sending: { icon: CircleDashed, label: 'Sending', className: 'text-info motion-safe:animate-pulse' },
  done: { icon: Check, label: 'Done', className: 'text-ok' },
  failed: { icon: X, label: 'Refused', className: 'text-down' },
  skipped: { icon: Minus, label: 'Not sent', className: 'text-fg-subtle' },
}

/** The writes in the order they go out: switch, from → to, why; and while applying, each one's outcome. */
function PlanList({ plan, outcomes, atTenant, panel }: { plan: PlannedWrite[]; outcomes: Record<string, Outcome> | null; atTenant: boolean; panel: ContingencyPanel }) {
  if (!plan.length) return <p className="text-sm text-fg-muted">No switch is set at this scope: nothing to return to its default.</p>
  return (
    <ol className="flex flex-col divide-y divide-line rounded-lg border border-line">
      {plan.map((w) => {
        const sw = panel.switches.find((s) => s.key === w.key)
        const from = sw ? effectiveAt(sw, atTenant) : null
        const to = w.value === null ? (atTenant ? sw?.global_effective : sw?.default) : w.value
        const o = outcomes?.[w.key]
        const look = o ? OUTCOME_LOOK[o.state] : null
        const Icon = look?.icon
        return (
          <li key={w.key} className={cn('flex items-start gap-3 px-4 py-3', (w.already || w.blocked) && 'bg-surface-2/50')}>
            <div className="min-w-0 flex-1">
              <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm font-medium text-fg">
                {switchName(w.key)}
                <span className="font-mono text-2xs font-normal text-fg-subtle">{w.key}</span>
              </p>
              <p className="mt-0.5 text-sm text-fg-muted">{w.why}</p>
            </div>
            <div className="flex shrink-0 flex-col items-end gap-1 text-xs">
              <span className="flex items-center gap-1.5 tabular-nums text-fg">
                <span className="text-fg-muted">{from === null ? '—' : from ? 'on' : 'off'}</span>
                <ArrowRight className="size-3 text-fg-subtle" aria-label="to" />
                <span className="font-medium">{w.value === null ? `${to ? 'on' : 'off'} (${valueWord(null)})` : valueWord(w.value)}</span>
              </span>
              {w.already ? <Badge>Already set</Badge> : null}
              {w.blocked ? (
                <Badge tone="down" icon={<Lock aria-hidden="true" />} title={w.blocked}>
                  Counsel gate
                </Badge>
              ) : null}
              {look && Icon ? (
                <span className={cn('flex items-center gap-1 font-medium', look.className)}>
                  <Icon className="size-3.5" aria-hidden="true" />
                  {look.label}
                </span>
              ) : null}
            </div>
          </li>
        )
      })}
    </ol>
  )
}
