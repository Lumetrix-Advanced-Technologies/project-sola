import { useQueryClient } from '@tanstack/react-query'
import { useSession, useSolaMutation, useSolaQuery } from '@sola/sdk/react'
import { edu, eduKeys, type TipsQuery } from '@sola/sdk/modules/edu'
import { ProblemError } from '@sola/sdk'

/** Learner reads (every role has `edu.read`). Progress needs a signed-in user, which the console always has. */

export function useCourses() {
  return useSolaQuery(eduKeys.courses(), (c, { signal }) => edu.listCourses(c, { signal }), { staleTime: 60_000 })
}

export function useCourse(ref: string | undefined) {
  return useSolaQuery(eduKeys.course(ref ?? ''), (c, { signal }) => edu.getCourse(c, ref!, { signal }), { enabled: Boolean(ref) })
}

export function useLesson(ref: string | undefined) {
  return useSolaQuery(eduKeys.lesson(ref ?? ''), (c, { signal }) => edu.getLesson(c, ref!, { signal }), { enabled: Boolean(ref) })
}

export function useEduProgress(enabled = true) {
  const session = useSession()
  return useSolaQuery(eduKeys.progress(), (c, { signal }) => edu.progress(c, { signal }), {
    enabled: enabled && Boolean(session),
    staleTime: 60_000,
    // the academy is optional: a workspace without it (or a 403) simply shows no widget
    retry: (n, err) => n < 1 && !(err instanceof ProblemError && err.status >= 400 && err.status < 500),
  })
}

export function useTips(q: TipsQuery | null) {
  return useSolaQuery(eduKeys.tips(q ?? {}), (c, { signal }) => edu.tips(c, q ?? {}, { signal }), {
    enabled: Boolean(q),
    staleTime: 5 * 60_000,
    retry: false,
  })
}

/** Invalidate everything the academy shows (progress changes ripple to courses, the home widget and tips). */
export function useInvalidateEdu() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: eduKeys.all })
}

export function useStartLesson() {
  const qc = useQueryClient()
  return useSolaMutation((c, ref: string) => edu.startLesson(c, ref), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: eduKeys.progress() })
      void qc.invalidateQueries({ queryKey: eduKeys.courses() })
    },
  })
}

export function useCompleteLesson() {
  return useSolaMutation((c, ref: string) => edu.completeLesson(c, ref))
}

export function useSubmitQuiz() {
  return useSolaMutation((c, v: { ref: string; answers: Record<string, string> }) => edu.submitQuiz(c, v.ref, v.answers))
}

export function useDismissTip() {
  const qc = useQueryClient()
  return useSolaMutation((c, ref: string) => edu.dismissTip(c, ref), {
    onSuccess: () => qc.invalidateQueries({ queryKey: ['edu', 'tips'] }),
  })
}
