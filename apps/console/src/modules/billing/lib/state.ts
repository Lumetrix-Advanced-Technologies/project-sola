import type { Banner, BannerState, Subscription } from '@owletly/sdk/modules/billing'

// ── global banner ────────────────────────────────────────────────────────────────────────────────

/** States the console shows on EVERY page (the billing page shows all states itself). */
export const GLOBAL_BANNER_STATES: readonly BannerState[] = ['trial_ending', 'invoice_due', 'past_due', 'grace', 'suspended']

/** Grace and suspension cannot be dismissed: the workspace is about to stop (or has stopped) working. */
export function bannerDismissible(b: Pick<Banner, 'state' | 'severity'>): boolean {
  return b.severity !== 'critical' && b.state !== 'grace' && b.state !== 'suspended'
}

/** Session key for a dismissed banner: a new invoice or a new state shows it again. */
export function bannerKey(b: Pick<Banner, 'state' | 'invoice_id' | 'trial_end' | 'due_at'>): string {
  return `owletly.billing.banner:${b.state}:${b.invoice_id ?? b.trial_end ?? b.due_at ?? ''}`
}

export function showGlobalBanner(b: Banner | undefined, pathname: string, dismissed: (key: string) => boolean): boolean {
  if (!b || !GLOBAL_BANNER_STATES.includes(b.state)) return false
  if (pathname === '/billing' || pathname.startsWith('/billing/')) return false
  return !(bannerDismissible(b) && dismissed(bannerKey(b)))
}

export type BannerTone = 'info' | 'degraded' | 'down'

export function bannerTone(b: Pick<Banner, 'state' | 'severity'>): BannerTone {
  if (b.severity === 'critical' || b.state === 'grace' || b.state === 'suspended') return 'down'
  if (b.severity === 'warning' || b.state === 'past_due') return 'degraded'
  return 'info'
}

/**
 * The banner's sentence. Sentences that carry a date are written here so the date is in the WORKSPACE's zone (the
 * server's message formats dates in UTC, a day off for Sydney); otherwise the server's message wins, and a
 * sentence of our own covers a banner without one. `fmtDate` formats an ISO timestamp as a workspace-zone date.
 */
export function bannerText(b: Banner, fmtDate: (iso: string) => string): string {
  const dated =
    (b.state === 'trial_ending' || b.state === 'trial') && b.trial_end
      ? true
      : b.state === 'invoice_due' && b.due_at
        ? true
        : b.state === 'grace' && b.suspend_at
  if (b.message && !dated) return b.message
  switch (b.state) {
    case 'trial_ending':
      return b.trial_end ? `Your free trial ends on ${fmtDate(b.trial_end)}. Choose a plan to keep every product.` : 'Your free trial ends soon. Choose a plan to keep every product.'
    case 'invoice_due':
      return b.due_at ? `Your owletly invoice is due on ${fmtDate(b.due_at)}.` : 'Your owletly invoice is due.'
    case 'past_due':
      return 'Your owletly invoice is overdue. Pay it to keep the workspace running.'
    case 'grace':
      return b.suspend_at
        ? `Final notice: the workspace will be suspended on ${fmtDate(b.suspend_at)} unless the invoice is paid.`
        : 'Final notice: the workspace will be suspended soon unless the invoice is paid.'
    case 'suspended':
      return 'This workspace is suspended for non-payment. Paying the open invoice reactivates it at once.'
    case 'cancel_scheduled':
      return 'Your plan is set to end at the close of this billing period.'
    case 'cancelled':
      return 'Your paid plan has ended. The workspace is on the free plan.'
    case 'trial':
      return b.trial_end ? `Your free trial runs until ${fmtDate(b.trial_end)}. Choose a plan any time to keep going after it.` : 'You are on a free trial.'
    default:
      return ''
  }
}

// ── dunning track ────────────────────────────────────────────────────────────────────────────────

export interface DunningStage {
  key: 'due' | 'overdue' | 'final' | 'suspended'
  label: string
  /** ISO time the stage starts (or started), when known. */
  at?: string
  state: 'done' | 'current' | 'next'
}

const STAGE_INDEX: Partial<Record<BannerState, number>> = { invoice_due: 0, past_due: 1, grace: 2, suspended: 3 }

/**
 * Where an unpaid workspace stands between "invoice due" and "suspended" (billing.md §3.2: due on day 0, overdue
 * from day 1 with reminders, a final notice, then suspension). Null when nothing is unpaid.
 */
export function dunningStages(s: Pick<Subscription, 'banner' | 'past_due_since' | 'suspend_at' | 'open_invoice'>): DunningStage[] | null {
  const idx = STAGE_INDEX[s.banner.state]
  if (idx === undefined) return null
  const due = s.banner.due_at ?? s.open_invoice?.due_at
  const stages: Omit<DunningStage, 'state'>[] = [
    { key: 'due', label: 'Invoice due', at: due },
    { key: 'overdue', label: 'Overdue', at: s.past_due_since && s.past_due_since !== due ? s.past_due_since : undefined },
    { key: 'final', label: 'Final notice', at: undefined },
    { key: 'suspended', label: 'Suspended', at: s.suspend_at ?? s.banner.suspend_at },
  ]
  return stages.map((st, i) => ({ ...st, state: i < idx ? 'done' : i === idx ? 'current' : 'next' }))
}

// ── billing period ───────────────────────────────────────────────────────────────────────────────

export interface PeriodProgress {
  /** 0..1 of the period elapsed. */
  elapsed: number
  /** Whole days left (0 on the last day). */
  daysLeft: number
}

export function periodProgress(start: string | undefined, end: string | undefined, now: number): PeriodProgress | null {
  if (!start || !end) return null
  const a = Date.parse(start)
  const b = Date.parse(end)
  if (!Number.isFinite(a) || !Number.isFinite(b) || b <= a) return null
  const elapsed = Math.min(1, Math.max(0, (now - a) / (b - a)))
  const daysLeft = Math.max(0, Math.ceil((b - now) / 86_400_000))
  return { elapsed, daysLeft }
}
