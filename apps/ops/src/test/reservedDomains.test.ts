// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * N-07: a placeholder person's email address uses a reserved domain (RFC 2606 / RFC 6761: example.com, example.org,
 * example.net, *.example, *.test, *.invalid, *.localhost; .local for this machine) or Owletly's own, never a domain
 * someone may own: the alpha page's placeholders were mina@ and rafi@ on a real-looking shop's .com, bundled into the
 * public demo. Tests count too, since their addresses are copied into pages and runbooks.
 */
const RESERVED_TLDS = ['example', 'test', 'invalid', 'localhost', 'local']
const RESERVED_DOMAINS = ['owletly.com', 'example.com', 'example.org', 'example.net']

function reservedDomain(domain: string): boolean {
  const d = domain.toLowerCase()
  return RESERVED_TLDS.includes(d.split('.').at(-1)!) || RESERVED_DOMAINS.some((r) => d === r || d.endsWith(`.${r}`))
}

describe('placeholder email addresses use reserved domains (N-07)', () => {
  const src = fileURLToPath(new URL('..', import.meta.url))
  const self = fileURLToPath(import.meta.url)
  const files: string[] = []
  const walk = (dir: string) => {
    for (const f of readdirSync(dir)) {
      const p = join(dir, f)
      if (statSync(p).isDirectory()) walk(p)
      else if (/\.tsx?$/.test(f) && p !== self) files.push(p)
    }
  }
  walk(src)

  it('knows a reserved domain from a real-looking one', () => {
    for (const d of ['rangpur-crafts.example', 'shop.test', 'mail.owletly.com', 'owletly.local', 'x.example.com']) expect(reservedDomain(d), d).toBe(true)
    for (const d of ['rangpur-crafts.com', 'shop.com', 'b.co', 'owletly.com.bd', 'example.co']) expect(reservedDomain(d), d).toBe(false)
  })

  it('no email address in the ops sources or tests names a domain someone may own', () => {
    const found: string[] = []
    for (const file of files) {
      readFileSync(file, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          for (const m of line.matchAll(/[A-Za-z0-9._%+-]+@((?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,})\b/g)) {
            if (!reservedDomain(m[1]!)) found.push(`${relative(src, file)}:${i + 1} ${m[0]}`)
          }
        })
    }
    expect(files.length).toBeGreaterThan(50)
    expect(found).toEqual([])
  })
})
