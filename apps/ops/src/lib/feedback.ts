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
import type { FeedbackCluster, FeedbackClusterReport, FeedbackClusterUpdate, FeedbackTeam } from '@owletly/sdk/modules/notify'

export type { FeedbackCluster, FeedbackClusterReport, FeedbackClusterUpdate, FeedbackTeam }

export type FeedbackStatus = 'new' | 'triaged' | 'in_progress' | 'fixed' | 'released' | 'resolved' | 'wont_fix' | 'duplicate'
export type FeedbackSeverity = 'low' | 'normal' | 'high' | 'blocker'

export interface FeedbackItem {
  id: string
  tenant_id?: string
  user_id: string
  user_name: string
  user_email: string
  kind: 'bug' | 'idea' | 'question' | 'praise' | 'other' | string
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
  /** The automatic triage (D-1127): what the tester chose, where it went, its cluster. */
  reported_kind?: string
  reported_severity?: string
  area?: string
  area_label?: string
  team?: string
  team_label?: string
  severity_reasons?: string[]
  cluster_id?: string
  duplicate_of?: string
  similarity?: number
  triage_source?: 'pending' | 'auto' | 'human' | string
  released_in?: string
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
  { value: 'fixed', label: 'Fixed', tone: 'ok' },
  { value: 'released', label: 'Released', tone: 'ok' },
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

export const KIND_LABEL: Record<string, string> = { bug: 'Bug', idea: 'Idea', question: 'Question', praise: 'Praise', other: 'Other' }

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

// ── the triage board (D-1127: Owletly sorts every report; people override) ─────────────────────────────────────

/** The board's default: every cluster not closed yet (fixed ones wait for their release). */
export const BOARD_OPEN: FeedbackStatus[] = ['new', 'triaged', 'in_progress', 'fixed']

/** Why a cluster is as severe as it is (the explicit rules of services/core notify triage.go). */
export const REASON_LABEL: Record<string, string> = {
  security: 'Security',
  data_loss: 'Data loss',
  money: 'Money',
  blocked: 'Blocked flow',
  reported_blocker: 'Tester: blocks work',
  widespread: 'Many testers',
  human: 'Set by a person',
}

export interface BoardChoice {
  id: string
  label: string
  team?: string
}

/** notify.feedback_clusters: the open clusters, counts per team, and the area and team choices (one source: core). */
export interface ClusterBoard {
  data: FeedbackCluster[]
  open_by_team: Record<string, number>
  areas: BoardChoice[]
  teams: BoardChoice[]
}

/** notify.feedback_cluster: one cluster and its reports. */
export interface ClusterDetail {
  cluster: FeedbackCluster
  reports: FeedbackClusterReport[]
}

export const boardKeys = {
  all: ['ops', 'desk', 'feedback-board'] as const,
  list: (q: object) => ['ops', 'desk', 'feedback-board', 'list', q] as const,
  cluster: (id: string) => ['ops', 'desk', 'feedback-board', 'cluster', id] as const,
}

/** A cluster's editable fields as the drawer's form holds them. */
export interface ClusterForm {
  title: string
  area: string
  kind: string
  severity: string
  team: string
  status: string
  assignee: string
  bug_ref: string
  note: string
  released_in: string
  notify: boolean
}

export const clusterForm = (c: FeedbackCluster): ClusterForm => ({
  title: c.title,
  area: c.area,
  kind: c.kind,
  severity: c.severity,
  team: c.team,
  status: c.status,
  assignee: c.assignee,
  bug_ref: c.bug_ref,
  note: c.note,
  released_in: c.released_in,
  notify: false,
})

/** "v0.7.1", "2026.12.11-1": what released_in accepts (empty = not said). */
export const isReleaseVersion = (s: string): boolean => /^[A-Za-z0-9._+-]{0,64}$/.test(s.trim())

/** The update body: only what changed (bug reference upper-cased), or null when nothing did. */
export function clusterDiff(c: FeedbackCluster, f: ClusterForm): FeedbackClusterUpdate | null {
  const body: FeedbackClusterUpdate = { cluster_id: c.id }
  if (f.title.trim() && f.title.trim() !== c.title) body.title = f.title.trim()
  if (f.area !== c.area) body.area = f.area
  if (f.kind !== c.kind) body.kind = f.kind as FeedbackClusterUpdate['kind']
  if (f.severity !== c.severity) body.severity = f.severity as FeedbackClusterUpdate['severity']
  if (f.team !== c.team) body.team = f.team as FeedbackTeam
  if (f.status !== c.status) body.status = f.status as FeedbackStatus
  if (f.assignee.trim() !== c.assignee) body.assignee = f.assignee.trim()
  if (f.bug_ref.trim().toUpperCase() !== c.bug_ref) body.bug_ref = f.bug_ref.trim().toUpperCase()
  if (f.note.trim() !== c.note) body.note = f.note.trim()
  if (f.released_in.trim() !== c.released_in) body.released_in = f.released_in.trim()
  if (Object.keys(body).length === 1) return null
  if (f.notify) body.notify_testers = true
  return body
}

/** What saving tells the testers, in a sentence for the operator. */
export function testersHear(c: Pick<FeedbackCluster, 'reports' | 'status'>, next: string, notify: boolean): string | null {
  if (next === c.status) return null
  const n = `${c.reports} ${c.reports === 1 ? 'tester' : 'testers'}`
  if (next === 'fixed' || next === 'released') return `${n} will see it in the app and get an email (unless they turned feedback email off).`
  if (next === 'resolved' || next === 'wont_fix' || next === 'duplicate') return notify ? `${n} will see it in the app and get an email.` : `${n} will see it in the app.`
  if (next === 'in_progress') return `${n} will see that the team is working on it.`
  return null
}

/** A report's text without the screen size the console's dialog appends ("(screen 1440x900)"), for lists. */
export const withoutScreenSize = (text: string): string => text.replace(/\s*\(screen \d{2,5}x\d{2,5}\)\s*$/, '')
