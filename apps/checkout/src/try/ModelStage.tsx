import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { Box, Hand } from 'lucide-react'
import { cn } from '@owletly/ui'
import type { ViewerTheme } from '@owletly/sdk/modules/try'
import { fmtFor, type Lang } from '../lib/lang'
import { TRY_COPY } from './copy'
import type { ModelViewerElement } from './model-viewer'
import { ShopperFace } from '../components/ShopperFace'

/** model-viewer only knows its built-in lighting presets; anything else falls back to neutral. */
const ENV: Record<string, string> = { neutral: 'neutral', studio: 'neutral', outdoor: 'legacy' }

interface StageProps {
  glb?: string
  usdz?: string
  poster?: string | null
  alt: string
  theme: ViewerTheme
  arEnabled: boolean
  anchor?: string
  arScale?: string
  lang: Lang
  onRotate: () => void
  onArTap: () => void
}

/**
 * The 3D stage. model-viewer (and three.js under it) is imported only when this component mounts, so the
 * checkout route never pays for it. AR uses the platform launcher: Scene Viewer on Android, Quick Look on iOS
 * (needs the usdz), WebXR where available.
 */
export function ModelStage({ glb, usdz, poster, alt, theme, arEnabled, anchor, arScale, lang, onRotate, onArTap }: StageProps) {
  const t = TRY_COPY[lang]
  const f = fmtFor(lang)
  const ref = useRef<ModelViewerElement>(null)
  const [moduleReady, setModuleReady] = useState(false)
  const [progress, setProgress] = useState(0)
  const [failed, setFailed] = useState(false)
  const [canAR, setCanAR] = useState(false)
  const [touched, setTouched] = useState(false)

  useEffect(() => {
    let alive = true
    import('@google/model-viewer')
      .then(() => alive && setModuleReady(true))
      .catch(() => alive && setFailed(true))
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    const el = ref.current
    if (!moduleReady || !el) return
    let rotated = false
    const onProgress = (e: Event) => setProgress(Number((e as CustomEvent<{ totalProgress: number }>).detail?.totalProgress ?? 0))
    const onLoad = () => {
      setProgress(1)
      setCanAR(Boolean(el.canActivateAR))
    }
    const onError = () => setFailed(true)
    const onCamera = (e: Event) => {
      if ((e as CustomEvent<{ source: string }>).detail?.source !== 'user-interaction') return
      setTouched(true)
      if (!rotated) {
        rotated = true
        onRotate()
      }
    }
    el.addEventListener('progress', onProgress)
    el.addEventListener('load', onLoad)
    el.addEventListener('error', onError)
    el.addEventListener('camera-change', onCamera)
    return () => {
      el.removeEventListener('progress', onProgress)
      el.removeEventListener('load', onLoad)
      el.removeEventListener('error', onError)
      el.removeEventListener('camera-change', onCamera)
    }
  }, [moduleReady, onRotate])

  const loading = !failed && progress < 1
  const pct = Math.round(progress * 100)

  return (
    <div className="relative size-full">
      {moduleReady && !failed ? (
        <model-viewer
          ref={ref}
          src={glb}
          ios-src={usdz}
          poster={poster ?? undefined}
          alt={alt}
          camera-controls
          touch-action="pan-y"
          auto-rotate={theme.auto_rotate || undefined}
          auto-rotate-delay={1200}
          rotation-per-second="16deg"
          shadow-intensity={theme.shadow_intensity}
          exposure={theme.exposure}
          environment-image={ENV[theme.environment] ?? 'neutral'}
          ar={arEnabled || undefined}
          ar-modes="webxr scene-viewer quick-look"
          ar-scale={arScale === 'fixed' ? 'fixed' : 'auto'}
          ar-placement={anchor === 'wall' ? 'wall' : 'floor'}
          interaction-prompt="none"
          loading="eager"
          className="block size-full"
          style={{ background: 'transparent', ['--poster-color' as string]: 'transparent' }}
        >
          {/* Our own AR and progress UI below; empty slots hide the built-in ones. */}
          <span slot="ar-button" hidden />
          <span slot="progress-bar" hidden />
        </model-viewer>
      ) : null}

      {failed ? (
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 px-8 text-center text-sm text-fg-muted">
          <Box className="size-8 text-fg-faint" strokeWidth={1.5} aria-hidden="true" />
          <p className="max-w-[32ch]">{t.modelFailed}</p>
        </div>
      ) : null}

      {loading && !poster ? (
        // no poster to look at while the model streams in: the shop's face waits in the middle of the stage
        <div className="pointer-events-none absolute inset-0 grid place-items-center">
          <ShopperFace mood="wait" size={60} className="text-[var(--merchant)] opacity-80" />
        </div>
      ) : null}
      {loading ? (
        <div className="pointer-events-none absolute inset-x-8 bottom-6" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} aria-label={t.loadingModel(f.num(pct))}>
          <div className="h-1 overflow-hidden rounded-full bg-fg/8">
            {/* scaleX, not width: the bar grows on the compositor */}
            <div className="h-full origin-left rounded-full bg-product transition-transform duration-300 ease-out" style={{ transform: `scaleX(${Math.max(4, pct) / 100})` }} />
          </div>
        </div>
      ) : null}

      {!loading && !failed ? (
        <div className="pointer-events-none absolute inset-x-0 bottom-4 flex items-end justify-between gap-3 px-4">
          <span className={cn('flex items-center gap-1.5 whitespace-nowrap rounded-full bg-surface/85 px-3 py-1.5 text-xs text-fg-muted shadow-xs backdrop-blur transition-opacity duration-500', touched && 'opacity-0')}>
            <Hand className="size-3.5" aria-hidden="true" />
            {t.dragHint}
          </span>
          {arEnabled && canAR ? (
            <button
              type="button"
              onClick={() => {
                onArTap()
                void ref.current?.activateAR()
              }}
              className="pointer-events-auto flex h-11 shrink-0 items-center gap-2 whitespace-nowrap rounded-full bg-product px-4 text-sm font-medium text-white shadow-md transition-[filter] hover:brightness-110"
            >
              <Box className="size-4" aria-hidden="true" />
              {t.arButton}
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

/**
 * A 360° view from one image: a spin strip of `frames` equal frames side by side, or (frames ≤ 1) a panorama
 * that pans. Drag or use the arrow keys.
 */
export function Spin360({ url, frames, alt, lang, onRotate }: { url: string; frames?: number; alt: string; lang: Lang; onRotate: () => void }) {
  const t = TRY_COPY[lang]
  const n = Math.max(1, Math.floor(frames ?? 1))
  const [pos, setPos] = useState(0)
  const drag = useRef<{ x: number; start: number } | null>(null)
  const rotated = useRef(false)
  const turn = (next: number) => {
    setPos(next)
    if (!rotated.current) {
      rotated.current = true
      onRotate()
    }
  }
  const onDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    e.currentTarget.setPointerCapture(e.pointerId)
    drag.current = { x: e.clientX, start: pos }
  }
  const onMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag.current) return
    const dx = e.clientX - drag.current.x
    turn(n > 1 ? drag.current.start + Math.round(dx / 10) : drag.current.start + dx)
  }
  const frame = n > 1 ? ((pos % n) + n) % n : 0
  return (
    <div
      role="img"
      aria-label={`${alt}. ${t.spinHint}`}
      tabIndex={0}
      onPointerDown={onDown}
      onPointerMove={onMove}
      onPointerUp={() => (drag.current = null)}
      onPointerCancel={() => (drag.current = null)}
      onKeyDown={(e) => {
        if (e.key === 'ArrowLeft') turn(pos - (n > 1 ? 1 : 40))
        if (e.key === 'ArrowRight') turn(pos + (n > 1 ? 1 : 40))
      }}
      className="size-full cursor-grab touch-pan-y select-none bg-no-repeat active:cursor-grabbing"
      style={
        n > 1
          ? { backgroundImage: `url("${url}")`, backgroundSize: `${n * 100}% auto`, backgroundPosition: `${(frame / (n - 1)) * 100}% center` }
          : { backgroundImage: `url("${url}")`, backgroundSize: 'auto 100%', backgroundRepeat: 'repeat-x', backgroundPosition: `${pos}px center` }
      }
    />
  )
}
