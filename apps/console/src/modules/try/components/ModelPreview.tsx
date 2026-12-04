import { useEffect, useRef, useState } from 'react'
import { Box, ExternalLink, ImageOff, ShieldAlert } from 'lucide-react'
import type { AssetKind, AssetMetadata } from '@owletly/sdk/modules/try'
import { Button, Spinner, cn } from '@owletly/ui'
import { KIND } from '../lib/labels'

/**
 * Google's <model-viewer> web component, fetched only when someone asks for a preview (≈1 MB). Pinned version with a
 * Subresource Integrity hash, so a tampered CDN file never runs. The console's production CSP must allow the CDN
 * (script-src) and the merchant's asset hosts (connect-src / img-src); when it does not, the browser blocks the load
 * and we say so instead of spinning forever.
 */
export const MODEL_VIEWER_SRC = 'https://cdn.jsdelivr.net/npm/@google/model-viewer@4.4.0/dist/model-viewer.min.js'
const MODEL_VIEWER_SRI = 'sha384-wjsPzEO+lXOf7d9csIDfAQpPt2OKuUU3m0K9qsdKIuzX4N8czSF6hdh23eAbZa3p'

export type LoadFailure = 'csp' | 'network' | 'timeout'

let loading: Promise<void> | null = null

/** Resolves once `<model-viewer>` is defined; rejects with the reason the script could not run. */
export function loadModelViewer(timeoutMs = 20_000): Promise<void> {
  if (typeof window === 'undefined') return Promise.reject(new Error('network'))
  if (customElements.get('model-viewer')) return Promise.resolve()
  if (loading) return loading
  loading = new Promise<void>((resolve, reject) => {
    let blockedByCsp = false
    const onViolation = (e: SecurityPolicyViolationEvent) => {
      // browsers may report the full URL or only its origin
      if (e.blockedURI && (e.blockedURI === MODEL_VIEWER_SRC || e.blockedURI.startsWith('https://cdn.jsdelivr.net'))) blockedByCsp = true
    }
    document.addEventListener('securitypolicyviolation', onViolation)
    const done = (err?: LoadFailure) => {
      document.removeEventListener('securitypolicyviolation', onViolation)
      window.clearTimeout(timer)
      if (err) {
        loading = null // let a later attempt try again (e.g. after the policy is fixed)
        reject(new Error(err))
      } else resolve()
    }
    const timer = window.setTimeout(() => done('timeout'), timeoutMs)
    const s = document.createElement('script')
    s.type = 'module'
    s.src = MODEL_VIEWER_SRC
    s.integrity = MODEL_VIEWER_SRI
    s.crossOrigin = 'anonymous'
    s.referrerPolicy = 'no-referrer'
    s.onerror = () => {
      // the violation event fires before onerror for a CSP block
      window.setTimeout(() => done(blockedByCsp ? 'csp' : 'network'), 0)
    }
    s.onload = () => {
      customElements.whenDefined('model-viewer').then(
        () => done(),
        () => done('network'),
      )
    }
    document.head.appendChild(s)
  })
  return loading
}

const FAILURE_TEXT: Record<LoadFailure, { title: string; body: string }> = {
  csp: {
    title: 'The 3D viewer is blocked by this console’s security policy',
    body: 'The console only runs scripts from its own address, so the viewer from cdn.jsdelivr.net cannot load here. Customers are not affected: their try-on page loads it. Open the file directly to check it.',
  },
  network: {
    title: 'The 3D viewer did not load',
    body: 'cdn.jsdelivr.net did not answer. Check the connection and try again, or open the file directly.',
  },
  timeout: {
    title: 'The 3D viewer is taking too long',
    body: 'The viewer is about 1 MB. On a slow connection, try again or open the file directly.',
  },
}

/**
 * Preview of one asset: <model-viewer> for 3D files, the picture for 360° photos and image layers. Nothing loads until
 * the preview is mounted; callers mount it on demand.
 */
export function AssetPreview({
  kind,
  url,
  posterUrl,
  metadata,
  name,
  autoRotate = true,
  className,
}: {
  kind: AssetKind
  url: string
  posterUrl?: string | null
  metadata?: AssetMetadata
  name: string
  autoRotate?: boolean
  className?: string
}) {
  const isImage = /\.(png|jpe?g|webp|gif|avif)(\?|#|$)/i.test(url)
  const mode = KIND[kind].preview === 'image' || (KIND[kind].preview === 'model' && isImage) ? 'image' : KIND[kind].preview
  return (
    <div className={cn('relative overflow-hidden rounded-lg border border-line bg-[radial-gradient(circle_at_50%_40%,var(--color-surface)_0%,var(--color-surface-2)_70%)]', className)}>
      {mode === 'model' ? (
        <ModelView url={url} posterUrl={posterUrl} name={name} autoRotate={autoRotate} arScale={metadata?.ar_scale} />
      ) : mode === 'image' ? (
        <ImageView url={url} name={name} panorama={kind === 'image360'} />
      ) : (
        <Unpreviewable url={url} />
      )}
    </div>
  )
}

interface ModelViewProps {
  url: string
  posterUrl?: string | null
  name: string
  autoRotate: boolean
  arScale?: 'auto' | 'fixed'
}

/** Each retry remounts the viewer, so its state starts from "loading" without resetting it inside an effect. */
function ModelView(props: ModelViewProps) {
  const [attempt, setAttempt] = useState(0)
  return <ModelViewOnce key={`${props.url}|${attempt}`} {...props} onRetry={() => setAttempt((n) => n + 1)} />
}

function ModelViewOnce({ url, posterUrl, name, autoRotate, arScale, onRetry }: ModelViewProps & { onRetry: () => void }) {
  const host = useRef<HTMLDivElement>(null)
  const [state, setState] = useState<'loading' | 'ready' | 'model-error' | LoadFailure>('loading')

  useEffect(() => {
    let alive = true
    let el: HTMLElement | null = null
    loadModelViewer().then(
      () => {
        if (!alive || !host.current) return
        el = document.createElement('model-viewer')
        el.setAttribute('src', url)
        if (posterUrl) el.setAttribute('poster', posterUrl)
        el.setAttribute('alt', `3D preview of ${name}`)
        el.setAttribute('camera-controls', '')
        el.setAttribute('touch-action', 'pan-y')
        el.setAttribute('shadow-intensity', '1')
        el.setAttribute('exposure', '1')
        el.setAttribute('interaction-prompt', 'none')
        if (arScale === 'fixed') el.setAttribute('ar-scale', 'fixed')
        if (autoRotate && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) el.setAttribute('auto-rotate', '')
        el.style.width = '100%'
        el.style.height = '100%'
        el.style.setProperty('--poster-color', 'transparent')
        el.addEventListener('load', () => alive && setState('ready'))
        el.addEventListener('error', () => alive && setState('model-error'))
        host.current.appendChild(el)
      },
      (e: Error) => alive && setState((e.message as LoadFailure) || 'network'),
    )
    return () => {
      alive = false
      el?.remove()
    }
  }, [url, posterUrl, name, autoRotate, arScale])

  const failure = state === 'csp' || state === 'network' || state === 'timeout' ? FAILURE_TEXT[state] : null
  return (
    <div className="relative size-full min-h-56">
      <div ref={host} className="absolute inset-0" />
      {state === 'loading' ? (
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 text-sm text-fg-muted" role="status">
          <Spinner className="size-5" />
          Loading the 3D preview
        </div>
      ) : null}
      {failure ? <Fallback icon={state === 'csp' ? <ShieldAlert /> : <Box />} title={failure.title} body={failure.body} url={url} onRetry={state === 'csp' ? undefined : onRetry} /> : null}
      {state === 'model-error' ? (
        <Fallback
          icon={<Box />}
          title="The model file did not open"
          body="The viewer loaded, but this file could not be read. It may be blocked for this site (CORS), moved, or not a valid glTF binary."
          url={url}
          onRetry={onRetry}
        />
      ) : null}
    </div>
  )
}

function ImageView({ url, name, panorama }: { url: string; name: string; panorama: boolean }) {
  const [state, setState] = useState<'loading' | 'ready' | 'error'>('loading')
  return (
    <div className={cn('relative size-full min-h-56', panorama && 'owletly-scroll overflow-x-auto')}>
      {state !== 'error' ? (
        <img
          src={url}
          alt={`${panorama ? '360° photo' : 'Try-on layer'} of ${name}`}
          referrerPolicy="no-referrer"
          onLoad={() => setState('ready')}
          onError={() => setState('error')}
          className={cn('transition-opacity', panorama ? 'h-full min-h-56 max-w-none' : 'absolute inset-0 m-auto max-h-full max-w-full object-contain p-4', state === 'ready' ? 'opacity-100' : 'opacity-0')}
        />
      ) : null}
      {state === 'loading' ? (
        <div className="absolute inset-0 flex items-center justify-center" role="status">
          <Spinner className="size-5" />
          <span className="sr-only">Loading the picture</span>
        </div>
      ) : null}
      {state === 'error' ? (
        <Fallback
          icon={<ImageOff />}
          title="The picture did not load here"
          body="The address may be wrong, or this console’s security policy only shows pictures from its own address. Open the file to check it."
          url={url}
        />
      ) : null}
    </div>
  )
}

function Unpreviewable({ url }: { url: string }) {
  return (
    <div className="relative size-full min-h-56">
      <Fallback
        icon={<Box />}
        title="iPhone AR files have no browser preview"
        body="A .usdz opens in AR Quick Look on an iPhone or iPad. Preview the product’s .glb model instead; customers on Android and computers see that one."
        url={url}
      />
    </div>
  )
}

function Fallback({ icon, title, body, url, onRetry }: { icon: React.ReactNode; title: string; body: string; url: string; onRetry?: () => void }) {
  return (
    <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 p-5 text-center" role="note">
      <span className="text-fg-subtle [&_svg]:size-6" aria-hidden="true">
        {icon}
      </span>
      <p className="max-w-[40ch] text-sm font-medium text-fg">{title}</p>
      <p className="max-w-[48ch] text-xs text-fg-muted">{body}</p>
      <div className="mt-1 flex flex-wrap justify-center gap-2">
        <a
          href={url}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex h-8 items-center gap-1.5 rounded-md border border-line-strong bg-surface px-3 text-xs font-medium text-fg outline-none hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
        >
          <ExternalLink className="size-3.5" aria-hidden="true" />
          Open the file
        </a>
        {onRetry ? (
          <Button size="sm" variant="ghost" onClick={onRetry}>
            Try again
          </Button>
        ) : null}
      </div>
    </div>
  )
}
