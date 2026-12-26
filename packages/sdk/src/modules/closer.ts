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
import type { Audience, AudienceKind, Broadcast, BroadcastInput, BroadcastStatus, ChannelAccount, ConnectAccountInput, Conversation, ConversationStage, ConversationStatus, Intent, Message, Overview, QuickReply, QuickReplyInput, Recipient, SandboxInput, SendMessageInput, TrainingConsent, TurnResult } from '../generated/closer.generated'
export type * from '../generated/closer.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent

// ── enums ────────────────────────────────────────────────────────────────────────────────────

export type CloserChannel = 'messenger' | 'instagram' | 'whatsapp'
export type ConversationOutcome = 'ordered' | 'abandoned' | 'resolved' | 'handed_off'
export type HandoffReason = 'low_confidence' | 'customer_request' | 'complaint' | 'policy' | 'manual'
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
export type ReplyLanguage = 'bn' | 'en' | 'banglish'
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
export type RecipientStatus = 'pending' | 'sent' | 'failed' | 'skipped'

/** Quick-reply payloads the agent offers (send them back as `payload` from the sandbox). */
export const CloserPayloads = {
  confirmOrder: 'CONFIRM_ORDER',
  changeOrder: 'CHANGE_ORDER',
  confirmCancel: 'CONFIRM_CANCEL',
  keepOrder: 'KEEP_ORDER',
} as const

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

export interface AudiencePreview {
  count: number
  sample_contact_ids: ID[]
  /** true when the audience hit the 5 000-recipient cap. */
  capped: boolean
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
