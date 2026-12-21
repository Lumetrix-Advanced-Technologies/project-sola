import { lazy, Suspense, useDeferredValue, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, Navigate, useParams } from 'react-router'
import { ChevronRight, FileText, Folder, Image as ImageIcon, Search } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type KbEntry } from '@owletly/sdk/modules/ops'
import { useSession, useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { DateTime, EmptyState, Input, PageContainer, Skeleton, SkeletonText, cn } from '@owletly/ui'
import type { MarkdownLinkProps } from '@owletly/ui/markdown'
import { ProblemNotice } from '../components/QueryState'
import { count } from '../lib/format'
import { dirOf, kbHref, kbImagePath, kbLabel, markdownImageSources } from '../lib/kbPaths'

// react-markdown (+ lazy mermaid) ship only with the reader.
const Markdown = lazy(() => import('@owletly/ui/markdown').then((m) => ({ default: m.Markdown })))

const HOME = 'README.md'

interface Node {
  entry: KbEntry
  children: Node[]
}

function buildTree(entries: KbEntry[]): Node[] {
  const byPath = new Map<string, Node>()
  const roots: Node[] = []
  for (const e of entries) byPath.set(e.path, { entry: e, children: [] })
  for (const n of byPath.values()) {
    const parent = byPath.get(dirOf(n.entry.path))
    if (parent && parent !== n) parent.children.push(n)
    else roots.push(n)
  }
  const order = (a: Node, b: Node) => {
    const rank = (n: Node) => (n.entry.path.endsWith('README.md') ? 0 : n.entry.kind === 'file' ? 1 : 2)
    return rank(a) - rank(b) || a.entry.path.localeCompare(b.entry.path)
  }
  const sort = (ns: Node[]) => {
    ns.sort(order)
    for (const n of ns) sort(n.children)
  }
  sort(roots)
  return roots
}

/** Internal links go through the router; everything else is a plain anchor. */
function KbLink({ href, children, className }: MarkdownLinkProps) {
  if (href.startsWith('/kb/')) {
    return (
      <Link to={href} className={className}>
        {children}
      </Link>
    )
  }
  return (
    <a href={href} className={className}>
      {children}
    </a>
  )
}

/** The knowledge base as operators read it: ADRs, runbooks, module docs and the bug/incident logbook. */
export function KbPage() {
  const params = useParams()
  const path = (params['*'] ?? '').replace(/^\/+/, '') || HOME
  const tree = useOwletlyQuery(opsKeys.kb(), (c, { signal }) => ops.listKb(c, { signal }), { staleTime: 60_000 })
  const [needle, setNeedle] = useState('')
  const q = useDeferredValue(needle.trim())
  // The mobile tree closes on navigation: it is open only for the document it was opened on.
  const [navOpenAt, setNavOpenAt] = useState<string | null>(null)
  const navOpen = navOpenAt === path

  const roots = useMemo(() => buildTree(tree.data?.data ?? []), [tree.data])
  const kbDown = tree.error instanceof ProblemError && tree.error.is('kb_unavailable')

  return (
    <PageContainer width="wide" className="lg:py-6">
      {kbDown ? (
        <EmptyState
          size="lg"
          title="The knowledge base is not mounted"
          description="The API (owletly-core) cannot read OWLETLY_KB_DIR on this replica. Set it to the repo's kb/ directory and restart, or read kb/ in the repository."
        />
      ) : (
        <div className="grid gap-6 lg:grid-cols-[288px_minmax(0,1fr)] lg:gap-10">
          <aside className="min-w-0 lg:sticky lg:top-[72px] lg:max-h-[calc(100dvh-96px)] lg:self-start lg:overflow-y-auto owletly-scroll">
            <Input aria-label="Search the knowledge base" placeholder="Search ADRs, runbooks, logbook" value={needle} onChange={(e) => setNeedle(e.target.value)} leading={<Search className="size-4" />} />
            <button
              type="button"
              className="mt-3 flex w-full items-center justify-between rounded-md border border-line px-3 py-2 text-sm text-fg-muted lg:hidden"
              aria-expanded={navOpen}
              onClick={() => setNavOpenAt(navOpen ? null : path)}
            >
              Browse documents
              <ChevronRight className={cn('size-4 transition-transform', navOpen && 'rotate-90')} aria-hidden="true" />
            </button>
            <div className={cn('mt-3', !navOpen && !q && 'hidden lg:block')}>
              {q ? (
                <SearchResults q={q} onPick={() => setNeedle('')} />
              ) : tree.isPending ? (
                <div className="flex flex-col gap-2 py-2">
                  {Array.from({ length: 10 }, (_, i) => (
                    <Skeleton key={i} className="h-4" style={{ width: `${60 + ((i * 17) % 35)}%` }} />
                  ))}
                </div>
              ) : tree.isError ? (
                <ProblemNotice error={tree.error} onRetry={() => void tree.refetch()} compact />
              ) : (
                <nav aria-label="Knowledge base">
                  <Tree nodes={roots} current={path} depth={0} />
                  <p className="mt-4 px-2 text-xs text-fg-subtle">{count((tree.data?.data ?? []).filter((e) => e.kind === 'file').length)} documents, read-only from kb/.</p>
                </nav>
              )}
            </div>
          </aside>
          <article className="min-w-0">
            <Reader path={path} entries={tree.data?.data} />
          </article>
        </div>
      )}
    </PageContainer>
  )
}

function Tree({ nodes, current, depth }: { nodes: Node[]; current: string; depth: number }) {
  return (
    <ul className={cn('flex flex-col', depth > 0 && 'ml-3 border-l border-line pl-2')}>
      {nodes.map((n) => (
        <TreeNode key={n.entry.path} node={n} current={current} depth={depth} />
      ))}
    </ul>
  )
}

function TreeNode({ node, current, depth }: { node: Node; current: string; depth: number }) {
  const e = node.entry
  const inside = current === e.path || current.startsWith(`${e.path}/`)
  const [open, setOpen] = useState(inside || depth === 0)
  // Expand when navigation moves into this folder (adjusting state while rendering, not in an effect).
  const [wasInside, setWasInside] = useState(inside)
  if (inside !== wasInside) {
    setWasInside(inside)
    if (inside) setOpen(true)
  }
  if (e.kind === 'dir') {
    return (
      <li>
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
          className="flex w-full items-center gap-1.5 rounded-sm px-2 py-1 text-left text-sm font-medium text-fg outline-none hover:bg-fg/4 focus-visible:ring-2 focus-visible:ring-focus"
        >
          <ChevronRight className={cn('size-3.5 shrink-0 text-fg-subtle transition-transform', open && 'rotate-90')} aria-hidden="true" />
          <Folder className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
          <span className="truncate">{e.path.slice(e.path.lastIndexOf('/') + 1)}</span>
        </button>
        {open && node.children.length ? <Tree nodes={node.children} current={current} depth={depth + 1} /> : null}
      </li>
    )
  }
  const active = current === e.path
  const image = e.media_type?.startsWith('image/')
  const Icon = image ? ImageIcon : FileText
  return (
    <li>
      <Link
        to={`/kb/${e.path}`}
        title={e.title}
        aria-current={active ? 'page' : undefined}
        className={cn(
          'flex items-center gap-1.5 rounded-sm px-2 py-1 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
          active ? 'bg-fg/6 font-medium text-fg' : 'text-fg-muted hover:bg-fg/4 hover:text-fg',
        )}
      >
        <Icon className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
        <span className="truncate">{kbLabel(e.path, e.title)}</span>
      </Link>
    </li>
  )
}

function SearchResults({ q, onPick }: { q: string; onPick: () => void }) {
  const res = useOwletlyQuery(opsKeys.kbSearch(q), (c, { signal }) => ops.searchKb(c, q, 30, { signal }), { staleTime: 60_000 })
  if (res.isPending) return <SkeletonText lines={5} />
  if (res.isError) return <ProblemNotice error={res.error} compact />
  const hits = res.data.data
  if (!hits.length) return <p className="px-2 text-sm text-fg-subtle">Nothing in the knowledge base mentions “{q}”.</p>
  return (
    <ul className="flex flex-col gap-1" aria-label={`Search results for ${q}`}>
      {hits.map((h) => (
        <li key={h.path}>
          <Link to={`/kb/${h.path}`} onClick={onPick} className="block rounded-md px-2 py-2 outline-none hover:bg-fg/4 focus-visible:ring-2 focus-visible:ring-focus">
            <span className="line-clamp-2 text-sm font-medium text-fg">{h.title}</span>
            <span className="mt-0.5 block font-mono text-2xs text-fg-subtle">{h.path}</span>
            <span className="mt-1 line-clamp-3 text-xs text-fg-muted">{h.snippet}</span>
          </Link>
        </li>
      ))}
    </ul>
  )
}

/** Fetch KB images with the operator's bearer token into blob: URLs (the token never goes in a URL). */
function useKbImages(paths: string[]): Map<string, string> {
  const client = useOwletlyClient()
  const session = useSession()
  const token = session?.token
  const key = paths.join('\n')
  const [urls, setUrls] = useState<Map<string, string>>(new Map())
  useEffect(() => {
    if (!paths.length || !token) return
    const ctrl = new AbortController()
    const made: string[] = []
    Promise.all(
      paths.map(async (p) => {
        const res = await fetch(`${client.baseUrl}${ops.kbFilePath(p)}`, { headers: { Authorization: `Bearer ${token}` }, signal: ctrl.signal })
        if (!res.ok) return null
        const url = URL.createObjectURL(await res.blob())
        made.push(url)
        return [p, url] as const
      }),
    )
      .then((pairs) => setUrls(new Map(pairs.filter((x): x is readonly [string, string] => x !== null))))
      .catch(() => undefined)
    return () => {
      ctrl.abort()
      for (const u of made) URL.revokeObjectURL(u)
    }
    // `key` stands for `paths` (a new array each render).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, token, client.baseUrl])
  return urls
}

function Breadcrumbs({ path }: { path: string }) {
  const parts = path.split('/')
  return (
    <nav aria-label="Breadcrumb" className="mb-4 flex flex-wrap items-center gap-1 text-xs text-fg-subtle">
      <Link to="/kb" className="hover:text-fg">
        kb
      </Link>
      {parts.map((p, i) => (
        <span key={i} className="flex items-center gap-1">
          <ChevronRight className="size-3" aria-hidden="true" />
          <span className={i === parts.length - 1 ? 'text-fg-muted' : undefined}>{p}</span>
        </span>
      ))}
    </nav>
  )
}

function Reader({ path, entries }: { path: string; entries: KbEntry[] | undefined }) {
  const entry = entries?.find((e) => e.path === path)
  const isDir = entry?.kind === 'dir'
  const isImage = /\.(png|jpe?g|gif|svg|webp)$/i.test(path)
  const doc = useOwletlyQuery(opsKeys.kb(path), (c, { signal }) => ops.getKbDoc(c, path, { signal }), { enabled: !isDir && !isImage, staleTime: 60_000 })
  const imgPaths = useMemo(() => {
    if (isImage) return [path]
    return doc.data ? markdownImageSources(doc.data.markdown).map((s) => kbImagePath(path, s)).filter((p): p is string => p !== null) : []
  }, [doc.data, path, isImage])
  const images = useKbImages(imgPaths)

  // Scroll to #anchor after the document renders.
  useEffect(() => {
    if (!doc.data) return
    const id = decodeURIComponent(window.location.hash.slice(1))
    if (id) requestAnimationFrame(() => document.getElementById(id)?.scrollIntoView())
    else window.scrollTo({ top: 0 })
  }, [doc.data])

  if (isDir) {
    const children = (entries ?? []).filter((e) => dirOf(e.path) === path)
    const readme = children.find((e) => e.path.endsWith('/README.md'))
    if (readme) return <Navigate to={`/kb/${readme.path}`} replace />
    return (
      <>
        <Breadcrumbs path={path} />
        <h1 className="mb-4 font-display text-2xl font-semibold text-fg">{path.slice(path.lastIndexOf('/') + 1)}</h1>
        <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
          {children.map((c) => (
            <li key={c.path}>
              <Link to={`/kb/${c.path}`} className="flex items-center gap-2 px-4 py-2.5 text-sm text-fg hover:bg-fg/3">
                {c.kind === 'dir' ? <Folder className="size-4 text-fg-subtle" aria-hidden="true" /> : <FileText className="size-4 text-fg-subtle" aria-hidden="true" />}
                {c.kind === 'dir' ? c.path.slice(c.path.lastIndexOf('/') + 1) : c.title}
              </Link>
            </li>
          ))}
        </ul>
      </>
    )
  }

  if (isImage) {
    const url = images.get(path)
    return (
      <>
        <Breadcrumbs path={path} />
        {url ? <img src={url} alt={path} className="max-w-full rounded-lg border border-line" /> : <Skeleton className="h-80 rounded-lg" />}
      </>
    )
  }

  let body: ReactNode
  if (doc.isPending) {
    body = (
      <div className="flex flex-col gap-4" aria-busy="true">
        <Skeleton className="h-9 w-2/3" />
        <SkeletonText lines={8} />
      </div>
    )
  } else if (doc.isError) {
    body =
      doc.error instanceof ProblemError && doc.error.status === 404 ? (
        <EmptyState
          title="No such document"
          description={`kb/${path} does not exist or is outside the knowledge base.`}
          action={
            <Link to="/kb" className="text-sm font-medium text-fg underline underline-offset-2">
              Back to the index
            </Link>
          }
        />
      ) : (
        <ProblemNotice error={doc.error} onRetry={() => void doc.refetch()} />
      )
  } else {
    body = (
      <>
        <p className="mb-6 text-xs text-fg-subtle">
          {doc.data.updated_at ? (
            <>
              Updated <DateTime value={doc.data.updated_at} format="date" />
            </>
          ) : null}
          <span className="ml-3 font-mono">kb/{doc.data.path}</span>
        </p>
        <Suspense fallback={<SkeletonText lines={10} />}>
          <Markdown
            resolveHref={(href) => kbHref(path, href)}
            resolveSrc={(src) => {
              const p = kbImagePath(path, src)
              return p ? (images.get(p) ?? 'data:,') : src
            }}
            linkComponent={KbLink}
          >
            {doc.data.markdown}
          </Markdown>
        </Suspense>
      </>
    )
  }

  return (
    <div className="max-w-[860px]">
      <Breadcrumbs path={path} />
      {body}
    </div>
  )
}
