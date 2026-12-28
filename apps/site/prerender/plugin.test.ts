// @vitest-environment node
/** The real `vite build` of the site: static pages only, the hashed stylesheet, the host files from deploy/web. */
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import { afterAll, describe, expect, it } from 'vitest'
import { securityHeaders } from '../../../deploy/web/headers'
import { renderCaddySite, referenceTarget } from '../../../deploy/web/hosts'
import { contentTypeOf, siteOptions } from './plugin'

const root = fileURLToPath(new URL('..', import.meta.url))
const work = mkdtempSync(join(tmpdir(), 'owletly-site-'))
afterAll(() => rmSync(work, { recursive: true, force: true }))

const files = (dir: string): string[] =>
  (readdirSync(dir, { recursive: true }) as string[]).filter((f) => statSync(join(dir, f)).isFile()).map((f) => f.split('\\').join('/'))

describe('vite build', () => {
  it('writes the pages, the hashed CSS and fonts, no script; dist/_headers and the edge files from deploy/web', async () => {
    const outDir = join(work, 'dist')
    const edge = join(work, 'edge')
    process.env.OWLETLY_EDGE_OUT = edge
    try {
      await build({ root, configFile: join(root, 'vite.config.ts'), logLevel: 'silent', build: { outDir, emptyOutDir: true } })
    } finally {
      delete process.env.OWLETLY_EDGE_OUT
    }
    const out = files(outDir).sort()
    for (const p of ['index.html', '404.html', 'pricing/index.html', 'legal/index.html', 'legal/terms/index.html', 'legal/privacy/index.html', 'legal/security/index.html', '.well-known/security.txt', 'security.txt', '_headers', 'favicon.svg', 'robots.txt']) expect(out).toContain(p)
    // RFC 9116: the contact file is plain text, with the build's expiry six months out
    const securityTxt = readFileSync(join(outDir, '.well-known/security.txt'), 'utf8')
    expect(securityTxt).toBe(readFileSync(join(outDir, 'security.txt'), 'utf8'))
    expect(securityTxt).toMatch(/^# Owletly security contact \(RFC 9116\)/)
    expect(securityTxt).toContain('Contact: mailto:security@owletly.com\n')
    const expires = new Date(/^Expires: (\S+)$/m.exec(securityTxt)![1]!)
    expect(expires.getTime() - Date.now()).toBeGreaterThan(150 * 24 * 3600 * 1000)
    expect(expires.getTime() - Date.now()).toBeLessThan(366 * 24 * 3600 * 1000)
    // the pricing page's generated stylesheet (selection and currency rules), linked from that page only
    const pricingCss = out.filter((f) => /^assets\/pricing-[0-9a-f]{10}\.css$/.test(f))
    expect(pricingCss).toHaveLength(1)
    expect(readFileSync(join(outDir, 'pricing/index.html'), 'utf8')).toContain(`<link rel="stylesheet" href="/${pricingCss[0]}">`)
    expect(readFileSync(join(outDir, 'index.html'), 'utf8')).not.toContain(pricingCss[0])
    expect(out.filter((f) => f.endsWith('.js'))).toEqual([]) // the entry chunk is dropped
    const css = out.filter((f) => /^assets\/entry-[\w-]+\.css$/.test(f))
    expect(css).toHaveLength(1)
    expect(out.some((f) => /^assets\/poppins-latin-600-normal-[\w-]+\.woff2$/.test(f))).toBe(true)
    for (const page of out.filter((f) => f.endsWith('.html'))) {
      const doc = readFileSync(join(outDir, page), 'utf8')
      expect(doc, page).toContain(`<link rel="stylesheet" href="/${css[0]}">`)
      expect(doc, page).not.toMatch(/<script/i)
    }
    const stylesheet = readFileSync(join(outDir, css[0]!), 'utf8')
    expect(stylesheet).toMatch(/url\(\/assets\/poppins-latin-600-normal-[\w-]+\.woff2\)/)
    // the headers Netlify / Cloudflare Pages read, and the Caddy body the single-server edge imports
    expect(readFileSync(join(outDir, '_headers'), 'utf8')).toContain(`Content-Security-Policy: ${securityHeaders('site')[0]![1]}`)
    expect(readFileSync(join(edge, 'site', 'site.caddy'), 'utf8')).toBe(renderCaddySite(referenceTarget('site')))
  }, 60_000)

  it('the dev server answers the generated stylesheet as CSS, security.txt as text and the pages as HTML', () => {
    expect(contentTypeOf('assets/pricing-0123456789.css')).toBe('text/css; charset=utf-8')
    expect(contentTypeOf('.well-known/security.txt')).toBe('text/plain; charset=utf-8')
    expect(contentTypeOf('pricing/index.html')).toBe('text/html; charset=utf-8')
  })

  it('reads the legal drafts from kb/legal/drafts and the host name from OWLETLY_EDGE_DOMAIN', () => {
    expect(siteOptions('/repo/apps/site', {})).toEqual({ legalDir: '/repo/kb/legal/drafts', domain: 'owletly.com' })
    expect(siteOptions('/repo/apps/site', { OWLETLY_EDGE_DOMAIN: 'owletly.test', OWLETLY_LEGAL_DIR: '/x/legal' })).toEqual({ legalDir: '/x/legal', domain: 'owletly.test' })
  })

  it('takes the console link from VITE_OWLETLY_CONSOLE_URL, never from the host name (hosting-topology.md WEB-8)', () => {
    expect(siteOptions('/r/apps/site', { VITE_OWLETLY_CONSOLE_URL: 'https://console.example.com/' })).toMatchObject({ consoleUrl: 'https://console.example.com' })
    expect(siteOptions('/r/apps/site', { VITE_OWLETLY_CONSOLE_URL: '' })).not.toHaveProperty('consoleUrl')
    expect(() => siteOptions('/r/apps/site', { VITE_OWLETLY_CONSOLE_URL: 'console.example.com' })).toThrow(/VITE_OWLETLY_CONSOLE_URL/)
  })
})
