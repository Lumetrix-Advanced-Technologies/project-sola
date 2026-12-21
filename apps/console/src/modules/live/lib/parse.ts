import type { LiveParsed } from '@owletly/sdk/modules/live'

export type TokenKind = 'code' | 'qty' | 'size' | 'color' | 'keyword' | 'question' | 'negation'

export interface Segment {
  text: string
  kind?: TokenKind
}

const BN_DIGITS = '০১২৩৪৫৬৭৮৯'

/** Bangla digits → Latin, keeping string length (one code unit each), so indexes stay aligned. */
function latinDigits(s: string): string {
  return s.replace(/[০-৯]/g, (d) => String(BN_DIGITS.indexOf(d)))
}

function escapeRe(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/** "A12" → a regex that also finds "#a12", "a 12", "A-12", "a–12" in the comment. */
function codePattern(code: string): RegExp | null {
  const m = /^([A-Za-z]+)(\d+)$/.exec(code)
  if (!m) return code ? new RegExp(`#?${escapeRe(code)}`, 'i') : null
  return new RegExp(`#?${escapeRe(m[1]!)}[ \\t]*[-–_.]?[ \\t]*0*${m[2]}(?![0-9])`, 'i')
}

const WORD_EDGE = '(?<![\\p{L}\\p{N}])'
const WORD_END = '(?![\\p{L}\\p{N}])'

function wordPattern(word: string): RegExp {
  return new RegExp(`${WORD_EDGE}${escapeRe(word)}${WORD_END}`, 'iu')
}

/** Quantities the parser understands (x2, ×2, 2x, 2ta, ২টা, "2 pcs", duita, dui ta, দুইটা, two). */
const QTY_RE = new RegExp(
  `${WORD_EDGE}(?:[x×*]\\s*\\d+|\\d+\\s*(?:x|ta|টা|টি|pcs|pc|piece|pieces)${WORD_END}|qty\\s*\\d+|(?:ek|dui|tin|char|pach)\\s*(?:ta|টা)|(?:duita|tinta|charta|ekta|একটা|দুইটা|দুটো|তিনটা|চারটা)|two|three|four)`,
  'iu',
)

const QUESTION_RE = new RegExp(`\\?|${WORD_EDGE}(?:dam|daam|koto|price|ache|available|দাম|কত|আছে)${WORD_END}`, 'iu')
const NEGATION_RE = new RegExp(`${WORD_EDGE}(?:na|না|lagbe na|লাগবে না|don't|dont|no)${WORD_END}`, 'iu')

/**
 * Splits a comment into plain and recognised runs so the console can show *what the parser read*: the code,
 * the quantity, size, colour and keyword the server reported in `parsed`. Matching is best effort (the server
 * normalises, e.g. "kalo" → "black"); anything not found in the text still shows as a chip beside it.
 */
export function highlightComment(text: string, parsed: LiveParsed | null | undefined): Segment[] {
  if (!text) return []
  if (!parsed) return [{ text }]
  const hay = latinDigits(text)
  const ranges: Array<{ start: number; end: number; kind: TokenKind }> = []
  const add = (re: RegExp | null, kind: TokenKind) => {
    if (!re) return
    const m = re.exec(hay)
    if (m && m[0].length > 0) ranges.push({ start: m.index, end: m.index + m[0].length, kind })
  }
  const codes = parsed.codes?.length ? parsed.codes : parsed.code ? [parsed.code] : []
  for (const c of codes) add(codePattern(c), 'code')
  if (parsed.qty_explicit) add(QTY_RE, 'qty')
  if (parsed.size) add(wordPattern(parsed.size), 'size')
  if (parsed.color) add(wordPattern(parsed.color), 'color')
  if (parsed.keyword) add(wordPattern(parsed.keyword), 'keyword')
  if (parsed.negated) add(NEGATION_RE, 'negation')
  if (parsed.intent === 'price' || parsed.question) add(QUESTION_RE, 'question')

  ranges.sort((a, b) => a.start - b.start || b.end - a.end)
  const kept: typeof ranges = []
  for (const r of ranges) {
    const last = kept[kept.length - 1]
    if (last && r.start < last.end) continue // overlapping: the earlier, longer match wins
    kept.push(r)
  }
  const out: Segment[] = []
  let at = 0
  for (const r of kept) {
    if (r.start > at) out.push({ text: text.slice(at, r.start) })
    out.push({ text: text.slice(r.start, r.end), kind: r.kind })
    at = r.end
  }
  if (at < text.length) out.push({ text: text.slice(at) })
  return out
}

/** The parse result as short chips: code, ×qty, size, colour. */
export function parsedChips(parsed: LiveParsed | null | undefined): Array<{ kind: TokenKind; label: string }> {
  if (!parsed) return []
  const chips: Array<{ kind: TokenKind; label: string }> = []
  const codes = parsed.codes?.length ? parsed.codes : parsed.code ? [parsed.code] : []
  for (const c of codes) chips.push({ kind: 'code', label: c })
  if (parsed.qty && (parsed.qty_explicit || parsed.qty > 1)) chips.push({ kind: 'qty', label: `×${parsed.qty}` })
  if (parsed.size) chips.push({ kind: 'size', label: parsed.size })
  if (parsed.color) chips.push({ kind: 'color', label: parsed.color })
  if (parsed.negated) chips.push({ kind: 'negation', label: 'said no' })
  return chips
}

/** Demo comments for the simulator, built from the session's own codes. */
export function sampleComments(codes: string[], currentCode: string): string[] {
  const a = codes[0] ?? currentCode ?? 'A1'
  const b = codes[1] ?? a
  const c = codes[2] ?? b
  return [`${a} M 2ta`, `${b} dam koto?`, 'nibo', `#${c.toLowerCase()} L kalo`, `${b} ১টা নিবো`, `${a} lagbe na`, 'Z99 ekta']
}
