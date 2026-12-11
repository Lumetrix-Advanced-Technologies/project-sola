/**
 * In-app feedback (founders A-19, alpha plan §4.10): what a report holds and how it travels. The apps send it to
 * owletly-core's notify module (`POST /v1/notify/feedback`, then the screenshot as raw bytes to
 * `PUT /v1/notify/feedback/{id}/screenshot`); when that fails, the dialog offers the same report by email to the
 * support mailbox and as text to paste into the testers' group, so no report is lost.
 *
 * A report never carries shopper data on purpose: the page is the path only (no query string, no fragment: searches
 * and filters can hold a customer's name or phone), and the person is asked not to type customers' details.
 */

export type FeedbackApp = 'console' | 'ops' | 'checkout'

/** How bad it is, in the tester's words; the daily sorter maps it to the bug log's severities. */
export type FeedbackSeverity = 'blocker' | 'problem' | 'idea'

export const SEVERITIES: { value: FeedbackSeverity; label: string; hint: string }[] = [
  { value: 'blocker', label: 'Blocks my work', hint: 'I cannot continue.' },
  { value: 'problem', label: 'Something is wrong', hint: 'It works, but not as it should.' },
  { value: 'idea', label: 'Idea or question', hint: 'A wish, a question, a thought.' },
]

export interface FeedbackScreenshot {
  name: string
  content_type: 'image/png' | 'image/jpeg' | 'image/webp'
  /** Base64 of the image bytes (no data: prefix). */
  data_base64: string
}

/** A report as the dialog builds it (toNotifyFeedback turns it into the notify module's body). */
export interface FeedbackReport {
  message: string
  severity: FeedbackSeverity
  app: FeedbackApp
  /** location.pathname only. */
  page: string
  /** The app build (VITE_OWLETLY_BUILD: a version or commit), 'dev' locally. */
  build: string
  workspace_id: string | null
  viewport: string
  user_agent: string
  language: string
  screenshot: FeedbackScreenshot | null
}

/**
 * What sending a report came to. `unavailable`: no feedback endpoint (404 / 405 / 501); `failed`: anything else.
 * `screenshotFailed`: the report arrived but its screenshot could not be attached.
 */
export type FeedbackOutcome =
  | { delivered: true; reference?: string; screenshotFailed?: boolean }
  | { delivered: false; reason: 'unavailable' | 'failed'; detail?: string }

export const MAX_MESSAGE = 4000
/** A screenshot larger than this is refused before upload (after shrinking): the notify module's default cap (2 MiB). */
export const MAX_SCREENSHOT_BYTES = 2 * 1024 * 1024
export const SCREENSHOT_TYPES = ['image/png', 'image/jpeg', 'image/webp'] as const

/** The page as a report names it: the path, never the query string or the fragment. */
export function pageOf(location: Pick<Location, 'pathname'>): string {
  return location.pathname || '/'
}

export interface ReportContext {
  app: FeedbackApp
  build: string
  workspaceId?: string | null
}

export function buildReport(
  input: { message: string; severity: FeedbackSeverity; screenshot: FeedbackScreenshot | null },
  ctx: ReportContext,
  env: { location: Pick<Location, 'pathname'>; innerWidth: number; innerHeight: number; navigator: Pick<Navigator, 'userAgent' | 'language'> } = window,
): FeedbackReport {
  return {
    message: input.message.trim().slice(0, MAX_MESSAGE),
    severity: input.severity,
    app: ctx.app,
    page: pageOf(env.location),
    build: ctx.build || 'dev',
    workspace_id: ctx.workspaceId ?? null,
    viewport: `${env.innerWidth}x${env.innerHeight}`,
    user_agent: env.navigator.userAgent,
    language: env.navigator.language,
    screenshot: input.screenshot,
  }
}

const SEVERITY_LABEL = Object.fromEntries(SEVERITIES.map((s) => [s.value, s.label])) as Record<FeedbackSeverity, string>

/** The report as plain text: for the email fallback and for pasting into the testers' group. */
export function reportText(r: FeedbackReport): string {
  const lines = [
    `Owletly feedback (${SEVERITY_LABEL[r.severity]})`,
    '',
    r.message,
    '',
    `App: ${r.app} · page ${r.page}`,
    `Build: ${r.build}${r.workspace_id ? ` · workspace ${r.workspace_id}` : ''}`,
    `Screen: ${r.viewport} · ${r.language}`,
    `Browser: ${r.user_agent}`,
  ]
  if (r.screenshot) lines.push(`Screenshot: ${r.screenshot.name} (attach it to this email)`)
  return lines.join('\n')
}

/** A mailto: address with the report (mail clients cap the length: the message is cut, never the context lines). */
export function reportMailto(r: FeedbackReport, to: string): string {
  const subject = `Owletly feedback: ${SEVERITY_LABEL[r.severity]} (${r.app} ${r.page})`.slice(0, 140)
  let body = reportText(r)
  if (body.length > 1800) body = reportText({ ...r, message: `${r.message.slice(0, 1500)} …` })
  return `mailto:${to}?subject=${encodeURIComponent(subject)}&body=${encodeURIComponent(body)}`
}

/** An HTTP status from the feedback endpoint that means "not there (yet)". */
export const isUnavailableStatus = (status: number): boolean => status === 404 || status === 405 || status === 501

/** Why a picked or pasted file cannot be attached, or null. */
export function screenshotProblem(file: Pick<File, 'type' | 'size'>): string | null {
  if (!(SCREENSHOT_TYPES as readonly string[]).includes(file.type)) return 'Attach a PNG, JPEG or WebP image.'
  if (file.size > 12 * 1024 * 1024) return 'That image is too large (over 12 MB). Take a smaller screenshot.'
  return null
}

const readDataUrl = (blob: Blob) =>
  new Promise<string>((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(String(r.result))
    r.onerror = () => reject(r.error ?? new Error('could not read the image'))
    r.readAsDataURL(blob)
  })

/**
 * Reads a screenshot; a large one is scaled down (longest side 1600 px, JPEG) where the browser can draw it, so a
 * report stays small on a slow connection.
 */
export async function readScreenshot(file: File, maxSide = 1600): Promise<FeedbackScreenshot> {
  let dataUrl = await readDataUrl(file)
  let type = file.type as FeedbackScreenshot['content_type']
  if (file.size > 600 * 1024 && typeof document !== 'undefined') {
    try {
      const img = new Image()
      img.src = dataUrl
      await img.decode()
      const scale = Math.min(1, maxSide / Math.max(img.naturalWidth, img.naturalHeight))
      const canvas = document.createElement('canvas')
      canvas.width = Math.round(img.naturalWidth * scale)
      canvas.height = Math.round(img.naturalHeight * scale)
      const g = canvas.getContext('2d')
      if (g) {
        g.drawImage(img, 0, 0, canvas.width, canvas.height)
        const smaller = canvas.toDataURL('image/jpeg', 0.85)
        if (smaller.length < dataUrl.length) {
          dataUrl = smaller
          type = 'image/jpeg'
        }
      }
    } catch {
      // keep the original
    }
  }
  const data = dataUrl.slice(dataUrl.indexOf(',') + 1)
  const name = type === 'image/jpeg' && file.type !== 'image/jpeg' ? file.name.replace(/\.\w+$/, '') + '.jpg' : file.name || 'screenshot.png'
  if ((data.length * 3) / 4 > MAX_SCREENSHOT_BYTES) throw new Error('That image is still too large after shrinking it. Crop it and try again.')
  return { name, content_type: type, data_base64: data }
}

/** The body of owletly-core's POST /v1/notify/feedback (the notify module; unknown fields are refused). */
export interface NotifyFeedbackBody {
  text: string
  kind: 'bug' | 'idea'
  severity: 'low' | 'normal' | 'blocker'
  page_url: string
  app: FeedbackApp
  app_version: string
  locale: string
}

/**
 * A report as the notify module takes it. The workspace and the browser come from the session and the request itself;
 * the screen size, which the module does not keep, ends the text so the person sorting reports still sees it.
 */
export function toNotifyFeedback(r: FeedbackReport): NotifyFeedbackBody {
  return {
    text: `${r.message}\n\n(screen ${r.viewport})`,
    kind: r.severity === 'idea' ? 'idea' : 'bug',
    severity: r.severity === 'blocker' ? 'blocker' : r.severity === 'problem' ? 'normal' : 'low',
    page_url: r.page,
    app: r.app,
    app_version: r.build,
    locale: r.language,
  }
}

const bytesOf = (b64: string): Uint8Array<ArrayBuffer> => Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))

/** What <FeedbackButton>'s sender needs from the app's API client. */
export interface FeedbackTransport {
  /** POST a JSON body (idempotent per report); answers the parsed body. */
  post: (path: string, body: NotifyFeedbackBody) => Promise<unknown>
  /** PUT raw image bytes with their content type (the screenshot). */
  putImage: (path: string, image: Blob) => Promise<unknown>
}

/**
 * A `send` for <FeedbackButton> over the app's API client: POST /v1/notify/feedback, then the screenshot (if any) to
 * the upload path the answer names. A 404, 405 or 501 means the server has no feedback inbox (the dialog then offers
 * email and copy); anything else that fails is `failed`, with a sentence for the person. A screenshot that cannot be
 * attached does not undo the report: it is delivered, with `screenshotFailed`.
 */
export function feedbackSender(api: FeedbackTransport): (r: FeedbackReport) => Promise<FeedbackOutcome> {
  return async (report) => {
    try {
      const res = (await api.post('/v1/notify/feedback', toNotifyFeedback(report))) as
        | { id?: string; reference?: string; screenshot_upload?: string }
        | undefined
        | null
      const out: FeedbackOutcome = { delivered: true, reference: res?.reference ?? res?.id }
      if (report.screenshot && res?.id) {
        const path = res.screenshot_upload ?? `/v1/notify/feedback/${encodeURIComponent(res.id)}/screenshot`
        try {
          await api.putImage(path, new Blob([bytesOf(report.screenshot.data_base64)], { type: report.screenshot.content_type }))
        } catch {
          out.screenshotFailed = true
        }
      }
      return out
    } catch (e) {
      const status = typeof (e as { status?: unknown })?.status === 'number' ? (e as { status: number }).status : 0
      if (isUnavailableStatus(status)) return { delivered: false, reason: 'unavailable' }
      const detail =
        status === 0
          ? 'Could not reach Owletly from this network.'
          : status === 413
            ? 'The screenshot is too large for the server.'
            : status === 429
              ? 'Too many reports in a short time.'
              : status >= 500
                ? 'Owletly is not answering right now.'
                : undefined
      return { delivered: false, reason: 'failed', detail }
    }
  }
}
