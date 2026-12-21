import type { QuestionResult, QuizQuestion, QuizResult } from '@owletly/sdk/modules/edu'

/**
 * The lesson quiz, client side. The server holds the answer keys: the reader picks one option per question, the
 * quiz is sent whole (the server refuses partial answers) and the grading comes back with the correct options and
 * explanations, shown at once next to each question. A failed attempt can be retried; a passed one is final.
 */
export interface QuizState {
  answers: Record<string, string>
  result: QuizResult | null
  /** Attempts graded in this visit. */
  attempts: number
}

export type QuizAction =
  | { type: 'choose'; question: string; option: string }
  | { type: 'graded'; result: QuizResult }
  | { type: 'retry' }

export const initialQuiz: QuizState = { answers: {}, result: null, attempts: 0 }

export function quizReducer(state: QuizState, action: QuizAction): QuizState {
  switch (action.type) {
    case 'choose':
      // answers are locked while a grading is on screen
      if (state.result) return state
      return { ...state, answers: { ...state.answers, [action.question]: action.option } }
    case 'graded':
      return { ...state, result: action.result, attempts: state.attempts + 1 }
    case 'retry':
      if (!state.result || state.result.passed) return state
      return { ...state, answers: {}, result: null }
  }
}

/** Every question answered with one of its own options. */
export function readyToSubmit(quiz: readonly QuizQuestion[], answers: Record<string, string>): boolean {
  return quiz.length > 0 && quiz.every((q) => q.options.some((o) => o.id === answers[q.id]))
}

export type OptionMark = 'correct' | 'wrong' | 'missed' | 'none'

/**
 * How one option reads after grading: the chosen right answer is "correct", a chosen wrong one is "wrong", and the
 * right answer the reader did not choose is "missed" (shown so they learn it). Before grading every option is "none".
 */
export function optionMark(graded: QuestionResult | undefined, optionId: string): OptionMark {
  if (!graded) return 'none'
  if (optionId === graded.chosen) return graded.correct ? 'correct' : 'wrong'
  if (optionId === graded.correct_option) return 'missed'
  return 'none'
}

export function gradedQuestion(result: QuizResult | null, questionId: string): QuestionResult | undefined {
  return result?.questions.find((q) => q.id === questionId)
}
