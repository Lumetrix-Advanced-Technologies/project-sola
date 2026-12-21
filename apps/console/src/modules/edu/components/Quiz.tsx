import { useId } from 'react'
import { CircleCheck, CircleX, RotateCcw } from 'lucide-react'
import { type EduLanguage, type QuizQuestion } from '@owletly/sdk/modules/edu'
import { Button, cn } from '@owletly/ui'
import { bnDigits, pick } from '../lib/lang'
import { gradedQuestion, optionMark, readyToSubmit, type QuizAction, type QuizState } from '../lib/quiz'
import { T } from './CourseCard'

const COPY = {
  en: {
    title: 'Check what you learned',
    intro: (n: number, pass: number) => `${n} ${n === 1 ? 'question' : 'questions'}. Get ${pass}% right to finish the lesson.`,
    check: 'Check answers',
    retry: 'Try again',
    answerAll: 'Answer every question to check.',
    passed: (c: number, t: number, s: number) => `${c} of ${t} right (${s}%). Lesson passed.`,
    failed: (c: number, t: number, s: number, p: number) => `${c} of ${t} right (${s}%). You need ${p}%: read the explanations, then try again.`,
    correct: 'Correct',
    wrong: 'Not quite',
    rightAnswer: 'The right answer',
  },
  bn: {
    title: 'যা শিখলেন, যাচাই করুন',
    intro: (n: number, pass: number) => `${bnDigits(n)}টি প্রশ্ন। পাঠ শেষ করতে ${bnDigits(pass)}% সঠিক লাগবে।`,
    check: 'উত্তর যাচাই করুন',
    retry: 'আবার চেষ্টা করুন',
    answerAll: 'যাচাই করতে সব প্রশ্নের উত্তর দিন।',
    passed: (c: number, t: number, s: number) => `${bnDigits(t)}টির মধ্যে ${bnDigits(c)}টি সঠিক (${bnDigits(s)}%)। পাঠে পাস করেছেন।`,
    failed: (c: number, t: number, s: number, p: number) =>
      `${bnDigits(t)}টির মধ্যে ${bnDigits(c)}টি সঠিক (${bnDigits(s)}%)। ${bnDigits(p)}% লাগবে: ব্যাখ্যাগুলো পড়ে আবার চেষ্টা করুন।`,
    correct: 'সঠিক',
    wrong: 'হয়নি',
    rightAnswer: 'সঠিক উত্তর',
  },
} as const

export interface QuizProps {
  quiz: QuizQuestion[]
  state: QuizState
  dispatch: (a: QuizAction) => void
  onSubmit: () => void
  submitting: boolean
  passPercent: number
  lang: EduLanguage
  error?: string | null
}

/**
 * The lesson quiz. Native radio groups (arrow keys, screen readers), one fieldset per question. After "Check
 * answers" each question shows at once whether it was right, the right answer and why. A wrong pick gives one small
 * shake; a right one pops its tick in. Under reduced motion both are plain state changes.
 */
export function Quiz({ quiz, state, dispatch, onSubmit, submitting, passPercent, lang, error }: QuizProps) {
  const t = COPY[lang]
  const uid = useId()
  const graded = state.result
  const ready = readyToSubmit(quiz, state.answers)
  const num = (n: number) => (lang === 'bn' ? bnDigits(n) : String(n))
  return (
    <section aria-labelledby={`${uid}-h`} className="rounded-xl border border-line bg-surface p-5 sm:p-6">
      <T lang={lang} as="h2" className="font-display text-lg font-medium text-fg">
        <span id={`${uid}-h`}>{t.title}</span>
      </T>
      <T lang={lang} as="p" className="mt-1 text-sm text-fg-muted">
        {t.intro(quiz.length, passPercent)}
      </T>

      <form
        className="mt-5 flex flex-col gap-6"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready && !graded) onSubmit()
        }}
      >
        {quiz.map((q, qi) => {
          const g = gradedQuestion(graded, q.id)
          return (
            <fieldset key={q.id} className="min-w-0" aria-describedby={g ? `${uid}-${q.id}-fb` : undefined}>
              <legend className="mb-2.5 flex gap-2 text-base font-medium text-fg">
                <span className="tabular-nums text-fg-subtle">{num(qi + 1)}.</span>
                <T lang={lang}>{pick(q, 'prompt', lang)}</T>
              </legend>
              <div className={cn('flex flex-col gap-1.5', g && !g.correct && 'edu-shake')}>
                {q.options.map((o) => {
                  const mark = optionMark(g, o.id)
                  const chosen = state.answers[q.id] === o.id
                  return (
                    <label
                      key={o.id}
                      className={cn(
                        'flex min-h-11 cursor-pointer items-center gap-3 rounded-lg border px-3.5 py-2.5 text-sm transition-colors duration-150',
                        'has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-accent/40',
                        mark === 'correct' || mark === 'missed'
                          ? 'border-ok/45 bg-ok/8'
                          : mark === 'wrong'
                            ? 'border-down/45 bg-down/6'
                            : chosen
                              ? 'border-[var(--product-ink)] bg-product-soft'
                              : 'border-line bg-surface hover:border-line-strong hover:bg-surface-2/60',
                        graded && 'cursor-default',
                      )}
                    >
                      <input
                        type="radio"
                        name={`${uid}-${q.id}`}
                        value={o.id}
                        checked={chosen}
                        disabled={Boolean(graded)}
                        onChange={() => dispatch({ type: 'choose', question: q.id, option: o.id })}
                        className="size-4 shrink-0 accent-[var(--product-ink)]"
                      />
                      <T lang={lang} className="min-w-0 flex-1 text-fg">
                        {pick(o, 'text', lang)}
                      </T>
                      {mark === 'correct' || mark === 'missed' ? (
                        <span className="edu-mark-pop inline-flex shrink-0 items-center gap-1 text-xs font-medium text-ok">
                          <CircleCheck className="size-4" aria-hidden="true" />
                          <T lang={lang}>{mark === 'correct' ? t.correct : t.rightAnswer}</T>
                        </span>
                      ) : mark === 'wrong' ? (
                        <span className="edu-mark-pop inline-flex shrink-0 items-center gap-1 text-xs font-medium text-down">
                          <CircleX className="size-4" aria-hidden="true" />
                          <T lang={lang}>{t.wrong}</T>
                        </span>
                      ) : null}
                    </label>
                  )
                })}
              </div>
              {g ? (
                <T lang={lang} as="p" className="edu-fade mt-2 text-sm text-fg-muted">
                  <span id={`${uid}-${q.id}-fb`}>{pick(g, 'explain', lang)}</span>
                </T>
              ) : null}
            </fieldset>
          )
        })}

        <div className="flex flex-wrap items-center gap-3 border-t border-line pt-4" aria-live="polite">
          {graded ? (
            <>
              <T
                lang={lang}
                as="p"
                className={cn('flex-1 text-sm font-medium', graded.passed ? 'text-ok' : 'text-fg')}
              >
                {graded.passed
                  ? t.passed(graded.correct, graded.total, graded.score)
                  : t.failed(graded.correct, graded.total, graded.score, graded.pass_percent)}
              </T>
              {!graded.passed ? (
                <Button type="button" icon={<RotateCcw />} onClick={() => dispatch({ type: 'retry' })} className={cn(lang === 'bn' && 'font-bengali')}>
                  {t.retry}
                </Button>
              ) : null}
            </>
          ) : (
            <>
              <Button type="submit" variant="primary" loading={submitting} disabled={!ready} className={cn(lang === 'bn' && 'font-bengali')}>
                {t.check}
              </Button>
              {!ready ? (
                <T lang={lang} className="text-xs text-fg-subtle">
                  {t.answerAll}
                </T>
              ) : null}
            </>
          )}
          {error ? (
            <p role="alert" className="w-full text-sm text-down">
              {error}
            </p>
          ) : null}
        </div>
      </form>
    </section>
  )
}
