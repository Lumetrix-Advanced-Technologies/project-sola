import { useState } from 'react'
import { Check, Clock, Eye, RotateCcw, X } from 'lucide-react'
import type { EduLanguage } from '@owletly/sdk/modules/edu'
import { Badge, Button, OwlMark, SuccessBurst, cn, markColor } from '@owletly/ui'
import { Markdown } from '@owletly/ui/markdown'
import { DIFFICULTIES, brandOf, productLabel, type LessonDraft } from '../../lib/academy'

const UI = {
  en: { stop: '.', minutes: (n: number) => `${n} min`, quiz: 'Quick check', check: 'Check my answers', again: 'Try again', right: 'Correct', wrong: 'Not quite', score: (c: number, t: number) => `${c} of ${t} right`, pass: 'Passed: the lesson is complete.', fail: (p: number) => `You need ${p}% to pass. Read the lesson again and retry.`, answerAll: 'Answer every question first.' },
  bn: { stop: '।', minutes: (n: number) => `${toBn(n)} মিনিট`, quiz: 'ছোট যাচাই', check: 'উত্তর মিলিয়ে দেখুন', again: 'আবার চেষ্টা করুন', right: 'সঠিক', wrong: 'ঠিক হয়নি', score: (c: number, t: number) => `${toBn(t)}টির মধ্যে ${toBn(c)}টি সঠিক`, pass: 'পাস: পাঠটি শেষ হয়েছে।', fail: (p: number) => `পাস করতে ${toBn(p)}% লাগবে। পাঠটি আবার পড়ে চেষ্টা করুন।`, answerAll: 'আগে সব প্রশ্নের উত্তর দিন।' },
}

function toBn(n: number): string {
  return String(n).replace(/\d/g, (d) => '০১২৩৪৫৬৭৮৯'[Number(d)] ?? d)
}

/**
 * "Preview as merchant": the lesson the way a workspace member meets it in the console's academy — the language
 * switch (Bangla first), the product's owl, the reading time, the body and the quiz graded locally with the answer
 * key. A preview records nothing (no progress, no quiz attempt) and shows unsaved edits.
 */
export function LessonPreview({ draft, courseTitle, passPercent = 60 }: { draft: LessonDraft; courseTitle?: { en: string; bn: string }; passPercent?: number }) {
  const [lang, setLang] = useState<EduLanguage>('bn')
  const t = UI[lang]
  const pick = (en: string, bn: string) => (lang === 'bn' ? bn || en : en || bn)
  const brand = brandOf(draft.product)
  return (
    <div lang={lang} className={cn(lang === 'bn' && 'font-bengali')}>
      <div className="mb-6 flex items-center justify-between gap-3">
        <p className="inline-flex items-center gap-1.5 text-xs text-fg-subtle" lang="en">
          <Eye className="size-3.5" aria-hidden="true" />
          Preview: nothing is recorded
        </p>
        <div role="group" aria-label="Lesson language" className="flex rounded-full border border-line bg-surface p-0.5 text-xs font-medium" lang="en">
          {(['bn', 'en'] as const).map((l) => (
            <button
              key={l}
              type="button"
              aria-pressed={lang === l}
              onClick={() => setLang(l)}
              className={cn('owl-press h-8 rounded-full px-3 transition-colors duration-150', lang === l ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg', l === 'bn' && 'font-bengali')}
            >
              {l === 'bn' ? 'বাংলা' : 'English'}
            </button>
          ))}
        </div>
      </div>

      <div className="flex items-start gap-3">
        <OwlMark size={40} state="idle-blink" color={markColor(brand)} ears={false} />
        <div className="min-w-0">
          {courseTitle ? <p className="text-xs text-fg-subtle">{pick(courseTitle.en, courseTitle.bn)}</p> : null}
          <h2 className="font-display text-2xl font-semibold leading-tight text-fg">{pick(draft.title_en, draft.title_bn) || '—'}</h2>
          <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-fg-muted" lang="en">
            <Badge tone="product">{productLabel(draft.product)}</Badge>
            <span className="inline-flex items-center gap-1" lang={lang}>
              <Clock className="size-3" aria-hidden="true" />
              {t.minutes(draft.minutes)}
            </span>
            <span>{DIFFICULTIES.find((d) => d.value === draft.difficulty)?.label}</span>
          </div>
        </div>
      </div>
      {pick(draft.summary_en, draft.summary_bn) ? <p className="mt-4 text-fg-muted">{pick(draft.summary_en, draft.summary_bn)}</p> : null}

      <div className="mt-6 border-t border-line pt-6">
        <Markdown mermaid={false} headingOffset={1}>
          {pick(draft.body_en, draft.body_bn)}
        </Markdown>
      </div>

      {draft.quiz.length ? <QuizPreview draft={draft} lang={lang} passPercent={passPercent} key={lang} /> : null}
    </div>
  )
}

function QuizPreview({ draft, lang, passPercent }: { draft: LessonDraft; lang: EduLanguage; passPercent: number }) {
  const t = UI[lang]
  const [answers, setAnswers] = useState<Record<string, string>>({})
  const [checked, setChecked] = useState(false)
  const [tries, setTries] = useState(0)
  const pick = (en: string, bn: string) => (lang === 'bn' ? bn || en : en || bn)
  const total = draft.quiz.length
  const correct = draft.quiz.filter((q) => answers[q.id] === q.answer).length
  const all = draft.quiz.every((q) => answers[q.id])
  const passed = checked && Math.round((correct / total) * 100) >= passPercent
  return (
    <section className="mt-10 rounded-xl border border-line bg-surface-2/60 p-5" aria-labelledby="pv-quiz">
      <h3 id="pv-quiz" className="font-display text-lg font-medium text-fg">
        {t.quiz}
      </h3>
      <ol className="mt-4 flex flex-col gap-6">
        {draft.quiz.map((q, i) => (
          <li key={q.id}>
            <fieldset disabled={checked}>
              <legend className="mb-2 font-medium text-fg">
                {lang === 'bn' ? toBn(i + 1) : i + 1}. {pick(q.prompt_en, q.prompt_bn)}
              </legend>
              <div className="flex flex-col gap-1.5">
                {q.options.map((o) => {
                  const chosen = answers[q.id] === o.id
                  const right = checked && o.id === q.answer
                  const wrong = checked && chosen && o.id !== q.answer
                  return (
                    <label
                      key={o.id}
                      className={cn(
                        'owl-press flex cursor-pointer items-center gap-3 rounded-lg border px-3 py-2.5 text-sm transition-colors duration-150',
                        right ? 'border-ok/50 bg-ok/8' : wrong ? 'border-down/40 bg-down/6' : chosen ? 'border-product bg-product-soft' : 'border-line bg-surface hover:border-line-strong',
                      )}
                    >
                      <input type="radio" name={`pv-${q.id}`} checked={chosen} onChange={() => setAnswers((a) => ({ ...a, [q.id]: o.id }))} className="size-4 accent-[var(--color-product)]" />
                      <span className="flex-1 text-fg">{pick(o.text_en, o.text_bn)}</span>
                      {right ? <Check className="size-4 text-ok" aria-label={t.right} /> : wrong ? <X className="size-4 text-down" aria-label={t.wrong} /> : null}
                    </label>
                  )
                })}
              </div>
              {checked && pick(q.explain_en, q.explain_bn) ? <p className="mt-2 text-sm text-fg-muted">{pick(q.explain_en, q.explain_bn)}</p> : null}
            </fieldset>
          </li>
        ))}
      </ol>
      <div className="mt-6 flex flex-wrap items-center gap-3" aria-live="polite">
        {checked ? (
          <>
            {passed ? <SuccessBurst size={36} product="edu" playKey={tries} label={t.pass} /> : null}
            <p className="flex-1 text-sm text-fg">
              <span className="font-medium">
                {t.score(correct, total)}
                {t.stop}
              </span>{' '}
              {passed ? t.pass : t.fail(passPercent)}
            </p>
            <Button
              size="sm"
              icon={<RotateCcw />}
              onClick={() => {
                setChecked(false)
                setAnswers({})
              }}
            >
              {t.again}
            </Button>
          </>
        ) : (
          <>
            <Button
              variant="primary"
              disabled={!all}
              onClick={() => {
                setChecked(true)
                setTries((n) => n + 1)
              }}
            >
              {t.check}
            </Button>
            {!all ? <span className="text-xs text-fg-subtle">{t.answerAll}</span> : null}
          </>
        )}
      </div>
    </section>
  )
}
