// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * N-07, BUG-0981: a placeholder person's email address uses a reserved domain (RFC 2606 / RFC 6761: example.com,
 * example.org, example.net, *.example, *.test, *.invalid, *.localhost; .local and .internal for private names) or
 * Owletly's own, never a domain someone may own (a@b.co and a.b@x.com were). Tests count too, since their addresses are
 * copied into pages and runbooks. The shared packages (this one and @owletly/sdk, whose tsconfig has no Node types) are
 * checked here; the console, ops and owletly-core have their own guards with the same reserved rule.
 */
const RESERVED_TLDS = ['example', 'test', 'invalid', 'localhost', 'local', 'internal']
const RESERVED_DOMAINS = ['owletly.com', 'example.com', 'example.org', 'example.net']
const STORE_DOMAINS = ['myshopify.com']

function reservedDomain(domain: string): boolean {
  const d = domain.toLowerCase()
  const under = (r: string) => d === r || d.endsWith(`.${r}`)
  return RESERVED_TLDS.includes(d.split('.').at(-1)!) || RESERVED_DOMAINS.some(under) || STORE_DOMAINS.some((r) => d.endsWith(`.${r}`))
}

// An email address, and the malformed ones tests feed validators (a bare @x.com, a doubled a@@b.com).
const EMAIL = /[A-Za-z0-9._%+-]*@+((?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,})\b/g
// A URL's scheme://userinfo@. The host after that '@' is a server, not an address's domain (https://user:pw@host), but
// the userinfo may hold a percent-encoded address (smtps://u%40x.com:pw@host).
const URL_USERINFO = /([A-Za-z][A-Za-z0-9+.-]*:\/\/[A-Za-z0-9._~%!$&*+=:;-]*)@/g

/** The addresses on a domain someone may own that one line names. */
function placeholders(line: string): string[] {
  const scan = line.replace(URL_USERINFO, '$1 ').replaceAll('%40', '@')
  return [...scan.matchAll(EMAIL)].filter((m) => !reservedDomain(m[1]!)).map((m) => m[0])
}

describe('placeholder email addresses use reserved domains (N-07, BUG-0981)', () => {
  const packages = fileURLToPath(new URL('../..', import.meta.url))
  const self = fileURLToPath(import.meta.url)
  const files: string[] = []
  const walk = (dir: string) => {
    for (const f of readdirSync(dir)) {
      const p = join(dir, f)
      if (statSync(p).isDirectory()) walk(p)
      else if (/\.(tsx?|json|md)$/.test(f) && p !== self) files.push(p)
    }
  }
  walk(join(packages, 'ui', 'src'))
  walk(join(packages, 'sdk', 'src'))

  it('knows a reserved domain from a real-looking one', () => {
    for (const d of ['example.com', 'dhakathreads.test', 'mail.owletly.com', 'owletly.local', 'db.internal', 'b.example', 'my-store.myshopify.com'])
      expect(reservedDomain(d), d).toBe(true)
    for (const d of ['business.com', 'x.com', 'b.co', 'myshopify.com', 'example.co', 'owletly.com.bd']) expect(reservedDomain(d), d).toBe(false)
  })

  it('finds malformed and percent-encoded addresses, and lets URL credentials through (BUG-0981)', () => {
    expect(placeholders(`fill(input, 'a@b.co'); initials('a.b@x.com')`)).toEqual(['a@b.co', 'a.b@x.com'])
    expect(placeholders(`{ '@x.com': false, 'a@@b.com': false }`)).toEqual(['@x.com', 'a@@b.com'])
    expect(placeholders(`'smtps://u%40x.com:pw@mail.owletly.com', '/v1/invite?email=a%40b.co'`)).toEqual(['u@x.com', 'a@b.co'])
    expect(placeholders(`'//x@gmail.com is no URL'`)).toEqual(['x@gmail.com'])
    expect(
      placeholders(
        `'https://user:pw@invoice.stripe.com/i/1', 'https://user@cdn.shop.example/a.glb', 'postgres://app:s3cret@db.internal:5432/x', 'smtps://u%40mail.example:pw@smtp.gmail.com'`,
      ),
    ).toEqual([])
    expect(placeholders(`'owner@dhakathreads.test', 'ops@owletly.com', 'user@my-store.myshopify.com', 'a@@b.example', '@x.example', '%40s'`)).toEqual([])
  })

  it('no email address in the ui or sdk sources or tests names a domain someone may own', () => {
    const found: string[] = []
    for (const file of files) {
      readFileSync(file, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          for (const addr of placeholders(line)) found.push(`${relative(packages, file)}:${i + 1} ${addr}`)
        })
    }
    expect(files.filter((f) => f.startsWith(join(packages, 'sdk', 'src'))).length).toBeGreaterThan(20)
    expect(files.length).toBeGreaterThan(80)
    expect(found).toEqual([])
  })
})
