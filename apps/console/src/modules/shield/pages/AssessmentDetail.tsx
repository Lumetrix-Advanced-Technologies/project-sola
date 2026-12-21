import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronRight, PenLine, PhoneCall, RefreshCw, ShieldAlert, Truck } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { salesKeys } from '@owletly/sdk/modules/sales'
import { VERIFICATION_STATUSES, shield, shieldKeys, type AdvancePayment, type Assessment, type OrderView } from '@owletly/sdk/modules/shield'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  DateTime,
  EmptyState,
  JsonViewer,
  KeyValue,
  Money,
  OrderStatusPill,
  Skeleton,
  SkeletonText,
  buttonClass,
  cn,
  useToast,
} from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { Bn, DecisionBadge, Gate, LabelPill, Phone } from '../components/bits'
import { EvidenceTable, OrderInputs, ScoreLedger, ScoreRuler } from '../components/ScoreExplain'
import { OverrideDialog, allowedOverrides } from '../components/OverrideDialog'
import { AdvanceCard, CallAttempt, ShipmentSummary, advanceHeld } from '../components/Panels'
import { ReportDialog } from '../components/ReportDialog'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { ADVANCE_STATUS, BASIS_LONG, DECISION, OVERRIDE, VERIFICATION_STATE, channelLabel } from '../lib/labels'
import { pct, shortId } from '../lib/format'
import { confidenceWord } from '../lib/score'
import { actorLabel, useOrder, useShieldSettings, useTeamNames, useThresholds } from '../lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'

/**
 * The advance actually asked of the customer now: the order's newest attempt, unless it was cancelled (superseded or
 * aborted, nothing is asked any more). It can differ from the assessment's policy fee (BUG-1013).
 */
function advanceAsked(list: readonly AdvancePayment[] | undefined): AdvancePayment | undefined {
  const newest = [...(list ?? [])].sort((a, b) => b.attempt - a.attempt)[0]
  return newest && newest.status !== 'cancelled' ? newest : undefined
}

/**
 * The assessment the order's advance `asked` was asked from (BUG-1013 review): the one its verification rests on (the
 * first assessment, or a re-score that turned a pending call into an advance), or a later one a teammate overrode to an
 * advance (shield's override takes that assessment's fee and marks it, but leaves the verification's assessment_id; an
 * advance older than the assessment is not the override's), whichever is newer. Any other re-score is not: shield
 * stores it and leaves an open advance alone, only ever lowering it (to what is due, or the not-ready cap) from the
 * amount it asked.
 */
function advanceSourceId(v: OrderView | undefined, asked: AdvancePayment | undefined): string | undefined {
  const rests = v?.verification?.assessment_id
  if (!v || !rests) return undefined
  const from = v.assessments
    .filter((a) => a.id === rests || (a.override_decision === 'advance_fee' && (!asked || Date.parse(asked.created_at) >= Date.parse(a.created_at))))
    .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0]
  return from?.id ?? rests
}

/**
 * Money the customer paid that is owed back to them, not taken off the cash at the door: paid late, twice or short
 * (unallocated), or for an order since cancelled (a refund reason or clock), while anything is still held. Shield's
 * owedBack; reinstating a late payment clears all three (BUG-1013 review).
 */
function owedBack(p: AdvancePayment): boolean {
  return advanceHeld(p) > 0 && (p.unallocated || Boolean(p.refund_due_at) || Boolean(p.refund_due_reason))
}

/** What becomes of the advance asked, as the end of the advance line: only one waiting or paid to the order comes off the cash at the door. */
function askedOutcome(p: AdvancePayment): string {
  switch (p.status) {
    case 'initiated':
      return ', deducted from what the customer pays at the door.'
    case 'paid':
      return owedBack(p)
        ? '. Paid, but owed back to the customer, so nothing is deducted at the door: see the advance below.'
        : ', deducted from what the customer pays at the door.'
    case 'refunded':
      return advanceHeld(p) > 0 ? '. Partly refunded since: see the advance below.' : '. Refunded since: see the advance below.'
    default:
      return `. ${ADVANCE_STATUS[p.status].label}: nothing is deducted at the door.`
  }
}

/**
 * The advance line under the score (BUG-1013). The assessment stores the policy's fee before shield caps it for the
 * order (never more than is due; goods not ready to ship: at most the compliance cap, or manual review instead) and
 * before a teammate sets an amount, so "asked" is the advance payment's own amount; the policy's fee is shown beside it
 * when they differ. `own`: the advance was asked from this assessment, so a smaller amount is its fee capped; on a
 * later re-score it was set under an earlier one and is only compared. No advance asked (an earlier assessment, or the
 * order went to review): the policy's fee, named so.
 */
function AdvanceLine({ fee, currency, asked, own, inReview }: { fee: number; currency: string; asked?: AdvancePayment; own: boolean; inReview: boolean }) {
  const money = (minor: number, cur = currency, strong = true) => (
    <Money minor={minor} currency={cur} fraction="auto" className={strong ? 'font-medium text-fg' : undefined} />
  )
  if (!asked) {
    return (
      <p className="text-sm text-fg-muted">
        Advance by policy: {money(fee)}.{inReview ? ' Nothing is asked now: see “Review because”.' : null}
      </p>
    )
  }
  if (asked.mode === 'prepayment') {
    return (
      <p className="text-sm text-fg-muted">
        Payment asked before delivery: {money(asked.amount_minor, asked.currency)}, the whole amount due (the customer chose to pay first; the policy&rsquo;s advance is{' '}
        {money(fee, currency, false)}).
      </p>
    )
  }
  const policy = own ? <>the policy&rsquo;s {money(fee, currency, false)}</> : <>this assessment&rsquo;s policy fee is {money(fee, currency, false)}</>
  return (
    <p className="text-sm text-fg-muted">
      Advance asked: {money(asked.amount_minor, asked.currency)}
      {asked.amount_minor === fee ? null : asked.mode === 'manual' ? (
        <> (set by a teammate; {policy})</>
      ) : !own ? (
        <> (set under an earlier assessment; {policy})</>
      ) : asked.amount_minor < fee ? (
        <> ({policy}, capped for this order)</>
      ) : null}
      {askedOutcome(asked)}
    </p>
  )
}

const TRIGGER: Record<string, string> = {
  order: 'Order confirmed',
  amended: 'Order changed',
  reassess: 'Re-scored by a teammate',
  port: 'Port check',
  seed: 'Demo data',
}

/** Verification states that change within seconds without anyone acting. */
const TRANSIENT: string[] = ['assessing', 'calling', 'advance_pending']

export function Component() {
  const { assessmentId, orderId: orderParam } = useParams()
  const navigate = useNavigate()
  const one = useOwletlyQuery(shieldKeys.assessment(assessmentId ?? ''), (c, { signal }) => shield.getAssessment(c, assessmentId!, { signal }), {
    enabled: Boolean(assessmentId),
  })
  const orderId = orderParam ?? one.data?.order_id
  const view = useOwletlyQuery(shieldKeys.order(orderId ?? ''), (c, { signal }) => shield.getOrder(c, orderId!, { signal }), {
    enabled: Boolean(orderId),
    // a call or a payment link is being worked on by shield's jobs: follow it until it settles
    refetchInterval: (q) => {
      const st = q.state.data?.verification?.state
      return st && TRANSIENT.includes(st) ? 5_000 : st === 'voice_pending' || st === 'retry_wait' ? 30_000 : false
    },
  })
  const order = useOrder(orderId)
  const settings = useShieldSettings()
  const { low, high } = useThresholds(settings.data)
  const perms = usePermissions()
  const names = useTeamNames()
  const [override, setOverride] = useState(false)
  const [report, setReport] = useState(false)
  const qc = useQueryClient()
  const { toast } = useToast()

  const reassess = useOwletlyMutation((c) => shield.reassess(c, orderId!), {
    onSuccess: (a) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.order(orderId!) })
      toast({ tone: 'ok', title: `Re-scored: ${a.score}`, description: `${DECISION[a.decision].label}. The new assessment is now the current one.` })
      navigate(`/shield/assessments/${a.id}`, { replace: true })
    },
    onError: (e) => toast({ tone: 'down', title: 'Could not re-score', description: problemMessage(e) }),
  })
  const retry = useOwletlyMutation((c) => shield.retryOrderCall(c, orderId!), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      toast({ tone: 'ok', title: 'Calling again now', description: 'The result appears here within a few minutes.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'No call placed', description: problemMessage(e) }),
  })

  const v: OrderView | undefined = view.data
  const selected: Assessment | null | undefined = assessmentId ? (v?.assessments.find((a) => a.id === assessmentId) ?? one.data) : v?.assessment
  const latest = v?.assessment
  const o = order.data
  const number = o?.number || (orderId ? `Order ${shortId(orderId)}` : 'Assessment')
  const inVerification = Boolean(o && (VERIFICATION_STATUSES as readonly string[]).includes(o.status))
  const canOverride = perms.can(PERM.override)
  const canVerify = perms.can(PERM.verification)
  const canReport = perms.can(PERM.blacklist)
  const overrides = allowedOverrides(o?.status)
  const isLatest = selected && latest ? selected.id === latest.id : true
  const verification = v?.verification
  // the assessment the order's advance was asked from: its line says what was asked; a later re-score only compares
  const asked = advanceAsked(v?.advance_payments)
  const advanceFrom = advanceSourceId(v, asked)
  const ownsAdvance = selected ? (advanceFrom ? selected.id === advanceFrom : isLatest) : false
  const loadError = one.error ?? view.error
  const notFound = loadError instanceof ProblemError && loadError.status === 404

  const actions = (
    <>
      {o && (o.status === 'refused' || o.status === 'returned') ? (
        <Gate allowed={canReport} reason={NO_PERMISSION}>
          <Button variant="secondary" icon={<ShieldAlert />} disabled={!canReport} onClick={() => setReport(true)}>
            Report customer
          </Button>
        </Gate>
      ) : null}
      {inVerification ? (
        <Gate allowed={canVerify} reason={NO_PERMISSION}>
          <Button variant="secondary" icon={<RefreshCw />} disabled={!canVerify} loading={reassess.isPending} onClick={() => reassess.mutate()}>
            Re-score
          </Button>
        </Gate>
      ) : null}
      {inVerification && overrides.length ? (
        <Gate allowed={canOverride} reason={NO_PERMISSION}>
          <Button variant="primary" icon={<PenLine />} disabled={!canOverride} onClick={() => setOverride(true)}>
            Change decision
          </Button>
        </Gate>
      ) : null}
    </>
  )

  return (
    <ShieldPage
      title={<span className="font-mono text-xl">{number}</span>}
      crumbs={
        <>
          <Link to="/shield/assessments" className="rounded-xs outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]">
            Assessments
          </Link>
          <ChevronRight className="size-3.5" aria-hidden="true" />
          <span className="text-fg-muted">{number}</span>
        </>
      }
      meta={
        <>
          {o ? <OrderStatusPill status={o.status} /> : null}
          {o?.customer?.name ? <Bn className="text-sm text-fg-muted">{o.customer.name}</Bn> : null}
          {o ? <Money minor={o.total_minor} currency={o.currency} fraction="auto" className="text-sm text-fg-muted" /> : null}
        </>
      }
      actions={actions}
      nav={false}
    >
      {loadError && !notFound ? (
        <ProblemNotice error={loadError} title="This assessment did not load" onRetry={() => void (one.error ? one.refetch() : view.refetch())} />
      ) : null}
      {notFound ? (
        <Card>
          <EmptyState
            title="Shield has no record of this order"
            description="Only orders that reached verification are scored. Drafts and orders created before shield was turned on have no assessment."
            action={
              <Link to="/shield/assessments" className={buttonClass({ variant: 'primary', size: 'sm' })}>
                Back to assessments
              </Link>
            }
          />
        </Card>
      ) : null}

      {!notFound ? (
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="flex min-w-0 flex-col gap-6">
            {selected && !isLatest ? (
              <p className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-surface-2/60 px-4 py-2.5 text-sm text-fg-muted">
                You are looking at an earlier assessment of this order.
                {latest ? (
                  <Link
                    to={`/shield/assessments/${latest.id}`}
                    className="font-medium text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
                  >
                    See the current one
                  </Link>
                ) : null}
              </p>
            ) : null}
            <Card>
              <CardHeader title="Why this score">
                {selected ? (
                  <p className="mt-0.5 text-sm text-fg-muted">
                    {TRIGGER[selected.trigger] ?? selected.trigger}, <DateTime value={selected.created_at} />. Scored by model{' '}
                    <span className="font-mono text-xs text-fg">{selected.model_version}</span>.
                  </p>
                ) : null}
              </CardHeader>
              <CardBody className="flex flex-col gap-6">
                {!selected ? (
                  <div className="flex flex-col gap-4">
                    <Skeleton className="h-14 w-48" />
                    <Skeleton className="h-20 w-full" />
                    <SkeletonText lines={4} />
                  </div>
                ) : (
                  <>
                    <div className="flex flex-wrap items-end gap-x-8 gap-y-4">
                      <div>
                        <p className="text-xs text-fg-subtle">Score</p>
                        <p className="font-display text-5xl font-semibold leading-none tracking-[-0.02em] text-fg">{selected.score}</p>
                      </div>
                      <div className="flex min-w-0 flex-col gap-1">
                        <p className="text-xs text-fg-subtle">Decision</p>
                        <p className="flex items-center gap-2 text-lg font-medium text-fg">
                          {(() => {
                            const Icon = DECISION[selected.decision].icon
                            return <Icon className="size-5 text-[var(--shield-ink)]" aria-hidden="true" strokeWidth={1.75} />
                          })()}
                          {DECISION[selected.decision].label}
                        </p>
                        <p className="max-w-md text-sm text-fg-muted">{BASIS_LONG[selected.decision_basis]}</p>
                        {/* what drove the score (delivery history, adjustments): reasons alone are empty for a history-driven score (BUG-0299) */}
                        {selected.summary ? <p className="max-w-md text-sm text-fg">{selected.summary}</p> : null}
                      </div>
                      <div className="flex gap-6">
                        <div>
                          <p className="text-xs text-fg-subtle">Refusal probability</p>
                          <p className="text-lg font-medium tabular-nums text-fg">{pct(selected.probability)}</p>
                        </div>
                        <div>
                          <p className="text-xs text-fg-subtle">Confidence</p>
                          <p className="text-lg font-medium tabular-nums text-fg">
                            {pct(selected.confidence, 0)} <span className="text-sm font-normal text-fg-muted">{confidenceWord(selected.confidence)}</span>
                          </p>
                        </div>
                      </div>
                    </div>
                    <ScoreRuler
                      probability={selected.probability}
                      reasons={selected.reasons}
                      score={selected.score}
                      decision={selected.decision}
                      low={low}
                      high={high}
                    />
                    <ScoreLedger
                      probability={selected.probability}
                      reasons={selected.reasons}
                      score={selected.score}
                      decision={selected.decision}
                      basis={selected.decision_basis}
                      low={low}
                      high={high}
                    />
                    {/* once the order's advances are known: never the policy's fee first, then what was asked */}
                    {selected.advance_fee_minor && !view.isPending ? (
                      <AdvanceLine
                        fee={selected.advance_fee_minor}
                        currency={selected.currency}
                        asked={isLatest || ownsAdvance ? asked : undefined}
                        own={ownsAdvance}
                        inReview={(isLatest || ownsAdvance) && verification?.state === 'manual_review'}
                      />
                    ) : null}
                  </>
                )}
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title="Where the probability came from"
                description="Delivery history for this phone number. Other shops stay anonymous; the network only shares totals."
              />
              <CardBody>{selected ? <EvidenceTable inputs={selected.inputs} probability={selected.probability} /> : <SkeletonText lines={5} />}</CardBody>
            </Card>

            <Card>
              <CardHeader title="What the model saw" description="The order as it was when scored. Raw phone numbers are never stored with an assessment." />
              <CardBody className="flex flex-col gap-5">
                {selected ? (
                  <>
                    <OrderInputs inputs={selected.inputs} currency={selected.currency} />
                    <KeyValue
                      columns={2}
                      items={[
                        { label: 'Model version', value: selected.model_version, mono: true },
                        { label: 'Settings fingerprint', value: selected.settings_hash, mono: true },
                        { label: 'Evidence as of', value: <DateTime value={selected.inputs?.as_of} /> },
                        { label: 'Phone key', value: `${(selected.inputs?.phone_hmac ?? '').slice(0, 12)}…`, mono: true },
                        { label: 'Assessment id', value: selected.id, mono: true, copy: selected.id },
                      ]}
                    />
                    <details className="group rounded-md border border-line">
                      <summary className="cursor-pointer select-none rounded-md px-3 py-2 text-sm text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]">
                        Full input snapshot (JSON)
                      </summary>
                      <div className="border-t border-line p-2">
                        <JsonViewer value={selected.inputs} expandDepth={1} maxHeight={420} />
                      </div>
                    </details>
                  </>
                ) : (
                  <SkeletonText lines={4} />
                )}
              </CardBody>
            </Card>
          </div>

          <aside className="flex min-w-0 flex-col gap-6" aria-label="Order and verification">
            <Card>
              <CardHeader title="Customer and order" />
              <CardBody>
                {order.isPending && orderId ? (
                  <SkeletonText lines={4} />
                ) : order.error ? (
                  <ProblemNotice error={order.error} compact />
                ) : o ? (
                  <KeyValue
                    items={[
                      { label: 'Customer', value: o.pii_erased_at ? 'Erased on request' : <Bn>{o.customer.name}</Bn> },
                      { label: 'Phone', value: o.pii_erased_at ? '—' : <Phone value={o.customer.phone} /> },
                      {
                        label: 'Deliver to',
                        value: <Bn>{[o.shipping_address.area, o.shipping_address.district].filter(Boolean).join(', ') || o.shipping_address.line1}</Bn>,
                      },
                      { label: 'Total', value: <Money minor={o.total_minor} currency={o.currency} fraction="auto" /> },
                      { label: 'Due at the door', value: <Money minor={o.due_minor} currency={o.currency} fraction="auto" /> },
                      { label: 'Payment', value: o.payment_method === 'cod' ? 'Cash on delivery' : o.payment_method },
                      { label: 'Channel', value: channelLabel(o.channel) },
                    ]}
                  />
                ) : null}
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title="Verification"
                actions={
                  o?.status === 'voice_confirming' &&
                  verification &&
                  ['retry_wait', 'exhausted', 'manual_review', 'voice_pending', 'calling'].includes(verification.state) ? (
                    <Gate allowed={canVerify} reason={NO_PERMISSION}>
                      <Button size="sm" variant="secondary" icon={<PhoneCall />} disabled={!canVerify} loading={retry.isPending} onClick={() => retry.mutate()}>
                        Call again now
                      </Button>
                    </Gate>
                  ) : null
                }
              />
              <CardBody className="flex flex-col gap-4">
                {view.isPending && orderId ? (
                  <SkeletonText lines={3} />
                ) : verification ? (
                  <>
                    <div className="flex flex-wrap items-center gap-2">
                      <LabelPill label={VERIFICATION_STATE[verification.state]} />
                      <DecisionBadge decision={verification.decision} />
                    </div>
                    <KeyValue
                      items={[
                        { label: 'Calls placed', value: String(verification.voice_attempts) },
                        ...(verification.next_attempt_at ? [{ label: 'Next call', value: <DateTime value={verification.next_attempt_at} /> }] : []),
                        ...(verification.advance_due_at && ['advance_pending', 'awaiting_payment'].includes(verification.state)
                          ? [{ label: 'Advance due by', value: <DateTime value={verification.advance_due_at} /> }]
                          : []),
                        ...(verification.advance_paid_at ? [{ label: 'Advance paid', value: <DateTime value={verification.advance_paid_at} /> }] : []),
                        ...(verification.review_reason ? [{ label: 'Review because', value: verification.review_reason }] : []),
                        ...(verification.outcome_reason
                          ? [{ label: 'Outcome', value: <Bn>{verification.outcome_reason.replace(/^(shield|override): /, '')}</Bn> }]
                          : []),
                        { label: 'Last change', value: <DateTime value={verification.updated_at} /> },
                      ]}
                    />
                  </>
                ) : (
                  <p className="text-sm text-fg-subtle">No verification step for this order.</p>
                )}
                <OverrideTrail assessments={v?.assessments ?? []} names={names} />
              </CardBody>
            </Card>

            {v && v.voice_calls.length ? (
              <Card>
                <CardHeader
                  title="Confirmation calls"
                  description={`${v.voice_calls.length} ${v.voice_calls.length === 1 ? 'attempt' : 'attempts'}, newest first.`}
                />
                <CardBody>
                  <ul className="flex flex-col gap-2">
                    {[...v.voice_calls]
                      .sort((a, b) => b.attempt - a.attempt)
                      .map((c) => (
                        <CallAttempt key={c.id} call={c} max={settings.data?.settings.voice_max_attempts} />
                      ))}
                  </ul>
                </CardBody>
              </Card>
            ) : null}

            {v && v.advance_payments.length ? (
              <Card>
                <CardHeader title="Advance delivery charge" />
                <CardBody className="flex flex-col gap-2">
                  {v.advance_payments.map((p) => (
                    <AdvanceCard key={p.id} payment={p} canRefund={canOverride} />
                  ))}
                </CardBody>
              </Card>
            ) : null}

            {v && v.shipments.length ? (
              <Card>
                <CardHeader
                  title="Parcel"
                  actions={
                    <Link to={`/shield/dispatch?tab=parcels&parcel=${v.shipments[0]!.id}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                      <Truck className="size-3.5" aria-hidden="true" />
                      Tracking
                    </Link>
                  }
                />
                <CardBody className="flex flex-col gap-3">
                  {v.shipments.map((s) => (
                    <ShipmentSummary key={s.id} shipment={s} />
                  ))}
                </CardBody>
              </Card>
            ) : null}

            {v && v.assessments.length > 1 ? (
              <Card>
                <CardHeader title="Score history" description="Every assessment of this order, newest first." />
                <CardBody className="px-2 pb-2">
                  <ul className="flex flex-col">
                    {v.assessments.map((a) => {
                      const current = a.id === selected?.id
                      return (
                        <li key={a.id}>
                          <Link
                            to={`/shield/assessments/${a.id}`}
                            aria-current={current ? 'true' : undefined}
                            className={cn(
                              'flex items-center gap-3 rounded-md px-3 py-2 text-sm outline-none transition-colors hover:bg-surface-2/70 focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]',
                              current && 'bg-product-soft',
                            )}
                          >
                            <span className="w-8 text-right font-semibold tabular-nums">{a.score}</span>
                            <span className="min-w-0 flex-1">
                              <span className="block text-fg">{DECISION[a.decision].label}</span>
                              <span className="block text-xs text-fg-subtle">
                                {TRIGGER[a.trigger] ?? a.trigger}, <DateTime value={a.created_at} />
                              </span>
                            </span>
                          </Link>
                        </li>
                      )
                    })}
                  </ul>
                </CardBody>
              </Card>
            ) : null}
          </aside>
        </div>
      ) : null}

      {orderId ? (
        <OverrideDialog
          open={override}
          onClose={() => setOverride(false)}
          orderId={orderId}
          orderNumber={o?.number}
          status={o?.status}
          current={verification?.decision ?? latest?.decision}
          currency={o?.currency}
        />
      ) : null}
      {report && orderId ? (
        <ReportDialog onClose={() => setReport(false)} preset={{ orderId, label: `${number}${o?.customer?.name ? `, ${o.customer.name}` : ''}` }} />
      ) : null}
    </ShieldPage>
  )
}

/** Audit trail of overrides on this order's assessments: who, when, what, why. */
function OverrideTrail({ assessments, names }: { assessments: Assessment[]; names?: Map<string, string> }) {
  const rows = assessments.filter((a) => a.override_decision)
  if (!rows.length) return null
  return (
    <div className="flex flex-col gap-2 border-t border-line pt-3">
      <p className="text-xs font-medium text-fg-subtle">Overrides</p>
      <ul className="flex flex-col gap-2.5">
        {rows.map((a) => (
          <li key={a.id} className="text-sm">
            <p className="text-fg">
              <span className="font-medium">{actorLabel(a.overridden_by, names)}</span> chose{' '}
              <span className="font-medium">{OVERRIDE[a.override_decision!].label.toLowerCase()}</span>
              {a.overridden_at ? (
                <>
                  {' '}
                  <DateTime value={a.overridden_at} className="text-fg-muted" />
                </>
              ) : null}
            </p>
            {a.override_reason ? <Bn as="p" className="text-sm text-fg-muted">{`“${a.override_reason}”`}</Bn> : null}
          </li>
        ))}
      </ul>
    </div>
  )
}
