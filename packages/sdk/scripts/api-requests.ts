/**
 * The requests the SDK sends (kb/architecture/compaction.md, D-1695): api-surface.txt pins the SDK's types, this pins
 * what its functions do with them. Every exported function whose first parameter is an OwletlyClient (a module
 * object's member such as `crm.createContact`, or a top-level export such as `streamLiveSession`) is called with a
 * recording client, and every member of an exported `…Keys` object (the query keys the console invalidates by) is
 * called too. Each call is made twice when the function has optional parameters: `min` with the required ones only,
 * `all` with every one. An argument is a probe: a stand-in that prints as `{name}`, gives `{name.key}` for any member
 * read and spreads into the members its declared type has, so the record shows which argument went where. Written
 * per call: every client method called with its arguments (method, path, body, query and options, `{res}` for what a
 * previous call answered) and what the function returned or threw. A changed path, a dropped `idempotencyKey: true`,
 * a query key renamed, a body built differently or `{ ...opts, x }` turned into `{ x, ...opts }` prints differently.
 *
 * The snapshot is api-requests.txt in the package; src/api-requests.test.ts fails on any difference. Regenerate it
 * only when the snapshot tool itself was wrong (never during the compaction):
 *
 *   OWLETLY_UPDATE_API_REQUESTS=1 npm test -w @owletly/sdk -- api-requests
 */
import ts from 'typescript'
import { entryPoints, isTest, join, parseConfig } from './api-surface'

interface PlanParam {
  name: string
  optional: boolean
  rest: boolean
  keys: string[] // the members of its declared type (what a spread of it yields)
  array?: PlanParam // an array (always, never only maybe): its element
}

interface PlanItem {
  entry: string // ".", "./modules/crm"
  source: string // "src/modules/crm.ts"
  path: string[] // ["crm", "createContact"] or ["streamLiveSession"]
  kind: 'client' | 'keys'
  params: PlanParam[] // after the client for kind client
}

/** Reads, from the types, which exports to call and with what parameters. */
function requestPlan(pkgDir: string): PlanItem[] {
  pkgDir = ts.sys.resolvePath(pkgDir)
  const parsed = parseConfig(pkgDir)
  const program = ts.createProgram(
    parsed.fileNames.filter((f) => f.includes('/src/') && !isTest(f)),
    { ...parsed.options, noEmit: true },
  )
  const checker = program.getTypeChecker()
  const isClient = (p: ts.Symbol | undefined) => !!p && /\bOwletlyClient\b/.test(checker.typeToString(checker.getTypeOfSymbol(p)))
  const keysOf = (t: ts.Type): string[] => {
    t = checker.getNonNullableType(t)
    const parts = t.isUnion() ? t.types : [t]
    const keys: string[] = []
    for (const m of parts) {
      if (!(m.flags & ts.TypeFlags.Object) || checker.isArrayType(m) || checker.isTupleType(m)) continue
      if (checker.getSignaturesOfType(m, ts.SignatureKind.Call).length > 0) continue
      for (const p of checker.getPropertiesOfType(m)) if (!keys.includes(p.name)) keys.push(p.name)
    }
    return keys
  }
  const elementOf = (name: string, t: ts.Type): PlanParam | undefined => {
    t = checker.getNonNullableType(t)
    if (!checker.isArrayType(t)) return undefined
    const [elem] = checker.getTypeArguments(t as ts.TypeReference)
    if (!elem) return undefined
    return { name: `${name}[0]`, optional: false, rest: false, keys: keysOf(elem), array: elementOf(`${name}[0]`, elem) }
  }
  const params = (sig: ts.Signature, skip: number): PlanParam[] =>
    sig.getParameters().slice(skip).map((p) => {
      const d = p.valueDeclaration
      const decl = d && ts.isParameter(d) ? d : undefined
      const t = checker.getTypeOfSymbol(p)
      return {
        name: p.name,
        optional: !!(decl?.questionToken || decl?.initializer || decl?.dotDotDotToken),
        rest: !!decl?.dotDotDotToken,
        keys: keysOf(t),
        array: decl?.dotDotDotToken ? undefined : elementOf(p.name, t),
      }
    })
  const out: PlanItem[] = []
  for (const entry of entryPoints(pkgDir)) {
    const sf = program.getSourceFile(join(pkgDir, entry.source))
    const mod = sf && checker.getSymbolAtLocation(sf)
    if (!mod) throw new Error(`api-requests: no module for ${entry.source}`)
    for (const exp of checker.getExportsOfModule(mod)) {
      const sym = exp.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(exp) : exp
      if (!(sym.flags & ts.SymbolFlags.Value)) continue
      const t = checker.getTypeOfSymbol(sym)
      const [sig] = checker.getSignaturesOfType(t, ts.SignatureKind.Call)
      const base = { entry: entry.name, source: entry.source }
      if (/^use[A-Z]/.test(exp.name)) continue // a React hook runs inside a component only (react.test.tsx)
      if (sig) {
        if (isClient(sig.getParameters()[0])) out.push({ ...base, path: [exp.name], kind: 'client', params: params(sig, 1) })
        continue
      }
      if (!(t.flags & ts.TypeFlags.Object)) continue
      for (const m of checker.getPropertiesOfType(t)) {
        const [msig] = checker.getSignaturesOfType(checker.getTypeOfSymbol(m), ts.SignatureKind.Call)
        if (!msig) continue
        if (exp.name.endsWith('Keys')) out.push({ ...base, path: [exp.name, m.name], kind: 'keys', params: params(msig, 0) })
        else if (isClient(msig.getParameters()[0])) out.push({ ...base, path: [exp.name, m.name], kind: 'client', params: params(msig, 1) })
      }
    }
  }
  return out
}

// ── probes ─────────────────────────────────────────────────────────────────────────────────────

const labels = new WeakMap<object, string>()
let applied: string[] | undefined // where a call of a probe is written (the record being made)

/** A stand-in value printed as {label}: any member read is a probe too, a call gives {label()}. */
function probe(label: string, keys: string[] = []): unknown {
  const children = new Map<PropertyKey, unknown>()
  const child = (k: PropertyKey) => {
    if (!children.has(k)) children.set(k, probe(`${label}.${String(k)}`))
    return children.get(k)
  }
  const p = new Proxy(() => {}, {
    get(_t, k) {
      if (k === Symbol.toPrimitive) return () => `{${label}}`
      if (k === 'toString' || k === 'valueOf') return () => `{${label}}`
      if (k === 'then' || k === 'toJSON' || typeof k === 'symbol') return undefined
      return child(k)
    },
    has: (_t, k) => keys.includes(String(k)),
    ownKeys: () => keys,
    getOwnPropertyDescriptor: (_t, k) =>
      keys.includes(String(k)) ? { value: child(k), enumerable: true, configurable: true, writable: true } : undefined,
    apply: (_t, _this, args: unknown[]) => {
      applied?.push(`{${label}}(${args.map((a) => show(a)).join(', ')})`)
      return probe(`${label}()`)
    },
  })
  labels.set(p, label)
  return p
}

/** A value as the record writes it: a probe by its label, an object by its members (undefined left out, as JSON does). */
function show(v: unknown, depth = 0): string {
  if (v === undefined) return 'undefined'
  if (v === null) return 'null'
  if ((typeof v === 'object' || typeof v === 'function') && labels.has(v)) return `{${labels.get(v)}}`
  if (typeof v === 'string') return JSON.stringify(v)
  if (typeof v === 'number' || typeof v === 'boolean' || typeof v === 'bigint') return String(v)
  if (typeof v === 'function') return 'fn'
  if (depth > 6) return '…'
  if (v instanceof Promise) return 'promise'
  if (Array.isArray(v)) return `[${v.map((x) => show(x, depth + 1)).join(',')}]`
  const o = v as Record<string, unknown>
  if (typeof o[Symbol.asyncIterator as unknown as string] === 'function') return 'async iterator'
  const proto = Object.getPrototypeOf(v)
  if (proto !== Object.prototype && proto !== null) {
    const name = (proto?.constructor as { name?: string } | undefined)?.name ?? 'object'
    if (v instanceof URLSearchParams || v instanceof FormData) return `${name}(${show([...v.entries()], depth + 1)})`
    return name
  }
  const parts = Object.entries(o)
    .filter(([, x]) => x !== undefined)
    .map(([k, x]) => `${k}:${show(x, depth + 1)}`)
  return `{${parts.join(',')}}`
}

// ── the recording client ───────────────────────────────────────────────────────────────────────

const MAX_CALLS = 25

function recorder(log: string[]): unknown {
  let n = 0
  const record = (method: string, args: unknown[]) => {
    while (args.length > 0 && args[args.length - 1] === undefined) args = args.slice(0, -1)
    log.push(`c.${method}(${args.map((a) => show(a)).join(', ')})`)
    if (++n > MAX_CALLS) throw new Error(`api-requests: more than ${MAX_CALLS} calls`)
    return probe(n === 1 ? 'res' : `res${n}`)
  }
  const client: Record<string, unknown> = { baseUrl: 'https://api.owletly.example' }
  for (const m of ['request', 'get', 'post', 'put', 'patch', 'delete', 'page']) {
    client[m] = (...args: unknown[]) => Promise.resolve(record(m, args))
  }
  client.paginate = (...args: unknown[]) => {
    record('paginate', args)
    return (async function* () {})()
  }
  return client
}

const settle = (v: unknown): Promise<{ value?: unknown; error?: unknown; pending?: boolean }> => {
  if (!(v instanceof Promise)) return Promise.resolve({ value: v })
  return Promise.race([
    v.then(
      (value) => ({ value }),
      (error) => ({ error }),
    ),
    new Promise<{ pending: boolean }>((r) => setTimeout(() => r({ pending: true }), 300)),
  ])
}

/** Calls every planned function (load gives an entry's module) and prints the record. */
export async function apiRequests(pkgDir: string, load: (source: string) => Promise<Record<string, unknown>>): Promise<string> {
  const plan = requestPlan(pkgDir)
  // a function two entry points export (the root re-exports modules) is printed once, under its module
  const order = (e: string) => (e === '.' ? 1 : 0)
  plan.sort((a, b) => order(a.entry) - order(b.entry) || (a.entry < b.entry ? -1 : a.entry > b.entry ? 1 : 0))
  const seen = new Map<string, unknown>() // name → the function printed under it
  const blocks: string[] = []
  let calls = 0
  for (const item of plan) {
    const mod = await load(item.source)
    let fn: unknown = mod
    for (const k of item.path) fn = (fn as Record<string, unknown> | undefined)?.[k]
    if (typeof fn !== 'function') throw new Error(`api-requests: ${item.entry} ${item.path.join('.')} is no function`)
    const name = item.path.join('.')
    if (seen.get(name) === fn) continue
    seen.set(name, fn)
    const sig = item.params.map((p) => `${p.rest ? '...' : ''}${p.name}${p.optional && !p.rest ? '?' : ''}`)
    const head = `${item.path.join('.')}(${[...(item.kind === 'client' ? ['c'] : []), ...sig].join(', ')})  ${item.entry}`
    const lines: string[] = [head]
    const variants: [string, boolean][] = item.params.some((p) => p.optional) ? [['min', false], ['all', true]] : [['call', true]]
    for (const [name, all] of variants) {
      const arg = (p: PlanParam): unknown => (p.array ? [arg(p.array)] : probe(p.name, p.keys))
      const args = item.params.filter((p) => all || !p.optional).map(arg)
      const log: string[] = []
      applied = log
      let res: { value?: unknown; error?: unknown; pending?: boolean }
      try {
        res = await settle((fn as (...a: unknown[]) => unknown)(...(item.kind === 'client' ? [recorder(log)] : []), ...args))
      } catch (error) {
        res = { error }
      }
      applied = undefined
      calls++
      for (const l of log) lines.push(`  ${name} > ${l}`)
      if (res.pending) lines.push(`  ${name} pending`)
      else if (res.error !== undefined) {
        const e = res.error as { name?: string; message?: string }
        lines.push(`  ${name} ! ${e?.name ?? 'Error'}: ${e?.message ?? String(e)}`)
      } else lines.push(`  ${name} = ${show(res.value)}`)
    }
    blocks.push(lines.join('\n'))
  }
  return (
    '# GENERATED by src/api-requests.test.ts (do not edit): OWLETLY_UPDATE_API_REQUESTS=1 npm test -w @owletly/sdk -- api-requests\n' +
    `# ${blocks.length} functions, ${calls} calls: NAME(params; ? optional)  ENTRY, then per call (min: required arguments only,\n` +
    '#   all: every argument; call: no optional ones) > a client method (or a probe) called, = what it returned, ! what it\n' +
    '#   threw; an array argument is [one probe]; a function the result holds is "fn" (not called); React hooks are left out\n' +
    '#   {name} = a probe (an argument, {name.key} one of its members, {res} what the client answered)\n' +
    blocks.sort().join('\n') +
    '\n'
  )
}

export const requestsFile = (pkgDir: string) => join(ts.sys.resolvePath(pkgDir), 'api-requests.txt')

/**
 * How got differs from want, "" when equal: a line that does not start with a space heads a block (a function with
 * its calls), and a changed line is reported under its head (up to 20 places).
 */
export function blockDiff(want: string, got: string): string {
  if (want === got) return ''
  const split = (s: string) => {
    const blocks = new Map<string, string[]>()
    let head = ''
    for (const l of s.split('\n')) {
      if (l === '' || l.startsWith(' ')) blocks.set(head, [...(blocks.get(head) ?? []), l])
      else blocks.set((head = l), blocks.get(l) ?? [])
    }
    return blocks
  }
  const minus = (a: string[], b: string[]) => {
    const left = new Map<string, number>()
    for (const l of b) left.set(l, (left.get(l) ?? 0) + 1)
    return a.filter((l) => {
      const n = left.get(l) ?? 0
      if (n > 0) left.set(l, n - 1)
      return n === 0
    })
  }
  const w = split(want)
  const g = split(got)
  const out: string[] = []
  for (const h of w.keys()) if (!g.has(h)) out.push(`- ${h}`)
  for (const [h, lines] of g) {
    const before = w.get(h)
    if (before === undefined) {
      out.push(`+ ${h}`)
      continue
    }
    const changed = [...minus(before, lines).map((l) => `  - ${l}`), ...minus(lines, before).map((l) => `  + ${l}`)]
    if (changed.length > 0) out.push(`  ${h}`, ...changed)
  }
  return out.length > 0 ? out.slice(0, 60).join('\n') : 'the same lines in another order'
}
