import { ProblemError } from '@owletly/sdk'
import { problemNotice } from '@owletly/ui/problem'
import { problemMessage as connectMessage } from '../../connect/lib/problem'

export { fieldError } from '@owletly/ui/problem'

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

/** The plain sentence, the HTTP status and code (to quote to support) and a retry. */
export const ProblemNotice = problemNotice({ message: problemMessage, fields: false, detail: false })
