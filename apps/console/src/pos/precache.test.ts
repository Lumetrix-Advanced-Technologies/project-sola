import { describe, expect, it, vi } from 'vitest'
import { POS_NAVIGATION, keepInPrecache, navigationRules, posShellFiles, isBuildAsset, type ShellChunk } from './precache'

describe('the POS app’s precached shell (B4)', () => {
  it('keeps the entry, the /pos pages and what they import; leaves the console’s other lazy pages out', () => {
    const c = (fileName: string, facadeModuleId: string | null, imports: string[] = [], isEntry = false, dynamicImports: string[] = []): ShellChunk => ({
      type: 'chunk',
      fileName,
      facadeModuleId,
      imports,
      isEntry,
      dynamicImports,
    })
    const bundle: Record<string, ShellChunk> = {
      'assets/index.js': c('assets/index.js', '/app/src/main.tsx', ['assets/react.js'], true, ['assets/Ledger.js', 'assets/Sell.js']),
      'assets/CameraScanner.js': c('assets/CameraScanner.js', '/app/src/pos/components/CameraScanner.tsx', [], false, ['assets/zxing.js']),
      'assets/zxing.js': c('assets/zxing.js', '/app/node_modules/@zxing/library/esm/index.js'),
      'assets/react.js': c('assets/react.js', null),
      'assets/Sell.js': c('assets/Sell.js', '/app/src/pos/pages/Sell.tsx', ['assets/ui.js']),
      'assets/ui.js': c('assets/ui.js', null, ['assets/format.js']),
      'assets/format.js': c('assets/format.js', null),
      'assets/Ledger.js': c('assets/Ledger.js', '/app/src/modules/books/pages/Ledger.tsx', ['assets/mermaid.js']),
      'assets/mermaid.js': c('assets/mermaid.js', null),
      'assets/index.css': { type: 'asset', fileName: 'assets/index.css' },
    }
    const shell = posShellFiles(bundle)
    // the camera's zxing reader is a dynamic import of a POS chunk: in; the entry's lazy console pages: out
    expect([...shell].sort()).toEqual(
      ['assets/CameraScanner.js', 'assets/zxing.js', 'assets/format.js', 'assets/index.js', 'assets/react.js', 'assets/Sell.js', 'assets/ui.js'].sort(),
    )
    expect(keepInPrecache('assets/mermaid.js', shell)).toBe(false)
    expect(keepInPrecache('/assets/Sell.js', shell)).toBe(true)
    for (const f of ['index.html', 'assets/index.css', 'icon-192.png', 'site.webmanifest']) expect(keepInPrecache(f, shell)).toBe(true)
  })

  it('answers navigations under /pos only: every other console page comes from the network', () => {
    for (const p of ['/pos', '/pos/', '/pos/r/abc', '/pos/setup']) expect(POS_NAVIGATION.test(p)).toBe(true)
    for (const p of ['/', '/books', '/position', '/posts/1', '/settings/pos']) expect(POS_NAVIGATION.test(p)).toBe(false)
  })

  it('the navigation rules follow the build’s base path (hosting-topology.md WEB-7)', () => {
    const matches = (res: RegExp[], p: string) => res.some((r) => r.test(p))
    // the root: exactly the rules the console always had
    for (const base of ['/', '', './']) {
      const root = navigationRules(base)
      expect(root.navigateFallbackAllowlist).toEqual([POS_NAVIGATION])
      expect(root.navigateFallbackDenylist.map(String)).toEqual([String(/^\/(v1|public|hooks|mcp)\//)])
    }
    for (const base of ['/app/', '/app', 'app/', '/shop/app/']) {
      const b = `/${base.replace(/^\/+|\/+$/g, '')}/`
      const r = navigationRules(base)
      for (const p of ['pos', 'pos/', 'pos/r/abc']) expect(matches(r.navigateFallbackAllowlist, `${b}${p}`), `${base} ${p}`).toBe(true)
      for (const p of ['/pos', `${b}`, `${b}books`, `${b}position`, `${b}settings/pos`]) expect(matches(r.navigateFallbackAllowlist, p), `${base} ${p}`).toBe(false)
      for (const p of ['/v1/x', '/public/v1/x', '/hooks/x/y', '/mcp/', `${b}v1/x`, `${b}mcp/`]) expect(matches(r.navigateFallbackDenylist, p), `${base} ${p}`).toBe(true)
      for (const p of [`${b}pos`, `${b}books`, '/v1']) expect(matches(r.navigateFallbackDenylist, p), `${base} ${p}`).toBe(false)
    }
    // a base with regex characters is matched literally
    expect(navigationRules('/a.b/').navigateFallbackAllowlist[0]!.test('/aXb/pos')).toBe(false)
  })

  it('the runtime cache of hashed assets follows the base too, read from the worker’s own URL (WEB-7)', () => {
    // written into sw.js as text: it must work with no binding from this module
    const serialised = new Function(`return (${isBuildAsset.toString()})`)() as typeof isBuildAsset
    const at = (sw: string, href: string, sameOrigin = true) => {
      vi.stubGlobal('location', new URL(sw))
      try {
        return [isBuildAsset, serialised].map((f) => f({ url: new URL(href), sameOrigin }))
      } finally {
        vi.unstubAllGlobals()
      }
    }
    expect(at('https://app.example.com/sw.js', 'https://app.example.com/assets/index-abc.js')).toEqual([true, true])
    expect(at('https://cdn.example.com/app/sw.js', 'https://cdn.example.com/app/assets/index-abc.js')).toEqual([true, true])
    expect(at('https://cdn.example.com/app/sw.js', 'https://cdn.example.com/assets/index-abc.js')).toEqual([false, false])
    expect(at('https://cdn.example.com/app/sw.js', 'https://cdn.example.com/app/pos')).toEqual([false, false])
    expect(at('https://app.example.com/sw.js', 'https://api.example.com/assets/x.js', false)).toEqual([false, false])
  })
})
