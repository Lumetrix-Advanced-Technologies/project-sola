// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * An ops read that sends the operator's access reason is an audited read of one tenant's data (ops.tenant_data.viewed).
 * It must go through useAuditedQuery / useAuditedPaged (lib/audited.ts), which never hand React Query an AbortSignal:
 * with one, StrictMode's remount cancels the read and sends it again, so one action is audited twice in dev. It happens
 * only on an operator action (never polled), and its key carries the reason it sends (another reason reads again).
 * The behaviour itself: lib/auditedReads.test.tsx.
 */
describe('every ops read that sends the access reason is an audited read', () => {
  const src = fileURLToPath(new URL('..', import.meta.url))
  const files: string[] = []
  const walk = (dir: string) => {
    for (const f of readdirSync(dir)) {
      const p = join(dir, f)
      if (statSync(p).isDirectory()) walk(p)
      else if (/\.tsx?$/.test(f) && !/\.test\.tsx?$/.test(f)) files.push(p)
    }
  }
  walk(src)

  /** Comments blanked out (newlines kept, so line numbers stay right): they may name the hooks. */
  const code = (text: string) => text.replace(/\/\*[\s\S]*?\*\/|^\s*\/\/.*$/gm, (c) => c.replace(/[^\n]/g, ' '))

  /** Every call of one of `hooks` in the ops sources (not its definition): where, its argument text, its file's code. */
  function calls(hooks: string[]) {
    const out: { at: string; args: string; text: string }[] = []
    const re = new RegExp(`(?<!function\\s+)\\b(${hooks.join('|')})\\s*(<[^(]*?>)?\\(`, 'g')
    for (const file of files) {
      const text = code(readFileSync(file, 'utf8'))
      for (const m of text.matchAll(re)) {
        let i = m.index + m[0].length
        for (let depth = 1; depth && i < text.length; i++) depth += text[i] === '(' ? 1 : text[i] === ')' ? -1 : 0
        out.push({ at: `${relative(src, file)}:${text.slice(0, m.index).split('\n').length} ${m[1]}`, args: text.slice(m.index + m[0].length, i - 1), text })
      }
    }
    return out
  }

  it('goes through useAuditedQuery / useAuditedPaged, never a hook that hands it an AbortSignal', () => {
    const plain = calls(['useOwletlyQuery', 'usePaged', 'useQuery', 'useInfiniteQuery', 'useQueries'])
    expect(plain.length).toBeGreaterThan(10) // the scan sees the ops sources
    expect(plain.filter((c) => /\breason\b|accessReason/.test(c.args)).map((c) => c.at)).toEqual([])
  })

  it('and an audited read never reads the signal', () => {
    const audited = calls(['useAuditedQuery', 'useAuditedPaged'])
    expect(audited.length).toBeGreaterThan(10)
    expect(audited.filter((c) => /\bsignal\b/.test(c.args)).map((c) => c.at)).toEqual([])
  })

  /** A call's first argument (the query key) and the rest, split at the first top-level comma. */
  function splitKey(args: string): [key: string, rest: string] {
    let depth = 0
    for (let i = 0; i < args.length; i++) {
      const ch = args[i]!
      if ('([{'.includes(ch)) depth++
      else if (')]}'.includes(ch)) depth--
      else if (ch === ',' && depth === 0) return [args.slice(0, i).trim(), args.slice(i + 1)]
    }
    return [args.trim(), '']
  }

  it('never polls: a refetchInterval only with `audited:`, for the platform-wide form that sends no reason', () => {
    const polled = calls(['useAuditedQuery', 'useAuditedPaged']).filter((c) => /\brefetchInterval\b/.test(c.args))
    expect(polled.length).toBeGreaterThan(0) // Events and Jobs still poll every tenant's rows
    expect(polled.filter((c) => !/\baudited\s*:/.test(c.args)).map((c) => c.at)).toEqual([])
  })

  it('carries the reason it sends in its query key, so another reason is another (audited) read', () => {
    const audited = calls(['useAuditedQuery', 'useAuditedPaged'])
    const missing = audited.filter((c) => {
      const [key, rest] = splitKey(c.args)
      if (!/\breason\s*:/.test(rest)) return false // sends no reason
      // a key held in a variable: its definition in the same file
      const resolved = /^\w+$/.test(key) ? (c.text.match(new RegExp(`\\b(?:const|let) ${key} = ([^\\n]*)`))?.[1] ?? '') : key
      return !/reason/i.test(resolved)
    })
    expect(missing.map((c) => c.at)).toEqual([])
  })
})
