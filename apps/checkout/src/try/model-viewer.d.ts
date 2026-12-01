import type { DetailedHTMLProps, HTMLAttributes } from 'react'

/** The subset of <model-viewer> (https://modelviewer.dev) the try page uses. */
export interface ModelViewerElement extends HTMLElement {
  canActivateAR: boolean
  activateAR(): Promise<void>
  loaded: boolean
}

type ModelViewerAttributes = DetailedHTMLProps<HTMLAttributes<ModelViewerElement>, ModelViewerElement> & {
  src?: string
  'ios-src'?: string
  poster?: string
  alt?: string
  'camera-controls'?: boolean
  'touch-action'?: string
  'auto-rotate'?: boolean
  'auto-rotate-delay'?: number | string
  'rotation-per-second'?: string
  'shadow-intensity'?: number | string
  exposure?: number | string
  'environment-image'?: string
  ar?: boolean
  'ar-modes'?: string
  'ar-scale'?: string
  'ar-placement'?: string
  'interaction-prompt'?: string
  loading?: 'auto' | 'lazy' | 'eager'
  reveal?: 'auto' | 'manual'
}

declare module 'react' {
  // eslint-disable-next-line @typescript-eslint/no-namespace
  namespace JSX {
    interface IntrinsicElements {
      'model-viewer': ModelViewerAttributes
    }
  }
}
