import { useRef, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, CircleCheck, ListPlus, Plus, Trash2, X } from 'lucide-react'
import type { AcademyQuizQuestion } from '@owletly/sdk/modules/edu'
import { Button, EmptyState, IconButton, Textarea, Tooltip, cn } from '@owletly/ui'
import { LIMITS, addOption, moveItem, newQuestion, removeOption, type FieldErrors } from '../../lib/academy'
import { fromPointer, useFlip } from '../../lib/useFlip'

/**
 * The quiz of a lesson: up to 10 multiple-choice questions, 2 to 6 options each, one correct option and an
 * explanation, every text in Bangla and English (the server grades; answers never reach workspaces).
 * Errors use the server's field paths (quiz[0].options[1].text_bn).
 */
export function QuizBuilder({ quiz, onChange, errors, disabled }: { quiz: AcademyQuizQuestion[]; onChange: (q: AcademyQuizQuestion[]) => void; errors: FieldErrors; disabled?: boolean }) {
  const listRef = useRef<HTMLOListElement>(null)
  const capture = useFlip(listRef, quiz.map((q) => q.id))
  const update = (i: number, q: AcademyQuizQuestion) => onChange(quiz.map((x, j) => (j === i ? q : x)))
  const full = quiz.length >= LIMITS.questions

  if (!quiz.length) {
    return (
      <div className="rounded-lg border border-dashed border-line-strong">
        <EmptyState
          size="sm"
          mood="idle-blink"
          title="No quiz on this lesson"
          description="Learners finish it by marking it done. With a quiz, passing it completes the lesson (60% by default)."
          action={
            <Button icon={<ListPlus />} disabled={disabled} onClick={() => onChange([newQuestion(quiz)])}>
              Add the first question
            </Button>
          }
        />
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      {errors.quiz ? <p className="text-sm text-down">{errors.quiz}</p> : null}
      <ol ref={listRef} className="flex flex-col gap-4">
        {quiz.map((q, i) => (
          <li key={q.id} data-flip={q.id}>
            <QuestionCard
              index={i}
              total={quiz.length}
              q={q}
              errors={errors}
              disabled={disabled}
              onChange={(next) => update(i, next)}
              onMove={(delta, animate) => {
                capture(animate)
                onChange(moveItem(quiz, i, delta))
              }}
              onRemove={() => onChange(quiz.filter((_, j) => j !== i))}
            />
          </li>
        ))}
      </ol>
      <div className="flex items-center gap-3">
        <Button icon={<Plus />} disabled={disabled || full} onClick={() => onChange([...quiz, newQuestion(quiz)])}>
          Add a question
        </Button>
        <span className="text-xs text-fg-subtle">
          {quiz.length} of {LIMITS.questions} questions
        </span>
      </div>
    </div>
  )
}

function QuestionCard({
  index,
  total,
  q,
  errors,
  disabled,
  onChange,
  onMove,
  onRemove,
}: {
  index: number
  total: number
  q: AcademyQuizQuestion
  errors: FieldErrors
  disabled?: boolean
  onChange: (q: AcademyQuizQuestion) => void
  onMove: (delta: -1 | 1, animate: boolean) => void
  onRemove: () => void
}) {
  const f = `quiz[${index}]`
  const err = (k: string) => errors[`${f}.${k}`]
  const set = (patch: Partial<AcademyQuizQuestion>) => onChange({ ...q, ...patch })
  const setOpt = (j: number, patch: { text_en?: string; text_bn?: string }) => set({ options: q.options.map((o, k) => (k === j ? { ...o, ...patch } : o)) })
  const radioName = `answer-${q.id}-${index}`
  return (
    <fieldset disabled={disabled} className="rounded-lg border border-line bg-surface">
      <legend className="sr-only">Question {index + 1}</legend>
      <div className="flex items-center justify-between gap-3 border-b border-line px-4 py-2.5">
        <p className="flex items-baseline gap-2">
          <span className="font-display text-md font-medium text-fg">Question {index + 1}</span>
          <span className="font-mono text-2xs text-fg-subtle">{q.id}</span>
          {err('id') ? <span className="text-xs text-down">{err('id')}</span> : null}
        </p>
        <div className="flex items-center gap-0.5">
          <IconButton size="sm" aria-label={`Move question ${index + 1} up`} disabled={index === 0} onClick={(e) => onMove(-1, fromPointer(e))}>
            <ArrowUp />
          </IconButton>
          <IconButton size="sm" aria-label={`Move question ${index + 1} down`} disabled={index === total - 1} onClick={(e) => onMove(1, fromPointer(e))}>
            <ArrowDown />
          </IconButton>
          <Tooltip content="Remove this question">
            <IconButton size="sm" aria-label={`Remove question ${index + 1}`} onClick={onRemove}>
              <Trash2 />
            </IconButton>
          </Tooltip>
        </div>
      </div>

      <div className="flex flex-col gap-4 p-4">
        <div className="grid gap-3 md:grid-cols-2">
          <Pair label="Question in Bangla" lang="bn" error={err('prompt_bn')}>
            <Textarea lang="bn" className="font-bengali" rows={2} maxLength={LIMITS.prompt} value={q.prompt_bn} onChange={(e) => set({ prompt_bn: e.target.value })} aria-invalid={Boolean(err('prompt_bn')) || undefined} />
          </Pair>
          <Pair label="Question in English" error={err('prompt_en')}>
            <Textarea rows={2} maxLength={LIMITS.prompt} value={q.prompt_en} onChange={(e) => set({ prompt_en: e.target.value })} aria-invalid={Boolean(err('prompt_en')) || undefined} />
          </Pair>
        </div>

        <div role="radiogroup" aria-label={`Options of question ${index + 1}; the selected one is the correct answer`}>
          <div className="mb-1.5 flex items-baseline justify-between gap-3">
            <p className="text-sm font-medium text-fg">Options</p>
            <p className="text-xs text-fg-subtle">Select the correct one</p>
          </div>
          {err('options') ? <p className="mb-2 text-xs text-down">{err('options')}</p> : null}
          {err('answer') ? <p className="mb-2 text-xs text-down">{err('answer')}</p> : null}
          <ul className="flex flex-col gap-2">
            {q.options.map((o, j) => {
              const correct = q.answer === o.id
              const ef = `options[${j}]`
              return (
                <li key={o.id} className={cn('flex items-start gap-2 rounded-md border p-2 transition-colors duration-150', correct ? 'border-ok/45 bg-ok/6' : 'border-line')}>
                  <label className="flex h-8.5 cursor-pointer items-center gap-2 pl-1 pr-1.5" title={correct ? 'The correct answer' : 'Make this the correct answer'}>
                    <input type="radio" name={radioName} checked={correct} onChange={() => set({ answer: o.id })} className="size-4 accent-[var(--color-ok)]" aria-label={`Option ${o.id.toUpperCase()} is the correct answer`} />
                    <span title={o.id} className={cn('w-14 truncate font-mono text-xs uppercase', correct ? 'text-ok' : 'text-fg-subtle')}>
                      {o.id}
                    </span>
                    {correct ? <CircleCheck className="size-3.5 text-ok" aria-hidden="true" /> : null}
                  </label>
                  <div className="grid min-w-0 flex-1 gap-2 md:grid-cols-2">
                    <OptionInput lang="bn" placeholder="বাংলায়" value={o.text_bn} error={err(`${ef}.text_bn`)} onChange={(v) => setOpt(j, { text_bn: v })} label={`Option ${o.id.toUpperCase()} in Bangla`} />
                    <OptionInput placeholder="In English" value={o.text_en} error={err(`${ef}.text_en`)} onChange={(v) => setOpt(j, { text_en: v })} label={`Option ${o.id.toUpperCase()} in English`} />
                  </div>
                  <IconButton
                    size="sm"
                    className="mt-1"
                    aria-label={`Remove option ${o.id.toUpperCase()}`}
                    disabled={q.options.length <= LIMITS.options.min}
                    onClick={() => set(removeOption(q, o.id))}
                  >
                    <X />
                  </IconButton>
                </li>
              )
            })}
          </ul>
          <Button size="sm" variant="ghost" icon={<Plus />} className="mt-2" disabled={q.options.length >= LIMITS.options.max} onClick={() => onChange(addOption(q))}>
            Add an option
          </Button>
        </div>

        <div className="grid gap-3 md:grid-cols-2">
          <Pair label="Why, in Bangla" lang="bn" hint="Shown after the learner answers" error={err('explain_bn')}>
            <Textarea lang="bn" className="font-bengali" rows={2} maxLength={LIMITS.explain} value={q.explain_bn} onChange={(e) => set({ explain_bn: e.target.value })} />
          </Pair>
          <Pair label="Why, in English" hint="Shown after the learner answers" error={err('explain_en')}>
            <Textarea rows={2} maxLength={LIMITS.explain} value={q.explain_en} onChange={(e) => set({ explain_en: e.target.value })} />
          </Pair>
        </div>
      </div>
    </fieldset>
  )
}

/** A labelled control for one language (the quiz has many: a light label instead of a full Field). */
function Pair({ label, hint, error, lang, children }: { label: string; hint?: string; error?: string; lang?: 'bn'; children: ReactNode }) {
  return (
    <label className="flex flex-col gap-1.5">
      <span className="flex items-baseline justify-between gap-2 text-xs">
        <span className="font-medium text-fg-muted">{label}</span>
        {hint ? <span className="text-fg-subtle">{hint}</span> : null}
      </span>
      <span lang={lang} className="contents">
        {children}
      </span>
      {error ? <span className="text-xs text-down">{error}</span> : null}
    </label>
  )
}

function OptionInput({ value, onChange, label, error, placeholder, lang, className }: { value: string; onChange: (v: string) => void; label: string; error?: string; placeholder: string; lang?: 'bn'; className?: string }) {
  return (
    <span className={cn('flex min-w-0 flex-col gap-1', className)}>
      <input
        lang={lang}
        aria-label={label}
        aria-invalid={Boolean(error) || undefined}
        placeholder={placeholder}
        maxLength={LIMITS.option}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className={cn(
          'h-8.5 w-full min-w-0 rounded-md border bg-surface px-2.5 text-sm text-fg outline-none transition-colors duration-150 placeholder:text-fg-faint focus-visible:border-focus focus-visible:ring-3 focus-visible:ring-focus/20',
          error ? 'border-down/60' : 'border-line-strong',
          lang === 'bn' && 'font-bengali',
        )}
      />
      {error ? <span className="text-2xs text-down">{error}</span> : null}
    </span>
  )
}
