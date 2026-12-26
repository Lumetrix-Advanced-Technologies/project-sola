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
import type { ID, List } from '../types'
import type { Activity, ActivityInput, ActivityPatch, ActivityType, Board, ChannelIdentity, Contact, ContactAddress, ContactInput, ContactKind, ContactOrder, ContactPatch, CrmSummary, Deal, DealInput, DealPatch, DealStatus, Lifecycle, MergeResult, MoveDealInput, Pipeline, PipelineInput, Segment, SegmentInput, SegmentPatch, SegmentPreview, SegmentRules, Stage, StageInput, TagCount, TaskScope, TimelineItem, UpsertContactInput } from '../generated/crm.generated'
export type * from '../generated/crm.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
export type ContactLocale = 'bn' | 'en' | 'banglish'
export type Channel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual'

/** An address as sent by clients (`is_default` optional; the server keeps exactly one default). */
export type AddressInput = Omit<ContactAddress, 'is_default'> & { is_default?: boolean }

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

export interface MergeInput {
  primary_id: ID
  duplicate_ids: ID[]
}

export interface LinkIdentityInput {
  channel: Channel
  external_id: string
  account_id?: string
  /** Move an identity that belongs to another contact (else 409 identity_linked). */
  move?: boolean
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
