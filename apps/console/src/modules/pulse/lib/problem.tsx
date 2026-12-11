import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'

/** Plain-language messages for the problem codes of pulse and try (kb pulse §5, try §5) and the platform. */
const CODE_MESSAGE: Record<string, string> = {
  // pulse
  feature_disabled: 'This feature is turned off for the workspace.',
  setting_operator_only: 'Only the Owletly operations team can change that setting.',
  invalid_settings: 'Some settings are out of range.',
  fx_rate_missing: 'An ad account or order is in a foreign currency and has no exchange rate yet. Add one in the pulse settings.',
  fx_rate_invalid: 'An exchange rate in the pulse settings is not a valid number.',
  ads_auth_failed: 'Meta refused the access token. Reconnect the ad account with a new token.',
  ads_rejected: 'Meta rejected the request for this ad account.',
  ads_request_failed: 'Meta did not answer. The next scheduled sync tries again.',
  integration_not_configured: 'The Meta connection is not set up for this workspace.',
  // try
  link_not_found: 'That link does not exist any more.',
  link_expired: 'That link has expired. Issue a new one.',
  link_revoked: 'That link was stopped. Issue a new one.',
  asset_exists: 'This product already has an asset of that kind with the same URL.',
  version_conflict: 'Someone else changed this a moment ago. Reload it and try again.',
  asset_limit: 'This product already has the most assets allowed. Remove one first.',
  product_unavailable: 'The product is archived or no longer sellable.',
  probe_disabled: 'URL checks are switched off for this workspace, so assets go live without a check.',
  cta_disabled: 'The order button is switched off for try-on pages.',
  catalog_unavailable: 'Stock is not answering, so the product cannot be checked. Try again in a minute.',
  checkout_unavailable: 'Checkout is not answering. Try again in a minute.',
  rate_limited: 'Too many requests in a short time. Wait a moment and try again.',
  // platform
  idempotency_conflict: 'This request was already sent with different details. Reload and try again.',
  not_found: 'This record does not exist, or it belongs to another workspace.',
}

/** Field-level codes the try asset API returns, in the merchant's words. */
const FIELD_CODE_MESSAGE: Record<string, string> = {
  url_scheme: 'Use an https:// address.',
  url_credentials: 'Remove the user name or password from the address.',
  url_port: 'Use the standard https port (no :port in the address).',
  url_host: 'Use a public web address (no IP address, localhost or internal name).',
  url_host_not_allowed: 'This host is not on the workspace’s list of allowed asset hosts.',
  url_extension: 'The file extension does not fit this kind (for example .glb for a 3D model).',
  kind_disabled: 'This kind of asset is switched off for the workspace.',
  out_of_range: 'The value is out of range.',
  not_allowed: 'This field is not allowed for this kind.',
  too_large: 'The file is larger than the workspace allows.',
}

/** Humane sentence for a problem+json error; field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return error.code === 'timeout' ? 'Owletly took too long to answer. Try again.' : 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 503 && error.code === 'module_killed') return 'This product is paused by the Owletly operations team. Nothing is lost; it resumes on its own.'
    if (CODE_MESSAGE[error.code]) return CODE_MESSAGE[error.code]!
    if (error.status === 403) return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 404) return 'This record does not exist, or it belongs to another workspace.'
    if (error.status === 429) return CODE_MESSAGE.rate_limited!
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    if (error.errors.some((e) => e.field && e.field !== '$')) return 'Some fields need a fix before this can be saved.'
    return sentence(error.detail || error.title)
  }
  return error instanceof Error ? error.message : String(error)
}

/** The message for one field error: our wording for known codes, else the server's. */
export function fieldMessage(code: string, message: string): string {
  return FIELD_CODE_MESSAGE[code] ?? sentence(message)
}

/**
 * Inline error block: what failed, the server's words, per-field errors, and a retry when it helps.
 * Used for failed queries (page sections) and failed mutations (forms and dialogs).
 */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
}) {
  const p = error instanceof ProblemError ? error : null
  const fields = p?.errors.filter((e) => e.field && e.field !== '$') ?? []
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const msg = problemMessage(error)
  const detail = p?.detail && sentence(p.detail) !== msg ? p.detail : null
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? msg}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{msg}</p> : null}
        {fields.length ? (
          <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-fg-muted">
            {fields.map((f) => (
              <li key={f.field + f.code}>
                <span className="font-medium text-fg">{fieldLabel(f.field)}</span>: {fieldMessage(f.code, f.message)}
              </li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 break-words text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
            {detail && !fields.length ? `: ${detail}` : ''}
          </p>
        ) : null}
      </div>
      {onRetry ? (
        <Button size="sm" variant="ghost" icon={<RotateCw />} onClick={onRetry} className="-my-0.5 shrink-0">
          Retry
        </Button>
      ) : null}
    </div>
  )
}

function sentence(s: string): string {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** "metadata.offset.x" → "Offset x"; "ttl_hours" → "Ttl hours". */
export function fieldLabel(field: string): string {
  const s = field
    .replace(/^metadata\./, '')
    .replace(/_minor\b/, '')
    .replace(/\[(\d+)\]/g, ' $1')
    .replace(/[._]/g, ' ')
    .trim()
  const nice: Record<string, string> = { url: 'Address', 'poster url': 'Poster address', 'ttl hours': 'Valid for', 'product id': 'Product', 'contact id': 'Customer' }
  const k = s.toLowerCase()
  if (nice[k]) return nice[k]!
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/** Field-error lookup for forms: tries each dotted path exactly, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  for (const f of fields) {
    const hit = error.errors.find((e) => e.field === f)
    if (hit) return fieldMessage(hit.code, hit.message)
  }
  for (const f of fields) {
    const hit = error.errors.find((e) => e.field.startsWith(`${f}.`) || e.field.startsWith(`${f}[`))
    if (hit) return fieldMessage(hit.code, hit.message)
  }
  return undefined
}
