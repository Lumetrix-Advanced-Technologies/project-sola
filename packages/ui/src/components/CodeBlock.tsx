import { useEffect, useRef, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { cn } from '../lib/cn'

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}

export function CopyButton({ text, size = 'sm', className, label = 'Copy' }: { text: string; size?: 'xs' | 'sm'; className?: string; label?: string }) {
  const [done, setDone] = useState(false)
  const t = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(t.current), [])
  return (
    <button
      type="button"
      aria-label={done ? 'Copied' : label}
      title={done ? 'Copied' : label}
      onClick={async (e) => {
        e.stopPropagation()
        if (await copyText(text)) {
          setDone(true)
          clearTimeout(t.current)
          t.current = setTimeout(() => setDone(false), 1400)
        }
      }}
      className={cn(
        'inline-flex shrink-0 items-center justify-center rounded-sm text-fg-faint outline-none transition-colors hover:bg-fg/6 hover:text-fg focus-visible:ring-2 focus-visible:ring-accent/40',
        size === 'xs' ? 'size-5 [&_svg]:size-3' : 'size-7 [&_svg]:size-3.5',
        className,
      )}
    >
      {done ? <Check className="text-ok" /> : <Copy />}
    </button>
  )
}

export interface CodeBlockProps {
  code: string
  language?: string
  /** Show line numbers. */
  lineNumbers?: boolean
  maxHeight?: number
  className?: string
}

export function CodeBlock({ code, language, lineNumbers, maxHeight = 480, className }: CodeBlockProps) {
  const lines = code.replace(/\n$/, '').split('\n')
  return (
    <div className={cn('group relative overflow-hidden rounded-lg border border-line bg-sunken', className)}>
      <div className="flex h-8 items-center justify-between border-b border-line px-3">
        <span className="text-xs text-fg-subtle">{language ?? 'text'}</span>
        <CopyButton text={code} />
      </div>
      <pre className="sola-scroll overflow-auto px-4 py-3 font-mono text-xs leading-5 text-fg" style={{ maxHeight }}>
        {lineNumbers ? (
          <code className="grid grid-cols-[auto_1fr] gap-x-4">
            {lines.map((l, i) => (
              <span key={i} className="contents">
                <span className="select-none text-right text-fg-faint tabular-nums">{i + 1}</span>
                <span className="whitespace-pre">{l || ' '}</span>
              </span>
            ))}
          </code>
        ) : (
          <code>{code}</code>
        )}
      </pre>
    </div>
  )
}
