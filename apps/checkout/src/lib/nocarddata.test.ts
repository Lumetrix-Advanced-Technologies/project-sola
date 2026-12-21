import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * ADR-0021 Confirmation, "No card data": Owletly is SAQ A, so no app may ever render an input that collects a card
 * number, expiry or CVC. Card entry happens only on the provider-hosted page (Stripe Checkout) the shopper is sent
 * to. This scans every app's sources for the markers of a card field.
 */
const APPS = resolve(__dirname, '../../..')
const CARD_FIELD = [
  /autocomplete\s*=\s*["'{]\s*["']?cc-/i, // autocomplete="cc-number" / autoComplete={'cc-csc'}
  /\bname\s*=\s*["']card/i, // name="cardNumber"
  /\bname\s*=\s*["'](cvc|cvv|pan)\b/i,
  /inputMode\s*=\s*["']numeric["'][^>]*placeholder\s*=\s*["']\d{4}\s?\d{4}\s?\d{4}/i, // a 16-digit placeholder
]

function sources(dir: string): string[] {
  const out: string[] = []
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === 'dist') continue
    const p = join(dir, name)
    if (statSync(p).isDirectory()) out.push(...sources(p))
    else if (/\.(tsx?|jsx?|html)$/.test(name) && !/\.test\.tsx?$/.test(name)) out.push(p)
  }
  return out
}

describe('no card data in any app (ADR-0021, SAQ A)', () => {
  const files = readdirSync(APPS)
    .map((a) => join(APPS, a, 'src'))
    .filter((d) => {
      try {
        return statSync(d).isDirectory()
      } catch {
        return false
      }
    })
    .flatMap(sources)

  it('scans the apps', () => {
    expect(files.length).toBeGreaterThan(50)
    expect(files.some((f) => f.includes(`${join('checkout', 'src')}`))).toBe(true)
  })

  it('has no input that collects card details', () => {
    const hits = files.flatMap((f) => {
      const text = readFileSync(f, 'utf8')
      return CARD_FIELD.filter((re) => re.test(text)).map((re) => `${relative(APPS, f)} matches ${re}`)
    })
    expect(hits).toEqual([])
  })

  it('would catch one', () => {
    expect(CARD_FIELD.some((re) => re.test('<input autoComplete="cc-number" />'))).toBe(true)
    expect(CARD_FIELD.some((re) => re.test('<Input name="cardNumber" />'))).toBe(true)
    expect(CARD_FIELD.some((re) => re.test('<input name="cvc" />'))).toBe(true)
  })
})
