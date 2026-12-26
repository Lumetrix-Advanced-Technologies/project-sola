import { describe, expect, it } from 'vitest'
import { POS_NAVIGATION, keepInPrecache, posShellFiles, type ShellChunk } from './precache'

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
})
