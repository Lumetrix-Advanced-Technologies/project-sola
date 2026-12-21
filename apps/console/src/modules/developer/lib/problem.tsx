import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'
import { problemMessage as connectMessage } from '../../connect/lib/problem'

/** Problem codes of the keys, webhooks and MCP APIs in words the owner can act on (open-platform.md §2-§4). */
export const DEV_PROBLEM_TEXT: Record<string, string> = {
  unsafe_url:
    'Owletly cannot send to that address: it must be a public https address (no private or local addresses, no user name or password in it).',
  too_many_endpoints: 'This workspace has the most webhook endpoints it can have. Delete one you no longer use first.',
  endpoint_disabled: 'This endpoint is off. Switch it on before sending a test or sending a delivery again.',
  version_conflict: 'Someone changed this a moment ago. Reload, then try again.',
  permission_denied: 'Only the workspace owner can create a key with the owner role. Pick another role.',
  listing_ai_disabled: 'The AI listing writer is switched off for this workspace by the Owletly team.',
  open_platform_unavailable: 'Webhooks and MCP are not available right now. Try again in a little while.',
  // a create repeated after a lost answer: the key or endpoint exists, but its secret is shown only once and is gone
  idempotent_secret_not_replayable:
    'It was created, but the answer with its secret was lost on the way and the secret is never shown twice. Revoke the new key (or rotate the endpoint’s secret) and use the fresh one.',
  scope_exceeds_key: 'A key can create keys only with access it has itself. Pick fewer permissions.',
  role_exceeds_key: 'A key can create keys only with a role it has itself. Pick a smaller role.',
}

export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError && DEV_PROBLEM_TEXT[error.code]) return DEV_PROBLEM_TEXT[error.code]!
  return connectMessage(error)
}

/** Field-error lookup: exact path first, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  for (const f of fields) if (map[f]) return capital(map[f])
  for (const f of fields) {
    const k = Object.keys(map).find((key) => key.startsWith(`${f}.`) || key.startsWith(`${f}[`))
    if (k) return capital(map[k])
  }
  return undefined
}

const capital = (s: string | undefined) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s)

/** Inline error block: the plain sentence, the HTTP status and code (to quote to support) and a retry. */
export function ProblemNotice({ error, title, onRetry, className }: { error: unknown; title?: ReactNode; onRetry?: () => void; className?: string }) {
  const p = error instanceof ProblemError ? error : null
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const message = problemMessage(error)
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 px-4 py-3 text-sm', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? message}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{message}</p> : null}
        {p ? (
          <p className="mt-1 text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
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
