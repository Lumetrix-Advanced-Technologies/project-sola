/** Bengali script block (U+0980–U+09FF). */
const BENGALI = /[ঀ-৿]/

export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && BENGALI.test(s))
}

/**
 * `lang` for a run of chat text: Bengali script gets `bn` so the design system switches to Hind Siliguri
 * (no letter-spacing, taller line height); everything else stays in the UI face.
 */
export function langOf(s: string | null | undefined): 'bn' | undefined {
  return hasBengali(s) ? 'bn' : undefined
}

/** "+8801712345678" → "01712-345678" (how Bangladeshi merchants read numbers). Leaves anything else alone. */
export function formatBdPhone(e164: string | null | undefined): string {
  if (!e164) return ''
  const m = /^\+?880(1\d{3})(\d{6})$/.exec(e164.replace(/[\s-]/g, ''))
  return m ? `0${m[1]}-${m[2]}` : e164
}

/** A stable, readable id for a sandbox customer ("try-k3f9"). */
export function newSandboxUserId(): string {
  const a = Math.random().toString(36).slice(2, 6)
  const b = Date.now().toString(36).slice(-4)
  return `try-${a}${b}`
}

/** Pull http(s) URLs out of a message body so they can be rendered as links. */
export function splitLinks(body: string): Array<{ text: string; href?: string }> {
  const out: Array<{ text: string; href?: string }> = []
  const re = /https?:\/\/[^\s<>"')]+/g
  let last = 0
  for (const m of body.matchAll(re)) {
    const i = m.index ?? 0
    if (i > last) out.push({ text: body.slice(last, i) })
    out.push({ text: m[0], href: m[0] })
    last = i + m[0].length
  }
  if (last < body.length) out.push({ text: body.slice(last) })
  return out
}

/** "https://pay.example.com/o/AQGiHJDX…" → "pay.example.com/o/AQGiHJ…F5vA": readable in a bubble, full URL on the link. */
export function shortUrl(url: string, max = 36): string {
  const bare = url.replace(/^https?:\/\//, '')
  if (bare.length <= max) return bare
  return `${bare.slice(0, max - 6)}…${bare.slice(-4)}`
}
