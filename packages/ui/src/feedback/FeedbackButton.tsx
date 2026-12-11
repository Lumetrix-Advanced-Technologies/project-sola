import { useId, useRef, useState, type ClipboardEvent, type FormEvent } from 'react'
import { ImagePlus, Mail, MessageSquareText, X } from 'lucide-react'
import { OwlMark } from '../brand/OwlMark'
import { Button, buttonClass } from '../components/Button'
import { CopyButton } from '../components/CodeBlock'
import { Dialog } from '../components/Dialog'
import { Field, Textarea } from '../components/form'
import { cn } from '../lib/cn'
import {
  MAX_MESSAGE,
  SEVERITIES,
  buildReport,
  readScreenshot,
  reportMailto,
  reportText,
  screenshotProblem,
  type FeedbackOutcome,
  type FeedbackReport,
  type FeedbackScreenshot,
  type FeedbackSeverity,
  type ReportContext,
} from './feedback'

export interface FeedbackButtonProps extends ReportContext {
  /** Sends the report (POST /v1/notify/feedback, feedbackSender); never throws: answers what happened. */
  send: (report: FeedbackReport) => Promise<FeedbackOutcome>
  /** Where the email fallback goes. Default support@owletly.com. */
  supportEmail?: string
  className?: string
}

type Phase = { at: 'edit' } | { at: 'sent'; reference?: string; screenshotFailed?: boolean } | { at: 'fallback'; report: FeedbackReport; reason: 'unavailable' | 'failed'; detail?: string }

/**
 * The tester feedback button (A-19): a small owl in the header that opens a short form (what happened, how bad, an
 * optional screenshot). It reports the page path, the build and the workspace, never the query string, and asks
 * people not to type customers' details (A-09).
 */
export function FeedbackButton({ send, supportEmail = 'support@owletly.com', className, ...ctx }: FeedbackButtonProps) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        title="Send feedback to the Owletly team"
        className={cn(
          'owl-hover-wink inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border border-line bg-surface px-1.5 text-sm text-fg-muted outline-none transition-colors hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-focus sm:pr-3',
          className,
        )}
      >
        <OwlMark size="xs" state="idle-blink" ears />
        {/* a phone header shows the owl alone; the word stays the button's accessible name */}
        <span className="max-sm:sr-only">Feedback</span>
      </button>
      {open ? <FeedbackDialog onClose={() => setOpen(false)} send={send} supportEmail={supportEmail} {...ctx} /> : null}
    </>
  )
}

export interface FeedbackDialogProps extends ReportContext {
  onClose: () => void
  send: FeedbackButtonProps['send']
  supportEmail: string
}

export function FeedbackDialog({ onClose, send, supportEmail, ...ctx }: FeedbackDialogProps) {
  const [message, setMessage] = useState('')
  const [severity, setSeverity] = useState<FeedbackSeverity>('problem')
  const [shot, setShot] = useState<{ file: FeedbackScreenshot; preview: string } | null>(null)
  const [shotError, setShotError] = useState<string | null>(null)
  const [reading, setReading] = useState(false)
  const [sending, setSending] = useState(false)
  const [phase, setPhase] = useState<Phase>({ at: 'edit' })
  const fileRef = useRef<HTMLInputElement>(null)
  const groupId = useId()

  const attach = async (file: File | null | undefined) => {
    if (!file) return
    const problem = screenshotProblem(file)
    if (problem) {
      setShotError(problem)
      return
    }
    setShotError(null)
    setReading(true)
    try {
      const s = await readScreenshot(file)
      setShot({ file: s, preview: `data:${s.content_type};base64,${s.data_base64}` })
    } catch (e) {
      setShotError(e instanceof Error ? e.message : 'Could not read that image.')
    } finally {
      setReading(false)
    }
  }

  const onPaste = (e: ClipboardEvent) => {
    const item = [...e.clipboardData.items].find((i) => i.kind === 'file' && i.type.startsWith('image/'))
    if (item) {
      e.preventDefault()
      void attach(item.getAsFile())
    }
  }

  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    if (!message.trim() || sending) return
    const report = buildReport({ message, severity, screenshot: shot?.file ?? null }, ctx)
    setSending(true)
    const outcome = await send(report)
    setSending(false)
    setPhase(
      outcome.delivered
        ? { at: 'sent', reference: outcome.reference, screenshotFailed: outcome.screenshotFailed }
        : { at: 'fallback', report, reason: outcome.reason, detail: outcome.detail },
    )
  }

  if (phase.at === 'sent') {
    return (
      <Dialog
        open
        onClose={onClose}
        title="Thank you"
        size="sm"
        footer={
          <Button variant="primary" onClick={onClose} autoFocus>
            Close
          </Button>
        }
      >
        <div className="flex items-center gap-4">
          <OwlMark size="lg" state="happy-hop" />
          <p className="text-sm text-fg-muted">
            Your report reached the Owletly team{phase.reference ? <> (reference <span className="font-mono text-fg break-all">{phase.reference}</span>)</> : null}. Someone reads every
            report each day and answers in the testers’ group.
            {phase.screenshotFailed ? <> The screenshot could not be attached: if it matters, send it to the testers’ group.</> : null}
          </p>
        </div>
      </Dialog>
    )
  }

  if (phase.at === 'fallback') {
    const text = reportText(phase.report)
    return (
      <Dialog
        open
        onClose={onClose}
        title={phase.reason === 'unavailable' ? 'Send it by email instead' : 'Could not send your report'}
        description={
          phase.reason === 'unavailable'
            ? 'The in-app inbox is not open on this server yet. Your report is ready below: email it, or paste it into the testers’ group.'
            : `${phase.detail ? `${phase.detail} ` : ''}Nothing is lost: email the report, paste it into the testers’ group, or try again.`
        }
        size="md"
        footer={
          <>
            {phase.reason === 'failed' ? (
              <Button variant="ghost" onClick={() => setPhase({ at: 'edit' })}>
                Back
              </Button>
            ) : (
              <Button variant="ghost" onClick={onClose}>
                Close
              </Button>
            )}
            <a href={reportMailto(phase.report, supportEmail)} className={buttonClass({ variant: 'primary', size: 'md' })}>
              <Mail className="mr-1.5 size-4" aria-hidden="true" />
              Email {supportEmail}
            </a>
          </>
        }
      >
        <div className="flex flex-col gap-2">
          <div className="flex items-center justify-between text-xs text-fg-subtle">
            <span>The report</span>
            <span className="inline-flex items-center gap-1">
              Copy for the group <CopyButton text={text} label="Copy the report" />
            </span>
          </div>
          <pre className="max-h-56 overflow-auto rounded-lg border border-line bg-surface-2 p-3 font-mono text-xs whitespace-pre-wrap text-fg">{text}</pre>
          {phase.report.screenshot ? <p className="text-xs text-fg-subtle">Email cannot carry the screenshot by itself: attach it to the email or the group message.</p> : null}
        </div>
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title="Tell the Owletly team"
      description="What happened, or what would make this better? Bangla or English is fine."
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} loading={sending} disabled={!message.trim() || reading} icon={<MessageSquareText />}>
            Send
          </Button>
        </>
      }
    >
      <form onSubmit={(e) => void submit(e)} onPaste={onPaste} className="flex flex-col gap-4">
        <fieldset className="flex flex-col gap-2">
          <legend id={groupId} className="mb-2 text-sm font-medium text-fg">
            How bad is it?
          </legend>
          <div role="radiogroup" aria-labelledby={groupId} className="grid gap-2 sm:grid-cols-3">
            {SEVERITIES.map((s) => (
              <label
                key={s.value}
                className={cn(
                  'flex cursor-pointer flex-col rounded-lg border px-3 py-2 text-sm transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                  severity === s.value ? 'border-accent bg-accent-soft text-fg' : 'border-line bg-surface text-fg-muted hover:border-line-strong',
                )}
              >
                <input type="radio" name="feedback-severity" value={s.value} checked={severity === s.value} onChange={() => setSeverity(s.value)} className="sr-only" />
                <span className="font-medium text-fg">{s.label}</span>
                <span className="text-xs text-fg-subtle">{s.hint}</span>
              </label>
            ))}
          </div>
        </fieldset>
        <Field label="What happened?" required help="Please do not write customers’ names, phone numbers or addresses.">
          <Textarea rows={5} maxLength={MAX_MESSAGE} value={message} onChange={(e) => setMessage(e.target.value)} autoFocus placeholder="I tapped Confirm order and the page stayed on loading…" />
        </Field>
        <div className="flex flex-col gap-2">
          <span className="text-sm font-medium text-fg">Screenshot (optional)</span>
          {shot ? (
            <div className="flex items-center gap-3 rounded-lg border border-line bg-surface-2 p-2">
              <img src={shot.preview} alt="Screenshot to send" className="h-16 w-24 rounded-md border border-line object-cover object-top" />
              <span className="min-w-0 flex-1 truncate text-sm text-fg-muted">{shot.file.name}</span>
              <button
                type="button"
                aria-label="Remove the screenshot"
                onClick={() => setShot(null)}
                className="inline-flex size-7 items-center justify-center rounded-md text-fg-subtle outline-none hover:bg-fg/6 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
              >
                <X className="size-4" aria-hidden="true" />
              </button>
            </div>
          ) : (
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" variant="secondary" icon={<ImagePlus />} loading={reading} onClick={() => fileRef.current?.click()}>
                Add a screenshot
              </Button>
              <span className="text-xs text-fg-subtle">or paste one here (Ctrl+V)</span>
              <input
                ref={fileRef}
                type="file"
                accept="image/png,image/jpeg,image/webp"
                className="sr-only"
                tabIndex={-1}
                aria-label="Screenshot file"
                onChange={(e) => {
                  void attach(e.target.files?.[0])
                  e.target.value = ''
                }}
              />
            </div>
          )}
          {shotError ? (
            <p role="alert" className="text-xs text-down">
              {shotError}
            </p>
          ) : null}
        </div>
        <p className="text-xs text-fg-subtle">
          Sent with it: this page’s address without anything after “?”, the app version{ctx.workspaceId ? ', your workspace' : ''} and your screen size.
        </p>
      </form>
    </Dialog>
  )
}
