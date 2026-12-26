import { ProblemError } from '@owletly/sdk'
import { problemNotice } from '@owletly/ui/problem'

export { fieldError } from '@owletly/ui/problem'

/** Plain sentences for the live problem codes (kb/architecture/modules/live.md §5). */
const LIVE_PROBLEM: Record<string, string> = {
  video_in_use: 'Another open session already uses this live video. End that session or use a different video id.',
  version_conflict: 'Someone else changed this session while you were editing. Reload it and apply your changes again.',
  session_ended: 'This session has ended. Ended sessions are kept as a record and cannot be changed.',
  session_has_history: 'This session already has comments, so it cannot be deleted. End it instead.',
  comment_claimed: 'This comment already holds stock.',
  claim_not_locked: 'This hold is no longer active: it was ordered, expired or released.',
  claim_converted: 'This hold already became an order.',
  claim_not_possible: 'No stock could be held for this comment.',
  catalog_unavailable: 'Stock is not answering, so codes cannot be looked up right now.',
  inventory_unavailable: 'Stock is not answering, so stock cannot be held right now.',
  invalid_cursor: 'The live feed lost its place. Reload the page.',
}

/** Plain sentence for a problem+json error. Field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403) return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'owlLIVE is paused by the operations team. Comments are kept and processed when it resumes.'
    if (LIVE_PROBLEM[error.code]) return LIVE_PROBLEM[error.code]!
    if (error.status === 404) return 'This live session does not exist in this workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

export const ProblemNotice = problemNotice({ message: problemMessage })
