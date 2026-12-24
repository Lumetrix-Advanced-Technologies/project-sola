import { useEffect, useRef, useState } from 'react'
import { Button, Dialog } from '@owletly/ui'
import { cameraAvailable, cameraReader, TILL_FORMATS } from '../lib/barcode'
import { usePosCopy } from '../lib/i18n'

/**
 * Scans a code with the device camera: the browser's BarcodeDetector where it reads the till's formats (Chrome on
 * Android, D-1680), zxing everywhere else (lib/zxing.ts, loaded when the camera first opens). When the camera is refused
 * or missing the dialog says so and the code is scanned with a keyboard-wedge scanner or typed instead.
 */
export function CameraScanner({ open, onClose, onScan, formats = TILL_FORMATS, title }: {
  open: boolean
  onClose: () => void
  onScan: (code: string) => void
  formats?: string[]
  title?: string
}) {
  const t = usePosCopy()
  return (
    <Dialog open={open} onClose={onClose} title={title ?? t.camera.title} footer={<Button onClick={onClose}>{t.common.close}</Button>}>
      {open && (cameraAvailable() ? <CameraView formats={formats} onScan={onScan} /> : <Fallback>{t.camera.noCamera}</Fallback>)}
    </Dialog>
  )
}

function Fallback({ children }: { children: string }) {
  return (
    <p role="alert" className="text-sm text-fg-muted">
      {children}
    </p>
  )
}

/** The camera while the dialog is open: started on mount, stopped on unmount. */
function CameraView({ formats, onScan }: { formats: string[]; onScan: (code: string) => void }) {
  const t = usePosCopy()
  const video = useRef<HTMLVideoElement>(null)
  const [refused, setRefused] = useState(false)
  const [reader, setReader] = useState<'native' | 'zxing' | null>(null)
  const done = useRef(onScan)
  useEffect(() => {
    done.current = onScan
  }, [onScan])

  useEffect(() => {
    let stream: MediaStream | null = null
    let timer: ReturnType<typeof setTimeout> | undefined
    let live = true
    void (async () => {
      try {
        const [{ kind, detector }, s] = await Promise.all([
          cameraReader(formats),
          navigator.mediaDevices.getUserMedia({ video: { facingMode: 'environment' }, audio: false }),
        ])
        if (!live) {
          s.getTracks().forEach((tr) => tr.stop())
          return
        }
        stream = s
        setReader(kind)
        const v = video.current
        if (!v) return
        v.srcObject = s
        await v.play().catch(() => undefined)
        // one frame at a time (zxing decodes on the main thread: never two at once), every 250 ms
        const tick = async () => {
          if (!live) return
          if (v.videoWidth) {
            const code = (await detector.detect(v).catch(() => [])).find((c) => c.rawValue)?.rawValue
            if (code && live) {
              live = false
              done.current(code)
              return
            }
          }
          timer = setTimeout(() => void tick(), 250)
        }
        void tick()
      } catch {
        if (live) setRefused(true)
      }
    })()
    return () => {
      live = false
      if (timer) clearTimeout(timer)
      stream?.getTracks().forEach((tr) => tr.stop())
    }
  }, [formats])

  if (refused) return <Fallback>{t.camera.refused}</Fallback>
  return (
    <div className="space-y-2">
      <video ref={video} className="aspect-video w-full rounded-lg bg-inverse object-cover" muted playsInline aria-label={t.camera.video} />
      {reader === 'zxing' && <p className="text-xs text-fg-subtle">{t.camera.zxingHint}</p>}
    </div>
  )
}
