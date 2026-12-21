/**
 * Scrubbing a recording before it becomes a fixture (kb/runbooks/demo.md §6): no session token, API key, signing secret,
 * cookie, real email address, real phone number, internal host name or local path leaves the scratch stack. Every
 * value goes through the same rules; `audit` then reads the finished fixture text and lists anything that still looks
 * like one, and the recorder refuses to write a fixture with findings.
 *
 * What becomes what:
 *  - JWTs and bearer tokens → PLACEHOLDER.token (the mock layer serves its own fake session token there);
 *  - the scratch stack's origins (the checkout's public base, the dev servers, owletly-core) → PLACEHOLDER.origin;
 *    other localhost / 127.0.0.1 URLs, database / cache / bus URLs → demo.invalid;
 *  - signed link tokens (checkout, try, play, the payment simulator) → readable demo tokens, the same everywhere;
 *  - owletly_sk_ keys, whsec_ secrets, provider keys and every value under a secret-looking field → redacted;
 *  - email addresses outside reserved test domains → userN@example.test; phone numbers → numbers no operator issues
 *    (Bangladesh +880 10…, elsewhere +1 202 555 01xx); IP addresses → 203.0.113.0/24 (documentation range);
 *  - home directories → /srv/owletly;
 *  - a local URL a preview cut short ("http://127…") → PLACEHOLDER.origin + "…";
 *  - Owletly's own costs in an operator's note ("Owletly pays Tk 0.31-0.64 an SMS, …") → removed, up to the next ";"
 *    or ")": what a supplier charges Owletly is not for the demo's audience.
 */
import { PLACEHOLDER } from './fixtures.ts'

export interface ScrubOptions {
  /**
   * Origins of the scratch stack: links on them become links on the demo site. A plain origin becomes
   * PLACEHOLDER.origin; a pair says where on the demo it lives (the console's origin → PLACEHOLDER.origin + '/app').
   */
  origins?: (string | [from: string, to: string])[]
  /** Exact strings that must never appear (the run's own secrets and passwords). */
  secrets?: string[]
}

const FAKE_EMAIL_DOMAIN = /(?:\.test|\.example|\.invalid|\.localhost|\.local|(?:^|\.)example\.(?:com|org|net))$/i
/** owletly's own published role addresses (printed on owletly.com): not a person's. */
const PUBLIC_ROLE_EMAIL = /^(?:support|privacy|hello|billing|security|legal|abuse|noreply|no-reply)@owletly\.com$/i
const EMAIL = /[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}/g

const JWT = /eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*/g
/** A bearer credential, not the word after "Bearer" in prose ("the Bearer token Steadfast sends"): 8+ characters with a digit. */
const BEARER = /Bearer\s+(?!__DEMO_TOKEN__)(?=[A-Za-z._~+/-]*\d)[A-Za-z0-9._~+/-]{8,}=*/g
const OWLETLY_KEY = /owletly_sk_(?!demo_)[A-Za-z0-9_-]+/g
const WEBHOOK_SECRET = /whsec_(?!demo)[A-Za-z0-9+/=_-]+/g
const PROVIDER_KEY = /\b(sk|pk|rk)_(live|test)_(?!demo)[A-Za-z0-9]+/g
const SERVICE_URL = /\b(postgres(?:ql)?|rediss?|nats|amqps?|mysql|mongodb(?:\+srv)?):\/\/[^\s"'<>]+/g
const LOCAL_URL = /https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\]|0\.0\.0\.0)(?::\d+)?/g
const LOCAL_HOST = /\blocalhost(?::\d+)?\b/g
const LOOPBACK_V6 = /(?<![\w:])::1(?![\w:])/g
const HOME_DIR = /(?:\/home|\/Users)\/[^/\s"'<>]+/g
const IPV4 = /(?<![\d.])(?:\d{1,3}\.){3}\d{1,3}(?![\d.])/g
const DOC_IP = /^(?:192\.0\.2|198\.51\.100|203\.0\.113)\.|^0\.0\.0\.0$/
/**
 * A URL a preview cut short ("…: http://127…" in an inbox's last-message line): the host is too short for the origin
 * and local-URL rules, which need the whole host. Only a cut that is the start of a local host is replaced.
 */
const CUT_URL = /https?:\/\/([A-Za-z0-9.:[\]-]*)(?:…|\.\.\.)/g
const LOCAL_HOSTS = ['127.0.0.1', 'localhost', '[::1]', '0.0.0.0']
/**
 * Owletly's own costs in an operator's note: the pricing catalogue's note says what an SMS costs Owletly ("(Tk 0.80;
 * Owletly pays Tk 0.31-0.64 an SMS, so 5 tokens could lose money)"). The clause goes, up to the next ";" or ")".
 */
const OWN_COST = /(?:[;,]\s*)?\b(?:Owletly pays|costs Owletly|Owletly['’]s (?:own )?costs?)\b[^;)]*/gi

/** Bangladesh mobile numbers in any common spelling: +8801711500001, 8801711500001, 01711500001, +880 1711-500001. */
const BD_PHONE = /(?<![\dA-Za-z])(\+880|880|0)[ -]?(1[3-9]\d{2}[ -]?\d{6})(?![\dA-Za-z])/g
/** Other E.164 numbers. */
const E164 = /(?<![\dA-Za-z])\+(?!880)([1-9]\d{8,14})(?!\d)/g

/** Path segments of owletly's public links and APIs that carry a signed token (apps/checkout lib/route.ts, the SDK). */
const LINK_IN_URL = /https?:\/\/[^/\s"'<>]+\/(o|try|play)\/([A-Za-z0-9_-]{4,256})(?=$|[/?#"'\s<>])/g
const SIM_IN_URL = /\/pay\/sim\/([A-Za-z0-9_-][A-Za-z0-9_.-]{3,2047})(?=$|[/?#"'\s<>])/g
/**
 * The token is URL-safe characters only (collectLinkTokens: 12 or more, with a digit). An API path quoted in a settings
 * description ends in a placeholder ("…", "{token}", "token"), which must never be taken for a token: every "…" or
 * "token" in the recording would become one.
 */
const TOKEN_IN_API =
  /\/public\/v1\/(checkout\/links|checkout\/orders|try\/experiences|play\/games|payments\/sim|payments\/return|shield\/advance)\/([A-Za-z0-9_~%.-]{4,2048})(?=$|[^A-Za-z0-9_~%.-])/g

const LINK_KIND: Record<string, string> = {
  o: 'link',
  try: 'try',
  play: 'play',
  'checkout/links': 'link',
  'checkout/orders': 'order',
  'try/experiences': 'try',
  'play/games': 'play',
  'payments/sim': 'sim',
  'payments/return': 'return',
  'shield/advance': 'advance',
}

/** Fields whose string values are secrets whatever they look like. */
const SECRET_FIELD =
  /(?:^|_)(?:secret|password|passphrase|private_key|client_secret|signing_secret|signing_key|api_key|apikey|refresh_token|access_token|mfa_token|id_token|recovery_codes?|totp_secret|otpauth_url|webhook_secret|credentials?)$/i

export const REDACTED = 'demo-redacted'

export class Scrubber {
  private readonly origins: [string, string][]
  private readonly secrets: string[]
  private readonly tokens = new Map<string, string>()
  private readonly tokenCount = new Map<string, number>()
  private readonly emails = new Map<string, string>()
  private readonly phones = new Map<string, string>()
  private readonly intlPhones = new Map<string, string>()
  private readonly ips = new Map<string, string>()
  private readonly keys = new Map<string, string>()
  private tokenPattern: RegExp | null = null

  constructor(opts: ScrubOptions = {}) {
    // longest first: http://localhost:5191 before http://localhost:51
    const pairs = (opts.origins ?? []).map((o): [string, string] => (typeof o === 'string' ? [o, PLACEHOLDER.origin] : o))
    this.origins = [...new Map(pairs.filter(([f]) => f)).entries()].sort(([a], [b]) => b.length - a.length)
    this.secrets = [...new Set(opts.secrets ?? [])].filter((s) => s.length >= 6).sort((a, b) => b.length - a.length)
  }

  /** The demo token standing in for a signed link token (the same one every time it appears). */
  linkToken(token: string, kind: string): string {
    const known = this.tokens.get(token)
    if (known) return known
    const n = (this.tokenCount.get(kind) ?? 0) + 1
    this.tokenCount.set(kind, n)
    // the payment simulator's tokens are `sim_<payload>.<mac>`; the others are URL-safe without dots
    const demo = kind === 'sim' ? `sim_demo${n}.demo` : `demo-${kind}-${n}`
    this.tokens.set(token, demo)
    this.tokenPattern = null
    return demo
  }

  /** Finds the signed link tokens in a recorded value (URLs and public API paths), before anything is scrubbed. */
  collectLinkTokens(value: unknown): void {
    const visit = (s: string) => {
      for (const m of s.matchAll(LINK_IN_URL)) if (m[1] && m[2]) this.linkToken(m[2], LINK_KIND[m[1]] ?? 'link')
      for (const m of s.matchAll(SIM_IN_URL)) if (m[1]) this.linkToken(m[1], 'sim')
      for (const m of s.matchAll(TOKEN_IN_API)) {
        // a sentence may end right after the token ("…/return/<token>.")
        const token = m[2]?.replace(/\.+$/, '')
        if (m[1] && token && token.length >= 12 && /\d/.test(token)) this.linkToken(safeDecode(token), LINK_KIND[m[1]] ?? 'link')
      }
    }
    walkStrings(value, visit)
  }

  /** How many link tokens were found and replaced. */
  get linkTokenCount(): number {
    return this.tokens.size
  }

  private replaceTokens(s: string): string {
    if (this.tokens.size === 0) return s
    if (!this.tokenPattern) {
      const all = [...this.tokens.keys()].sort((a, b) => b.length - a.length).map(escapeRegExp)
      this.tokenPattern = new RegExp(all.join('|'), 'g')
    }
    return s.replace(this.tokenPattern, (t) => this.tokens.get(t) ?? t)
  }

  private email(addr: string): string {
    const domain = addr.slice(addr.lastIndexOf('@') + 1)
    if (FAKE_EMAIL_DOMAIN.test(domain) || PUBLIC_ROLE_EMAIL.test(addr)) return addr
    const k = addr.toLowerCase()
    let fake = this.emails.get(k)
    if (!fake) {
      fake = `user${this.emails.size + 1}@example.test`
      this.emails.set(k, fake)
    }
    return fake
  }

  private bdPhone(prefix: string, rest: string): string {
    const digits = rest.replace(/\D/g, '')
    let fake = this.phones.get(digits)
    if (!fake) {
      // 010 is not a Bangladesh operator prefix: these numbers cannot reach anyone
      fake = `10${String(this.phones.size + 1).padStart(8, '0')}`
      this.phones.set(digits, fake)
    }
    return `${prefix}${fake}`
  }

  private intlPhone(digits: string): string {
    let fake = this.intlPhones.get(digits)
    if (!fake) {
      // 555-0100..0199 are reserved for fiction in the North American numbering plan
      fake = `+1202555${String(100 + (this.intlPhones.size % 100)).padStart(4, '0')}`
      this.intlPhones.set(digits, fake)
    }
    return fake
  }

  private ip(addr: string): string {
    if (DOC_IP.test(addr) || !addr.split('.').every((p) => Number(p) <= 255)) return addr
    let fake = this.ips.get(addr)
    if (!fake) {
      fake = `203.0.113.${(this.ips.size % 250) + 1}`
      this.ips.set(addr, fake)
    }
    return fake
  }

  private apiKey(key: string): string {
    let fake = this.keys.get(key)
    if (!fake) {
      fake = `owletly_sk_demo_${String(this.keys.size + 1).padStart(12, '0')}`
      this.keys.set(key, fake)
    }
    return fake
  }

  /** One string, every rule applied. */
  string(input: string): string {
    let s = input
    for (const secret of this.secrets) if (s.includes(secret)) s = s.split(secret).join(REDACTED)
    s = s.replace(JWT, PLACEHOLDER.token)
    s = s.replace(BEARER, `Bearer ${PLACEHOLDER.token}`)
    s = this.replaceTokens(s)
    for (const [from, to] of this.origins) if (s.includes(from)) s = s.split(from).join(to)
    s = s.replace(SERVICE_URL, (_m, scheme: string) => `${scheme}://demo.invalid`)
    s = s.replace(CUT_URL, (m, host: string) => (isLocalStart(host) ? `${PLACEHOLDER.origin}…` : m))
    s = s.replace(LOCAL_URL, 'https://demo.invalid')
    s = s.replace(LOCAL_HOST, 'demo.invalid')
    s = s.replace(OWLETLY_KEY, (k) => this.apiKey(k))
    s = s.replace(WEBHOOK_SECRET, 'whsec_demo')
    s = s.replace(PROVIDER_KEY, (_m, kind: string, mode: string) => `${kind}_${mode}_demo`)
    s = s.replace(HOME_DIR, '/srv/owletly')
    s = s.replace(EMAIL, (e) => this.email(e))
    s = s.replace(BD_PHONE, (_m, prefix: string, rest: string) => this.bdPhone(prefix, rest))
    s = s.replace(E164, (_m, digits: string) => this.intlPhone(digits))
    s = s.replace(IPV4, (a) => this.ip(a))
    s = s.replace(LOOPBACK_V6, '2001:db8::1')
    const costless = s.replace(OWN_COST, '')
    // "(Owletly pays …)" on its own leaves an empty pair of brackets behind
    if (costless !== s) s = costless.replace(/\s*\(\s*\)/g, '')
    return s
  }

  /**
   * The value of a secret-looking field. A string (or a list of strings: recovery codes) is redacted, except a session
   * token, which becomes the placeholder (the mock layer serves the demo's own token there, so signing in again works),
   * and an empty value. An object there is metadata, such as a settings form's JSON schema for the secret, and is
   * scrubbed like any other value (a secret inside it sits under a secret-looking field of its own).
   */
  private redact(v: unknown): unknown {
    if (typeof v === 'string') {
      const s = this.string(v)
      return s === PLACEHOLDER.token || s === '' ? s : REDACTED
    }
    if (Array.isArray(v) && v.every((x) => typeof x === 'string')) return v.map((x) => this.redact(x))
    return this.value(v)
  }

  /** A recorded value: every string scrubbed, secret-looking fields redacted. Returns a new value. */
  value(v: unknown, field?: string): unknown {
    if (field && SECRET_FIELD.test(field)) return this.redact(v)
    if (typeof v === 'string') return this.string(v)
    if (Array.isArray(v)) return v.map((x) => this.value(x))
    if (v && typeof v === 'object') {
      const out: Record<string, unknown> = {}
      for (const [k, x] of Object.entries(v)) out[this.string(k)] = this.value(x, k)
      return out
    }
    return v
  }
}


/** Whether a cut URL's host ("127", "127.0.0.1:80", "localh") is the start of a local host. */
function isLocalStart(host: string): boolean {
  const name = host.replace(/:\d*$/, '')
  return name.length > 0 && LOCAL_HOSTS.some((l) => l.startsWith(name))
}

function walkStrings(v: unknown, visit: (s: string) => void): void {
  if (typeof v === 'string') visit(v)
  else if (Array.isArray(v)) for (const x of v) walkStrings(x, visit)
  else if (v && typeof v === 'object')
    for (const [k, x] of Object.entries(v)) {
      visit(k)
      walkStrings(x, visit)
    }
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export interface AuditOptions {
  /** The run's own secrets and passwords: none may appear. */
  secrets?: string[]
  /** Other words that must not appear (the recording machine's user and host name). */
  forbidden?: string[]
}

/**
 * What still looks private in a finished fixture's text. An empty list means it may be written. The patterns are the
 * scrubber's own, applied to the whole serialised file (keys, paths and bodies alike).
 */
export function audit(text: string, opts: AuditOptions = {}): string[] {
  const findings: string[] = []
  const check = (label: string, re: RegExp) => {
    const m = re.exec(text)
    if (m) findings.push(`${label}: …${text.slice(Math.max(0, m.index - 40), m.index + m[0].length + 40)}…`)
  }
  check('a JWT', /eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\./)
  check('a bearer token', /Bearer\s+(?!__DEMO_TOKEN__)(?=[A-Za-z._~+/-]*\d)[A-Za-z0-9._~+/-]{8,}/)
  check('an owletly API key', /owletly_sk_(?!demo_)[A-Za-z0-9_-]{6,}/)
  check('a webhook secret', /whsec_(?!demo)[A-Za-z0-9+/=_-]{6,}/)
  check('a provider key', /\b(?:sk|pk|rk)_(?:live|test)_(?!demo)[A-Za-z0-9]{6,}/)
  check('a local host', /\blocalhost\b|127\.0\.0\.1|\[::1\]/)
  check('a service URL', /\b(?:postgres(?:ql)?|rediss?|nats|amqps?|mysql):\/\/(?!demo\.invalid)/)
  check('a home directory', /\/(?:home|Users)\/(?!owletly)[^/\s"]+\//)
  check('a Bangladesh mobile number', /(?<![\dA-Za-z])(?:\+880|880|0)[ -]?1[3-9]\d{2}[ -]?\d{6}(?![\dA-Za-z])/)
  check('a webmail address', /@(?:gmail|googlemail|yahoo|outlook|hotmail|icloud|proton(?:mail)?)\.[a-z.]+/i)
  check('Owletly’s own costs', /\b(?:Owletly pays|costs Owletly|Owletly['’]s (?:own )?costs?)\b/i)
  for (const m of text.matchAll(CUT_URL)) {
    if (!isLocalStart(m[1] ?? '')) continue
    findings.push(`a local URL cut short: …${text.slice(Math.max(0, m.index - 40), m.index + m[0].length + 40)}…`)
    break
  }
  for (const s of opts.secrets ?? []) if (s.length >= 6 && text.includes(s)) findings.push('one of the run’s secrets')
  for (const w of opts.forbidden ?? []) if (w.length >= 3 && new RegExp(`\\b${escapeRegExp(w)}\\b`, 'i').test(text)) findings.push(`the word “${w}”`)
  return findings
}
