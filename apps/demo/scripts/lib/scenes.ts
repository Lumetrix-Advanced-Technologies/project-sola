/**
 * The recorder's sample activity (kb/runbooks/demo.md §5): before the walk, the scratch stack is used the way a shop and
 * its customers use owletly, through the real API and the simulators only, so the screens show what the dev seed alone
 * does not have. Every step goes through the code path a real shop takes (signed channel webhooks, the agent, billing's
 * meter, the payment simulator), never through the database.
 *
 *  - Customer conversations on the shop's simulated WhatsApp number, answered by the agent and charged by the meter:
 *    one answered by templates only ("Auto-reply"), one that began as an auto-reply and was upgraded when the AI
 *    replied ("AI chat", the upgrade charged the difference) and one the AI answered from the start ("AI chat").
 *    The AI replies need the scratch brain with its fake model server (stack.ts: no model; the "model" returns the
 *    brain's own safe draft). AI replies are switched on for the shop (closer's llm_enabled, an operator's audited
 *    setting) only for those turns and switched back to the seed's default afterwards.
 *  - Token packs bought with bKash on the payment simulator: one whose first attempt was declined (a "payment failed"
 *    dunning event) and the second paid (the pack stays in the balance), and one paid and then refunded on request
 *    within the 3 business days (Refunds on Plan & billing, the refund row in the statement).
 *
 * Every name and number here is made up: WhatsApp ids on Bangladesh's unissued 010 prefix, no real person's details.
 */
import { createHmac, randomUUID } from 'node:crypto'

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
  /** Whether the scratch brain (with its fake model) is up: the AI chat examples need it. */
  ai: boolean
  log: (line: string) => void
}

class Api {
  private readonly base: string
  private readonly token?: string

  constructor(base: string, token?: string) {
    this.base = base
    this.token = token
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
      signal: AbortSignal.timeout(30_000),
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

async function until<T>(what: string, timeoutMs: number, probe: () => Promise<T | undefined>): Promise<T> {
  const end = Date.now() + timeoutMs
  while (Date.now() < end) {
    const v = await probe()
    if (v !== undefined) return v
    await new Promise((r) => setTimeout(r, 500))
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
const RUMANA: Customer = { waId: '8801000000102', name: 'Rumana Akter' }
const IMRAN: Customer = { waId: '8801000000103', name: 'Imran Chowdhury' }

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
  const r = await new Api(ctx.core).call<{ status?: string; stored?: number }>('POST', '/hooks/closer/whatsapp', body, { 'X-Hub-Signature-256': sig })
  if (r.status !== 200 || !r.body?.stored) throw new Error(`the simulated WhatsApp message was not stored (HTTP ${r.status} ${JSON.stringify(r.body).slice(0, 200)})`)
}

/** The conversation of a customer (by name), if there is one yet. */
async function findConversation(ctx: SceneContext, who: Customer): Promise<string | undefined> {
  const r = await new Api(ctx.core, ctx.owner).ok<{ data: { id: string; customer_name?: string }[] }>(
    'GET',
    `/v1/closer/conversations?limit=20&q=${encodeURIComponent(who.name)}`,
  )
  return r.data.find((c) => c.customer_name === who.name)?.id
}

async function messages(ctx: SceneContext, convId: string): Promise<Msg[]> {
  return (await new Api(ctx.core, ctx.owner).ok<{ data: Msg[] }>('GET', `/v1/closer/conversations/${convId}/messages?limit=100`)).data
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
  const convId = known ?? (await until(`${who.name}'s conversation`, 30_000, () => findConversation(ctx, who)))
  await until('the agent’s reply', 90_000, async () => ((await messages(ctx, convId)).some((m) => agentOut(m) && !seen.has(m.id)) ? true : undefined))
  // the turn's whole answer (a reply may come in more than one message) before the next message is sent
  await new Promise((r) => setTimeout(r, 1500))
  const all = await messages(ctx, convId)
  const trail = all.map((m) => `${m.direction}/${m.sender} [${(m.flags ?? []).join(',')}] ${m.body.slice(0, 60).replace(/\s+/g, ' ')}`).join('\n    ')
  const flags = all.filter((m) => agentOut(m) && !seen.has(m.id)).flatMap((m) => m.flags ?? [])
  return { flags: flags.filter((f) => BILLING_FLAGS.includes(f)), trail }
}

/** AI replies on or back to the default for the shop (closer's llm_enabled; an operator's audited setting). */
async function aiReplies(ctx: SceneContext, on: boolean): Promise<void> {
  await new Api(ctx.core, ctx.operator).ok('PATCH', `/ops/v1/modules/closer/settings?tenant_id=${ctx.tenantId}`, {
    values: { llm_enabled: on ? true : null },
    reason: on ? 'Demo recording: AI replies on for the AI chat examples' : 'Demo recording: AI replies back to the default (off)',
  })
}

export async function conversations(ctx: SceneContext): Promise<string[]> {
  const done: string[] = []
  const expect = (who: Customer, t: { flags: string[]; trail: string }, want: string) => {
    if (!t.flags.includes(want)) throw new Error(`${who.name}: the agent's reply is flagged [${t.flags.join(', ')}], expected ${want}:\n    ${t.trail}`)
  }
  // AI replies off (the seed's default): the agent answers with rules and templates, an auto-reply conversation
  expect(TANVIR, await turn(ctx, TANVIR, 'Puffer Jacket er dam koto?'), 'auto_reply')
  done.push(`${TANVIR.name}: auto-reply`)
  if (!ctx.ai) {
    ctx.log('! no scratch brain: the AI chat examples are not recorded (the inbox shows auto-reply conversations only)')
    return done
  }
  expect(RUMANA, await turn(ctx, RUMANA, 'Hi! Is the Kashmiri Shawl available?'), 'auto_reply')
  await aiReplies(ctx, true)
  try {
    // the same customer conversation, now answered by the (fake) model: upgraded to an AI chat, the difference charged
    expect(RUMANA, await turn(ctx, RUMANA, 'What colours does the Kashmiri Shawl come in, and how much is it?'), 'ai_chat_upgrade')
    done.push(`${RUMANA.name}: auto-reply upgraded to an AI chat`)
    expect(IMRAN, await turn(ctx, IMRAN, 'How much is the Silk Embroidered Panjabi?'), 'ai_chat')
    done.push(`${IMRAN.name}: AI chat`)
  } finally {
    await aiReplies(ctx, false)
  }
  return done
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
  const owner = new Api(ctx.core, ctx.owner)
  const co = await owner.ok<CheckoutAnswer>('POST', `/v1/billing/tokens/packs/${encodeURIComponent(code)}/checkout`, { provider: 'bkash' })
  await new Api(ctx.core).ok('POST', `/public/v1/payments/sim/${encodeURIComponent(simToken(co.next_action.url))}/complete`, { outcome })
  return co
}

async function packBucket(ctx: SceneContext, invoiceId: string): Promise<Bucket> {
  const owner = new Api(ctx.core, ctx.owner)
  return until('the pack’s tokens', 60_000, async () => {
    const v = await owner.ok<TokensView>('GET', '/v1/billing/tokens')
    return v.buckets?.find((b) => b.invoice_id === invoiceId)
  })
}

export async function tokenPacks(ctx: SceneContext): Promise<string[]> {
  const owner = new Api(ctx.core, ctx.owner)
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
