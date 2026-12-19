// @vitest-environment node
/**
 * deploy/web on Vercel (kb/runbooks/web-hosting.md §3.2): vercel.json in an app's Root Directory, rendered from
 * headers.ts like every other host config. apps/site/vercel.json is a file snapshot: generated, do not edit; after an
 * intended change run `npx vitest run -u ../../deploy/web` in apps/ops and review the diff. Runs with the ops tests.
 */
import { describe, expect, it } from 'vitest'
import { ASSET_CACHE, WEB_APPS } from './headers.js'
import { hostTarget, renderVercel, vercelBuildOf } from './hosts.js'

type Rule = { source: string; destination?: string; headers?: { key: string; value: string }[] }
type Config = { framework: null; installCommand: string; buildCommand: string; outputDirectory: string; headers: Rule[]; rewrites?: Rule[] }
const parse = (text: string) => JSON.parse(text) as Config
const matches = (r: Rule, path: string) => new RegExp(`^${r.source}$`).test(path)

describe('vercel.json', () => {
  it('apps/site/vercel.json is the rendered config (owletly.com on Vercel)', async () => {
    await expect(renderVercel(hostTarget('site'))).toMatchFileSnapshot('../../apps/site/vercel.json')
  })

  it.each(WEB_APPS)('%s: the full production header set on every path, exactly once, and the year-long cache on /assets/ only', (app) => {
    const t = hostTarget(app)
    const c = parse(renderVercel(t))
    const at = (path: string) => c.headers.filter((r) => matches(r, path)).flatMap((r) => r.headers!.map((h) => [h.key, h.value]))
    for (const path of ['/', '/index.html', '/deep/link', '/assets/index-abc.js']) {
      const got = at(path)
      expect(got.filter(([k]) => k !== 'Cache-Control'), path).toEqual(t.headers)
      expect(new Set(got.map(([k]) => k!.toLowerCase())).size, path).toBe(got.length)
    }
    expect(at('/assets/index-abc.js')).toContainEqual(['Cache-Control', ASSET_CACHE])
    expect(at('/deep/link').some(([k]) => k === 'Cache-Control')).toBe(false)
  })

  it('single-page apps open every deep link; the static site answers an unknown path with its 404 page', () => {
    for (const app of ['console', 'ops', 'checkout'] as const) expect(parse(renderVercel(hostTarget(app))).rewrites).toEqual([{ source: '/(.*)', destination: '/index.html' }])
    expect(parse(renderVercel(hostTarget('site'))).rewrites).toBeUndefined()
  })

  it('builds from the repo root (npm workspaces) into the app’s dist/', () => {
    const c = parse(renderVercel(hostTarget('site')))
    expect(c).toMatchObject({ framework: null, ...vercelBuildOf('site') })
    expect(c.buildCommand).toBe('cd ../.. && npm run build -w @owletly/site')
    expect(c.outputDirectory).toBe('dist')
  })
})
