import { useEffect, useId, useState } from 'react'
import type { Mermaid } from 'mermaid'
import { CodeBlock } from '../components/CodeBlock'
import { Skeleton } from '../components/Skeleton'
import { useCurrentTheme } from '../lib/theme'

type MermaidApi = Mermaid
let loader: Promise<MermaidApi> | null = null
let configuredTheme: string | null = null

function loadMermaid(): Promise<MermaidApi> {
  loader ??= import('mermaid').then((m) => m.default)
  return loader
}

function cssVar(name: string, fallback: string): string {
  if (typeof document === 'undefined') return fallback
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback
}

/** Renders a ```mermaid block to SVG. securityLevel "strict": no scripts, no click handlers, sanitised labels. */
export default function Mermaid({ code }: { code: string }) {
  const rid = useId().replace(/[^A-Za-z0-9]/g, '')
  const [state, setState] = useState<{ svg?: string; error?: string; code?: string }>({})
  const theme = useCurrentTheme()

  useEffect(() => {
    let cancelled = false
    loadMermaid()
      .then(async (mermaid) => {
        if (configuredTheme !== theme) {
          mermaid.initialize({
            startOnLoad: false,
            securityLevel: 'strict',
            theme: 'base',
            fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif',
            themeVariables: {
              background: cssVar('--color-surface', theme === 'dark' ? '#12363a' : '#ffffff'),
              primaryColor: cssVar('--color-surface-2', theme === 'dark' ? '#183f43' : '#eaf2f1'),
              primaryTextColor: cssVar('--color-fg', theme === 'dark' ? '#f3f8f7' : '#0e2e32'),
              primaryBorderColor: cssVar('--color-line-strong', '#bdd0cd'),
              lineColor: cssVar('--color-fg-subtle', '#415f62'),
              secondaryColor: cssVar('--color-accent-soft', '#d8ebe9'),
              tertiaryColor: cssVar('--color-sunken', '#e2edeb'),
              fontSize: '13px',
            },
          })
          configuredTheme = theme
        }
        const { svg } = await mermaid.render(`mmd${rid}`, code)
        if (!cancelled) setState({ svg, code })
      })
      .catch((e: unknown) => {
        if (!cancelled) setState({ error: e instanceof Error ? e.message : String(e), code })
      })
    return () => {
      cancelled = true
    }
  }, [code, rid, theme])

  if (state.code !== code) return <Skeleton className="my-4 h-48 w-full rounded-lg" />
  if (state.error !== undefined || !state.svg) {
    return (
      <div className="my-4 flex flex-col gap-2">
        <p className="text-xs text-degraded">This diagram could not be drawn; showing its source instead.</p>
        <CodeBlock code={code} language="mermaid" />
      </div>
    )
  }
  return (
    <figure
      className="owletly-scroll my-5 flex justify-center overflow-x-auto rounded-lg border border-line bg-surface p-4 [&_svg]:h-auto [&_svg]:max-w-full"
      // Output of mermaid.render with securityLevel "strict" (DOMPurify-sanitised SVG).
      dangerouslySetInnerHTML={{ __html: state.svg }}
    />
  )
}
