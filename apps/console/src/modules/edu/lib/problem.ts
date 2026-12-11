import { ProblemError } from '@owletly/sdk'

/** Plain sentences for the owlEDU problem codes (kb/architecture/modules/edu.md). */
const EDU_PROBLEM: Record<string, string> = {
  user_required: 'Lessons and progress belong to a person. Sign in with your own account to learn.',
  quizzes_disabled: 'Quizzes are switched off for your workspace. Mark the lesson as done instead.',
  no_quiz: 'This lesson has no quiz. Mark it as done instead.',
  quiz_required: 'Pass this lesson’s quiz to complete it. Your workspace counts a lesson as done only when its quiz is passed.',
  validation_failed: 'Answer every question, then check your answers.',
  edu_unavailable: 'The academy is resting for a moment. Your progress is safe; try again in a minute.',
}

export function eduProblem(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (EDU_PROBLEM[error.code]) return EDU_PROBLEM[error.code]!
    if (error.status === 404) return 'This lesson is not in the academy any more. It may have been moved or unpublished.'
    if (error.status === 403) return 'Your role cannot open the academy. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'The academy is paused by the Owletly operations team. Your progress is kept.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}
