/**
 * developer — owletly as a platform (ADR-0025 §5-§6): scoped API keys, outbound webhooks, the MCP server and the AI
 * listing writer. Server: services/core/internal/modules/connect (open_platform.go, webhook_out*.go, mcp*.go,
 * listing_ai.go) and identity (scopes.go) · docs: kb/architecture/open-platform.md.
 *
 * API-key scopes narrow where a key works: `read` / `write` (the REST API), `webhooks:manage` (the webhook endpoints
 * API), `mcp:read` / `mcp:write` (the MCP server at /mcp). The secret of a key or of a webhook endpoint is returned
 * ONCE (create / rotate): show it, let the owner copy it, never store it in the console. The server never keeps it for
 * an idempotent replay either: repeating a create with the same Idempotency-Key answers 409
 * `idempotent_secret_not_replayable` (the key / endpoint exists; its secret is gone — revoke or rotate it).
 *
 * A key may create keys only within its own power (403 `scope_exceeds_key` / `role_exceeds_key`); such a key records
 * `created_by_key`, inherits its creator and is revoked with it.
 *
 * Webhook deliveries are signed `X-Owletly-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>`
 * (two `v1` values for 24 h after a rotation); receivers dedupe on `X-Owletly-Event-Id`. `verifyWebhookSignature`
 * implements the check for JavaScript receivers (Web Crypto: browsers, Node 20+, Deno, edge workers).
 *
 * Access: webhook reads need `connect.webhook.read`, changes `connect.webhook.manage` (owner, admin); listing drafts
 * `connect.read` / `connect.manage`; keys `identity.api_key.read` / `.manage`.
 */
import type { OwletlyClient, RequestOptions, PageParams } from '../client'
import type { ID, Page, Role, Timestamp } from '../types'
import type { ApiKeyScope, CreateScopedKey, DeliveryStatus, DraftPatch, DraftStatus, EndpointInput, EndpointWithSecret, GenerateDrafts, ListingDraft, ListingJob, ListingJobStatus, McpConfirmation, ScopedApiKey, WebhookDelivery, WebhookEndpoint } from '../generated/developer.generated'
export type * from '../generated/developer.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/connect'

/** Ready-made scope sets for the console's "create key" dialog. */
export const SCOPE_PRESETS: Record<'rest' | 'readonly' | 'zapier' | 'assistant_read' | 'assistant', ApiKeyScope[]> = {
  rest: ['read', 'write'],
  readonly: ['read'],
  /** Zapier / Make / n8n: read and write the REST API and subscribe REST hooks. */
  zapier: ['read', 'write', 'webhooks:manage'],
  /** An AI assistant that only looks. */
  assistant_read: ['mcp:read'],
  /** An AI assistant that may act (every write is audited and follows owletly's rules). */
  assistant: ['mcp:write'],
}

/**
 * The role each preset starts with (NEW-18, D-1080): least privilege, Sales for an assistant that acts, Viewer for one
 * that only looks; Admin (needed to publish listings) only when the owner picks it; never Owner for an assistant.
 */
export const PRESET_DEFAULT_ROLE: Record<keyof typeof SCOPE_PRESETS, Role> = {
  rest: 'sales',
  readonly: 'viewer',
  zapier: 'sales',
  assistant_read: 'viewer',
  assistant: 'sales',
}

/** NEW-18: a key may not hold every scope at once, and an assistant (MCP) key may not have the owner role. */
export function keyPolicyProblem(roles: Role[], scopes: ApiKeyScope[]): 'full_access_key_refused' | 'assistant_key_owner_refused' | null {
  const all: ApiKeyScope[] = ['read', 'write', 'mcp:read', 'mcp:write', 'webhooks:manage']
  const has = (sc: ApiKeyScope) =>
    scopes.includes(sc) || (sc === 'read' && scopes.includes('write')) || (sc === 'mcp:read' && scopes.includes('mcp:write'))
  if (all.every(has)) return 'full_access_key_refused'
  if ((has('mcp:read') || has('mcp:write')) && roles.includes('owner')) return 'assistant_key_owner_refused'
  return null
}

// ── outbound webhooks ───────────────────────────────────────────────────────────────────────

export type WebhookGroup = 'orders' | 'returns' | 'stock' | 'payments' | 'connect' | 'inbox'

export interface WebhookEventType {
  type: string
  group: WebhookGroup
  description: string
  /** The payload fields delivered (ids, statuses, amounts — never names, phones or addresses). */
  fields: string[]
  line_fields?: string[]
}

/** The body owletly POSTs to an endpoint. */
export interface WebhookEnvelope<T = Record<string, unknown>> {
  id: ID
  type: string
  created_at: Timestamp
  api_version: string
  workspace_id: ID
  delivery_id: ID
  data: T
}

// ── MCP ─────────────────────────────────────────────────────────────────────────────────────

export interface McpTool {
  name: string
  title: string
  description: string
  inputSchema: Record<string, unknown>
  annotations: { title: string; readOnlyHint: boolean; destructiveHint: boolean; idempotentHint: boolean; openWorldHint: boolean }
  scope: 'mcp:read' | 'mcp:write'
}

/** The MCP server's OAuth discovery (RFC 9728): what Claude.ai / ChatGPT connectors read first. */
export interface ProtectedResourceMetadata {
  resource: string
  authorization_servers: string[]
  scopes_supported: string[]
  bearer_methods_supported: string[]
  resource_name?: string
}

// ── API ─────────────────────────────────────────────────────────────────────────────────────

const ep = (id: ID) => `${API}/webhook-endpoints/${enc(id)}`
const draft = (id: ID) => `${API}/listing-drafts/${enc(id)}`

export const developer = {
  // keys
  listKeys: (c: OwletlyClient, opts?: Opts) => c.get<Page<ScopedApiKey>>('/v1/identity/api-keys', opts),
  /** The secret is in the answer ONCE. */
  createKey: (c: OwletlyClient, input: CreateScopedKey, opts?: Opts) =>
    c.post<{ api_key: ScopedApiKey; secret: string }>('/v1/identity/api-keys', input, { idempotencyKey: true, ...opts }),
  revokeKey: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`/v1/identity/api-keys/${enc(id)}`, opts),

  // webhooks
  listEventTypes: (c: OwletlyClient, opts?: Opts) =>
    c.get<{ data: WebhookEventType[]; api_version: string; signature: Record<string, string> }>(`${API}/webhook-events`, opts),
  listEndpoints: (c: OwletlyClient, opts?: Opts) => c.get<{ data: WebhookEndpoint[]; enabled: boolean }>(`${API}/webhook-endpoints`, opts),
  /** 201 with the secret (once). 422 unsafe_url, 400 unknown event type, 409 too_many_endpoints. */
  createEndpoint: (c: OwletlyClient, input: EndpointInput & { url: string; event_types: string[] }, opts?: Opts) =>
    c.post<EndpointWithSecret>(`${API}/webhook-endpoints`, input, { idempotencyKey: true, ...opts }),
  getEndpoint: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<WebhookEndpoint>(ep(id), opts),
  /** `enabled: true` re-enables an endpoint disabled after failures (counters reset). */
  updateEndpoint: (c: OwletlyClient, id: ID, patch: EndpointInput, opts?: Opts) => c.patch<WebhookEndpoint>(ep(id), patch, opts),
  deleteEndpoint: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(ep(id), opts),
  /** A new secret (once); the previous one keeps signing for 24 hours. */
  rotateSecret: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<EndpointWithSecret>(`${ep(id)}/rotate-secret`, undefined, opts),
  /** Queues a `connect.webhook_endpoint.tested` delivery. */
  sendTest: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<WebhookDelivery>(`${ep(id)}/test`, undefined, opts),
  listDeliveries: (c: OwletlyClient, id: ID, params?: PageParams & { status?: DeliveryStatus }, opts?: Opts) =>
    c.page<WebhookDelivery>(`${ep(id)}/deliveries`, params, opts),
  getDelivery: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<WebhookDelivery>(`${API}/webhook-deliveries/${enc(id)}`, opts),
  /** A new delivery of the same event (same event id). 409 endpoint_disabled. */
  replayDelivery: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.post<WebhookDelivery>(`${API}/webhook-deliveries/${enc(id)}/replay`, undefined, opts),

  // MCP
  listMcpTools: (c: OwletlyClient, opts?: Opts) =>
    c.get<{
      data: McpTool[]
      protocol_versions: string[]
      /** Absolute MCP URL for assistants (OWLETLY_PUBLIC_API_URL, else http://localhost:<port> in dev). */
      endpoint: string
      /** The path on owletly-core ("/mcp"). */
      endpoint_path?: string
    }>(`${API}/mcp/tools`, opts),
  /** Assistant orders waiting for a person (default `pending`; `all` for the history). Needs sales.read. */
  listMcpConfirmations: (c: OwletlyClient, status: McpConfirmation['status'] | 'all' = 'pending', opts?: Opts) =>
    c.get<{ data: McpConfirmation[] }>(`${API}/mcp/confirmations`, { ...opts, query: { status } }),
  /** Confirms the draft order in the signed-in person's name (409 confirmation_decided, 422 confirmation_failed). */
  approveMcpConfirmation: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.post<McpConfirmation>(`${API}/mcp/confirmations/${enc(id)}/approve`, undefined, opts),
  /** Cancels the draft order. */
  rejectMcpConfirmation: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<McpConfirmation>(`${API}/mcp/confirmations/${enc(id)}/reject`, reason ? { reason } : undefined, opts),
  /** RFC 9728 metadata of the MCP server (public; no token). */
  mcpResourceMetadata: (c: OwletlyClient, opts?: Opts) =>
    c.get<ProtectedResourceMetadata>('/.well-known/oauth-protected-resource/mcp', { ...opts, auth: false }),

  // listing writer
  listDrafts: (c: OwletlyClient, filter?: { product_id?: ID; connection_id?: ID; status?: DraftStatus }, opts?: Opts) =>
    c.get<{ data: ListingDraft[]; enabled: boolean }>(`${API}/listing-drafts`, { ...opts, query: { ...filter } }),
  /**
   * 201 `{ data: drafts }` (one product, deterministic writer) or 202 `{ data: [], job }` (a listing job: poll
   * `getListingJob`). 403 listing_ai_disabled, 404 unknown product, 422 listing_not_supported.
   */
  generateDrafts: (c: OwletlyClient, input: GenerateDrafts, opts?: Opts) =>
    c.post<{ data: ListingDraft[]; job?: ListingJob }>(`${API}/listing-drafts/generate`, input, opts),
  /** The workspace's 20 most recent listing jobs. */
  listListingJobs: (c: OwletlyClient, filter?: { status?: ListingJobStatus }, opts?: Opts) =>
    c.get<{ data: ListingJob[] }>(`${API}/listing-jobs`, { ...opts, query: { ...filter } }),
  /** One job's progress. 404 for another workspace's job. */
  getListingJob: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<ListingJob>(`${API}/listing-jobs/${enc(id)}`, opts),
  getDraft: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<ListingDraft>(draft(id), opts),
  /** Edits go back to review (status draft); 400 over the channel's limits, 409 draft_not_editable. */
  editDraft: (c: OwletlyClient, id: ID, patch: DraftPatch, opts?: Opts) => c.patch<ListingDraft>(draft(id), patch, opts),
  approveDraft: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<ListingDraft>(`${draft(id)}/approve`, undefined, opts),
  rejectDraft: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<ListingDraft>(`${draft(id)}/reject`, undefined, opts),
  /** Publishes through connect's publish path. 409 draft_not_approved. */
  publishDraft: (c: OwletlyClient, id: ID, opts?: Opts) => c.post<ListingDraft>(`${draft(id)}/publish`, undefined, opts),
}

export const developerKeys = {
  all: ['developer'] as const,
  keys: () => ['developer', 'keys'] as const,
  endpoints: () => ['developer', 'webhook-endpoints'] as const,
  deliveries: (endpointId: ID, params?: object) => ['developer', 'webhook-endpoints', endpointId, 'deliveries', params ?? {}] as const,
  drafts: (filter?: object) => ['developer', 'listing-drafts', filter ?? {}] as const,
  listingJobs: (filter?: object) => ['developer', 'listing-jobs', filter ?? {}] as const,
  listingJob: (id: ID) => ['developer', 'listing-jobs', id] as const,
  tools: () => ['developer', 'mcp-tools'] as const,
  confirmations: (status?: string) => ['developer', 'mcp-confirmations', status ?? 'pending'] as const,
}

// ── helpers ─────────────────────────────────────────────────────────────────────────────────

/** Characters left for a draft field on its channel (negative = over the limit). */
export function draftRoom(d: Pick<ListingDraft, 'title' | 'bullets' | 'limits'>): { title: number; bullets: number; bullet: number[] } {
  const len = (s: string) => [...s].length
  return {
    title: d.limits.title - len(d.title),
    bullets: d.limits.bullets - d.bullets.length,
    bullet: d.bullets.map((b) => d.limits.bullet - len(b)),
  }
}

/** A listing job that will not change any more (stop polling). */
export function listingJobFinished(job: Pick<ListingJob, 'status'>): boolean {
  return job.status === 'succeeded' || job.status === 'partial' || job.status === 'failed'
}

/** The MCP connection snippet for Claude Code (`.mcp.json`), with the key read from an environment variable. */
export function mcpConfig(baseUrl: string, envVar = 'OWLETLY_API_KEY'): Record<string, unknown> {
  return {
    mcpServers: {
      owletly: { type: 'http', url: `${baseUrl.replace(/\/+$/, '')}/mcp`, headers: { Authorization: `Bearer \${${envVar}}` } },
    },
  }
}

const hex = (buf: ArrayBuffer) => [...new Uint8Array(buf)].map((b) => b.toString(16).padStart(2, '0')).join('')

/** Constant-time comparison of two hex strings. */
function safeEqual(a: string, b: string): boolean {
  if (a.length !== b.length) return false
  let diff = 0
  for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i)
  return diff === 0
}

/**
 * Verifies an X-Owletly-Signature header against the RAW request body (verify before parsing it). Resolves true when
 * one v1 matches HMAC-SHA256(secret, "<t>.<body>") and t is within `toleranceSeconds` of now.
 */
export async function verifyWebhookSignature(
  secret: string,
  header: string,
  rawBody: string,
  toleranceSeconds = 300,
  nowSeconds = Math.floor(Date.now() / 1000),
): Promise<boolean> {
  let t = ''
  const sigs: string[] = []
  for (const part of header.split(',')) {
    const [k, v] = part.trim().split('=', 2)
    if (k === 't' && v) t = v
    if (k === 'v1' && v) sigs.push(v)
  }
  const ts = Number(t)
  if (!t || !Number.isFinite(ts) || sigs.length === 0 || Math.abs(nowSeconds - ts) > toleranceSeconds) return false
  const te = new TextEncoder()
  const key = await crypto.subtle.importKey('raw', te.encode(secret), { name: 'HMAC', hash: 'SHA-256' }, false, ['sign'])
  const want = hex(await crypto.subtle.sign('HMAC', key, te.encode(`${t}.${rawBody}`)))
  return sigs.some((s) => safeEqual(s, want))
}
