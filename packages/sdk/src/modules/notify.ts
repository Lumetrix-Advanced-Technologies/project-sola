/**
 * notify — Owletly's own email and SMS (owners' alerts, invitations, reminders) and the in-app "Send feedback" button.
 * Server: services/core/internal/modules/notify · docs: kb/architecture/modules/notify.md, kb/runbooks/email-and-sms.md.
 *
 *   import { notify, notifyKeys, captureFeedbackContext } from '@owletly/sdk/modules/notify'
 *
 * 1. PREFERENCES (`/v1/notify/preferences`): every signed-in member manages their OWN choices in the current workspace
 *    (no permission needed; API keys get 403 `user_required`, operators without a workspace 403 `tenant_required`).
 *    Email categories `alerts` (connect oversell, failed syncs, broken connections, disabled webhooks), `billing`,
 *    `privacy`, `feedback` are on by default; account mail (invitations, password and two-step notices) cannot be
 *    switched off. SMS needs a verified number: `startPhoneVerification` texts a 6-digit code (10 minutes, 3 requests
 *    an hour, 5 tries), `verifyPhone` confirms it, then SMS categories may be switched on (409 `phone_not_verified`
 *    before). Quiet hours (default 22:00-09:00 in the workspace's time zone) hold SMS — and alert/billing email when
 *    `quiet_hours.email` is on — until they end; `urgent_bypass` lets oversell alerts through.
 * 2. DELIVERY LOG (`listMessages`): the workspace's sent email and SMS; owners and admins (`notify.messages.inspect`).
 *    One-time passwords and codes are never stored (shown as ••••••).
 * 3. FEEDBACK (A-19): `sendFeedback` (text, kind, severity, page, app, version, and the app's recent errors from an
 *    `createErrorTrail()`) → `{id, ack}`; then optionally `attachScreenshot(id, blob)` (PNG, JPEG or WebP, ≤ 2 MiB,
 *    within 60 minutes, once); `myFeedback` lists the caller's reports with their status and latest `update`;
 *    `markFeedbackSeen` clears the unread updates. Owletly sorts every report itself (D-1127, 2026-12-11): kind
 *    (bug, idea, question, praise), severity (data loss, money, security, a blocked flow → high), area and owning team,
 *    duplicates and clusters, on-call escalation; `ack` is the acknowledgement in the tester's language. Operators can
 *    send feedback from ops too (no workspace). Never paste shoppers' personal data into a report (A-09).
 *
 * Problem codes worth handling: 400 `validation_failed` (per-field `errors[]`), `invalid_code`, `body_too_large`;
 * 403 `user_required`, `tenant_required`, `permission_denied`; 409 `phone_not_verified`, `no_pending_code`,
 * `sms_not_available` (no SMS route for that country in production), `phone_opted_out` (the number replied STOP),
 * `screenshot_exists`, `screenshot_window_closed`; 429 `rate_limited` (`retry_after` seconds);
 * 503 `sms_paused`, `sms_failed`, `feedback_disabled`, `module_killed`.
 */
import type { RequestOptions, OwletlyClient, PageParams } from '../client'
import type { ID, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/notify'

// ── preferences ──────────────────────────────────────────────────────────────────────────────────

export type NotifyChannel = 'email' | 'sms'
/** Categories a member may switch off (account mail is mandatory). */
export type NotifyCategory = 'alerts' | 'billing' | 'privacy' | 'feedback'
export type NotifyLocale = '' | 'en' | 'bn'

export interface NotificationPreferences {
  email: { alerts: boolean; billing: boolean; privacy: boolean; feedback: boolean }
  sms: { alerts: boolean; billing: boolean }
  /** E.164; '' until a number is verified. */
  sms_phone: string
  sms_phone_verified_at?: Timestamp
  /** A number waiting for its code. */
  pending_phone?: string
  quiet_hours: {
    enabled: boolean
    /** HH:MM in the workspace's time zone; '' = the workspace default (22:00-09:00). */
    start: string
    end: string
    /** Also hold alert and billing emails (SMS is always held). */
    email: boolean
  }
  /** Oversell alerts break through quiet hours. */
  urgent_bypass: boolean
  /** '' = the workspace's language. */
  locale: NotifyLocale
  updated_at?: Timestamp
  /** A real SMS route exists on this server (false: hide the SMS section). */
  sms_available: boolean
  categories: NotifyCategory[]
}

/** PUT body: send only what changes. */
export interface PreferencesPatch {
  email?: Partial<NotificationPreferences['email']>
  sms?: Partial<NotificationPreferences['sms']>
  quiet_hours?: Partial<NotificationPreferences['quiet_hours']>
  urgent_bypass?: boolean
  locale?: NotifyLocale
}

export interface PhoneVerificationStarted {
  /** Masked: "+880******123". */
  pending_phone: string
  expires_at: Timestamp
  channel: 'sms'
  /** Development or test server: no real SMS left the server. */
  simulated: boolean
}

// ── delivery log ─────────────────────────────────────────────────────────────────────────────────

export type MessageStatus =
  | 'queued'
  | 'sending'
  | 'sent'
  | 'delivered'
  | 'failed'
  | 'suppressed'
  | 'skipped'
  | 'simulated'
  | 'bounced'
  | 'complained'

export interface NotifyMessage {
  id: ID
  tenant_id?: ID
  channel: NotifyChannel
  template: string
  category: 'account' | 'alerts' | 'billing' | 'privacy' | 'feedback' | 'team'
  locale: 'en' | 'bn'
  recipient: string
  recipient_user_id?: ID
  subject?: string
  body_text?: string
  status: MessageStatus
  status_reason?: string
  provider?: string
  segments?: number
  attempts: number
  /** Held until (quiet hours, a rate limit, a paused channel). */
  not_before?: Timestamp
  created_at: Timestamp
  updated_at: Timestamp
  sent_at?: Timestamp
  delivered_at?: Timestamp
}

export interface MessageQuery extends PageParams {
  channel?: NotifyChannel
  status?: MessageStatus
  template?: string
}

// ── feedback ─────────────────────────────────────────────────────────────────────────────────────

export type FeedbackKind = 'bug' | 'idea' | 'question' | 'praise' | 'other'
export type FeedbackSeverity = 'low' | 'normal' | 'high' | 'blocker'
export type FeedbackApp = 'console' | 'ops' | 'checkout' | 'api'
/** new → triaged → in_progress → fixed → released; resolved, wont_fix and duplicate close a report without a release. */
export type FeedbackStatus = 'new' | 'triaged' | 'in_progress' | 'fixed' | 'released' | 'resolved' | 'wont_fix' | 'duplicate'
/** The owning team queues (product families). */
export type FeedbackTeam = 'platform' | 'keeper' | 'erp' | 'edu' | 'live' | 'xr'

/** One failed call (`api`) or uncaught script error (`script`) the app saw before the report (codes and ids only). */
export interface ClientError {
  at?: Timestamp
  kind: 'api' | 'script'
  status?: number
  code?: string
  request_id?: string
  method?: string
  /** A path only: the server drops a query string or a host. */
  route?: string
  message?: string
}

export interface FeedbackInput {
  /** 1-5000 characters. */
  text: string
  kind?: FeedbackKind
  severity?: FeedbackSeverity
  app: FeedbackApp
  /** The page's URL or path (≤ 500). */
  page_url?: string
  /** Build id / version (≤ 64). */
  app_version?: string
  locale?: string
  /** The last few errors the app saw (createErrorTrail().recent()); the server keeps 10, scrubbed. */
  context?: { recent_errors?: ClientError[] }
}

/** The latest in-app update on a report, in the tester's language. */
export interface FeedbackUpdate {
  code: 'received' | 'in_progress' | 'fixed' | 'released' | 'resolved' | 'wont_fix' | 'duplicate'
  message: string
  at: Timestamp
  unread: boolean
}

export interface FeedbackCreated {
  id: ID
  status: FeedbackStatus
  created_at: Timestamp
  /** Where to PUT the screenshot. */
  screenshot_upload: string
  /** The automatic triage's acknowledgement (absent while automatic triage is switched off). */
  ack?: FeedbackUpdate
  kind?: FeedbackKind
  severity?: FeedbackSeverity
  area?: string
  team?: FeedbackTeam | ''
}

export interface FeedbackItem {
  id: ID
  tenant_id?: ID
  user_id: ID
  user_name: string
  user_email: string
  kind: FeedbackKind
  severity: FeedbackSeverity
  text: string
  page_url: string
  app: FeedbackApp
  app_version: string
  locale: string
  status: FeedbackStatus
  bug_ref: string
  triage_note: string
  triaged_at?: Timestamp
  has_screenshot: boolean
  created_at: Timestamp
  updated_at: Timestamp
  /** The module or page it concerns ('sales', 'stock', 'general' …) and the team that owns it (with their names). */
  area?: string
  area_label?: string
  team?: FeedbackTeam
  team_label?: string
  fixed_at?: Timestamp
  released_at?: Timestamp
  released_in?: string
  update?: FeedbackUpdate
}

/** How many of these reports have an update the person has not opened yet. */
export function unreadFeedback(items: Pick<FeedbackItem, 'update'>[]): number {
  return items.filter((f) => f.update?.unread).length
}

/**
 * The app's recent errors, for feedback reports: a small ring of failed API calls (5xx, network failures, and 4xx
 * other than 401, 403, 404 and 409, which are answers rather than faults) and uncaught script errors. Keeps codes,
 * request ids and paths only — never a query string, a body or a header.
 *
 *   const trail = createErrorTrail()
 *   createClient({ fetch: trail.fetch(globalThis.fetch.bind(globalThis)) }); trail.listen(window)
 *   notify.sendFeedback(c, { …, context: { recent_errors: trail.recent() } })
 */
export function createErrorTrail(size = 10, now: () => Date = () => new Date()) {
  const ring: ClientError[] = []
  const push = (e: ClientError) => {
    ring.push({ ...e, at: now().toISOString() })
    if (ring.length > size) ring.splice(0, ring.length - size)
  }
  const pathOf = (input: RequestInfo | URL): string => {
    const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    try {
      return new URL(raw, 'http://x').pathname.slice(0, 200)
    } catch {
      return ''
    }
  }
  const answers = new Set([401, 403, 404, 409])
  return {
    record: push,
    /** Oldest first. */
    recent: (): ClientError[] => ring.map((e) => ({ ...e })),
    clear: () => {
      ring.length = 0
    },
    /** Wraps a fetch so failed calls are recorded (the response is returned untouched). */
    fetch:
      (inner: typeof fetch): typeof fetch =>
      async (input, init) => {
        const method = (init?.method ?? (typeof input === 'object' && 'method' in input ? input.method : 'GET')).toUpperCase()
        try {
          const res = await inner(input, init)
          if (res.status >= 500 || (res.status >= 400 && !answers.has(res.status))) {
            let code: string | undefined
            try {
              const body = (await res.clone().json()) as { code?: unknown }
              if (typeof body?.code === 'string') code = body.code.slice(0, 64)
            } catch {
              // not a problem document
            }
            push({ kind: 'api', status: res.status, code, request_id: res.headers.get('X-Request-ID') ?? undefined, method, route: pathOf(input) })
          }
          return res
        } catch (err) {
          if (!(err instanceof DOMException && err.name === 'AbortError')) push({ kind: 'api', method, route: pathOf(input), message: 'network error' })
          throw err
        }
      },
    /** Records uncaught script errors and rejections of the window (returns a function that stops listening). */
    listen: (target: Pick<Window, 'addEventListener' | 'removeEventListener'>) => {
      const onError = (e: Event) => push({ kind: 'script', message: String((e as ErrorEvent).message ?? 'error').slice(0, 200) })
      const onRejection = (e: Event) => {
        const r = (e as PromiseRejectionEvent).reason
        push({ kind: 'script', message: String(r instanceof Error ? r.message : r).slice(0, 200) })
      }
      target.addEventListener('error', onError)
      target.addEventListener('unhandledrejection', onRejection)
      return () => {
        target.removeEventListener('error', onError)
        target.removeEventListener('unhandledrejection', onRejection)
      }
    },
  }
}

export type ErrorTrail = ReturnType<typeof createErrorTrail>

/** Image types the server accepts (checked by content, not by name). */
export const SCREENSHOT_TYPES = ['image/png', 'image/jpeg', 'image/webp'] as const
/** Default size limit (the server setting feedback.max_screenshot_kb). */
export const MAX_SCREENSHOT_BYTES = 2048 * 1024

/**
 * The context a feedback button sends with a report: the current path (query and hash dropped, so tokens in links
 * never leave), the app's version and the page language. Pure: pass `location` and `navigator`-like values.
 */
export function captureFeedbackContext(
  app: FeedbackApp,
  loc: { origin: string; pathname: string },
  version = '',
  locale = '',
): Pick<FeedbackInput, 'app' | 'page_url' | 'app_version' | 'locale'> {
  return { app, page_url: (loc.origin + loc.pathname).slice(0, 500), app_version: version.slice(0, 64), locale: locale.slice(0, 16) }
}

/** Client-side check before uploading (the server checks again): null when acceptable, else a reason. */
export function screenshotProblem(file: { type: string; size: number }, maxBytes = MAX_SCREENSHOT_BYTES): string | null {
  if (!(SCREENSHOT_TYPES as readonly string[]).includes(file.type)) return 'unsupported_type'
  if (file.size <= 0) return 'empty'
  if (file.size > maxBytes) return 'too_large'
  return null
}

// ── API ──────────────────────────────────────────────────────────────────────────────────────────

export const notify = {
  getPreferences: (c: OwletlyClient, o?: Opts) => c.get<NotificationPreferences>(`${API}/preferences`, o),
  updatePreferences: (c: OwletlyClient, patch: PreferencesPatch, o?: Opts) =>
    c.put<NotificationPreferences>(`${API}/preferences`, patch, o),
  /** Texts a code to `phone` (any local spelling of a Bangladeshi mobile, or +<country><number>). */
  startPhoneVerification: (c: OwletlyClient, phone: string, locale?: 'en' | 'bn', o?: Opts) =>
    c.post<PhoneVerificationStarted>(`${API}/preferences/phone`, locale ? { phone, locale } : { phone }, o),
  verifyPhone: (c: OwletlyClient, code: string, o?: Opts) =>
    c.post<NotificationPreferences>(`${API}/preferences/phone/verify`, { code }, o),
  removePhone: (c: OwletlyClient, o?: Opts) => c.delete<NotificationPreferences>(`${API}/preferences/phone`, o),

  /** The workspace's delivery log, newest first (owners and admins). */
  listMessages: (c: OwletlyClient, q: MessageQuery = {}, o?: Opts) => c.get<Page<NotifyMessage>>(`${API}/messages`, { ...o, query: q }),

  /** Sends a report (idempotent per call: retries never create a second report). */
  sendFeedback: (c: OwletlyClient, input: FeedbackInput, o?: Opts) =>
    c.post<FeedbackCreated>(`${API}/feedback`, input, { idempotencyKey: true, ...o }),
  /** Attaches the screenshot to the caller's own report (raw image body). */
  attachScreenshot: (c: OwletlyClient, id: ID, image: Blob, o?: Opts) =>
    c.put<void>(`${API}/feedback/${enc(id)}/screenshot`, image, { ...o, headers: { ...o?.headers, 'Content-Type': image.type || 'application/octet-stream' } }),
  /** The caller's own reports with their status and latest update. */
  myFeedback: (c: OwletlyClient, q: PageParams = {}, o?: Opts) => c.get<Page<FeedbackItem>>(`${API}/feedback`, { ...o, query: q }),
  /** Marks the updates on the caller's reports as read; answers how many there were. */
  markFeedbackSeen: (c: OwletlyClient, o?: Opts) => c.post<{ seen: number }>(`${API}/feedback/seen`, undefined, o),
  /** Path of a report's screenshot (fetch it with the bearer token and show it as a blob URL). */
  screenshotPath: (id: ID) => `${API}/feedback/${enc(id)}/screenshot`,
}

export const notifyKeys = {
  all: ['notify'] as const,
  preferences: () => ['notify', 'preferences'] as const,
  messages: (q: MessageQuery = {}) => ['notify', 'messages', q.channel ?? '', q.status ?? '', q.template ?? '', q.cursor ?? ''] as const,
  myFeedback: () => ['notify', 'feedback', 'mine'] as const,
}

// ── ops (manifest actions; the ops console's generic action runner calls them) ─────────────────────

/**
 * Ops-side keys of the notify actions (POST /ops/v1/modules/notify/actions/{key}, platform admins with two-step
 * login). Dangerous ones need `confirm: true`. Feedback triage: `notify.feedback_list`, `notify.feedback_triage`
 * ({feedback_id, status, assignee, bug_ref: "BUG-NNNN", note, notify_submitter}); the triage board (D-1127):
 * `feedbackClusters` (FeedbackClusterQuery → {data: FeedbackCluster[], open_by_team}), `feedbackCluster`
 * ({cluster_id} → {cluster, reports: FeedbackClusterReport[]}), `feedbackClusterUpdate` (FeedbackClusterUpdate),
 * `feedbackClusterMerge` ({into_cluster_id, from_cluster_id}), `feedbackMove` ({feedback_id, cluster_id?}),
 * `feedbackRetriage` ({limit?, dry_run?}).
 */
export const NOTIFY_ACTIONS = {
  status: 'notify.status',
  sendTest: 'notify.send_test',
  mailDnsCheck: 'notify.mail_dns_check',
  suppressionAdd: 'notify.suppression_add',
  suppressionRemove: 'notify.suppression_remove',
  suppressionList: 'notify.suppression_list',
  retryFailed: 'notify.retry_failed',
  purgeMessages: 'notify.purge_messages',
  feedbackList: 'notify.feedback_list',
  feedbackTriage: 'notify.feedback_triage',
  feedbackClusters: 'notify.feedback_clusters',
  feedbackCluster: 'notify.feedback_cluster',
  feedbackClusterUpdate: 'notify.feedback_cluster_update',
  feedbackClusterMerge: 'notify.feedback_cluster_merge',
  feedbackMove: 'notify.feedback_move',
  feedbackRetriage: 'notify.feedback_retriage',
} as const

/** Why a cluster is as severe as it is (explicit rules; `human`: a person set it). */
export type SeverityReason = 'security' | 'data_loss' | 'money' | 'blocked' | 'reported_blocker' | 'widespread' | 'human'

/** A group of similar reports on ops' triage board (platform data: it spans workspaces). */
export interface FeedbackCluster {
  id: ID
  title: string
  area: string
  area_label: string
  kind: FeedbackKind
  severity: FeedbackSeverity
  severity_reasons: SeverityReason[]
  team: FeedbackTeam
  team_label: string
  status: FeedbackStatus
  reports: number
  reporters: number
  workspaces: number
  duplicates: number
  assignee: string
  bug_ref: string
  note: string
  released_in: string
  overridden_by?: string
  overridden_at?: Timestamp
  escalated_severity?: '' | 'high' | 'blocker'
  escalated_at?: Timestamp
  digested_at?: Timestamp
  first_seen: Timestamp
  last_seen: Timestamp
  created_at: Timestamp
  updated_at: Timestamp
}

export interface FeedbackClusterQuery {
  /** Default: new, triaged, in_progress, fixed. */
  status?: FeedbackStatus[]
  team?: FeedbackTeam
  area?: string
  severity?: FeedbackSeverity
  limit?: number
}

/** A report inside a cluster as the board shows it (text shortened; no address, no user agent). */
export interface FeedbackClusterReport {
  id: ID
  tenant_id?: ID
  created_at: Timestamp
  kind: FeedbackKind
  severity: FeedbackSeverity
  reported_kind: string
  reported_severity: string
  severity_reasons: SeverityReason[]
  status: FeedbackStatus
  app: FeedbackApp
  app_version: string
  page: string
  text: string
  has_screenshot: boolean
  similarity: number
  duplicate_of?: ID | null
  triage_source: 'pending' | 'auto' | 'human'
  recent_errors: number
  area: string
  team: FeedbackTeam
}

/** A person's change of a cluster (omitted = unchanged). Area, kind, severity, team and title pin the cluster. */
export interface FeedbackClusterUpdate {
  cluster_id: ID
  title?: string
  area?: string
  kind?: FeedbackKind
  severity?: FeedbackSeverity
  team?: FeedbackTeam
  status?: FeedbackStatus
  assignee?: string
  bug_ref?: string
  note?: string
  released_in?: string
  /** Also email the testers for resolved, wont_fix and duplicate (fixed and released always are). */
  notify_testers?: boolean
}
