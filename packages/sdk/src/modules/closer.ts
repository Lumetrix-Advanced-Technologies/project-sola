/**
 * closer — AI sales agent + omnichannel inbox (/v1/closer/…, owletly closer).
 * Server: services/core/internal/modules/closer; docs: kb/architecture/modules/closer.md.
 *
 * Permissions: reads need `closer.read` (every role incl. viewer); replying, assigning, autopilot, closing,
 * quick replies and the sandbox need `closer.conversation.manage`; broadcasts `closer.broadcast.manage`;
 * channel accounts `closer.settings.manage` (sales holds closer.*; admin/owner everything).
 * Money is `<name>_minor` (integer paisa) + `currency`. Phones are E.164 (`+8801…`).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, List, Page, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── enums ────────────────────────────────────────────────────────────────────────────────────

export type CloserChannel = 'messenger' | 'instagram' | 'whatsapp'
export type ConversationStatus = 'open' | 'pending' | 'closed'
export type ConversationStage =
  | 'browsing'
  | 'quoting'
  | 'collecting_details'
  | 'awaiting_confirmation'
  | 'checkout_sent'
  | 'ordered'
  | 'support'
  | 'handoff'
export type ConversationSource = 'organic' | 'ad' | 'live_reply' | 'comment' | 'broadcast'
export type ConversationOutcome = 'ordered' | 'abandoned' | 'resolved' | 'handed_off'
export type HandoffReason = 'low_confidence' | 'customer_request' | 'complaint' | 'policy' | 'manual'
export type MessageDirection = 'in' | 'out'
export type MessageSender = 'customer' | 'ai' | 'human' | 'system'
export type MessageType =
  | 'text'
  | 'image'
  | 'audio'
  | 'video'
  | 'file'
  | 'sticker'
  | 'location'
  | 'buttons'
  | 'template'
  | 'link'
  | 'comment'
  | 'system'
export type MessageStatus = 'received' | 'queued' | 'sent' | 'delivered' | 'read' | 'failed'
export type ReplyLanguage = 'bn' | 'en' | 'banglish'
/** Closed intent set (ai.md §3.2). */
export type Intent =
  | 'greeting'
  | 'product_inquiry'
  | 'price_inquiry'
  | 'availability'
  | 'order_intent'
  | 'provide_phone'
  | 'provide_address'
  | 'confirm_order'
  | 'cancel_order'
  | 'order_status'
  | 'complaint'
  | 'human_handoff'
  | 'smalltalk'
  | 'unknown'
/** Message flags set by the agent (inbound and outbound). */
export type MessageFlag =
  | 'stt_unavailable'
  | 'transcribed'
  | 'image_unmatched'
  | 'guardrail_fallback'
  | 'brain_fallback'
  | 'rate_limited'
  | 'autopilot_off'
  | 'outside_business_hours'
  | 'reprocessed'
  | 'erased'
  /** The reply that opened a customer conversation charged as an AI chat (an AI model wrote it; 2026-12-12). */
  | 'ai_chat'
  /** The reply that opened a customer conversation charged as an auto-reply (rules and templates, no AI model). */
  | 'auto_reply'
  /** The AI model's reply that upgraded an auto-reply conversation to an AI chat (charged the difference). */
  | 'ai_chat_upgrade'
  /** The holding reply sent at a zero balance (enforce) instead of the agent's. */
  | 'tokens_exhausted'
  | (string & {})
export type BroadcastStatus = 'draft' | 'scheduled' | 'sending' | 'sent' | 'cancelled' | 'failed'
export type AudienceKind = 'past_buyers' | 'contacts' | 'conversations' | 'segment'
export type RecipientStatus = 'pending' | 'sent' | 'failed' | 'skipped'
export type ChannelAccountStatus = 'connected' | 'disconnected' | 'needs_attention'

/** Quick-reply payloads the agent offers (send them back as `payload` from the sandbox). */
export const CloserPayloads = {
  confirmOrder: 'CONFIRM_ORDER',
  changeOrder: 'CHANGE_ORDER',
  confirmCancel: 'CONFIRM_CANCEL',
  keepOrder: 'KEEP_ORDER',
} as const

// ── conversations and messages ───────────────────────────────────────────────────────────────

export interface Address {
  line1: string
  area?: string
  upazila?: string
  district?: string
  division?: string
  post_code?: string
  country?: string
}

export interface CartLine {
  product_id: ID
  variant_id?: ID | null
  sku: string
  code?: string
  name: string
  qty: number
  qty_given?: boolean
  size?: string
  color?: string
  sizes?: string[]
  colors?: string[]
  unit_price_minor?: number
  currency?: string
  rule?: string
}

export interface Candidate {
  product_id: ID
  sku: string
  code?: string
  name: string
  price_minor: number
  currency: string
}

/** The agent's working memory (read-only for clients; the agent moves it). */
export interface ConversationContext {
  cart?: CartLine[]
  candidates?: Candidate[]
  focus_product_id?: ID
  name?: string
  phone?: string
  address?: Address | null
  last_intent?: Intent | ''
  /** What the agent asked last: size | color | quantity | name | phone | address | confirmation | cancel_confirmation. */
  awaiting?: string
  ai_turns: number
  low_confidence_streak?: number
  unknown_streak?: number
  negative_streak?: number
  image_streak?: number
  guardrail_rejections?: number
  pending_cancel_order_id?: ID
  checkout_url?: string
  checkout_sent_at?: Timestamp
  order_id?: ID
  order_number?: string
}

/** Ad attribution of the first inbound (Messenger ad referral, WhatsApp click-to-WhatsApp). */
export interface AdReferral {
  source?: string
  type?: string
  ad_id?: string
  campaign_id?: string
  ref?: string
  headline?: string
  source_url?: string
  ctwa_clid?: string
  post_id?: string
  at?: Timestamp
  [k: string]: unknown
}

export interface MessagePreview {
  direction: MessageDirection
  sender: MessageSender
  type: MessageType
  body: string
  created_at: Timestamp
}

export interface Conversation {
  id: ID
  contact_id: ID | null
  channel: CloserChannel
  account_id: string
  external_thread_id: string
  sandbox: boolean
  customer_name: string
  status: ConversationStatus
  assignee_user_id: ID | null
  autopilot: boolean
  stage: ConversationStage
  context: ConversationContext
  ad_referral: AdReferral | null
  source: ConversationSource
  language: ReplyLanguage | ''
  handoff_reason: HandoffReason | null
  handed_off_at: Timestamp | null
  outcome: ConversationOutcome | null
  order_id: ID | null
  last_message_at: Timestamp | null
  last_inbound_at: Timestamp | null
  last_outbound_at: Timestamp | null
  unread_count: number
  closed_at: Timestamp | null
  version: number
  created_at: Timestamp
  updated_at: Timestamp
  /** Inbox list only. */
  last_message?: MessagePreview
  /** Meta 24-hour customer-service window (WhatsApp outside it: templates only). */
  window_open: boolean
  /**
   * What the thread's latest metered customer conversation is billed as (2026-12-12): `auto_reply` (rules and templates,
   * no AI model, 3 tokens) or `ai_chat` (an AI model replied, 15 tokens); absent when none was metered. Set on the inbox list
   * and the conversation read. Label: "Auto-reply" / "AI chat".
   */
  billed_type?: 'auto_reply' | 'ai_chat'
}

export interface Attachment {
  type: string
  url?: string
  id?: string
  mime_type?: string
  caption?: string
}

export interface QuickReplyButton {
  title: string
  payload: string
}

export interface Message {
  id: ID
  conversation_id: ID
  channel: CloserChannel
  direction: MessageDirection
  sender: MessageSender
  sender_user_id: ID | null
  type: MessageType
  body: string
  attachments: Attachment[]
  /** quick_replies, template {name, language, params}, tag, comment_id, payload (postbacks). */
  payload: Record<string, unknown> | null
  intent: Intent | null
  confidence: number | null
  entities: Record<string, unknown> | null
  language: string | null
  provider: string | null
  provider_message_id: string | null
  status: MessageStatus
  error: string | null
  reply_to_message_id: ID | null
  flags: MessageFlag[]
  created_at: Timestamp
  updated_at: Timestamp
}

// A type literal (not an interface) so it is assignable to the client's Query index signature.
export type ConversationListParams = {
  limit?: number
  cursor?: string | null
  status?: ConversationStatus
  stage?: ConversationStage
  channel?: CloserChannel
  /** `me`, `none` or a user id. */
  assignee?: 'me' | 'none' | ID
  unread?: boolean
  contact_id?: ID
  /** Name, thread id or message text. */
  q?: string
  /** true: only "Try the agent" conversations (excluded by default). */
  sandbox?: boolean
}

export type CursorParams = {
  limit?: number
  cursor?: string | null
}

export interface SendMessageInput {
  text?: string
  quick_reply_id?: ID
  buttons?: QuickReplyButton[]
  /** https URLs only. */
  attachments?: Attachment[]
  /** Approved WhatsApp template (required outside the 24-hour window). */
  template_name?: string
  template_language?: string
  template_params?: string[]
  /** By default a human reply turns the AI off for this conversation. */
  keep_autopilot?: boolean
  idempotency_key?: string
}

export interface AgentState {
  autopilot_paused: boolean
  paused_reason: string
  paused_by: string
  paused_at: Timestamp | null
  brain_degraded: boolean
  brain_degraded_at: Timestamp | null
}

export interface ChannelAccount {
  id: ID
  channel: CloserChannel
  /** Page id / Instagram account id / WhatsApp phone number id. */
  account_id: string
  name: string
  status: ChannelAccountStatus
  detail: string
  last_webhook_at: Timestamp | null
  connected_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
}

export interface Overview {
  /** open, pending, closed, unread, handoff, autopilot_off. */
  counts: Record<string, number>
  agent: AgentState
  channel_accounts: ChannelAccount[]
  integrations_mode: 'simulator' | 'live' | (string & {})
  autopilot_flag: boolean
  /** owletly-brain | core-heuristic */
  brain: string
}

export interface CloserMeta {
  channels: CloserChannel[]
  stages: ConversationStage[]
  statuses: ConversationStatus[]
  intents: Intent[]
  handoff_reasons: HandoffReason[]
  outcomes: ConversationOutcome[]
  audience_kinds: AudienceKind[]
  webhooks: { meta: string; whatsapp: string }
}

// ── quick replies ────────────────────────────────────────────────────────────────────────────

export interface QuickReply {
  id: ID
  /** a-z 0-9 _ - (a leading "/" is stripped). */
  shortcut: string
  title: string
  body: string
  language: ReplyLanguage | ''
  tags: string[]
  usage_count: number
  created_by: string
  created_at: Timestamp
  updated_at: Timestamp
}

export interface QuickReplyInput {
  shortcut?: string
  title?: string
  body?: string
  language?: ReplyLanguage | ''
  tags?: string[]
}

// ── broadcasts ───────────────────────────────────────────────────────────────────────────────

export interface Audience {
  kind: AudienceKind
  /** past_buyers: a stock category (id or name) or a product. */
  category_id?: ID
  category?: string
  product_id?: ID
  /** contacts */
  contact_ids?: ID[]
  /** conversations: everyone who wrote within this many days (default 90). */
  since_days?: number
  /** segment (needs crm segment members; 422 segment_unavailable until crm exposes them). */
  segment_id?: ID
}

export interface Broadcast {
  id: ID
  name: string
  segment_id: ID | null
  audience: Audience
  /** any = each recipient's latest channel. */
  channel: CloserChannel | 'any'
  template_name: string
  template_language: string
  template_params: string[]
  body: string
  scheduled_at: Timestamp | null
  status: BroadcastStatus
  /** recipients, sent, skipped, failed, pending, skip reasons… */
  stats: Record<string, unknown>
  source: 'manual' | 'season_start'
  source_ref: string | null
  created_by: string
  started_at: Timestamp | null
  finished_at: Timestamp | null
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

export interface BroadcastInput {
  name?: string
  audience?: Audience
  segment_id?: ID | null
  channel?: CloserChannel | 'any'
  template_name?: string
  template_language?: string
  template_params?: string[]
  body?: string
  scheduled_at?: Timestamp | null
}

export interface Recipient {
  id: ID
  contact_id: ID
  conversation_id: ID | null
  status: RecipientStatus
  /** no_opt_in · blocked · no_identity · outside_window · contact_not_found · no_template_for_channel · crm_unavailable */
  skip_reason: string | null
  message_id: ID | null
  error: string | null
  sent_at: Timestamp | null
  created_at: Timestamp
}

export interface AudiencePreview {
  count: number
  sample_contact_ids: ID[]
  /** true when the audience hit the 5 000-recipient cap. */
  capped: boolean
}

// ── channel accounts ─────────────────────────────────────────────────────────────────────────

export interface ConnectAccountInput {
  channel: CloserChannel
  account_id: string
  name?: string
}

// ── sandbox ("Try the agent") ────────────────────────────────────────────────────────────────

export interface SandboxInput {
  channel: CloserChannel
  /** Any stable id for the simulated customer (1–64 chars). */
  external_user_id: string
  name?: string
  text: string
  /** Quick-reply payload (e.g. CloserPayloads.confirmOrder). */
  payload?: string
  /** Simulate an ad click (Messenger ad referral / WhatsApp CTWA). */
  referral?: { ad_id?: string; campaign_id?: string; source?: string; ref?: string; headline?: string }
  attachments?: { type: 'image' | 'audio' | 'video' | 'file' | 'sticker'; url?: string }[]
}

export interface Understanding {
  language: string
  intent: Intent
  confidence: number
  entities: {
    product_codes: string[]
    phone?: string
    address?: string
    district?: string
    size?: string
    color?: string
    quantity?: number | null
    [k: string]: unknown
  }
  sentiment?: { label: string; score: number }
  provider?: string
  [k: string]: unknown
}

/** One agent turn: the stored inbound (with understanding), the replies sent, and what changed. */
export interface TurnResult {
  conversation: Conversation
  inbound: Message
  replies: Message[]
  understanding?: Understanding
  /** autopilot_off · autopilot_paused · autopilot_flag_off · rate_limited · already_answered · duplicate · preempted · … */
  skipped?: string
  handoff_reason?: HandoffReason
  order_id?: ID
  checkout_url?: string
}

// ── client ───────────────────────────────────────────────────────────────────────────────────

const base = '/v1/closer'
const conv = (id: ID) => `${base}/conversations/${enc(id)}`

export const closer = {
  meta: (c: OwletlyClient, opts?: Opts) => c.get<CloserMeta>(`${base}/meta`, opts),
  overview: (c: OwletlyClient, opts?: Opts) => c.get<Overview>(`${base}/overview`, opts),

  // ── inbox ──
  listConversations: (c: OwletlyClient, params?: ConversationListParams, opts?: Opts) =>
    c.page<Conversation>(`${base}/conversations`, params, opts),
  getConversation: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Conversation>(conv(id), opts),
  /** Newest first; pass next_cursor to load older messages. */
  listMessages: (c: OwletlyClient, id: ID, params?: CursorParams, opts?: Opts) => c.page<Message>(`${conv(id)}/messages`, params, opts),
  /** Human reply. 422 outside_messaging_window (WhatsApp > 24 h without a template); 502 with {message, code} when the provider refused. */
  sendMessage: (c: OwletlyClient, id: ID, input: SendMessageInput, opts?: Opts) =>
    c.post<Message>(`${conv(id)}/messages`, input, { idempotencyKey: true, ...opts }),
  markRead: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Conversation>(`${conv(id)}/read`, undefined, opts),
  assign: (c: OwletlyClient, id: ID, input: { user_id?: ID | null; me?: boolean }, opts?: Opts) =>
    c.post<Conversation>(`${conv(id)}/assign`, input, opts),
  /** Turning autopilot on releases a handed-off conversation back to the agent. */
  setAutopilot: (c: OwletlyClient, id: ID, enabled: boolean, opts?: Opts) =>
    c.post<Conversation>(`${conv(id)}/autopilot`, { enabled }, opts),
  /** Assign to me, stop the AI, stage handoff. */
  takeOver: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Conversation>(`${conv(id)}/takeover`, undefined, opts),
  setStatus: (c: OwletlyClient, id: ID, status: Exclude<ConversationStatus, 'closed'>, opts?: Opts) =>
    c.post<Conversation>(`${conv(id)}/status`, { status }, opts),
  /** Outcome defaults from the stage (ordered / handed_off / resolved). */
  close: (c: OwletlyClient, id: ID, outcome?: ConversationOutcome, opts?: Opts) =>
    c.post<Conversation>(`${conv(id)}/close`, outcome ? { outcome } : undefined, opts),
  reopen: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Conversation>(`${conv(id)}/reopen`, undefined, opts),
  /**
   * A message's photo the browser cannot load from the channel itself (a WhatsApp photo carries a media id only;
   * BUG-1044): its `n`-th attachment (0-based) as an image Blob, fetched by Owletly from the channel. Only WhatsApp
   * media ids and Meta's media CDN are fetched: 404 `media_unavailable` for anything else (not a photo, another host,
   * gone at the channel), 503 `channel_unavailable` while the channel does not answer. Show it with URL.createObjectURL.
   */
  attachmentImage: (c: OwletlyClient, messageId: ID, n: number, opts?: Opts) =>
    c.get<Blob>(`${base}/messages/${enc(messageId)}/attachments/${n}`, {
      ...opts,
      headers: { Accept: 'image/*, application/problem+json', ...opts?.headers },
      responseType: 'blob',
    }),

  // ── quick replies ──
  listQuickReplies: (c: OwletlyClient, q?: string, opts?: Opts) =>
    c.get<List<QuickReply>>(`${base}/quick-replies`, { ...opts, query: q ? { q } : undefined }),
  createQuickReply: (c: OwletlyClient, input: QuickReplyInput, opts?: Opts) =>
    c.post<QuickReply>(`${base}/quick-replies`, input, { idempotencyKey: true, ...opts }),
  updateQuickReply: (c: OwletlyClient, id: ID, input: QuickReplyInput, opts?: Opts) =>
    c.patch<QuickReply>(`${base}/quick-replies/${enc(id)}`, input, opts),
  deleteQuickReply: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${base}/quick-replies/${enc(id)}`, opts),

  // ── broadcasts ──
  listBroadcasts: (c: OwletlyClient, params?: CursorParams & { status?: BroadcastStatus }, opts?: Opts) =>
    c.page<Broadcast>(`${base}/broadcasts`, params, opts),
  getBroadcast: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<Broadcast>(`${base}/broadcasts/${enc(id)}`, opts),
  createBroadcast: (c: OwletlyClient, input: BroadcastInput, opts?: Opts) =>
    c.post<Broadcast>(`${base}/broadcasts`, input, { idempotencyKey: true, ...opts }),
  updateBroadcast: (c: OwletlyClient, id: ID, input: BroadcastInput, opts?: Opts) =>
    c.patch<Broadcast>(`${base}/broadcasts/${enc(id)}`, input, opts),
  previewAudience: (c: OwletlyClient, audience: Audience, opts?: Opts) =>
    c.post<AudiencePreview>(`${base}/broadcasts/audience-preview`, audience, opts),
  /** 202: sending (or scheduled when scheduled_at is in the future). 403 broadcasts_disabled, 409 broadcast_not_sendable. */
  sendBroadcast: (c: OwletlyClient, id: ID, scheduledAt?: Timestamp, opts?: Opts) =>
    c.post<Broadcast>(`${base}/broadcasts/${enc(id)}/send`, scheduledAt ? { scheduled_at: scheduledAt } : undefined, {
      idempotencyKey: true,
      ...opts,
    }),
  /** Drafts and cancelled broadcasts that reached nobody (409 broadcast_not_deletable otherwise). */
  deleteBroadcast: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${base}/broadcasts/${enc(id)}`, opts),
  cancelBroadcast: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<Broadcast>(`${base}/broadcasts/${enc(id)}/cancel`, undefined, opts),
  listRecipients: (c: OwletlyClient, id: ID, params?: CursorParams & { status?: RecipientStatus }, opts?: Opts) =>
    c.page<Recipient>(`${base}/broadcasts/${enc(id)}/recipients`, params, opts),

  // ── channel accounts ──
  listChannelAccounts: (c: OwletlyClient, opts?: Opts) => c.get<List<ChannelAccount>>(`${base}/channel-accounts`, opts),
  /** 409 account_taken when another workspace owns the page / number. */
  connectChannelAccount: (c: OwletlyClient, input: ConnectAccountInput, opts?: Opts) =>
    c.post<ChannelAccount>(`${base}/channel-accounts`, input, { idempotencyKey: true, ...opts }),
  disconnectChannelAccount: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<ChannelAccount>(`${base}/channel-accounts/${enc(id)}`, opts),

  // ── sandbox ("Try the agent") ──
  /** Injects a synthetic inbound exactly like a webhook and returns the agent's reply synchronously. */
  trySandbox: (c: OwletlyClient, input: SandboxInput, opts?: Opts) => c.post<TurnResult>(`${base}/sandbox/messages`, input, opts),
  resetSandbox: (c: OwletlyClient, input: { channel: CloserChannel; external_user_id: string }, opts?: Opts) =>
    c.post<Conversation>(`${base}/sandbox/reset`, input, opts),

  // ── the training-data opt-in (beta D5; terms of service §9.6) ──
  /** Whether the programme is open for the workspace and whether its owner opted in (any member may read it). */
  getTrainingConsent: (c: OwletlyClient, opts?: Opts) => c.get<TrainingConsent>(`${base}/training-consent`, opts),
  /**
   * The owner's opt-in or opt-out (a signed-in OWNER only: 403 `owner_required` otherwise; audited). Opting in while
   * the programme is closed for the workspace is 409 `training_unavailable`; opting out always works.
   */
  setTrainingConsent: (c: OwletlyClient, optedIn: boolean, opts?: Opts) =>
    c.put<TrainingConsent>(`${base}/training-consent`, { opted_in: optedIn }, opts),
}

/**
 * The workspace's training-data opt-in (GET/PUT /v1/closer/training-consent; beta D5). With it, content first created
 * in Owletly itself (sandbox chats, orders taken on Owletly's own pages, listing drafts of products kept in Owletly)
 * may improve Owletly's own models with personal information removed; data from Shopify, Meta, WhatsApp or any other
 * platform never does (D-746).
 */
export interface TrainingConsent {
  /** The programme is open for this workspace (flag closer.training_opt_in); without it nothing is consented. */
  available: boolean
  opted_in: boolean
  /** available && opted_in: new first-party records are consented as they are written. */
  effective: boolean
}

export type CloserApi = typeof closer

/** Query keys, so invalidation stays consistent across apps. */
export const closerKeys = {
  all: ['closer'] as const,
  overview: () => ['closer', 'overview'] as const,
  conversations: (params?: ConversationListParams) => ['closer', 'conversations', params ?? {}] as const,
  conversation: (id: ID) => ['closer', 'conversation', id] as const,
  messages: (id: ID) => ['closer', 'conversation', id, 'messages'] as const,
  attachmentImage: (messageId: ID, n: number) => ['closer', 'message', messageId, 'attachment', n] as const,
  quickReplies: (q?: string) => ['closer', 'quick-replies', q ?? ''] as const,
  broadcasts: (params?: object) => ['closer', 'broadcasts', params ?? {}] as const,
  broadcast: (id: ID) => ['closer', 'broadcast', id] as const,
  recipients: (id: ID) => ['closer', 'broadcast', id, 'recipients'] as const,
  channelAccounts: () => ['closer', 'channel-accounts'] as const,
  trainingConsent: () => ['closer', 'training-consent'] as const,
}

export type { Page }
