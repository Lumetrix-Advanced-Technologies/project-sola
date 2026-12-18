/**
 * The recorder's sample activity (kb/runbooks/demo.md §5): before the walk, the scratch stack is used the way a shop and
 * its customers use owletly, through the real API and the simulators only, so the screens show what the dev seed alone
 * does not have. Every step goes through the code path a real shop takes (signed channel webhooks, the agent, billing's
 * meter, the payment simulator), never through the database.
 *
 *  - Customer conversations on the shop's simulated WhatsApp number, answered by the agent and charged by the meter:
 *    one answered by templates only ("Auto-reply"), then (a scene of its own) one that began as an auto-reply and was
 *    upgraded when the AI replied ("AI chat", the upgrade charged the difference) and one the AI answered from the
 *    start ("AI chat"). The AI replies need the scratch brain (stack.ts) with its fake model server (no model; the
 *    "model" returns the brain's own safe draft) or, with OWLETLY_DEMO_LLM=gemma, a local Gemma behind the brain's
 *    guardrails; when Gemma's AI chats fail, the recorder plays them again on the fake model with two other customers
 *    (AI_CHATS_AGAIN). AI replies are switched on for the shop (closer's llm_enabled, an operator's audited setting)
 *    only for those turns and switched back to the seed's default afterwards.
 *  - Token packs bought with bKash on the payment simulator: one whose first attempt was declined (a "payment failed"
 *    dunning event) and the second paid (the pack stays in the balance), and one paid and then refunded on request
 *    within the 3 business days (Refunds on Plan & billing, the refund row in the statement).
 *  - Two reports the owner sends with the console's feedback button (an idea and a question), so the console's
 *    "your reports" updates and ops' feedback desk are not empty.
 *  - A read-only API key for a spreadsheet export (Settings → API keys); its secret is thrown away at once.
 *
 * Each scene is time-boxed and stands alone (playScenes): one that fails or hangs is stopped (its requests and waits
 * end at once), reported and undone, and the recording goes on without it. Every name and number here is made up: WhatsApp ids on Bangladesh's unissued 010 prefix, no real
 * person's details. No buyer money is held anywhere (D-587: the packs are the shop's own purchases from Owletly) and
 * nothing here feeds a model's training (D-746: the fake model and the local Gemma keep nothing).
 */
import { createHmac, randomUUID } from 'node:crypto'
import { setTimeout as sleep } from 'node:timers/promises'
import { settled, timeboxed } from './crawl.ts'

/** The simulated Meta app's webhook secret (channel.SimulatorAppSecret): public, accepted only in dev simulator mode. */
const SIMULATOR_APP_SECRET = 'owletly-simulator-meta-app-secret'
/** The dev seed's WhatsApp number (closer seedAccountID). */
const SEED_WHATSAPP = 'dhaka-threads-whatsapp'

export interface SceneContext {
  /** owletly-core's base URL. */
  core: string
  /** The shop owner's and the operator's session tokens. */
  owner: string
  operator: string
  /** The shop's workspace id. */
  tenantId: string
  /** Whether the scratch brain (with its fake model or the local Gemma) is up: the AI chat examples need it. */
  ai: boolean
  /** How long one agent reply may take (a CPU model is slower than the fake one). Default 90 s. */
  replyMs?: number
  /** Stops the scene: every request and wait after it is aborted fails at once (playScenes, at the scene's time box). */
  signal?: AbortSignal
  log: (line: string) => void
}

class Api {
  private readonly base: string
  private readonly token?: string
  private readonly signal?: AbortSignal

  constructor(base: string, token?: string, signal?: AbortSignal) {
    this.base = base
    this.token = token
    this.signal = signal
  }

  async call<T = Record<string, unknown>>(method: string, path: string, body?: unknown, headers: Record<string, string> = {}): Promise<{ status: number; body: T }> {
    const res = await fetch(`${this.base}${path}`, {
      method,
      headers: {
        Accept: 'application/json',
        ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
        ...(this.token ? { Authorization: `Bearer ${this.token}` } : {}),
        ...(method !== 'GET' ? { 'Idempotency-Key': randomUUID() } : {}),
        ...headers,
      },
      body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body),
      signal: this.signal ? AbortSignal.any([this.signal, AbortSignal.timeout(30_000)]) : AbortSignal.timeout(30_000),
    })
    const text = await res.text()
    let parsed: unknown
    try {
      parsed = text ? JSON.parse(text) : null
    } catch {
      parsed = text
    }
    return { status: res.status, body: parsed as T }
  }

  async ok<T = Record<string, unknown>>(method: string, path: string, body?: unknown, headers?: Record<string, string>): Promise<T> {
    const r = await this.call<T>(method, path, body, headers)
    if (r.status >= 300) throw new Error(`${method} ${path.split('?')[0]}: HTTP ${r.status} ${JSON.stringify(r.body).slice(0, 300)}`)
    return r.body
  }
}

/** The owner's (or another session's) API, stopped with the scene. */
const api = (ctx: SceneContext, token?: string) => new Api(ctx.core, token, ctx.signal)

/** Asks `probe` every half second until it has an answer; fails after `timeoutMs`, or at once when the scene is stopped. */
export async function until<T>(what: string, timeoutMs: number, probe: () => Promise<T | undefined>, signal?: AbortSignal): Promise<T> {
  const end = Date.now() + timeoutMs
  while (Date.now() < end) {
    signal?.throwIfAborted()
    const v = await probe()
    if (v !== undefined) return v
    // a stopped scene fails with why it was stopped (not "The operation was aborted")
    await sleep(500, undefined, { signal }).catch(() => signal?.throwIfAborted())
  }
  throw new Error(`timed out waiting for ${what}`)
}

// ── conversations ────────────────────────────────────────────────────────────────────────────────────────────────────

interface Msg {
  id: string
  direction: string
  sender: string
  body: string
  flags?: string[] | null
}

interface Customer {
  /** WhatsApp id: Bangladesh's 010 prefix is issued to no operator. */
  waId: string
  name: string
}

const TANVIR: Customer = { waId: '8801000000101', name: 'Tanvir Hasan' }

/** The AI chat examples' two customers: one upgraded from an auto-reply, one answered by the AI from the start. */
interface AiCast {
  upgraded: Customer
  ai: Customer
}

const FIRST_CAST: AiCast = { upgraded: { waId: '8801000000102', name: 'Rumana Akter' }, ai: { waId: '8801000000103', name: 'Imran Chowdhury' } }
/** The second try on the fake model (Gemma's AI chats failed): fresh conversations, so nothing of the first try counts. */
const SECOND_CAST: AiCast = { upgraded: { waId: '8801000000104', name: 'Farhana Islam' }, ai: { waId: '8801000000105', name: 'Sabbir Ahmed' } }

/** A customer's WhatsApp message, signed like Meta signs it, through closer's real webhook path. */
async function inbound(ctx: SceneContext, who: Customer, text: string): Promise<void> {
  const ts = Math.floor(Date.now() / 1000)
  const doc = {
    object: 'whatsapp_business_account',
    entry: [
      {
        id: SEED_WHATSAPP,
        changes: [
          {
            field: 'messages',
            value: {
              messaging_product: 'whatsapp',
              metadata: { phone_number_id: SEED_WHATSAPP },
              contacts: [{ wa_id: who.waId, profile: { name: who.name } }],
              messages: [{ from: who.waId, id: `wamid.demo.${randomUUID()}`, timestamp: String(ts), type: 'text', text: { body: text } }],
            },
          },
        ],
      },
    ],
  }
  const body = JSON.stringify(doc)
  const sig = `sha256=${createHmac('sha256', SIMULATOR_APP_SECRET).update(body).digest('hex')}`
  const r = await api(ctx).call<{ status?: string; stored?: number }>('POST', '/hooks/closer/whatsapp', body, { 'X-Hub-Signature-256': sig })
  if (r.status !== 200 || !r.body?.stored) throw new Error(`the simulated WhatsApp message was not stored (HTTP ${r.status} ${JSON.stringify(r.body).slice(0, 200)})`)
}

/** The conversation of a customer (by name), if there is one yet. */
async function findConversation(ctx: SceneContext, who: Customer): Promise<string | undefined> {
  const r = await api(ctx, ctx.owner).ok<{ data: { id: string; customer_name?: string }[] }>(
    'GET',
    `/v1/closer/conversations?limit=20&q=${encodeURIComponent(who.name)}`,
  )
  return r.data.find((c) => c.customer_name === who.name)?.id
}

async function messages(ctx: SceneContext, convId: string): Promise<Msg[]> {
  return (await api(ctx, ctx.owner).ok<{ data: Msg[] }>('GET', `/v1/closer/conversations/${convId}/messages?limit=100`)).data
}

const agentOut = (m: Msg) => m.direction === 'out' && m.sender === 'ai'
const BILLING_FLAGS = ['auto_reply', 'ai_chat', 'ai_chat_upgrade', 'tokens_exhausted']

/**
 * One customer turn: the message in, the agent's reply out (the replies that were not there before it was sent).
 * Returns their billing flags, and the thread (newest first) for an error message.
 */
async function turn(ctx: SceneContext, who: Customer, text: string): Promise<{ flags: string[]; trail: string }> {
  const known = await findConversation(ctx, who)
  const seen = new Set(known ? (await messages(ctx, known)).filter(agentOut).map((m) => m.id) : [])
  await inbound(ctx, who, text)
  const convId = known ?? (await until(`${who.name}'s conversation`, 30_000, () => findConversation(ctx, who), ctx.signal))
  const replied = async () => ((await messages(ctx, convId)).some((m) => agentOut(m) && !seen.has(m.id)) ? true : undefined)
  await until('the agent’s reply', ctx.replyMs ?? 90_000, replied, ctx.signal)
  // the turn's whole answer (a reply may come in more than one message) before the next message is sent
  await sleep(1500, undefined, { signal: ctx.signal }).catch(() => ctx.signal?.throwIfAborted())
  const all = await messages(ctx, convId)
  const trail = all.map((m) => `${m.direction}/${m.sender} [${(m.flags ?? []).join(',')}] ${m.body.slice(0, 60).replace(/\s+/g, ' ')}`).join('\n    ')
  const flags = all.filter((m) => agentOut(m) && !seen.has(m.id)).flatMap((m) => m.flags ?? [])
  return { flags: flags.filter((f) => BILLING_FLAGS.includes(f)), trail }
}

/** AI replies on or back to the default for the shop (closer's llm_enabled; an operator's audited setting). */
async function aiReplies(ctx: SceneContext, on: boolean): Promise<void> {
  await api(ctx, ctx.operator).ok('PATCH', `/ops/v1/modules/closer/settings?tenant_id=${ctx.tenantId}`, {
    values: { llm_enabled: on ? true : null },
    reason: on ? 'Demo recording: AI replies on for the AI chat examples' : 'Demo recording: AI replies back to the default (off)',
  })
}

function expectFlag(who: Customer, t: { flags: string[]; trail: string }, want: string): void {
  if (!t.flags.includes(want)) throw new Error(`${who.name}: the agent's reply is flagged [${t.flags.join(', ')}], expected ${want}:\n    ${t.trail}`)
}

/** AI replies off (the seed's default): the agent answers with rules and templates, an auto-reply conversation. */
export async function autoReply(ctx: SceneContext): Promise<string[]> {
  expectFlag(TANVIR, await turn(ctx, TANVIR, 'Puffer Jacket er dam koto?'), 'auto_reply')
  return [`${TANVIR.name}: auto-reply`]
}

/** The AI chat examples with one cast: an auto-reply upgraded when the AI replied, and an AI chat from the start. */
function aiChats(cast: AiCast): (ctx: SceneContext) => Promise<string[]> {
  return async (ctx) => {
    if (!ctx.ai) {
      ctx.log('! no scratch brain: the AI chat examples are not recorded (the inbox shows auto-reply conversations only)')
      return []
    }
    const { upgraded, ai } = cast
    const done: string[] = []
    expectFlag(upgraded, await turn(ctx, upgraded, 'Hi! Is the Kashmiri Shawl available?'), 'auto_reply')
    await aiReplies(ctx, true)
    try {
      // the same customer conversation, now answered by the model: upgraded to an AI chat, the difference charged
      expectFlag(upgraded, await turn(ctx, upgraded, 'What colours does the Kashmiri Shawl come in, and how much is it?'), 'ai_chat_upgrade')
      done.push(`${upgraded.name}: auto-reply upgraded to an AI chat`)
      expectFlag(ai, await turn(ctx, ai, 'How much is the Silk Embroidered Panjabi?'), 'ai_chat')
      done.push(`${ai.name}: AI chat`)
    } finally {
      // the scene's own switch back; when the scene was stopped, the undo does it (its requests would fail here)
      if (!ctx.signal?.aborted) await aiReplies(ctx, false)
    }
    return done
  }
}

// ── token packs ──────────────────────────────────────────────────────────────────────────────────────────────────────

interface Pack {
  code: string
  tokens: number
  price_minor: number
}

interface Bucket {
  id: string
  invoice_id?: string
  state?: string
}

interface TokensView {
  packs?: Pack[]
  buckets?: Bucket[]
}

interface CheckoutAnswer {
  invoice: { id: string; number?: string }
  next_action: { type: string; url?: string }
}

/** The simulator session token of a TEST payment page URL (…/pay/sim/<token>). */
function simToken(url: string | undefined): string {
  const i = url?.indexOf('/pay/sim/') ?? -1
  if (!url || i < 0) throw new Error(`not a payment simulator page: ${url}`)
  return url.slice(i + '/pay/sim/'.length).split(/[?#]/)[0]!
}

async function payAttempt(ctx: SceneContext, code: string, outcome: 'approve' | 'decline'): Promise<CheckoutAnswer> {
  const owner = api(ctx, ctx.owner)
  const co = await owner.ok<CheckoutAnswer>('POST', `/v1/billing/tokens/packs/${encodeURIComponent(code)}/checkout`, { provider: 'bkash' })
  await api(ctx).ok('POST', `/public/v1/payments/sim/${encodeURIComponent(simToken(co.next_action.url))}/complete`, { outcome })
  return co
}

async function packBucket(ctx: SceneContext, invoiceId: string): Promise<Bucket> {
  const owner = api(ctx, ctx.owner)
  return until(
    'the pack’s tokens',
    60_000,
    async () => {
      const v = await owner.ok<TokensView>('GET', '/v1/billing/tokens')
      return v.buckets?.find((b) => b.invoice_id === invoiceId)
    },
    ctx.signal,
  )
}

export async function tokenPacks(ctx: SceneContext): Promise<string[]> {
  const owner = api(ctx, ctx.owner)
  const view = await owner.ok<TokensView>('GET', '/v1/billing/tokens')
  const packs = [...(view.packs ?? [])].sort((a, b) => a.price_minor - b.price_minor)
  if (!packs.length) throw new Error('no token packs on sale in the shop’s currency')
  const done: string[] = []
  // the smallest pack: the first bKash attempt declined (a dunning event and a notice), the second paid; it stays
  const keep = packs[0]!
  const declined = await payAttempt(ctx, keep.code, 'decline')
  const paid = await payAttempt(ctx, keep.code, 'approve')
  if (paid.invoice.id !== declined.invoice.id) ctx.log('  (the second attempt opened a new invoice)')
  await packBucket(ctx, paid.invoice.id)
  done.push(`pack ${keep.code}: declined, then paid`)
  // the next pack: paid, then refunded on request within the 3 business days (untouched)
  const other = packs[1] ?? keep
  const bought = await payAttempt(ctx, other.code, 'approve')
  const bucket = await packBucket(ctx, bought.invoice.id)
  await owner.ok('POST', `/v1/billing/tokens/buckets/${bucket.id}/refund`, { reason: 'Bought the larger pack by mistake' })
  done.push(`pack ${other.code}: paid, then refunded`)
  return done
}

// ── tester feedback ──────────────────────────────────────────────────────────────────────────────────────────────────

/** What the owner might send with the console's feedback button: an idea and a question, nothing about a real bug. */
const REPORTS = [
  {
    kind: 'idea',
    severity: 'normal',
    text: 'Sample report: it would help to see the customer’s last order next to the chat in the inbox.',
    page_url: '/closer',
  },
  {
    kind: 'question',
    severity: 'low',
    text: 'Sample report: can a staff member see the token balance without seeing the invoices?',
    page_url: '/billing/tokens',
  },
]

export async function feedback(ctx: SceneContext): Promise<string[]> {
  const owner = api(ctx, ctx.owner)
  const done: string[] = []
  for (const r of REPORTS) {
    const res = await owner.call<{ id?: string; team?: string }>('POST', '/v1/notify/feedback', { ...r, app: 'console', locale: 'en' })
    if (res.status === 503) {
      // the feedback flag is off in this seed: nothing to show, nothing wrong
      ctx.log('! feedback is switched off in the seed: the feedback examples are not recorded')
      return done
    }
    if (res.status >= 300) throw new Error(`POST /v1/notify/feedback: HTTP ${res.status} ${JSON.stringify(res.body).slice(0, 200)}`)
    done.push(`a${r.kind === 'idea' ? 'n' : ''} ${r.kind} sent${res.body.team ? ` (sorted to ${res.body.team})` : ''}`)
  }
  return done
}

// ── API key ──────────────────────────────────────────────────────────────────────────────────────────────────────────

export async function apiKey(ctx: SceneContext): Promise<string[]> {
  // read only: the key could not change anything even if its secret were kept (it is not: the answer is dropped here)
  await api(ctx, ctx.owner).ok('POST', '/v1/identity/api-keys', { name: 'Spreadsheet export (sample)', scopes: ['read'] })
  return ['a read-only API key (its secret not kept)']
}

// ── running them ─────────────────────────────────────────────────────────────────────────────────────────────────────

export interface Scene {
  name: string
  run: (ctx: SceneContext) => Promise<string[]>
  /** The scene's time box. */
  minutes: number
  /** Puts back what the scene may have left switched on when it failed or ran out of time. */
  undo?: (ctx: SceneContext) => Promise<void>
}

/** The AI chat examples' scene (its name is how the recorder tells it failed). */
export const AI_CHATS = 'customer conversations with AI replies (AI chat)'

const switchAiOff = (ctx: SceneContext) => aiReplies(ctx, false)

export const SCENES: readonly Scene[] = [
  { name: 'a customer conversation answered by templates (auto-reply)', run: autoReply, minutes: 3 },
  { name: AI_CHATS, run: aiChats(FIRST_CAST), minutes: 10, undo: switchAiOff },
  { name: 'token packs on the payment simulator', run: tokenPacks, minutes: 4 },
  { name: 'tester feedback', run: feedback, minutes: 2 },
  { name: 'an API key', run: apiKey, minutes: 1 },
]

/** The AI chat examples once more, with two other customers: on the fake model, when Gemma's failed. */
export const AI_CHATS_AGAIN: Scene = { name: `${AI_CHATS}, again on the fake model`, run: aiChats(SECOND_CAST), minutes: 6, undo: switchAiOff }

/**
 * Plays the scenes one after the other, each in its time box: a scene that fails or hangs is stopped (its signal: every
 * request and wait it makes after that fails at once), reported and undone where it can be, and the others still run,
 * so one broken scene never costs the whole recording.
 */
export async function playScenes(ctx: SceneContext, scenes: readonly Scene[] = SCENES): Promise<{ done: string[]; failed: string[] }> {
  const done: string[] = []
  const failed: string[] = []
  for (const sc of scenes) {
    ctx.log(`${sc.name} …`)
    const stop = new AbortController()
    const run = sc.run({ ...ctx, signal: stop.signal })
    const r = await settled(sc.minutes * 60_000, run)
    if (r.kind === 'done') {
      for (const line of r.value) ctx.log(`  ${line}`)
      done.push(...r.value)
      continue
    }
    stop.abort(new Error(`${sc.name}: stopped`))
    // a scene past its time ends at its next request or wait: let it, so the undo is the last word
    if (r.kind === 'timedOut') await timeboxed(15_000, run.catch(() => undefined))
    const problem = r.kind === 'timedOut' ? `no end within ${sc.minutes} min` : r.error.message
    failed.push(`${sc.name}: ${problem}`)
    ctx.log(`! ${sc.name} failed (${problem}); the recording goes on without it`)
    if (sc.undo) await sc.undo({ ...ctx, signal: undefined }).catch((err: Error) => ctx.log(`! undoing ${sc.name}: ${err.message}`))
  }
  return { done, failed }
}
