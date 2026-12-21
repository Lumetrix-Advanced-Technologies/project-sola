import { Children, isValidElement, lazy, Suspense, useMemo, type ComponentType, type ReactElement, type ReactNode } from 'react'
import ReactMarkdown, { defaultUrlTransform, type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Link2 } from 'lucide-react'
import { cn } from '../lib/cn'
import { CodeBlock } from '../components/CodeBlock'
import { Skeleton } from '../components/Skeleton'

// Mermaid is ~1 MB; it loads only when a document actually contains a ```mermaid block.
const MermaidDiagram = lazy(() => import('./Mermaid'))

export interface MarkdownLinkProps {
  href: string
  children: ReactNode
  className?: string
}

export interface MarkdownProps {
  /** Markdown source (GitHub-flavoured: tables, task lists, strikethrough, autolinks). */
  children: string
  className?: string
  /**
   * Rewrite relative links (e.g. "../adr/0001-x.md" in the knowledge base) to app routes.
   * Return null to render plain text. Absolute http(s)/mailto links are left alone.
   */
  resolveHref?: (href: string) => string | null
  /** Rewrite image sources (e.g. kb assets served by the API). */
  resolveSrc?: (src: string) => string
  /** Render internal links with the app router (<Link to>). External links always open in a new tab. */
  linkComponent?: ComponentType<MarkdownLinkProps>
  /** Render ```mermaid blocks as diagrams (lazy-loaded). Default true. */
  mermaid?: boolean
  /** Base heading level offset: 1 renders "#" as <h2> (when the page already has an <h1>). Default 0. */
  headingOffset?: 0 | 1
}

const EXTERNAL = /^(https?:|mailto:|tel:)/i

/** "Order lifecycle (sales)" → "order-lifecycle-sales" (GitHub-style anchors). */
export function slugify(text: string): string {
  return text
    .toLowerCase()
    .trim()
    .replace(/[^\p{L}\p{N}\s-]/gu, '')
    .replace(/\s+/g, '-')
}

function textOf(node: ReactNode): string {
  let out = ''
  Children.forEach(node, (c) => {
    if (typeof c === 'string' || typeof c === 'number') out += String(c)
    else if (isValidElement(c)) out += textOf((c as ReactElement<{ children?: ReactNode }>).props.children)
  })
  return out
}

const HEADING_CLS = [
  'mt-10 mb-4 font-display text-[28px] font-semibold leading-9 tracking-[-0.015em] text-fg first:mt-0',
  'mt-10 mb-3 border-b border-line pb-2 font-display text-xl font-semibold text-fg first:mt-0',
  'mt-8 mb-2 font-display text-lg font-medium text-fg first:mt-0',
  'mt-6 mb-2 font-display text-md font-medium text-fg first:mt-0',
  'mt-5 mb-1.5 text-base font-semibold text-fg first:mt-0',
  'mt-5 mb-1.5 text-sm font-semibold text-fg-muted first:mt-0',
] as const

function makeHeading(level: number, offset: number) {
  const Tag = `h${Math.min(level + offset, 6)}` as 'h1'
  const cls = HEADING_CLS[Math.min(level - 1, 5)]
  return function Heading({ children }: { children?: ReactNode }) {
    const id = slugify(textOf(children))
    return (
      <Tag id={id} className={cn('group relative scroll-mt-20', cls)}>
        {children}
        <a
          href={`#${id}`}
          aria-label="Link to this section"
          className="ml-2 inline-flex align-middle text-fg-faint rounded-sm opacity-0 outline-none transition-opacity group-hover:opacity-100 focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-focus"
        >
          <Link2 className="size-4" aria-hidden="true" />
        </a>
      </Tag>
    )
  }
}

// Built once at module level so heading components keep a stable identity across renders.
const HEADINGS = ([0, 1] as const).map((off) => [1, 2, 3, 4, 5, 6].map((level) => makeHeading(level, off)))

/** Render trusted-but-not-our-own markdown (KB docs, module notes). Raw HTML is never rendered. */
export function Markdown({ children, className, resolveHref, resolveSrc, linkComponent: LinkComp, mermaid = true, headingOffset = 0 }: MarkdownProps) {
  const components = useMemo<Components>(() => {
    const [h1, h2, h3, h4, h5, h6] = HEADINGS[headingOffset] ?? []
    return {
    h1,
    h2,
    h3,
    h4,
    h5,
    h6,
    p: ({ children: c }) => <p className="my-3 leading-[1.7] text-fg">{c}</p>,
    ul: ({ children: c, className: k }) => (
      <ul className={cn('my-3 flex list-disc flex-col gap-1.5 pl-6 marker:text-fg-faint', k?.includes('contains-task-list') && 'list-none pl-1')}>{c}</ul>
    ),
    ol: ({ children: c, start }) => (
      <ol start={start} className="my-3 flex list-decimal flex-col gap-1.5 pl-6 marker:text-fg-subtle">
        {c}
      </ol>
    ),
    li: ({ children: c }) => <li className="leading-[1.65] text-fg [&>input]:mr-2 [&>input]:align-middle">{c}</li>,
    blockquote: ({ children: c }) => <blockquote className="my-4 border-l-2 border-accent pl-4 text-fg-muted">{c}</blockquote>,
    hr: () => <hr className="my-8 border-0 border-t border-line" />,
    strong: ({ children: c }) => <strong className="font-semibold text-fg">{c}</strong>,
    table: ({ children: c }) => (
      <div className="owletly-scroll my-5 overflow-x-auto rounded-lg border border-line">
        <table className="w-full border-collapse text-sm">{c}</table>
      </div>
    ),
    thead: ({ children: c }) => <thead className="bg-surface-2/60 text-left">{c}</thead>,
    th: ({ children: c, style }) => (
      <th style={style} className="border-b border-line px-3 py-2 text-xs font-medium text-fg-subtle">
        {c}
      </th>
    ),
    td: ({ children: c, style }) => (
      <td style={style} className="border-b border-line px-3 py-2 align-top text-fg [tr:last-child_&]:border-0">
        {c}
      </td>
    ),
    img: ({ src, alt }) => {
      const s = typeof src === 'string' ? (resolveSrc ? resolveSrc(src) : src) : undefined
      return s ? <img src={s} alt={alt ?? ''} loading="lazy" className="my-4 max-w-full rounded-lg border border-line" /> : null
    },
    a: ({ href, children: c }) => {
      const raw = href ?? ''
      const linkCls = 'font-medium text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg'
      if (EXTERNAL.test(raw)) {
        return (
          <a href={raw} target="_blank" rel="noreferrer noopener" className={linkCls}>
            {c}
          </a>
        )
      }
      if (raw.startsWith('#')) {
        return (
          <a href={raw} className={linkCls}>
            {c}
          </a>
        )
      }
      const to = resolveHref ? resolveHref(raw) : raw
      if (to === null) return <span>{c}</span>
      if (LinkComp)
        return (
          <LinkComp href={to} className={linkCls}>
            {c}
          </LinkComp>
        )
      return (
        <a href={to} className={linkCls}>
          {c}
        </a>
      )
    },
    pre: ({ children: c }) => <>{c}</>,
    code: ({ className: k, children: c }) => {
      const lang = /language-([\w-]+)/.exec(k ?? '')?.[1]
      const text = String(Array.isArray(c) ? c.join('') : (c ?? ''))
      const block = lang !== undefined || text.includes('\n')
      if (!block) return <code className="rounded-xs bg-fg/6 px-1 py-px font-mono text-[0.86em] text-fg">{c}</code>
      if (lang === 'mermaid' && mermaid) {
        return (
          <Suspense fallback={<Skeleton className="my-4 h-48 w-full rounded-lg" />}>
            <MermaidDiagram code={text} />
          </Suspense>
        )
      }
      return <CodeBlock code={text} language={lang} className="my-4" />
    },
  }
  }, [headingOffset, resolveHref, resolveSrc, LinkComp, mermaid])
  return (
    <div className={cn('owletly-markdown min-w-0 text-base text-fg', className)}>
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components} urlTransform={defaultUrlTransform} skipHtml>
        {children}
      </ReactMarkdown>
    </div>
  )
}
