/**
 * Tiny HTML helpers for the pre-rendered site: escaping, and a tagged template whose interpolations are escaped unless
 * they are already `Html` (so page code can nest fragments without ever concatenating untrusted text into markup).
 */

/** Markup that is already safe: produced by `html` or by the markdown renderer. */
export class Html {
  constructor(readonly value: string) {}
  toString(): string {
    return this.value
  }
}

const ESC: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }

export const escapeHtml = (s: string): string => s.replace(/[&<>"']/g, (c) => ESC[c]!)

type Part = Html | string | number | false | null | undefined | readonly Part[]

function part(v: Part): string {
  if (v === false || v === null || v === undefined) return ''
  if (v instanceof Html) return v.value
  if (Array.isArray(v)) return v.map(part).join('')
  return escapeHtml(String(v))
}

export function html(strings: TemplateStringsArray, ...values: Part[]): Html {
  let out = strings[0]!
  values.forEach((v, i) => (out += part(v) + strings[i + 1]!))
  return new Html(out)
}

/** Trusted markup as is (the generated SVG and the markdown renderer's output only). */
export const raw = (s: string): Html => new Html(s)
