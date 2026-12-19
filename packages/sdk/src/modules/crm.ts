/**
 * crm — contacts, channel identities, timelines, pipelines/deals (kanban), activities & tasks, segments
 * (/v1/crm/…, owletly closer). Server: services/core/internal/modules/crm; docs: kb/architecture/modules/crm.md.
 *
 * Permissions: every read needs `crm.read` (all roles incl. viewer); writes need `crm.contact.manage`,
 * `crm.deal.manage`, `crm.activity.manage` or `crm.segment.manage` (sales, admin, owner).
 * Money is `<name>_minor` (integer paisa) + `currency`. Phones are E.164 (`+8801…`); inputs accept any
 * BD format (`01712345678`, `+880 1712-345678`).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { Currency, ID, List, OrderStatus, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── shared enums ─────────────────────────────────────────────────────────────────────────────

export type ContactKind = 'person' | 'company'
export type Lifecycle = 'lead' | 'customer' | 'vendor' | 'blocked'
export type ContactLocale = 'bn' | 'en' | 'banglish'
export type Channel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual'
export type DealStatus = 'open' | 'won' | 'lost'
export type ActivityType = 'call' | 'note' | 'task' | 'meeting' | 'message'
/** `open` (default) · `overdue` · `today` (due by end of today in the workspace's zone, incl. overdue) · `upcoming` · `done` · `all`. */
export type TaskScope = 'open' | 'overdue' | 'today' | 'upcoming' | 'done' | 'all'

// ── contacts ─────────────────────────────────────────────────────────────────────────────────

/** contracts.Address plus a label and the default flag (exactly one default per contact). */
export interface ContactAddress {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  /** ISO 3166-1 alpha-2; BD when omitted. */
  country?: string
  label?: string
  is_default: boolean
}

/** Derived from order history (sales.order.* + imported history); never edited by users. */
export interface ContactStats {
  /** Orders that left draft (incl. cancelled). */
  orders_count: number
  delivered_count: number
  refused_count: number
  returned_count: number
  cancelled_count: number
  /** Σ delivered order totals in `currency`. */
  ltv_minor: number
  currency: Currency
  last_order_at: Timestamp | null
  /** delivered / (delivered + refused + returned) in basis points (10000 = 100 %); null without outcomes. */
  delivery_rate_bp: number | null
}

/** Latest owletly shield assessment seen for the contact (0–100, higher = riskier). */
export interface ContactRisk {
  score: number
  decision: string
  assessed_at: Timestamp
}

/** What a channel told us about a person. */
export interface ChannelProfile {
  name?: string
  avatar_url?: string
  locale?: string
  phone?: string
  email?: string
  account_id?: string
}

export interface ChannelIdentity {
  id: ID
  contact_id: ID
  channel: Channel
  /** PSID / IGSID / wa_id … */
  external_id: string
  /** Page / IG account / WA number the identity belongs to. */
  account_id: string
  profile: ChannelProfile
  last_seen_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface Contact {
  id: ID
  kind: ContactKind
  name: string
  /** E.164 or "" (chat-only contacts). */
  phone: string
  email: string
  addresses: ContactAddress[]
  /** District of the default address. */
  district: string
  /** Normalised: lower-case, spaces → "-". `risk:high` is set from owletly shield assessments. */
  tags: string[]
  lifecycle: Lifecycle
  source_channel: Channel | ''
  locale: ContactLocale | ''
  marketing_opt_in: boolean
  opted_in_at: Timestamp | null
  owner_user_id: ID | null
  notes: string
  avatar_url: string
  stats: ContactStats
  risk: ContactRisk | null
  /** Detail endpoints only. */
  identities?: ChannelIdentity[]
  first_seen_at: Timestamp
  /** Set on merged duplicates (tombstones): the surviving contact. */
  merged_into_id: ID | null
  archived_at: Timestamp | null
  /** Set after a data-subject erasure (PII removed). */
  anonymized_at: Timestamp | null
  /** Optimistic-locking version (send back as `version` in PATCH to detect concurrent edits). */
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

/** Compact contact row (segment previews). */
export interface ContactBrief {
  id: ID
  name: string
  phone: string
  district: string
  tags: string[]
  lifecycle: Lifecycle
  marketing_opt_in: boolean
  ltv_minor: number
  currency: Currency
}

/** An address as sent by clients (`is_default` optional; the server keeps exactly one default). */
export type AddressInput = Omit<ContactAddress, 'is_default'> & { is_default?: boolean }

export interface ContactInput {
  kind?: ContactKind
  /** A contact needs a name or a phone; a company needs a name. */
  name?: string
  phone?: string
  email?: string
  /** The first flagged (else the first) becomes the default. */
  addresses?: AddressInput[]
  tags?: string[]
  lifecycle?: Lifecycle
  /** Defaults to `manual`. */
  source_channel?: Channel
  /** bn | en | banglish (also accepts bn-BD, en_GB …). */
  locale?: string
  marketing_opt_in?: boolean
  owner_user_id?: ID | null
  notes?: string
  avatar_url?: string
}

/** PATCH: absent fields are unchanged; nullable fields accept null to clear. */
export interface ContactPatch {
  kind?: ContactKind
  name?: string
  phone?: string | null
  email?: string | null
  /** Replaces the whole list. */
  addresses?: AddressInput[]
  /** Replaces the whole set (use `tag` for atomic add/remove). */
  tags?: string[]
  lifecycle?: Lifecycle
  source_channel?: Channel | null
  locale?: string | null
  marketing_opt_in?: boolean
  owner_user_id?: ID | null
  notes?: string
  avatar_url?: string | null
  /** 409 version_conflict when it does not match. */
  version?: number
}

/** UpsertByPhone over HTTP (imports, integrations): fills empty fields only, never overwrites. */
export interface UpsertContactInput {
  phone: string
  name?: string
  email?: string
  address?: Omit<ContactAddress, 'is_default' | 'label'>
  source?: Channel
  tags?: string[]
}

export type ContactListParams = {
  limit?: number
  cursor?: string | null
  /** Phone (any format, or ≥ 4 digits of it), else name / email / exact tag. */
  q?: string
  /** Comma-separated; all must match. */
  tags?: string
  lifecycle?: Lifecycle
  kind?: ContactKind
  owner_id?: ID
  channel?: Channel
  include_archived?: boolean
}

export interface TagCount {
  tag: string
  count: number
}

export interface MergeInput {
  primary_id: ID
  duplicate_ids: ID[]
}

export interface MergeResult {
  winner_id: ID
  merged_ids: ID[]
  /** Rows re-pointed per child table (identities, deals, activities, timeline, order facts…). */
  repointed: Record<string, number>
  contact: Contact
}

export interface LinkIdentityInput {
  channel: Channel
  external_id: string
  account_id?: string
  /** Move an identity that belongs to another contact (else 409 identity_linked). */
  move?: boolean
}

/** One entry of GET /contacts/{id}/orders (crm's projection of sales orders + imported history). */
export interface ContactOrder {
  order_id: ID
  number: string
  status: OrderStatus
  total_minor: number
  currency: Currency
  placed_at: Timestamp | null
  delivered_at: Timestamp | null
  source: 'sales' | 'import'
}

/** A contact timeline row: an activity or a system event (order, risk, merge, conversation, deal…). */
export interface TimelineItem {
  kind: 'activity' | 'event'
  id: ID
  at: Timestamp
  /** Activity type, or event kind such as `order.delivered`, `risk.assessed`, `deal.won`, `conversation.started`. */
  type: string
  title: string
  body?: string
  data?: Record<string, unknown>
  deal_id?: ID
  user_id?: ID
  due_at?: Timestamp
  done_at?: Timestamp
}

// ── pipelines, stages, deals ─────────────────────────────────────────────────────────────────

export interface Stage {
  id: ID
  pipeline_id: ID
  name: string
  /** 0–100; weights the pipeline value. */
  probability: number
  position: number
  is_won: boolean
  is_lost: boolean
  created_at: Timestamp
  updated_at: Timestamp
}

export interface Pipeline {
  id: ID
  name: string
  position: number
  /** Resolved from the `default_pipeline` setting. */
  is_default: boolean
  stages: Stage[]
  archived_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface StageInput {
  name: string
  probability?: number
  is_won?: boolean
  is_lost?: boolean
}

export interface PipelineInput {
  name: string
  /** Defaults to New → Qualified → Quoted → Negotiation → Won / Lost. */
  stages?: StageInput[]
}

export interface DealSource {
  /** manual | conversation | ad | campaign | live | referral | import */
  kind?: string
  channel?: Channel
  conversation_id?: string
  ad_id?: string
  campaign_id?: string
}

export interface Deal {
  id: ID
  contact_id: ID
  contact?: { id: ID; name: string; phone: string }
  pipeline_id: ID
  stage_id: ID
  stage_name: string
  probability: number
  title: string
  value_minor: number
  currency: Currency
  /** YYYY-MM-DD (a business date in the workspace's zone; BUG-1043). */
  expected_close: string | null
  owner_user_id: ID | null
  source: DealSource
  source_ref?: string
  status: DealStatus
  lost_reason: string
  notes: string
  stage_entered_at: Timestamp
  last_activity_at: Timestamp | null
  closed_at: Timestamp | null
  /** Open with no stage move or activity for `stale_deal_days`. */
  is_stale: boolean
  archived_at: Timestamp | null
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface DealInput {
  contact_id: ID
  title: string
  value_minor?: number
  currency?: Currency
  /** Defaults to the default pipeline. */
  pipeline_id?: ID
  /** Defaults to the pipeline's first open stage. */
  stage_id?: ID
  expected_close?: string | null
  /** Defaults to the caller. */
  owner_user_id?: ID | null
  source?: DealSource
  notes?: string
}

/** Stage changes go through `moveDeal`. */
export interface DealPatch {
  title?: string
  value_minor?: number
  currency?: Currency
  expected_close?: string | null
  owner_user_id?: ID | null
  contact_id?: ID
  source?: DealSource
  notes?: string
  version?: number
}

export interface MoveDealInput {
  stage_id: ID
  /** Required when entering a lost stage and the `require_lost_reason` setting is on. */
  lost_reason?: string
  version?: number
}

export type DealListParams = {
  limit?: number
  cursor?: string | null
  pipeline_id?: ID
  stage_id?: ID
  contact_id?: ID
  owner_id?: ID
  status?: DealStatus
  q?: string
  include_archived?: boolean
}

export interface BoardColumn {
  stage: Stage
  deals: Deal[]
  count: number
  value_minor: number
  /** Σ value × stage probability / 100. */
  weighted_value_minor: number
  /** More deals than `per_stage` exist in this column. */
  truncated: boolean
}

export interface Board {
  pipeline: Pipeline
  columns: BoardColumn[]
  currency: Currency
}

// ── activities & tasks ───────────────────────────────────────────────────────────────────────

export interface Activity {
  id: ID
  type: ActivityType
  subject: string
  body: string
  due_at: Timestamp | null
  done_at: Timestamp | null
  done: boolean
  /** Open task past `due_at`. */
  overdue: boolean
  contact_id: ID | null
  deal_id: ID | null
  /** Assignee (tasks) or author. */
  user_id: ID | null
  created_by: ID | null
  source_ref?: string
  created_at: Timestamp
  updated_at: Timestamp
}

export interface ActivityInput {
  /** Defaults to `note`. Calls, notes and messages are logged as done. */
  type?: ActivityType
  subject: string
  body?: string
  due_at?: Timestamp | null
  done?: boolean
  /** At least one of contact_id / deal_id; a deal-only activity is attached to the deal's contact too. */
  contact_id?: ID
  deal_id?: ID
  /** Absent → the caller; `null` → unassigned (team queue). */
  user_id?: ID | null
}

export interface ActivityPatch {
  type?: ActivityType
  subject?: string
  body?: string
  due_at?: Timestamp | null
  /** true completes a task, false reopens it. */
  done?: boolean
  user_id?: ID | null
}

export type ActivityListParams = {
  limit?: number
  cursor?: string | null
  contact_id?: ID
  deal_id?: ID
  user_id?: ID
  type?: ActivityType
  open?: boolean
}

export type MyTasksParams = {
  limit?: number
  cursor?: string | null
  scope?: TaskScope
  /** Also show tasks nobody owns (the team queue). */
  include_unassigned?: boolean
}

// ── segments ─────────────────────────────────────────────────────────────────────────────────

/**
 * Every present rule must match (AND); list rules match any element except `tags_all`. Merged, archived
 * and erased contacts never match; blocked contacts only when `lifecycle` lists `blocked`. Dates are
 * calendar days of the workspace's zone (BUG-1043); the `*_days` variants are relative to now.
 */
export interface SegmentRules {
  tags_any?: string[]
  tags_all?: string[]
  tags_none?: string[]
  lifecycle?: Lifecycle[]
  kinds?: ContactKind[]
  districts?: string[]
  source_channels?: Channel[]
  /** YYYY-MM-DD: last order strictly before that day. */
  last_order_before?: string
  /** YYYY-MM-DD: last order on or after that day. */
  last_order_after?: string
  /** Last order more than N days ago (1–3650). */
  last_order_before_days?: number
  /** Last order within the last N days (1–3650). */
  last_order_after_days?: number
  min_ltv_minor?: number
  min_orders?: number
  opt_in_only?: boolean
}

export interface Segment {
  id: ID
  name: string
  description: string
  rules: SegmentRules
  /** Live member count (list with counts, detail, create/update). */
  count?: number
  created_by: ID | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface SegmentInput {
  name: string
  description?: string
  rules: SegmentRules
}

export interface SegmentPatch {
  name?: string
  description?: string
  rules?: SegmentRules
}

export interface SegmentPreview {
  count: number
  /** Up to 10 members. */
  sample: ContactBrief[]
  /** The rules as normalised by the server. */
  rules: SegmentRules
}

// ── summary ──────────────────────────────────────────────────────────────────────────────────

export interface CrmSummary {
  contacts: number
  open_deals: number
  open_tasks: number
  /** Open deals of the default pipeline. */
  pipeline_value_minor: number
  weighted_value_minor: number
  currency: Currency
}

export type PageQuery = { limit?: number; cursor?: string | null }

// ── API ──────────────────────────────────────────────────────────────────────────────────────

export const crm = {
  summary: (c: OwletlyClient, opts?: Opts) => c.get<CrmSummary>('/v1/crm/summary', opts),

  // ── contacts ──
  listContacts: (c: OwletlyClient, params?: ContactListParams, opts?: Opts) => c.page<Contact>('/v1/crm/contacts', params, opts),
  getContact: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Contact>(`/v1/crm/contacts/${enc(id)}`, opts),
  /** 409 `phone_taken` (meta `contact_id`) when another contact has the phone. */
  createContact: (c: OwletlyClient, input: ContactInput, opts?: Opts) => c.post<Contact>('/v1/crm/contacts', input, { idempotencyKey: true, ...opts }),
  upsertContact: (c: OwletlyClient, input: UpsertContactInput, opts?: Opts) => c.post<Contact>('/v1/crm/contacts/upsert', input, { idempotencyKey: true, ...opts }),
  updateContact: (c: OwletlyClient, id: ID, input: ContactPatch, opts?: Opts) => c.patch<Contact>(`/v1/crm/contacts/${enc(id)}`, input, opts),
  /** Soft delete (crm.contact.archived); restore with `restoreContact`. */
  archiveContact: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/crm/contacts/${enc(id)}`, opts),
  restoreContact: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Contact>(`/v1/crm/contacts/${enc(id)}/restore`, undefined, opts),
  /** Atomic add/remove (no lost updates between agents). */
  tagContact: (c: OwletlyClient, id: ID, change: { add?: string[]; remove?: string[] }, opts?: Opts) =>
    c.post<Contact>(`/v1/crm/contacts/${enc(id)}/tags`, change, opts),
  /** Folds duplicates into the primary (identities, deals, activities, timeline, orders move). Irreversible. */
  mergeContacts: (c: OwletlyClient, input: MergeInput, opts?: Opts) => c.post<MergeResult>('/v1/crm/contacts/merge', input, { idempotencyKey: true, ...opts }),
  timeline: (c: OwletlyClient, id: ID, params?: PageQuery, opts?: Opts) => c.page<TimelineItem>(`/v1/crm/contacts/${enc(id)}/timeline`, params, opts),
  contactOrders: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<List<ContactOrder>>(`/v1/crm/contacts/${enc(id)}/orders`, opts),
  tags: (c: OwletlyClient, params?: { limit?: number }, opts?: Opts) => c.get<List<TagCount>>('/v1/crm/tags', { ...opts, query: params }),

  // ── channel identities ──
  listIdentities: (c: OwletlyClient, contactId: ID, opts?: Opts) => c.get<List<ChannelIdentity>>(`/v1/crm/contacts/${enc(contactId)}/identities`, opts),
  linkIdentity: (c: OwletlyClient, contactId: ID, input: LinkIdentityInput, opts?: Opts) =>
    c.post<ChannelIdentity>(`/v1/crm/contacts/${enc(contactId)}/identities`, input, { idempotencyKey: true, ...opts }),
  unlinkIdentity: (c: OwletlyClient, contactId: ID, identityId: ID, opts?: Opts) =>
    c.delete<void>(`/v1/crm/contacts/${enc(contactId)}/identities/${enc(identityId)}`, opts),
  /** Resolve (channel, external id) → identity (contact_id follows merges). 404 when unknown. */
  findIdentity: (c: OwletlyClient, channel: Channel, externalId: string, opts?: Opts) =>
    c.get<ChannelIdentity>('/v1/crm/identities', { ...opts, query: { channel, external_id: externalId } }),

  // ── pipelines & stages ──
  /** Provisions the default pipeline on first use. */
  listPipelines: (c: OwletlyClient, params?: { include_archived?: boolean }, opts?: Opts) =>
    c.get<List<Pipeline>>('/v1/crm/pipelines', { ...opts, query: params }),
  getPipeline: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Pipeline>(`/v1/crm/pipelines/${enc(id)}`, opts),
  createPipeline: (c: OwletlyClient, input: PipelineInput, opts?: Opts) => c.post<Pipeline>('/v1/crm/pipelines', input, { idempotencyKey: true, ...opts }),
  updatePipeline: (c: OwletlyClient, id: ID, input: { name?: string; position?: number }, opts?: Opts) =>
    c.patch<Pipeline>(`/v1/crm/pipelines/${enc(id)}`, input, opts),
  /** 409 `pipeline_has_open_deals` / `last_pipeline`. */
  archivePipeline: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/crm/pipelines/${enc(id)}`, opts),
  /** Kanban: columns with up to `per_stage` deals (default 50, max 200) and totals. */
  board: (c: OwletlyClient, pipelineId: ID, params?: { per_stage?: number }, opts?: Opts) =>
    c.get<Board>(`/v1/crm/pipelines/${enc(pipelineId)}/board`, { ...opts, query: params }),
  addStage: (c: OwletlyClient, pipelineId: ID, input: StageInput & { position?: number }, opts?: Opts) =>
    c.post<Stage>(`/v1/crm/pipelines/${enc(pipelineId)}/stages`, input, { idempotencyKey: true, ...opts }),
  /** Every active stage id of the pipeline, in the new order. */
  reorderStages: (c: OwletlyClient, pipelineId: ID, stageIds: ID[], opts?: Opts) =>
    c.put<Pipeline>(`/v1/crm/pipelines/${enc(pipelineId)}/stages/order`, { stage_ids: stageIds }, opts),
  updateStage: (c: OwletlyClient, id: ID, input: Partial<StageInput>, opts?: Opts) => c.patch<Stage>(`/v1/crm/stages/${enc(id)}`, input, opts),
  /** Deals in the stage move to `move_to` (required when the stage holds deals). */
  deleteStage: (c: OwletlyClient, id: ID, params?: { move_to?: ID }, opts?: Opts) =>
    c.delete<void>(`/v1/crm/stages/${enc(id)}`, { ...opts, query: params }),

  // ── deals ──
  listDeals: (c: OwletlyClient, params?: DealListParams, opts?: Opts) => c.page<Deal>('/v1/crm/deals', params, opts),
  getDeal: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Deal>(`/v1/crm/deals/${enc(id)}`, opts),
  createDeal: (c: OwletlyClient, input: DealInput, opts?: Opts) => c.post<Deal>('/v1/crm/deals', input, { idempotencyKey: true, ...opts }),
  updateDeal: (c: OwletlyClient, id: ID, input: DealPatch, opts?: Opts) => c.patch<Deal>(`/v1/crm/deals/${enc(id)}`, input, opts),
  /** Kanban drag: entering a won/lost stage closes the deal (crm.deal.won / crm.deal.lost); leaving reopens it. */
  moveDeal: (c: OwletlyClient, id: ID, input: MoveDealInput, opts?: Opts) => c.post<Deal>(`/v1/crm/deals/${enc(id)}/move`, input, opts),
  archiveDeal: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/crm/deals/${enc(id)}`, opts),

  // ── activities & tasks ──
  listActivities: (c: OwletlyClient, params?: ActivityListParams, opts?: Opts) => c.page<Activity>('/v1/crm/activities', params, opts),
  getActivity: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Activity>(`/v1/crm/activities/${enc(id)}`, opts),
  createActivity: (c: OwletlyClient, input: ActivityInput, opts?: Opts) => c.post<Activity>('/v1/crm/activities', input, { idempotencyKey: true, ...opts }),
  updateActivity: (c: OwletlyClient, id: ID, input: ActivityPatch, opts?: Opts) => c.patch<Activity>(`/v1/crm/activities/${enc(id)}`, input, opts),
  completeTask: (c: OwletlyClient, id: ID, done = true, opts?: Opts) => c.patch<Activity>(`/v1/crm/activities/${enc(id)}`, { done }, opts),
  deleteActivity: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/crm/activities/${enc(id)}`, opts),
  /** The signed-in user's tasks by due date (403 `user_required` for API keys). */
  myTasks: (c: OwletlyClient, params?: MyTasksParams, opts?: Opts) => c.page<Activity>('/v1/crm/tasks/mine', params, opts),

  // ── segments (flag crm.segments; 403 feature_disabled when off) ──
  /** `counts=false` skips live member counts (faster). */
  listSegments: (c: OwletlyClient, params?: { counts?: boolean }, opts?: Opts) => c.get<List<Segment>>('/v1/crm/segments', { ...opts, query: params }),
  getSegment: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Segment>(`/v1/crm/segments/${enc(id)}`, opts),
  createSegment: (c: OwletlyClient, input: SegmentInput, opts?: Opts) => c.post<Segment>('/v1/crm/segments', input, { idempotencyKey: true, ...opts }),
  updateSegment: (c: OwletlyClient, id: ID, input: SegmentPatch, opts?: Opts) => c.patch<Segment>(`/v1/crm/segments/${enc(id)}`, input, opts),
  deleteSegment: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/crm/segments/${enc(id)}`, opts),
  /** Count + sample for unsaved rules (live builder). Read permission only; nothing is stored. */
  previewSegment: (c: OwletlyClient, rules: SegmentRules, opts?: Opts) => c.post<SegmentPreview>('/v1/crm/segments/preview', { rules }, opts),
  segmentMembers: (c: OwletlyClient, id: ID, params?: PageQuery, opts?: Opts) => c.page<Contact>(`/v1/crm/segments/${enc(id)}/members`, params, opts),
}

export type CrmApi = typeof crm

/** Query keys, so invalidation stays consistent across apps. */
export const crmKeys = {
  all: ['crm'] as const,
  summary: () => ['crm', 'summary'] as const,
  contacts: (params?: ContactListParams) => ['crm', 'contacts', params ?? {}] as const,
  contact: (id: ID) => ['crm', 'contact', id] as const,
  timeline: (id: ID) => ['crm', 'contact', id, 'timeline'] as const,
  contactOrders: (id: ID) => ['crm', 'contact', id, 'orders'] as const,
  identities: (id: ID) => ['crm', 'contact', id, 'identities'] as const,
  tags: () => ['crm', 'tags'] as const,
  pipelines: () => ['crm', 'pipelines'] as const,
  board: (pipelineId: ID) => ['crm', 'board', pipelineId] as const,
  deals: (params?: DealListParams) => ['crm', 'deals', params ?? {}] as const,
  deal: (id: ID) => ['crm', 'deal', id] as const,
  activities: (params?: ActivityListParams) => ['crm', 'activities', params ?? {}] as const,
  myTasks: (params?: MyTasksParams) => ['crm', 'tasks', 'mine', params ?? {}] as const,
  segments: () => ['crm', 'segments'] as const,
  segment: (id: ID) => ['crm', 'segment', id] as const,
  segmentMembers: (id: ID) => ['crm', 'segment', id, 'members'] as const,
}
