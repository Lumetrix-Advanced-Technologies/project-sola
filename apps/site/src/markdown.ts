/**
 * The legal drafts (kb/legal/drafts/*.md) as HTML for owletly.com/legal/… — at build time, no client script.
 *
 * A draft file is an internal header (title, status, sources, drafting notes) and, after the first horizontal rule, the
 * page to publish (kb/legal/drafts/README.md). Only the page is rendered:
 *  - `<!-- NOTE … -->` drafting comments never reach the HTML (removed first, and raw HTML is dropped by remark-rehype);
 *  - alternative paragraphs: `**[A] (publish once …)**` is left out until its condition is met in the draft itself;
 *    `**[B] (publish until …)**` is published without its marker;
 *  - `[TODO: …]` founder facts stay visible, marked, while the page is a draft;
 *  - links to another draft (`privacy-policy.md#…`) point at its page (`/legal/privacy/#…`); links into the rest of the
 *    knowledge base keep only their text (internal documents are never linked from the public site).
 */
import type { Element, ElementContent, Root, RootContent, Text } from 'hast'
import remarkGfm from 'remark-gfm'
import remarkParse from 'remark-parse'
import remarkRehype from 'remark-rehype'
import { unified } from 'unified'
import { escapeHtml } from './html.js'

export interface Draft {
  /** The internal header (everything before the first horizontal rule). */
  header: string
  /** The page to publish. */
  body: string
  /** The header's status line says Draft (the founders have not approved the page). */
  draft: boolean
}

const RULE = /^---[ \t]*$/m

/** Splits a draft file at its first horizontal rule. A file without one is all page. */
export function splitDraft(md: string): Draft {
  const m = RULE.exec(md)
  const header = m ? md.slice(0, m.index) : ''
  const body = m ? md.slice(m.index + m[0].length) : md
  return { header, body, draft: /Status:\s*\*{0,2}\s*Drafts?\b/i.test(header) }
}

/** Drafting comments and alternative paragraphs, before markdown parsing. */
export function preprocess(body: string): string {
  return (
    body
      .replace(/<!--[\s\S]*?-->/g, '')
      // a paragraph for later: from its marker to the blank line that ends it
      .replace(/^\*\*\[[A-Z]\] \(publish once [^)]*\)\*\*[\s\S]*?(?:\n[ \t]*\n|(?![\s\S]))/gm, '')
      .replace(/^\*\*\[[A-Z]\] \(publish until [^)]*\)\*\*[ \t]*/gm, '')
  )
}

export interface Heading {
  id: string
  text: string
}

export interface Rendered {
  /** The first level-1 heading (taken out of the body: the page shows it as its title). */
  title: string
  html: string
  /** The level-2 headings with their anchors, for the contents list. */
  toc: Heading[]
}

export interface RenderOptions {
  /** Where a link to another draft file goes ('terms-of-service.md' → '/legal/terms/'); null = text only. */
  pageFor: (file: string) => string | null
  /** Mark `[TODO: …]` (default true). */
  markTodos?: boolean
}

export function slugify(text: string): string {
  return (
    text
      .toLowerCase()
      .normalize('NFKD')
      .replace(/[̀-ͯ]/g, '')
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'section'
  )
}

const textOf = (n: ElementContent | RootContent): string =>
  n.type === 'text' ? n.value : n.type === 'element' ? n.children.map(textOf).join('') : ''

/** Rewrites one link target: a draft's page, an external or email address as is, anything else null (unwrap). */
function linkTarget(href: string, pageFor: RenderOptions['pageFor']): string | null {
  // GFM writes a bare www. address as http://; every outside link on owletly.com is https
  if (/^http:\/\//i.test(href)) return href.replace(/^http:/i, 'https:')
  if (/^(https:|mailto:)/i.test(href)) return href
  if (href.startsWith('#')) return href
  const m = /^(?:\.\/)?([\w.-]+\.md)(#[\w-]*)?$/.exec(href)
  if (m) {
    const page = pageFor(m[1]!)
    return page ? page + (m[2] ?? '') : null
  }
  return null
}

const TODO = /\[TODO(?::[^\]]*)?\]/g

function markTodos(children: ElementContent[]): ElementContent[] {
  const out: ElementContent[] = []
  for (const c of children) {
    if (c.type !== 'text' || !TODO.test(c.value)) {
      out.push(c)
      continue
    }
    TODO.lastIndex = 0
    let last = 0
    for (const m of c.value.matchAll(TODO)) {
      if (m.index > last) out.push({ type: 'text', value: c.value.slice(last, m.index) } satisfies Text)
      out.push({ type: 'element', tagName: 'mark', properties: { className: ['todo'] }, children: [{ type: 'text', value: m[0] }] })
      last = m.index + m[0].length
    }
    if (last < c.value.length) out.push({ type: 'text', value: c.value.slice(last) })
  }
  return out
}

function transform(node: Root | Element, opts: RenderOptions, ids: Set<string>, toc: Heading[]): void {
  const next: ElementContent[] = []
  for (const child of node.children as ElementContent[]) {
    if (child.type === 'element') {
      transform(child, opts, ids, toc)
      if (child.tagName === 'a') {
        const target = linkTarget(String(child.properties.href ?? ''), opts.pageFor)
        if (target === null) {
          next.push(...child.children) // an internal document: its text only
          continue
        }
        child.properties.href = target
      }
      if (child.tagName === 'h2' || child.tagName === 'h3') {
        let id = slugify(textOf(child))
        for (let i = 2; ids.has(id); i++) id = `${slugify(textOf(child))}-${i}`
        ids.add(id)
        child.properties.id = id
        if (child.tagName === 'h2') toc.push({ id, text: textOf(child) })
      }
      if (child.tagName === 'table') {
        // wide tables scroll inside their own box on a phone, never the page
        next.push({ type: 'element', tagName: 'div', properties: { className: ['table-wrap'] }, children: [child] })
        continue
      }
    }
    next.push(child)
  }
  // a TODO inside code (an address template) stays code
  const code = node.type === 'element' && (node.tagName === 'code' || node.tagName === 'pre')
  node.children = (opts.markTodos === false || code ? next : markTodos(next)) as Element['children'] & Root['children']
}

const VOID = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'source', 'track', 'wbr'])

function attrName(prop: string): string {
  if (prop === 'className') return 'class'
  if (prop === 'htmlFor') return 'for'
  if (/^(aria|data)[A-Z]/.test(prop)) return prop.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)
  return prop.toLowerCase()
}

/** hast → HTML. Text and attribute values are escaped; raw nodes, comments and any `style` are dropped (CSP). */
export function toHtml(node: Root | RootContent | ElementContent): string {
  switch (node.type) {
    case 'root':
      return node.children.map(toHtml).join('')
    case 'text':
      return escapeHtml(node.value)
    case 'element': {
      const attrs = Object.entries(node.properties ?? {})
        .filter(([k, v]) => k !== 'style' && !/^on/i.test(k) && v !== false && v !== null && v !== undefined)
        .map(([k, v]) => (v === true ? ` ${attrName(k)}` : ` ${attrName(k)}="${escapeHtml(Array.isArray(v) ? v.join(' ') : String(v))}"`))
        .join('')
      if (VOID.has(node.tagName)) return `<${node.tagName}${attrs}>`
      return `<${node.tagName}${attrs}>${node.children.map(toHtml).join('')}</${node.tagName}>`
    }
    default:
      return '' // raw, comment, doctype
  }
}

export function renderMarkdown(md: string, opts: RenderOptions): Rendered {
  const processor = unified().use(remarkParse).use(remarkGfm).use(remarkRehype)
  const tree = processor.runSync(processor.parse(preprocess(md))) as Root
  // the first level-1 heading is the page title
  const h1 = tree.children.findIndex((c) => c.type === 'element' && c.tagName === 'h1')
  const title = h1 >= 0 ? textOf(tree.children[h1]!).trim() : ''
  if (h1 >= 0) tree.children.splice(h1, 1)
  const toc: Heading[] = []
  transform(tree, opts, new Set(), toc)
  return { title, html: toHtml(tree).trim(), toc }
}
