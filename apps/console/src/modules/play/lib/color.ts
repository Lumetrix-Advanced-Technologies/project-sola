/** sRGB hex → relative luminance (WCAG 2.x). Invalid input reads as mid-grey. */
export function luminance(hex: string): number {
  const m = /^#?([0-9a-f]{6})/i.exec(hex.trim())
  if (!m) return 0.2
  const n = parseInt(m[1]!, 16)
  const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((v) => {
    const c = v / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * ch[0]! + 0.7152 * ch[1]! + 0.0722 * ch[2]!
}

export function contrast(a: string, b: string): number {
  const x = luminance(a)
  const y = luminance(b)
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}

/** Ink (#0E2E32, the owletly ink) or white, whichever reads better on `bg`. */
export function textOn(bg: string): 'light' | 'dark' {
  return contrast(bg, '#FFFFFF') >= contrast(bg, '#0E2E32') ? 'light' : 'dark'
}

export function isHex(v: string | undefined | null): v is string {
  return Boolean(v && /^#[0-9a-f]{6}([0-9a-f]{2})?$/i.test(v))
}
