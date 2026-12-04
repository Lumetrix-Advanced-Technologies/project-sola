import type { AssetKind, AssetStatus, DeviceClass, LinkChannel, LinkState, OsName } from '@owletly/sdk/modules/try'

/** What each asset kind is, in the merchant's words, and which file extensions fit it (server check §3.3). */
export const KIND: Record<AssetKind, { label: string; short: string; detail: string; ext: string[]; preview: 'model' | 'image' | 'none' }> = {
  glb: { label: '3D model (.glb)', short: '3D model', detail: 'Turn the product around in the browser; Android opens it in AR.', ext: ['.glb'], preview: 'model' },
  usdz: { label: 'iPhone AR model (.usdz)', short: 'iPhone AR', detail: 'Opens in AR Quick Look on iPhone and iPad. Add a .glb too for everyone else.', ext: ['.usdz'], preview: 'none' },
  image360: { label: '360° photo', short: '360° photo', detail: 'A panorama or a strip of frames shot around the product.', ext: ['.jpg', '.jpeg', '.png', '.webp', '.avif'], preview: 'image' },
  face_overlay: { label: 'Face try-on layer', short: 'Face layer', detail: 'Glasses, hijab pins, make-up: placed on the customer’s face by the camera.', ext: ['.glb', '.png', '.webp'], preview: 'model' },
  wrist_overlay: { label: 'Wrist try-on layer', short: 'Wrist layer', detail: 'Watches, bangles and bracelets on the customer’s wrist.', ext: ['.glb', '.png', '.webp'], preview: 'model' },
  ear_overlay: { label: 'Ear try-on layer', short: 'Ear layer', detail: 'Earrings and jhumkas, one ear or both.', ext: ['.glb', '.png', '.webp'], preview: 'model' },
}

export const KIND_ORDER: AssetKind[] = ['glb', 'usdz', 'image360', 'face_overlay', 'wrist_overlay', 'ear_overlay']

/** Overlays need the `try.face_ar` flag before customers see them. */
export function isOverlay(k: AssetKind): boolean {
  return k === 'face_overlay' || k === 'wrist_overlay' || k === 'ear_overlay'
}

export const ANCHOR_LABEL: Record<string, string> = {
  floor: 'On the floor',
  wall: 'On a wall',
  face: 'Whole face',
  forehead: 'Forehead',
  eyes: 'Eyes',
  nose: 'Nose',
  mouth: 'Mouth',
  chin: 'Chin',
  both_ears: 'Both ears',
  left_ear: 'Left ear',
  right_ear: 'Right ear',
  left_wrist: 'Left wrist',
  right_wrist: 'Right wrist',
}

export function anchorLabel(a: string | undefined): string {
  if (!a) return '—'
  return ANCHOR_LABEL[a] ?? a.replace(/_/g, ' ')
}

export const ASSET_STATUS: Record<AssetStatus, { label: string; tone: 'ok' | 'info' | 'down' }> = {
  ready: { label: 'Live', tone: 'ok' },
  processing: { label: 'Checking', tone: 'info' },
  failed: { label: 'Check failed', tone: 'down' },
}

/** The checker's reasons (`http_404: …`, `bad_content_type`, `too_large`, `timeout`) as a sentence. */
export function statusReason(reason: string): string {
  if (!reason) return ''
  const [code, ...rest] = reason.split(':')
  const detail = rest.join(':').trim()
  const http = /^http_(\d{3})$/.exec(code ?? '')
  if (http) return `The address answered HTTP ${http[1]}${http[1] === '404' ? ' (not found)' : http[1] === '403' ? ' (forbidden)' : ''}. Check the link.`
  const map: Record<string, string> = {
    bad_content_type: 'The address does not serve a file of this kind (wrong content type).',
    too_large: 'The file is larger than the workspace allows.',
    timeout: 'The address took too long to answer. owletly tries again on its own.',
    dns_error: 'The host name could not be found.',
    tls_error: 'The secure connection failed (the site’s certificate is not valid).',
    blocked_address: 'The address points to a private network, so owletly will not fetch it.',
    too_many_redirects: 'The address redirects too many times.',
    redirect_blocked: 'The address redirects to a host that is not allowed.',
    connect_error: 'The host refused the connection. owletly tries again on its own.',
    invalid_url: 'The address is not valid.',
    asset_edited: 'The asset was edited during the check; it is checked again.',
  }
  return map[code ?? ''] ?? (detail ? `${code}: ${detail}` : reason)
}

export const LINK_STATE: Record<LinkState, { label: string; tone: 'ok' | 'neutral' | 'down' }> = {
  active: { label: 'Active', tone: 'ok' },
  expired: { label: 'Expired', tone: 'neutral' },
  revoked: { label: 'Stopped', tone: 'down' },
}

export const LINK_CHANNELS: { value: LinkChannel; label: string }[] = [
  { value: 'messenger', label: 'Messenger' },
  { value: 'whatsapp', label: 'WhatsApp' },
  { value: 'instagram', label: 'Instagram' },
  { value: 'live_stream', label: 'Live stream' },
  { value: 'web', label: 'Website' },
  { value: 'pos', label: 'Shop counter' },
  { value: 'manual', label: 'Other' },
]

export function linkChannelLabel(c: string): string {
  return LINK_CHANNELS.find((x) => x.value === c)?.label ?? (c ? c.replace(/_/g, ' ') : '—')
}

export const DEVICE: Record<DeviceClass, string> = { mobile: 'Phone', tablet: 'Tablet', desktop: 'Computer', unknown: 'Unknown' }
export const OS: Record<OsName, string> = { ios: 'iPhone / iPad', android: 'Android', windows: 'Windows', macos: 'Mac', linux: 'Linux', other: 'Other' }

/** 85224 → "1 min 25 s". */
export function duration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0 s'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  const r = s % 60
  if (m < 60) return r ? `${m} min ${r} s` : `${m} min`
  const h = Math.floor(m / 60)
  return `${h} h ${m % 60} min`
}

/** 37118 → "36 KB". */
export function bytes(n: number | null | undefined): string {
  if (n === null || n === undefined) return '—'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KB`
  return `${(n / (1024 * 1024)).toFixed(1).replace(/\.0$/, '')} MB`
}

/** Hours → "7 days" / "36 hours". */
export function hoursLabel(h: number): string {
  if (h % 24 === 0) {
    const d = h / 24
    return `${d} ${d === 1 ? 'day' : 'days'}`
  }
  return `${h} ${h === 1 ? 'hour' : 'hours'}`
}

/** Whether the URL's file extension (if any) fits the kind; a URL without an extension is accepted by the server. */
export function extensionFits(kind: AssetKind, url: string): boolean {
  let path: string
  try {
    path = new URL(url).pathname
  } catch {
    return true
  }
  const last = path.split('/').pop() ?? ''
  if (!last.includes('.')) return true
  const ext = `.${last.split('.').pop()!.toLowerCase()}`
  return KIND[kind].ext.includes(ext)
}

/** Client-side mirror of the server's URL rules, so obvious mistakes show before saving (the server still decides). */
export function urlProblem(url: string): string | null {
  const v = url.trim()
  if (!v) return 'Paste the file’s address.'
  let u: URL
  try {
    u = new URL(v)
  } catch {
    return 'This is not a web address. It should start with https://'
  }
  if (u.protocol !== 'https:') return 'Use an https:// address.'
  if (u.username || u.password) return 'Remove the user name or password from the address.'
  if (u.port && u.port !== '443') return 'Use the standard https port (no :port in the address).'
  const h = u.hostname
  if (/^\d+\.\d+\.\d+\.\d+$/.test(h) || h.includes(':') || h === 'localhost' || /\.(local|internal|localhost)$/.test(h) || !h.includes('.')) {
    return 'Use a public web address (no IP address, localhost or internal name).'
  }
  return null
}
