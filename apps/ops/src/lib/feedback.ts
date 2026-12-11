/**
 * The feedback desk (A-19 in-app feedback; founders: "one named person sorting reports daily"): every workspace's
 * reports through ops (services/core ops feedback.go, notify's contracts.FeedbackDesk):
 *
 *   GET   /ops/v1/feedback?status=new,triaged&severity=&tenant_id=&limit=&cursor=   (ops.incident.read)
 *   GET   /ops/v1/feedback/{id}?reason=         audited view of that workspace's report (access reason)
 *   PATCH /ops/v1/feedback/{id}                 {status?, assignee?, bug_ref?, note?, notify_submitter?} (ops.incident.manage)
 *   GET   /ops/v1/feedback/{id}/screenshot?reason=   the image; audited like the report
 *
 * The SDK has no ops feedback calls yet, so they live here on the generic client. The access reason travels as
 * `?reason=` like every other audited ops read (the SDK's pattern, connectReads.ts): an X-Ops-Reason header cannot carry
 * the free text operators type, because fetch refuses header values outside ISO-8859-1 (’, Bangla) before any request
 * leaves (review 2, S3).
 */
import type { OwletlyClient, Page } from '@owletly/sdk'

export type FeedbackStatus = 'new' | 'triaged' | 'in_progress' | 'resolved' | 'wont_fix' | 'duplicate'
export type FeedbackSeverity = 'low' | 'normal' | 'high' | 'blocker'

export interface FeedbackItem {
  id: string
  tenant_id?: string
  user_id: string
  user_name: string
  user_email: string
  kind: 'bug' | 'idea' | 'question' | 'other' | string
  severity: FeedbackSeverity | string
  text: string
  page_url: string
  app: 'console' | 'ops' | 'checkout' | string
  app_version: string
  locale: string
  user_agent: string
  status: FeedbackStatus | string
  assignee: string
  bug_ref: string
  triage_note: string
  triaged_by?: string
  triaged_at?: string
  has_screenshot: boolean
  forwarded_at?: string
  created_at: string
  updated_at: string
}

export interface FeedbackQuery {
  status?: FeedbackStatus[]
  severity?: FeedbackSeverity | ''
  tenant_id?: string
  limit?: number
  cursor?: string
}

export interface FeedbackTriage {
  status?: FeedbackStatus
  assignee?: string
  bug_ref?: string
  note?: string
  notify_submitter?: boolean
}

export const FEEDBACK_STATUSES: Array<{ value: FeedbackStatus; label: string; tone: 'degraded' | 'info' | 'accent' | 'ok' | 'neutral' }> = [
  { value: 'new', label: 'New', tone: 'degraded' },
  { value: 'triaged', label: 'Triaged', tone: 'info' },
  { value: 'in_progress', label: 'In progress', tone: 'accent' },
  { value: 'resolved', label: 'Resolved', tone: 'ok' },
  { value: 'wont_fix', label: 'Won’t fix', tone: 'neutral' },
  { value: 'duplicate', label: 'Duplicate', tone: 'neutral' },
]

export const OPEN_STATUSES: FeedbackStatus[] = ['new', 'triaged', 'in_progress']

export const SEVERITY_LOOK: Record<string, { label: string; tone: 'down' | 'degraded' | 'neutral' | 'info' }> = {
  blocker: { label: 'Blocker', tone: 'down' },
  high: { label: 'High', tone: 'degraded' },
  normal: { label: 'Normal', tone: 'neutral' },
  low: { label: 'Low', tone: 'info' },
}

export const KIND_LABEL: Record<string, string> = { bug: 'Bug', idea: 'Idea', question: 'Question', other: 'Other' }

export function statusLook(s: string) {
  return FEEDBACK_STATUSES.find((x) => x.value === s) ?? { value: s as FeedbackStatus, label: s, tone: 'neutral' as const }
}

/** The access reason as the server reads it (trimmed, at most 200 characters); empty when none was given. */
const reasonOf = (reason: string): string => reason.trim().slice(0, 200)

export const feedbackApi = {
  list: (c: OwletlyClient, q: FeedbackQuery = {}, opts?: { signal?: AbortSignal }) =>
    c.get<Page<FeedbackItem>>('/ops/v1/feedback', {
      signal: opts?.signal,
      query: { status: q.status?.length ? q.status.join(',') : undefined, severity: q.severity || undefined, tenant_id: q.tenant_id, limit: q.limit, cursor: q.cursor },
    }),
  /** An audited view of one workspace's report (the access reason is recorded with it). */
  get: (c: OwletlyClient, id: string, reason: string) => c.get<FeedbackItem>(`/ops/v1/feedback/${encodeURIComponent(id)}`, { query: { reason: reasonOf(reason) || undefined } }),
  triage: (c: OwletlyClient, id: string, body: FeedbackTriage) => c.patch<FeedbackItem>(`/ops/v1/feedback/${encodeURIComponent(id)}`, body),
  /** The screenshot's path, with the access reason as `?reason=` when there is one. */
  screenshotPath: (id: string, reason = '') => {
    const why = reasonOf(reason)
    return `/ops/v1/feedback/${encodeURIComponent(id)}/screenshot${why ? `?reason=${encodeURIComponent(why)}` : ''}`
  },
  /** The screenshot as a blob: URL (fetched with the operator's token and reason; revoke it when done). */
  screenshot: async (c: Pick<OwletlyClient, 'baseUrl'>, token: string, id: string, reason: string, fetchFn: typeof fetch = fetch): Promise<string> => {
    const res = await fetchFn(`${c.baseUrl}${feedbackApi.screenshotPath(id, reason)}`, { headers: { Authorization: `Bearer ${token}` } })
    if (!res.ok) throw new Error(res.status === 404 ? 'This report has no screenshot.' : `The screenshot could not be read (${res.status}).`)
    return URL.createObjectURL(await res.blob())
  },
}

/** "BUG-0042" as kb/logbook/bugs.md numbers them, in any case (saved upper-cased); empty is allowed: no bug filed. */
export function isBugRef(s: string): boolean {
  return s.trim() === '' || /^BUG-\d{4}$/i.test(s.trim())
}

/** The triage body: only what changed, with the bug reference upper-cased. Null when nothing changed. */
export function triageDiff(item: Pick<FeedbackItem, 'status' | 'assignee' | 'bug_ref' | 'triage_note'>, next: { status: string; assignee: string; bug_ref: string; note: string; notify: boolean }): FeedbackTriage | null {
  const body: FeedbackTriage = {}
  if (next.status !== item.status) body.status = next.status as FeedbackStatus
  if (next.assignee.trim() !== item.assignee) body.assignee = next.assignee.trim()
  if (next.bug_ref.trim().toUpperCase() !== item.bug_ref) body.bug_ref = next.bug_ref.trim().toUpperCase()
  if (next.note.trim() !== item.triage_note) body.note = next.note.trim()
  if (Object.keys(body).length === 0) return null
  if (next.notify) body.notify_submitter = true
  return body
}

/** Reports first by what needs attention: blockers, then high, then the oldest new ones. */
export function triageOrder(a: Pick<FeedbackItem, 'severity' | 'status' | 'created_at'>, b: Pick<FeedbackItem, 'severity' | 'status' | 'created_at'>): number {
  const sev = (s: string) => ({ blocker: 0, high: 1, normal: 2, low: 3 })[s] ?? 2
  const st = (s: string) => (s === 'new' ? 0 : OPEN_STATUSES.includes(s as FeedbackStatus) ? 1 : 2)
  return st(a.status) - st(b.status) || sev(a.severity) - sev(b.severity) || a.created_at.localeCompare(b.created_at)
}
