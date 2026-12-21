import { ProblemError } from '@owletly/sdk'
import { problemMessage } from '../../../connect/lib/problem'

/** The AI listing writer's problem codes (open-platform.md §5), then connect's own (publish refusals). */
const LISTING_TEXT: Record<string, string> = {
  listing_ai_disabled: 'The AI listing writer is switched off for this workspace by the Owletly team.',
  listing_not_supported: 'Owletly does not write listing copy for this channel.',
  draft_not_editable: 'This draft can no longer be changed. Generate a new one (a live listing stays live until another is published).',
  draft_not_approved: 'Approve the draft before publishing it.',
  draft_not_approvable: 'Only a draft waiting for review can be approved.',
  draft_not_rejectable: 'Only drafts and approved drafts can be rejected.',
  version_conflict: 'This draft changed a moment ago. Close the editor and open it again.',
  connection_disconnected: 'That channel is disconnected.',
}

/** The owner-facing sentence for a bare code (listing job errors carry codes, not problems). */
export const listingCodeText = (code: string): string | undefined => LISTING_TEXT[code]

export function listingProblem(error: unknown): string {
  if (error instanceof ProblemError) {
    if (LISTING_TEXT[error.code]) return LISTING_TEXT[error.code]!
    if (error.code === 'validation_failed' && error.errors.length) return error.errors.map((e) => e.message).join(' ')
  }
  return problemMessage(error)
}
