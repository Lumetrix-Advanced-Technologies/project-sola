/** Path helpers for the knowledge-base reader (pure, unit-tested). */

/** Directory of a KB file path: "adr/0001-x.md" → "adr", "README.md" → "". */
export function dirOf(path: string): string {
  const i = path.lastIndexOf('/')
  return i < 0 ? '' : path.slice(0, i)
}

/**
 * Resolve a link found in a KB document against that document's directory. Returns the KB-relative
 * path (no leading slash) or null when the target escapes kb/ (for example "../../brand/tokens.json").
 */
export function resolveKbPath(fromDir: string, href: string): string | null {
  const clean = href.replace(/^\.\//, '')
  const parts = (clean.startsWith('/') ? clean.slice(1) : fromDir ? `${fromDir}/${clean}` : clean).split('/')
  const out: string[] = []
  for (const p of parts) {
    if (p === '' || p === '.') continue
    if (p === '..') {
      if (out.length === 0) return null
      out.pop()
      continue
    }
    out.push(p)
  }
  return out.length ? out.join('/') : null
}

const EXTERNAL = /^(https?:|mailto:|tel:)/i
const IMAGE = /\.(png|jpe?g|gif|svg|webp)$/i

/**
 * Map a Markdown link to an app route: KB Markdown → /kb/<path>#anchor, in-page anchors stay, external
 * links stay. Anything else (source files outside kb/, JSON, Go) renders as plain text (null).
 */
export function kbHref(docPath: string, href: string): string | null {
  if (!href) return null
  if (EXTERNAL.test(href)) return href
  if (href.startsWith('#')) return href
  const [target = '', hash] = href.split('#', 2)
  const resolved = resolveKbPath(dirOf(docPath), decodeURIComponentSafe(target))
  if (!resolved) return null
  if (!/\.md$/i.test(resolved) && !IMAGE.test(resolved)) return null
  return `/kb/${resolved}${hash ? `#${hash}` : ''}`
}

/** KB-relative path of an image referenced from a document, or null for external / escaping sources. */
export function kbImagePath(docPath: string, src: string): string | null {
  if (!src || EXTERNAL.test(src) || src.startsWith('data:')) return null
  const resolved = resolveKbPath(dirOf(docPath), decodeURIComponentSafe(src.split('#')[0] ?? ''))
  return resolved && IMAGE.test(resolved) ? resolved : null
}

/** Every image source in a Markdown document (![alt](src) and <img src="…">). */
export function markdownImageSources(md: string): string[] {
  const out = new Set<string>()
  for (const m of md.matchAll(/!\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)/g)) if (m[1]) out.add(m[1])
  for (const m of md.matchAll(/<img\b[^>]*\bsrc=["']([^"']+)["']/gi)) if (m[1]) out.add(m[1])
  return [...out]
}

/** Short, scannable label for a KB file in the tree. */
export function kbLabel(path: string, title: string): string {
  const name = path.slice(path.lastIndexOf('/') + 1)
  if (path.startsWith('architecture/modules/') && name !== 'README.md') return name.replace(/\.md$/i, '')
  let t = title.replace(/`/g, '').trim()
  const adr = /^ADR-(\d+):\s*(.*)$/.exec(t)
  if (adr) t = `${adr[1]} ${adr[2]}`
  t = t.replace(/^Runbook\s+—\s+/, '').replace(/^(?:Owletly|owletly)\s+—\s+/i, '')
  if (!t || /^MADR|copy this file/i.test(t)) t = name.replace(/\.md$/i, '').replace(/[-_]/g, ' ')
  return t
}

function decodeURIComponentSafe(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}
