// @vitest-environment node
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * public/site.webmanifest under a base path (hosting-topology.md WEB-7): every URL in it is relative, so the browser
 * resolves it against the manifest's own URL (`<base>site.webmanifest`). At the root that gives exactly the old
 * root-absolute values.
 */
const manifest = JSON.parse(readFileSync(join(fileURLToPath(new URL('.', import.meta.url)), '../../public/site.webmanifest'), 'utf8')) as {
  start_url: string
  scope: string
  icons: { src: string }[]
  shortcuts: { url: string; icons: { src: string }[] }[]
}
const urls = [manifest.start_url, manifest.scope, ...manifest.icons.map((i) => i.src), ...manifest.shortcuts.flatMap((s) => [s.url, ...s.icons.map((i) => i.src)])]

describe('the web app manifest (WEB-7)', () => {
  it('names no root-absolute URL', () => {
    for (const u of urls) expect(u, u).not.toMatch(/^\/|^[a-z]+:/i)
  })

  it('resolves under the root as before and under a base inside it', () => {
    const at = (base: string) => urls.map((u) => new URL(u, new URL('site.webmanifest', base)).pathname)
    expect(at('https://app.example.com/')).toEqual(['/', '/', '/icon-192.png', '/icon-512.png', '/icon-maskable-192.png', '/icon-maskable-512.png', '/pos', '/icon-192.png'])
    for (const p of at('https://cdn.example.com/app/')) expect(p.startsWith('/app/')).toBe(true)
  })
})
