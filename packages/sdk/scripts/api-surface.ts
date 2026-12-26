/**
 * The public declaration surface of a workspace package (kb/architecture/compaction.md, D-1695): the proof that the
 * line-of-code reduction changes no public SDK or UI type. It compiles the package's sources (tests left out) the way
 * `tsc --declaration --emitDeclarationOnly` does, into memory, type-checks the emitted declarations alone, and prints
 * every export of every entry point in package.json `exports`, structurally: a type by its members (sorted, inherited
 * ones included), a function by its signatures, a value by its type. A type an entry point exports is referred to by
 * its name; every other type (a module's private `type Opts`, `Omit<…>`, an inline object) is written out where it is
 * used, member by member, however deep, so two ways of writing the same type print the same and a change inside a
 * private type shows wherever it reaches the surface. A renamed, added, removed or retyped export or member does not
 * print the same.
 *
 * The snapshot is api-surface.txt in the package; src/api-surface.test.ts fails on any difference. Regenerate it only
 * when the surface is meant to change (never during the compaction):
 *
 *   node packages/sdk/scripts/update-api-surface.ts packages/sdk packages/ui
 *
 * Only `typescript` is imported (ts.sys for files), so the module type-checks under the package's own tsconfig.
 */
import ts from 'typescript'

const OUT = '.api-surface-out' // the virtual output directory inside the package (never written)

interface Entry {
  name: string // the import specifier: ".", "./react", "./modules/crm"
  source: string // the source file, relative to the package
}

export function join(...parts: string[]): string {
  return parts.join('/').replace(/\/+/g, '/').replace(/\/\.\//g, '/')
}

function readJSON(path: string): unknown {
  const text = ts.sys.readFile(path)
  if (text === undefined) throw new Error(`api-surface: cannot read ${path}`)
  return JSON.parse(text)
}

export const isTest = (f: string) => /\.test\.tsx?$/.test(f) || /\/src\/test\//.test(f)

/** The TypeScript entry points of package.json `exports` ("./modules/*" expanded; stylesheets left out). */
export function entryPoints(pkgDir: string): Entry[] {
  const pkg = readJSON(join(pkgDir, 'package.json')) as { exports?: Record<string, string> }
  const out: Entry[] = []
  for (const [name, target] of Object.entries(pkg.exports ?? {})) {
    if (!/\.tsx?$/.test(target)) continue
    if (!target.includes('*')) {
      out.push({ name, source: target.replace(/^\.\//, '') })
      continue
    }
    const dir = target.slice(2, target.lastIndexOf('/'))
    const ext = target.slice(target.lastIndexOf('*') + 1)
    for (const f of ts.sys.readDirectory(join(pkgDir, dir), [ext], undefined, undefined, 1).sort()) {
      if (isTest(f) || !f.endsWith(ext)) continue
      const base = f.slice(f.lastIndexOf('/') + 1, -ext.length)
      out.push({ name: name.replace('*', base), source: join(dir, base + ext) })
    }
  }
  return out.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0))
}

/** The package's tsconfig.json, parsed. */
export function parseConfig(pkgDir: string): ts.ParsedCommandLine {
  const parsed = ts.getParsedCommandLineOfConfigFile(join(pkgDir, 'tsconfig.json'), {}, {
    ...ts.sys,
    onUnRecoverableConfigFileDiagnostic: (d) => {
      throw new Error(ts.flattenDiagnosticMessageText(d.messageText, '\n'))
    },
  })
  if (!parsed) throw new Error(`api-surface: no tsconfig in ${pkgDir}`)
  return parsed
}

/** Compiles the package's declarations into memory: emitted path → text. */
function emitDeclarations(pkgDir: string): { files: Map<string, string>; options: ts.CompilerOptions } {
  const parsed = parseConfig(pkgDir)
  const src = join(pkgDir, 'src')
  const roots = parsed.fileNames.filter((f) => f.includes('/src/') && !isTest(f))
  const options: ts.CompilerOptions = {
    ...parsed.options,
    noEmit: false,
    declaration: true,
    emitDeclarationOnly: true,
    declarationMap: false,
    sourceMap: false,
    incremental: false,
    composite: false,
    rootDir: ts.sys.resolvePath(src),
    outDir: ts.sys.resolvePath(join(pkgDir, OUT)),
  }
  const files = new Map<string, string>()
  const program = ts.createProgram(roots, options)
  const res = program.emit(undefined, (name, text) => files.set(name, text), undefined, true)
  const errors = res.diagnostics.filter((d) => d.category === ts.DiagnosticCategory.Error)
  if (errors.length > 0) {
    throw new Error(`api-surface: declaration emit failed:\n${ts.formatDiagnostics(errors, formatHost)}`)
  }
  return { files, options }
}

const formatHost: ts.FormatDiagnosticsHost = {
  getCanonicalFileName: (f) => f,
  getCurrentDirectory: () => ts.sys.getCurrentDirectory(),
  getNewLine: () => '\n',
}

const flags =
  ts.TypeFormatFlags.NoTruncation |
  ts.TypeFormatFlags.UseSingleQuotesForStringLiteralType |
  ts.TypeFormatFlags.WriteArrowStyleSignature

/** FNV-1a (32 bit) in hex: a short, stable digest without node:crypto. */
function fnv1a(text: string): string {
  let h = 0x811c9dc5
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i)
    h = Math.imul(h, 0x01000193) >>> 0
  }
  return h.toString(16).padStart(8, '0')
}

/** Prints the surface of the package at pkgDir. */
export function apiSurface(pkgDir: string): string {
  pkgDir = ts.sys.resolvePath(pkgDir)
  const { files, options } = emitDeclarations(pkgDir)
  const checkOptions: ts.CompilerOptions = { ...options, noEmit: true, declaration: false, emitDeclarationOnly: false }
  const host = ts.createCompilerHost(checkOptions)
  const getSourceFile = host.getSourceFile
  const outDir = ts.sys.resolvePath(join(pkgDir, OUT))
  host.fileExists = (f) => files.has(f) || ts.sys.fileExists(f)
  host.directoryExists = (d) => d === outDir || d.startsWith(outDir + '/') || ts.sys.directoryExists(d)
  host.readFile = (f) => files.get(f) ?? ts.sys.readFile(f)
  host.getSourceFile = (f, lang, onError, create) => {
    const text = files.get(f)
    return text !== undefined ? ts.createSourceFile(f, text, lang, true) : getSourceFile(f, lang, onError, create)
  }
  const program = ts.createProgram([...files.keys()], checkOptions, host)
  const checker = program.getTypeChecker()
  const errors = ts.getPreEmitDiagnostics(program).filter((d) => d.category === ts.DiagnosticCategory.Error)
  if (errors.length > 0) {
    throw new Error(`api-surface: the emitted declarations do not type-check:\n${ts.formatDiagnostics(errors, formatHost)}`)
  }
  const clean = (s: string) =>
    s
      .split(outDir + '/')
      .join('')
      .split(pkgDir + '/')
      .join('')
      .replace(/import\("(?:[^"]*\/)?node_modules\/([^"]+)"\)/g, 'import("$1")')

  const typeText = (t: ts.Type) => clean(checker.typeToString(t, undefined, flags))

  const isPlainObject = (t: ts.Type): t is ts.ObjectType =>
    (t.flags & ts.TypeFlags.Object) !== 0 &&
    !checker.isArrayType(t) &&
    !checker.isTupleType(t) &&
    checker.getSignaturesOfType(t, ts.SignatureKind.Call).length === 0

  const fromLibrary = (s: ts.Symbol | undefined) =>
    !!s && (s.declarations ?? []).length > 0 && (s.declarations ?? []).every((d) => d.getSourceFile().fileName.includes('/node_modules/'))

  // the symbols the entry points export: the only types referred to by name (filled before anything is printed)
  const publicSymbols = new Set<ts.Symbol>()
  const named = (s: ts.Symbol) => publicSymbols.has(s) || fromLibrary(s)

  const sortJoin = (parts: string[], sep: string) => [...parts].sort().join(sep)
  const wrap = (s: string) => (/ [|&] |=>/.test(s) ? `(${s})` : s)

  const memo = new Map<ts.Type, string>()
  const expanding = new Set<ts.Type>()
  let cycle = false

  /**
   * A type as the surface prints it: an exported type (or a library one) by name with its type arguments; a union, an
   * intersection, an array or a tuple by its parts; any other object type (a private alias or interface, a mapped
   * type such as Omit<…>, an object literal) by its members, written out; a type met again inside itself as <Name>.
   */
  const render = (t: ts.Type, top?: ts.Symbol): string => {
    const hit = memo.get(t)
    if (hit !== undefined && !top) return hit
    if (expanding.has(t)) {
      cycle = true
      return `<${(t.aliasSymbol ?? t.symbol)?.name ?? '?'}>`
    }
    const outer = cycle
    cycle = false
    expanding.add(t)
    const text = renderNew(t, top)
    expanding.delete(t)
    if (!cycle && !top) memo.set(t, text)
    cycle = outer || cycle
    return text
  }

  const withArgs = (name: string, args: readonly ts.Type[] | undefined) =>
    args && args.length > 0 ? `${name}<${args.map((a) => render(a)).join(', ')}>` : name

  const renderNew = (t: ts.Type, top?: ts.Symbol): string => {
    const alias = t.aliasSymbol
    if (alias && alias !== top && (publicSymbols.has(alias) || (fromLibrary(alias) && !(t.flags & ts.TypeFlags.Object)))) {
      return withArgs(clean(checker.symbolToString(alias)), t.aliasTypeArguments)
    }
    if (t.flags & ts.TypeFlags.EnumLiteral && t.symbol && named(t.symbol)) return typeText(t)
    if (t.isUnion()) {
      const isBool = (m: ts.Type) => (m.flags & ts.TypeFlags.BooleanLiteral) !== 0
      const parts = t.types.map((m) => render(m))
      const rest = t.types.filter((m) => !isBool(m)).map((m) => render(m))
      return sortJoin(t.types.length - rest.length === 2 ? [...rest, 'boolean'] : parts, ' | ')
    }
    if (t.isIntersection()) return sortJoin(t.types.map((m) => render(m)), ' & ')
    if (!(t.flags & ts.TypeFlags.Object)) return typeText(t)
    if (checker.isArrayType(t)) {
      const ro = (t as ts.TypeReference).target.symbol?.name === 'ReadonlyArray' ? 'readonly ' : ''
      const [elem] = checker.getTypeArguments(t as ts.TypeReference)
      return `${ro}${elem ? wrap(render(elem)) : 'unknown'}[]`
    }
    if (checker.isTupleType(t)) {
      const target = (t as ts.TypeReference).target as ts.TupleType
      const elems = checker.getTypeArguments(t as ts.TypeReference).map((e, i) => {
        const f = target.elementFlags[i] ?? 0
        const r = render(e)
        return f & ts.ElementFlags.Rest || f & ts.ElementFlags.Variadic ? `...${wrap(r)}[]` : f & ts.ElementFlags.Optional ? `${r}?` : r
      })
      return `${target.readonly ? 'readonly ' : ''}[${elems.join(', ')}]`
    }
    const sym = t.symbol
    if (sym && sym !== top && sym.flags & (ts.SymbolFlags.Interface | ts.SymbolFlags.Class | ts.SymbolFlags.Enum) && named(sym)) {
      const ref = t as ts.TypeReference
      const n = ref.target?.typeParameters?.length ?? 0
      const args = n > 0 ? checker.getTypeArguments(ref).slice(0, n) : []
      return args.length > 0 ? withArgs(clean(checker.symbolToString(sym)), args) : typeText(t)
    }
    const calls = checker.getSignaturesOfType(t, ts.SignatureKind.Call)
    const onlyCalls =
      calls.length > 0 &&
      checker.getPropertiesOfType(t).length === 0 &&
      checker.getSignaturesOfType(t, ts.SignatureKind.Construct).length === 0 &&
      checker.getIndexInfosOfType(t).length === 0
    if (onlyCalls) return calls.length === 1 && calls[0] ? sigText(calls[0]) : sortJoin(calls.map((sig) => wrap(sigText(sig))), ' & ')
    const ms = members(t, '')
    return ms.length > 0 ? `{ ${ms.join('; ')} }` : '{}'
  }

  /** A signature by its type parameters, parameter types (…rest, optional?) and result: parameter names are not API. */
  const sigText = (sig: ts.Signature): string => {
    const tps = (sig.getTypeParameters() ?? []).map((tp) => {
      const c = tp.getConstraint()
      return typeText(tp) + (c ? ` extends ${render(c)}` : '')
    })
    const ps = sig.getParameters().map((p) => {
      const d = p.valueDeclaration
      const param = d && ts.isParameter(d) ? d : undefined
      return `${param?.dotDotDotToken ? '...' : ''}${render(checker.getTypeOfSymbol(p))}${param?.questionToken ? '?' : ''}`
    })
    return `${tps.length > 0 ? `<${tps.join(', ')}>` : ''}(${ps.join(', ')}) => ${render(checker.getReturnTypeOfSignature(sig))}`
  }

  const external = (p: ts.Symbol) => fromLibrary(p)
  // typeToString lists a union's members in the order the checker first met them, which moves when the program gains a
  // file (K5: the UI kit's query entry reordered React's aria unions): sorted, the hash depends on the types alone
  const libraryText = (t: ts.Type) => (t.isUnion() ? sortJoin(t.types.map(typeText), ' | ') : typeText(t))

  const readonly = (s: ts.Symbol) =>
    (s.declarations ?? []).some((d) => (ts.getCombinedModifierFlags(d) & ts.ModifierFlags.Readonly) !== 0)

  /** The members of an object type, one per line, sorted. */
  const members = (t: ts.Type, indent: string): string[] => {
    const lines: string[] = []
    for (const sig of checker.getSignaturesOfType(t, ts.SignatureKind.Call)) {
      lines.push(`${indent}${sigText(sig)}`)
    }
    for (const sig of checker.getSignaturesOfType(t, ts.SignatureKind.Construct)) {
      lines.push(`${indent}new ${sigText(sig)}`)
    }
    for (const info of checker.getIndexInfosOfType(t)) {
      lines.push(`${indent}${info.isReadonly ? 'readonly ' : ''}[key: ${render(info.keyType)}]: ${render(info.type)}`)
    }
    const props = checker
      .getPropertiesOfType(t)
      .filter((p) => !p.name.startsWith('__'))
      .sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0))
    // members a library declares (React's HTML attributes) collapse into one line: the interfaces they come from and a
    // hash of every such member with its type
    const inherited: string[] = []
    const from = new Set<string>()
    for (const p of props) {
      const optional = (p.flags & ts.SymbolFlags.Optional) !== 0 ? '?' : ''
      if (!external(p)) {
        lines.push(`${indent}${readonly(p) ? 'readonly ' : ''}${p.name}${optional}: ${render(checker.getTypeOfSymbol(p))}`)
        continue
      }
      inherited.push(`${readonly(p) ? 'readonly ' : ''}${p.name}${optional}: ${libraryText(checker.getTypeOfSymbol(p))}`)
      for (const d of p.declarations ?? []) {
        if (ts.isInterfaceDeclaration(d.parent) || ts.isClassDeclaration(d.parent)) from.add(d.parent.name?.text ?? '?')
        else if (ts.isTypeLiteralNode(d.parent) && ts.isTypeAliasDeclaration(d.parent.parent)) from.add(d.parent.parent.name.text)
      }
    }
    if (inherited.length > 0) {
      lines.push(`${indent}… ${inherited.length} members from ${[...from].sort().join(', ')} #${fnv1a(inherited.join('\n'))}`)
    }
    return lines
  }

  const block = (head: string, t: ts.Type): string[] => [`${head} {`, ...members(t, '    '), '  }']

  /** The type a type alias or interface stands for: an object by its members, anything else (unions included) as written out. */
  const typeBody = (t: ts.Type, self: ts.Symbol): string[] => {
    if (t.isUnion() && t.types.some(isPlainObject)) {
      const parts = t.types.map((m) =>
        isPlainObject(m) && !(m.aliasSymbol && named(m.aliasSymbol)) && !(m.symbol && m.symbol.flags & ts.SymbolFlags.Interface && named(m.symbol))
          ? block('  |', m).join('\n')
          : `  | ${render(m)}`,
      )
      return parts.sort().flatMap((p) => p.split('\n'))
    }
    if (isPlainObject(t)) return [...members(t, '    ')]
    return [`    = ${render(t, self)}`]
  }

  const typeParams = (s: ts.Symbol) => {
    const decl = s.declarations?.find((d) => ts.isInterfaceDeclaration(d) || ts.isTypeAliasDeclaration(d)) as
      | ts.InterfaceDeclaration
      | ts.TypeAliasDeclaration
      | undefined
    const tps = decl?.typeParameters
    return tps ? `<${tps.map((p) => p.getText().replace(/\s+/g, ' ')).join(', ')}>` : ''
  }

  const describe = (name: string, s: ts.Symbol): string[] => {
    const out: string[] = []
    if (s.flags & (ts.SymbolFlags.Interface | ts.SymbolFlags.TypeAlias)) {
      out.push(`  type ${name}${typeParams(s)}`, ...typeBody(checker.getDeclaredTypeOfSymbol(s), s))
    }
    if (s.flags & ts.SymbolFlags.Enum) {
      out.push(`  enum ${name}`)
      for (const m of checker.getExportsOfModule(s).sort((a, b) => (a.name < b.name ? -1 : 1))) {
        const decl = m.valueDeclaration
        const v = decl && ts.isEnumMember(decl) ? checker.getConstantValue(decl) : undefined
        out.push(`    ${m.name} = ${JSON.stringify(v)}`)
      }
    } else if (s.flags & ts.SymbolFlags.Class) {
      out.push(...block(`  class ${name}`, checker.getDeclaredTypeOfSymbol(s)))
      out.push(...block(`  class ${name} (static)`, checker.getTypeOfSymbol(s)).filter((l) => !l.includes('prototype: ')))
    } else if (s.flags & ts.SymbolFlags.Function) {
      out.push(`  function ${name}`)
      for (const sig of checker.getSignaturesOfType(checker.getTypeOfSymbol(s), ts.SignatureKind.Call)) {
        out.push(`    ${sigText(sig)}`)
      }
    } else if (s.flags & ts.SymbolFlags.Variable) {
      const t = checker.getTypeOfSymbol(s)
      if (isPlainObject(t) && !(t.aliasSymbol && named(t.aliasSymbol)) && !(t.symbol && t.symbol.flags & ts.SymbolFlags.Interface && named(t.symbol))) {
        out.push(...block(`  const ${name}:`, t))
      } else {
        out.push(`  const ${name}: ${render(t)}`)
      }
    } else if (s.flags & ts.SymbolFlags.Namespace) {
      out.push(`  namespace ${name}: ${checker.getExportsOfModule(s).map((e) => e.name).sort().join(', ')}`)
    }
    if (out.length === 0) out.push(`  ${name}: (unknown kind ${s.flags})`)
    return out
  }

  const modules = entryPoints(pkgDir).map((e) => {
    const sf = program.getSourceFile(join(outDir, e.source.replace(/^src\//, '').replace(/\.tsx?$/, '.d.ts')))
    const mod = sf && checker.getSymbolAtLocation(sf)
    const exports = mod ? checker.getExportsOfModule(mod).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0)) : []
    const targets = exports.map((x) => [x.name, x.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(x) : x] as const)
    for (const [, target] of targets) publicSymbols.add(target)
    return { entry: e, found: !!mod, targets }
  })
  const lines: string[] = []
  for (const m of modules) {
    lines.push(`# ${m.entry.name}`)
    if (!m.found) lines.push('  (no exports)')
    for (const [name, target] of m.targets) lines.push(...describe(name, target))
  }
  return `# GENERATED by packages/sdk/scripts/api-surface.ts (do not edit): node packages/sdk/scripts/update-api-surface.ts <package dir>\n${lines.join('\n')}\n`
}

/** The snapshot file of a package. */
export const surfaceFile = (pkgDir: string) => join(ts.sys.resolvePath(pkgDir), 'api-surface.txt')

/** The committed snapshot ("" when there is none yet). */
export const readSurface = (pkgDir: string) => ts.sys.readFile(surfaceFile(pkgDir)) ?? ''

/** Rewrites the snapshot of a package. */
export function writeSurface(pkgDir: string): void {
  ts.sys.writeFile(surfaceFile(pkgDir), apiSurface(pkgDir))
}

/** The lines only one side has (up to 20 each), or "" when the surfaces are equal. */
export function surfaceDiff(want: string, got: string): string {
  if (want === got) return ''
  const count = (s: string) => {
    const m = new Map<string, number>()
    for (const l of s.split('\n')) m.set(l, (m.get(l) ?? 0) + 1)
    return m
  }
  const only = (a: string, b: string, sign: string) => {
    const left = count(b)
    const out: string[] = []
    for (const l of a.split('\n')) {
      const n = left.get(l) ?? 0
      if (n > 0) left.set(l, n - 1)
      else if (out.length < 20) out.push(sign + l)
    }
    return out
  }
  const lines = [...only(want, got, '- '), ...only(got, want, '+ ')]
  return lines.length > 0 ? lines.join('\n') : 'the same lines in another order'
}
