// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import ts from 'typescript'
import { describe, expect, it } from 'vitest'

/**
 * `cn()` joins classes and never merges them (no tailwind-merge: the checkout's JS budget), so a `className` that sets
 * the same property as a component's own utility wins or loses by the CSS order, not by being passed later (BUG-0270:
 * `hidden sm:inline-flex` on a Badge, and `hidden lg:flex` on the Try page's order Button, never hid anything). The
 * components below always set `display`; a bare display utility on them is that bug. Put it on a wrapper element
 * instead, or use the important modifier (`hidden!`). Responsive or state variants (`sm:hidden`) are fine: they come
 * later in the CSS.
 */
const DISPLAY_OWNERS: Record<string, string> = {
  Button: 'inline-flex',
  IconButton: 'inline-flex',
  Badge: 'inline-flex',
  StatusPill: 'inline-flex',
  OrderStatusPill: 'inline-flex',
  Avatar: 'inline-flex',
  Kbd: 'inline-flex',
  CardHeader: 'flex',
  CardFooter: 'flex',
  TabList: 'flex',
  EmptyState: 'flex',
}
const DISPLAY = new Set(['hidden', 'block', 'inline', 'inline-block', 'flex', 'inline-flex', 'grid', 'inline-grid', 'contents', 'flow-root', 'table'])

const root = new URL('../../../', import.meta.url)

function tsxFiles(dir: URL, name: string): Array<[string, URL]> {
  const out: Array<[string, URL]> = []
  const entries = (() => {
    try {
      return readdirSync(dir, { withFileTypes: true })
    } catch {
      return [] // an app or package without src
    }
  })()
  for (const e of entries) {
    if (e.name === 'node_modules' || e.name === 'dist') continue
    if (e.isDirectory()) out.push(...tsxFiles(new URL(`${e.name}/`, dir), `${name}${e.name}/`))
    else if (e.name.endsWith('.tsx') && !e.name.includes('.test.')) out.push([`${name}${e.name}`, new URL(e.name, dir)])
  }
  return out
}

/** Every string literal inside a className expression (plain, template, inside cn(…) or a ternary). */
function classStrings(node: ts.Node): string[] {
  const out: string[] = []
  const visit = (n: ts.Node) => {
    if (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) out.push(n.text)
    else if (ts.isTemplateExpression(n)) out.push(n.head.text, ...n.templateSpans.map((s) => s.literal.text))
    ts.forEachChild(n, visit)
  }
  visit(node)
  return out
}

/** `file:line <Component> class` for every bare display utility given to a component that owns its display. */
function displayOverrides(file: string, src: string): string[] {
  const sf = ts.createSourceFile(file, src, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
  const out: string[] = []
  const visit = (node: ts.Node) => {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      const tag = node.tagName.getText(sf)
      const own = DISPLAY_OWNERS[tag]
      if (own) {
        for (const a of node.attributes.properties) {
          if (!ts.isJsxAttribute(a) || a.name.getText(sf) !== 'className' || !a.initializer) continue
          for (const c of classStrings(a.initializer).flatMap((s) => s.split(/\s+/))) {
            if (DISPLAY.has(c) && c !== own) out.push(`${file}:${sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1} <${tag}> ${c}`)
          }
        }
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return out
}

describe('className overrides on design-system components', () => {
  it('the scan catches the BUG-0270 pattern and lets the fixes through', () => {
    expect(displayOverrides('a.tsx', '<Badge tone="accent" className="hidden sm:inline-flex">x</Badge>')).toEqual(['a.tsx:1 <Badge> hidden'])
    expect(displayOverrides('b.tsx', `<Button className={cn('mt-7', open ? 'hidden' : 'w-full')} />`)).toEqual(['b.tsx:1 <Button> hidden'])
    expect(displayOverrides('c.tsx', '<span className="hidden sm:inline-flex"><Badge>x</Badge></span>')).toEqual([])
    expect(displayOverrides('d.tsx', '<Button className="hidden! lg:flex! sm:hidden bg-product!" />')).toEqual([])
    expect(displayOverrides('e.tsx', '<Card className="flex gap-2" />')).toEqual([]) // Card has no display of its own
  })

  it('no app or package hands a component a display utility that loses to its own', () => {
    const files = readdirSync(new URL('apps/', root), { withFileTypes: true })
      .filter((e) => e.isDirectory())
      .flatMap((e) => tsxFiles(new URL(`apps/${e.name}/src/`, root), `apps/${e.name}/src/`))
      .concat(
        readdirSync(new URL('packages/', root), { withFileTypes: true })
          .filter((e) => e.isDirectory())
          .flatMap((e) => tsxFiles(new URL(`packages/${e.name}/src/`, root), `packages/${e.name}/src/`)),
      )
    expect(files.length).toBeGreaterThan(100)
    expect(files.flatMap(([name, url]) => displayOverrides(name, readFileSync(url, 'utf8')))).toEqual([])
  })
})
