import { useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { cn } from '../lib/cn'
import { CopyButton } from './CodeBlock'

export interface JsonViewerProps {
  value: unknown
  /** Levels expanded initially. Default 2. */
  expandDepth?: number
  className?: string
  /** Show the copy button. Default true. */
  copyable?: boolean
  maxHeight?: number
}

/** Collapsible, copyable JSON tree for payloads, manifests and audit diffs. */
export function JsonViewer({ value, expandDepth = 2, className, copyable = true, maxHeight = 520 }: JsonViewerProps) {
  return (
    <div className={cn('relative rounded-lg border border-line bg-sunken', className)}>
      {copyable ? (
        <div className="absolute right-2 top-2 z-10">
          <CopyButton text={safeStringify(value)} label="Copy JSON" />
        </div>
      ) : null}
      <div className="sola-scroll overflow-auto p-3 pr-10 font-mono text-xs leading-5" style={{ maxHeight }}>
        <Node value={value} depth={0} expandDepth={expandDepth} />
      </div>
    </div>
  )
}

export function safeStringify(v: unknown): string {
  try {
    return JSON.stringify(v, (_k, x) => (typeof x === 'bigint' ? x.toString() : x), 2) ?? 'undefined'
  } catch {
    return String(v)
  }
}

function Node({ value, depth, expandDepth, name, last = true }: { value: unknown; depth: number; expandDepth: number; name?: string; last?: boolean }) {
  const [open, setOpen] = useState(depth < expandDepth)
  const key = name !== undefined ? <span className="text-fg-muted">{JSON.stringify(name)}: </span> : null
  const comma = last ? '' : ','
  if (value !== null && typeof value === 'object') {
    const isArr = Array.isArray(value)
    const entries: [string, unknown][] = isArr ? (value as unknown[]).map((v, i) => [String(i), v]) : Object.entries(value as Record<string, unknown>)
    const [o, c] = isArr ? ['[', ']'] : ['{', '}']
    if (entries.length === 0)
      return (
        <div>
          {key}
          <span className="text-fg-subtle">
            {o}
            {c}
          </span>
          {comma}
        </div>
      )
    return (
      <div>
        <button
          type="button"
          onClick={() => setOpen((x) => !x)}
          aria-expanded={open}
          className="-ml-4 inline-flex items-center rounded-xs text-left outline-none hover:bg-fg/5 focus-visible:ring-2 focus-visible:ring-accent/40"
        >
          <ChevronRight className={cn('size-3.5 text-fg-faint transition-transform duration-150', open && 'rotate-90')} aria-hidden="true" />
          <span className="ml-0.5">
            {key}
            <span className="text-fg-subtle">{o}</span>
          </span>
        </button>
        {open ? (
          <div className="border-l border-line pl-4">
            {entries.map(([k, v], i) => (
              <Node key={k} name={isArr ? undefined : k} value={v} depth={depth + 1} expandDepth={expandDepth} last={i === entries.length - 1} />
            ))}
          </div>
        ) : (
          <span className="text-fg-faint"> {entries.length} {isArr ? 'items' : 'keys'} </span>
        )}
        <span className="text-fg-subtle">{c}</span>
        {comma}
      </div>
    )
  }
  return (
    <div className="whitespace-pre-wrap break-all">
      {key}
      <Primitive value={value} />
      {comma}
    </div>
  )
}

function Primitive({ value }: { value: unknown }): ReactNode {
  if (value === null) return <span className="text-fg-faint">null</span>
  if (value === undefined) return <span className="text-fg-faint">undefined</span>
  if (typeof value === 'string') return <span className="text-ok">{JSON.stringify(value)}</span>
  if (typeof value === 'number' || typeof value === 'bigint') return <span className="text-info">{String(value)}</span>
  if (typeof value === 'boolean') return <span className="text-accent-strong">{String(value)}</span>
  return <span>{String(value)}</span>
}
