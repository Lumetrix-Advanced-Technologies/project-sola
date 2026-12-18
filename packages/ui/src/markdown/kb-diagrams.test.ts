import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * The knowledge base's diagrams draw in the ops console (`apps/ops` renders `kb/**` through this package's
 * `Mermaid`, ADR-0020). This is the "Mermaid blocks parse" check of the planned kb-lint (kb/README.md §5): every
 * ```mermaid block in `kb/**` and the root README parses with the mermaid the renderer loads, uses only the D-060 types,
 * and keeps `;` and `#` out of its text (kb/README.md §4.7: `;` ends a Mermaid statement). BUG-0425: the second
 * diagram of modules/play.md §3.3 had `BEGIN; lock …` in a sequence label and showed its source instead of drawing;
 * modules/books.md §3 had a `;` in a transition label; ai.md §7.3 named a flowchart node `call`, a Mermaid keyword.
 */
// the repository root (packages/ui/src/markdown → four levels up); a path, since Vite rewrites `new URL(…, import.meta.url)`
const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../../..')
const TYPES = ['flowchart', 'sequenceDiagram', 'stateDiagram-v2']
// product/roadmap.md §1 is a gantt chart: it predates D-060 and is the one recorded exception (kb/README.md §5)
const TYPE_EXCEPTIONS: Record<string, string> = { 'kb/product/roadmap.md': 'gantt' }

interface Block {
  file: string
  line: number // of the block's first line
  code: string
}

function markdownFiles(dir: string): string[] {
  const out: string[] = []
  for (const e of readdirSync(join(ROOT, dir), { withFileTypes: true })) {
    const path = `${dir}${e.name}`
    if (e.isDirectory()) out.push(...markdownFiles(`${path}/`))
    else if (e.name.endsWith('.md')) out.push(path)
  }
  return out
}

function blocks(): Block[] {
  const out: Block[] = []
  for (const file of [...markdownFiles('kb/'), 'README.md']) {
    let line = 0 // of the open block's first line, 0 outside a block
    let body: string[] = []
    for (const [i, text] of readFileSync(join(ROOT, file), 'utf8').split('\n').entries()) {
      if (!line) {
        if (/^\s*```mermaid\s*$/.test(text)) [line, body] = [i + 2, []]
      } else if (/^\s*```\s*$/.test(text)) {
        out.push({ file, line, code: body.join('\n') })
        line = 0
      } else body.push(text)
    }
  }
  return out
}

const hasKB = existsSync(join(ROOT, 'kb', 'README.md'))

describe.skipIf(!hasKB)('knowledge-base diagrams', () => {
  const all = hasKB ? blocks() : []

  it('finds the diagrams', () => {
    expect(all.length).toBeGreaterThan(50)
  })

  it('parse with the renderer’s mermaid', async () => {
    const mermaid = (await import('mermaid')).default
    mermaid.initialize({ startOnLoad: false, securityLevel: 'strict' })
    const failed: string[] = []
    for (const b of all) {
      try {
        await mermaid.parse(b.code)
      } catch (e) {
        failed.push(`${b.file}:${b.line}: ${(e instanceof Error ? e.message : String(e)).split('\n')[0]}`)
      }
    }
    expect(failed).toEqual([])
  }, 60_000)

  it('use only flowchart, sequenceDiagram and stateDiagram-v2 (D-060)', () => {
    const other = all
      .map((b) => ({ b, type: b.code.trim().split(/\s/)[0] ?? '' }))
      .filter(({ b, type }) => !TYPES.includes(type) && TYPE_EXCEPTIONS[b.file] !== type)
      .map(({ b, type }) => `${b.file}:${b.line}: ${type}`)
    expect(other).toEqual([])
  })

  it('keep ; and # out of the diagram text (kb/README.md §4.7)', () => {
    const bad = all.flatMap((b) =>
      b.code
        .split('\n')
        .map((line, n) => ({ line, n }))
        .filter(({ line }) => /[;#]/.test(line))
        .map(({ line, n }) => `${b.file}:${b.line + n}: ${line.trim()}`),
    )
    expect(bad).toEqual([])
  })
})
