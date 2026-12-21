import { useEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Clock, FileText, Lock, MessageSquareText, SendHorizontal, Zap } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { closer, closerKeys, type Conversation, type QuickReply, type SendMessageInput } from '@owletly/sdk/modules/closer'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Field, Input, Kbd, Textarea, cn, formatDateTime, useToast } from '@owletly/ui'
import { ProblemNotice, fieldError } from '../components/ProblemNotice'
import { languageLabel } from '../lib/labels'
import { langOf } from '../lib/text'
import { useQuickReplies } from './hooks'

/** When the Meta 24-hour customer-service window closes (last inbound + 24 h). */
export function windowClosesAt(c: Pick<Conversation, 'last_inbound_at'>, hours = 24): Date | null {
  if (!c.last_inbound_at) return null
  return new Date(new Date(c.last_inbound_at).getTime() + hours * 3_600_000)
}

function QuickReplyPicker({
  items,
  query,
  activeIndex,
  onPick,
  onHover,
}: {
  items: QuickReply[]
  query: string
  activeIndex: number
  onPick: (q: QuickReply) => void
  onHover: (i: number) => void
}) {
  return (
    <div
      id="closer-qr-list"
      role="listbox"
      aria-label="Quick replies"
      className="owletly-pop owletly-scroll absolute bottom-full left-0 right-0 z-20 mb-2 max-h-72 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover"
      style={{ '--pop-origin': 'bottom left' } as CSSProperties}
    >
      {items.length === 0 ? (
        <p className="px-3 py-2.5 text-sm text-fg-subtle">No quick reply starts with “/{query}”.</p>
      ) : (
        items.map((q, i) => (
          <button
            key={q.id}
            id={`closer-qr-${q.id}`}
            type="button"
            role="option"
            aria-selected={i === activeIndex}
            onMouseDown={(e) => {
              e.preventDefault()
              onPick(q)
            }}
            onMouseEnter={() => onHover(i)}
            className={cn('flex w-full flex-col gap-0.5 rounded-md px-3 py-2 text-left focus-visible:-outline-offset-2', i === activeIndex ? 'bg-surface-2' : 'hover:bg-surface-2/60')}
          >
            <span className="flex items-baseline gap-2">
              <span className="font-mono text-xs text-fg-muted">/{q.shortcut}</span>
              <span lang={langOf(q.title)} className="truncate text-sm font-medium text-fg">
                {q.title}
              </span>
              {q.language ? <span className="ml-auto shrink-0 text-2xs text-fg-subtle">{languageLabel(q.language)}</span> : null}
            </span>
            <span lang={langOf(q.body)} className="line-clamp-2 text-xs text-fg-muted">
              {q.body}
            </span>
          </button>
        ))
      )}
    </div>
  )
}

export interface ComposerProps {
  conversation: Conversation
  canReply: boolean
  onReopen?: () => void
  reopening?: boolean
  /** Text to append to the draft (e.g. a checkout link created from the rail). `nonce` makes repeats count. */
  insert?: { text: string; nonce: number } | null
}

/**
 * Human reply box. Enter sends, Shift+Enter adds a line, "/" opens quick replies. Outside WhatsApp's
 * 24-hour window only an approved template can be sent; Messenger and Instagram replies go out with the
 * human-agent tag (Meta allows that for 7 days).
 */
export function Composer({ conversation: c, canReply, onReopen, reopening, insert }: ComposerProps) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [text, setText] = useState('')
  const [picked, setPicked] = useState<QuickReply | null>(null)
  const [keepAi, setKeepAi] = useState(false)
  const [tpl, setTpl] = useState({ name: '', language: 'en', params: '' })
  const [pickerOpen, setPickerOpen] = useState(false)
  const [active, setActive] = useState(0)
  const ta = useRef<HTMLTextAreaElement>(null)
  const quick = useQuickReplies()

  // A new conversation starts with an empty box (state adjusted while rendering, not in an effect).
  const [forId, setForId] = useState(c.id)
  if (c.id !== forId) {
    setForId(c.id)
    setText('')
    setPicked(null)
    setKeepAi(false)
    setPickerOpen(false)
  }

  // Text pushed in from the rail (a fresh checkout link). Only a new nonce inserts, so a remounted composer
  // never re-inserts an older link into another conversation.
  const [insertNonce, setInsertNonce] = useState(insert?.nonce)
  if (insert?.nonce !== insertNonce) {
    setInsertNonce(insert?.nonce)
    if (insert?.text) {
      const add = insert.text
      setText((t) => (t.trim() ? `${t.trimEnd()}\n${add}` : add))
      setPicked(null)
    }
  }
  useEffect(() => {
    if (insert?.text) requestAnimationFrame(() => ta.current?.focus())
  }, [insert?.nonce, insert?.text])

  const templateOnly = c.channel === 'whatsapp' && !c.window_open
  const tagged = c.channel !== 'whatsapp' && !c.window_open
  const slash = /^\/([\w-]*)$/.exec(text)
  const query = slash?.[1]?.toLowerCase() ?? ''
  const matches = useMemo(() => {
    const all = quick.data?.data ?? []
    if (!pickerOpen) return []
    if (!query) return all
    return all.filter((q) => q.shortcut.toLowerCase().startsWith(query) || q.title.toLowerCase().includes(query))
  }, [quick.data, pickerOpen, query])

  const send = useOwletlyMutation((client, input: SendMessageInput) => closer.sendMessage(client, c.id, input), {
    onSuccess: () => {
      setText('')
      setPicked(null)
      setTpl((t) => ({ ...t, params: '' }))
      void qc.invalidateQueries({ queryKey: closerKeys.messages(c.id) })
      void qc.invalidateQueries({ queryKey: closerKeys.conversation(c.id) })
      void qc.invalidateQueries({ queryKey: ['closer', 'conversations'] })
      void qc.invalidateQueries({ queryKey: closerKeys.overview() })
      requestAnimationFrame(() => ta.current?.focus())
    },
    onError: (e) => {
      // 502: the message is stored as failed; show it in the thread.
      if (e instanceof ProblemError && e.status === 502) {
        void qc.invalidateQueries({ queryKey: closerKeys.messages(c.id) })
        const reason = typeof e.problem.error === 'string' ? e.problem.error : 'The channel refused the message.'
        toast({ tone: 'down', title: 'Not delivered', description: reason })
      }
    },
  })

  function pick(q: QuickReply) {
    setText(q.body)
    setPicked(q)
    setPickerOpen(false)
    requestAnimationFrame(() => {
      const el = ta.current
      if (el) {
        el.focus()
        el.setSelectionRange(el.value.length, el.value.length)
      }
    })
  }

  function submit() {
    if (send.isPending) return
    if (templateOnly) {
      if (!tpl.name.trim()) return
      send.mutate({
        template_name: tpl.name.trim(),
        template_language: tpl.language.trim() || 'en',
        template_params: tpl.params
          .split('|')
          .map((s) => s.trim())
          .filter(Boolean),
        keep_autopilot: keepAi || undefined,
      })
      return
    }
    const body = text.trim()
    if (!body) return
    const input: SendMessageInput = picked && picked.body.trim() === body ? { quick_reply_id: picked.id } : { text: body }
    if (keepAi && c.autopilot) input.keep_autopilot = true
    send.mutate(input)
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (pickerOpen && matches.length) {
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        setActive((i) => (i + 1) % matches.length)
        return
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault()
        setActive((i) => (i - 1 + matches.length) % matches.length)
        return
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault()
        const q = matches[active]
        if (q) pick(q)
        return
      }
    }
    if (pickerOpen && e.key === 'Escape') {
      e.preventDefault()
      setPickerOpen(false)
      return
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      submit()
    }
  }

  if (!canReply) {
    return (
      <div className="flex items-center gap-2 border-t border-line bg-surface px-4 py-3 text-sm text-fg-muted">
        <Lock className="size-4 shrink-0" aria-hidden="true" />
        Your role can read conversations but not reply. Ask the workspace owner for the sales role.
      </div>
    )
  }

  if (c.status === 'closed') {
    return (
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line bg-surface px-4 py-3">
        <p className="text-sm text-fg-muted">This conversation is closed. A new message from the customer reopens it.</p>
        {onReopen ? (
          <Button size="sm" onClick={onReopen} loading={reopening}>
            Reopen to reply
          </Button>
        ) : null}
      </div>
    )
  }

  const closes = windowClosesAt(c)
  const fieldErr = fieldError(send.error, 'text', 'template_name')
  const generalErr = send.error && !(send.error instanceof ProblemError && send.error.status === 502) && !fieldErr ? send.error : null

  return (
    <div className="border-t border-line bg-surface">
      {templateOnly ? (
        <div className="flex gap-2 border-b border-line bg-degraded/8 px-4 py-2 text-xs text-fg">
          <Clock className="mt-0.5 size-3.5 shrink-0 text-degraded" aria-hidden="true" />
          <p>
            The customer last wrote more than 24 hours ago{closes ? ` (window closed ${formatDateTime(closes, 'datetime')})` : ''}. WhatsApp only accepts an approved
            template until they write again.
          </p>
        </div>
      ) : tagged ? (
        <div className="flex gap-2 border-b border-line bg-surface-2 px-4 py-2 text-xs text-fg-muted">
          <Clock className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          <p>Outside the 24-hour window: your reply goes out with Meta’s human-agent tag (allowed for 7 days after their last message). Offers are not allowed.</p>
        </div>
      ) : null}

      <form
        className="px-3 pb-3 pt-2.5 sm:px-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {templateOnly ? (
          <div className="grid gap-2 sm:grid-cols-[1fr_88px]">
            <Field label="Template name" error={fieldError(send.error, 'template_name')} required>
              <Input value={tpl.name} onChange={(e) => setTpl({ ...tpl, name: e.target.value })} placeholder="order_update" autoComplete="off" spellCheck={false} />
            </Field>
            <Field label="Language">
              <Input value={tpl.language} onChange={(e) => setTpl({ ...tpl, language: e.target.value })} placeholder="en" autoComplete="off" spellCheck={false} />
            </Field>
            <Field label="Parameters" help="Separate values with |, in template order." className="sm:col-span-2">
              <Input value={tpl.params} onChange={(e) => setTpl({ ...tpl, params: e.target.value })} placeholder="Nadia | SO-2026-000036" autoComplete="off" />
            </Field>
          </div>
        ) : (
          <div className="relative">
            {pickerOpen ? <QuickReplyPicker items={matches} query={query} activeIndex={Math.min(active, Math.max(0, matches.length - 1))} onPick={pick} onHover={setActive} /> : null}
            <Textarea
              ref={ta}
              rows={2}
              value={text}
              lang={langOf(text)}
              aria-label="Reply"
              aria-autocomplete="list"
              aria-expanded={pickerOpen}
              aria-controls={pickerOpen ? 'closer-qr-list' : undefined}
              aria-activedescendant={pickerOpen && matches[active] ? `closer-qr-${matches[active]!.id}` : undefined}
              aria-invalid={fieldErr ? true : undefined}
              placeholder="Write a reply, or type / for quick replies"
              onChange={(e) => {
                const v = e.target.value
                setText(v)
                if (picked && v.trim() !== picked.body.trim()) setPicked(null)
                const open = /^\/[\w-]*$/.test(v)
                setPickerOpen(open)
                if (open) setActive(0)
              }}
              onKeyDown={onKeyDown}
              onBlur={() => setPickerOpen(false)}
              className="max-h-48 min-h-[68px] resize-none"
            />
          </div>
        )}
        {fieldErr ? <p className="mt-1 text-xs font-medium text-down">{fieldErr}</p> : null}
        {generalErr ? <ProblemNotice error={generalErr} compact className="mt-2" /> : null}

        <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2">
          {!templateOnly ? (
            <Button
              size="sm"
              variant="ghost"
              icon={<MessageSquareText />}
              onClick={() => {
                setText('/')
                setPickerOpen(true)
                setActive(0)
                ta.current?.focus()
              }}
              disabled={quick.isPending}
            >
              Quick replies
            </Button>
          ) : (
            <span className="inline-flex items-center gap-1 text-xs text-fg-subtle">
              <FileText className="size-3.5" aria-hidden="true" />
              Template message
            </span>
          )}
          {c.autopilot ? (
            <Checkbox
              checked={keepAi}
              onChange={(e) => setKeepAi(e.target.checked)}
              label={<span className="text-xs text-fg-muted">Keep the AI on after my reply</span>}
            />
          ) : (
            <span className="inline-flex items-center gap-1 text-xs text-fg-subtle">
              <Zap className="size-3.5" aria-hidden="true" />
              AI is off: you are answering this chat
            </span>
          )}
          <span className="ml-auto hidden items-center gap-1 text-2xs text-fg-subtle md:inline-flex">
            <Kbd>Enter</Kbd> send <Kbd>Shift</Kbd>+<Kbd>Enter</Kbd> new line
          </span>
          <Button
            type="submit"
            variant="primary"
            size="sm"
            icon={<SendHorizontal />}
            loading={send.isPending}
            disabled={templateOnly ? !tpl.name.trim() : !text.trim() || pickerOpen}
            className="ml-auto md:ml-0"
          >
            {templateOnly ? 'Send template' : 'Send'}
          </Button>
        </div>
      </form>
    </div>
  )
}
