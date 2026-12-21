import { useRef, useState, type FormEvent } from 'react'
import { Dices, FlaskConical, Send } from 'lucide-react'
import { live, type LiveParsed, type LiveProcessResult, type LiveSession } from '@owletly/sdk/modules/live'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, IconButton, Input, Money, cn } from '@owletly/ui'
import { COMMENT_ACTION, reasonLabel } from '../lib/labels'
import { qty, simAuthorId } from '../lib/format'
import { sampleComments } from '../lib/parse'
import { ProblemNotice } from '../lib/problem'
import { CommentText, ParsedChips } from './CommentText'
import { StateBadge } from './bits'

const VIEWERS = ['Rina Akter', 'Sabbir Hossain', 'Mitu Rahman', 'Tanvir Ahmed', 'Farhana Islam', 'Arif Chowdhury', 'নুসরাত জাহান', 'Shuvo Das']

function ResultLine({ r }: { r: LiveProcessResult }) {
  const meta = COMMENT_ACTION[r.comment.action] ?? COMMENT_ACTION.none
  const claim = r.claim
  return (
    <div className="flex flex-wrap items-center gap-2 text-sm">
      <StateBadge meta={meta} />
      {claim ? (
        <span className="text-fg-muted">
          <span className="font-mono text-[12px] font-semibold text-fg">{claim.code}</span>
          {claim.variant_label ? ` ${claim.variant_label}` : ''} ×{qty(claim.qty)} for {claim.author_name},{' '}
          <Money minor={claim.value_minor} currency={claim.currency} fraction="auto" className="text-fg" />
        </span>
      ) : (
        <span className="text-fg-muted">{reasonLabel(r.comment.action_reason) || 'No action'}</span>
      )}
    </div>
  )
}

/**
 * "Simulate a comment": stores a comment as if Meta sent it and processes it now (rehearsals and demos). Before
 * the session starts it previews the parser instead, because a scheduled session never holds stock.
 */
export function Simulator({ session, canManage }: { session: LiveSession; canManage: boolean }) {
  const [text, setText] = useState('')
  const [viewer, setViewer] = useState(VIEWERS[0]!)
  const [last, setLast] = useState<LiveProcessResult | null>(null)
  const [preview, setPreview] = useState<{ text: string; parsed: LiveParsed; error?: string } | null>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const isLive = session.status === 'live'
  const codes = [...session.featured].sort((a, b) => a.position - b.position).map((f) => f.code)
  const samples = sampleComments(codes, session.current_code)

  const simulate = useOwletlyMutation((c, v: { text: string; name: string }) =>
    live.simulateComment(c, session.id, { text: v.text, author_name: v.name, author_id: simAuthorId(v.name) }),
  )
  const parse = useOwletlyMutation((c, t: string) => live.parse(c, { text: t, session_id: session.id }))

  if (session.status === 'ended') return null

  function submit(e?: FormEvent) {
    e?.preventDefault()
    const t = text.trim()
    if (!t) {
      inputRef.current?.focus()
      return
    }
    if (isLive) {
      simulate.mutate(
        { text: t, name: viewer },
        {
          onSuccess: (r) => {
            setLast(r)
            setText('')
            inputRef.current?.focus()
          },
        },
      )
    } else {
      parse.mutate(t, { onSuccess: (r) => setPreview({ text: t, parsed: r.parsed, error: r.pattern_error }) })
    }
  }

  const busy = simulate.isPending || parse.isPending
  const error = simulate.error ?? parse.error
  return (
    <form onSubmit={submit} className="flex flex-col gap-2 border-b border-line bg-surface-2/50 px-4 py-3" aria-label={isLive ? 'Simulate a comment' : 'Preview a comment'}>
      <div className="flex flex-col">
        <p className="flex items-center gap-1.5 text-sm font-medium text-fg">
          <FlaskConical className="size-4 text-[var(--live-ink)]" aria-hidden="true" />
          {isLive ? 'Simulate a comment' : 'Preview a comment'}
        </p>
        <p className="text-xs text-fg-subtle">{isLive ? 'Processed like a real comment, so stock is really held.' : 'Nothing is held until you go live.'}</p>
      </div>
      <div className="flex flex-col gap-2">
        {isLive ? (
          <div className="flex min-w-0 items-center gap-1">
            <Input aria-label="Viewer name" value={viewer} onChange={(e) => setViewer(e.target.value)} disabled={!canManage} className="min-w-0 flex-1" lang="bn" leading={<span className="text-xs">As</span>} />
            <IconButton
              aria-label="Another viewer"
              size="md"
              disabled={!canManage}
              onClick={() => setViewer((v) => VIEWERS[(VIEWERS.indexOf(v) + 1) % VIEWERS.length] ?? VIEWERS[0]!)}
            >
              <Dices />
            </IconButton>
          </div>
        ) : null}
        <div className="flex min-w-0 flex-1 gap-2">
          <Input
            ref={inputRef}
            aria-label="Comment text"
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={`Try “${samples[0]}”`}
            disabled={!canManage && isLive}
            className="min-w-0 flex-1 text-[14px]"
            lang="bn"
            autoComplete="off"
            maxLength={500}
          />
          <Button type="submit" variant="primary" icon={<Send />} loading={busy} disabled={!canManage && isLive}>
            {isLive ? 'Send' : 'Preview'}
          </Button>
        </div>
      </div>
      <div className="-mx-4 flex gap-1 overflow-x-auto px-4 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden" role="group" aria-label="Example comments">
        {samples.map((s) => (
          <button
            key={s}
            type="button"
            disabled={!canManage && isLive}
            onClick={() => {
              setText(s)
              inputRef.current?.focus()
            }}
            lang="bn"
            className={cn(
              'h-7 shrink-0 rounded-full border border-line-strong bg-surface px-2.5 text-[14px] text-fg-muted outline-none transition-colors',
              'hover:border-fg-faint hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--live-ink)] disabled:opacity-50',
            )}
          >
            {s}
          </button>
        ))}
      </div>
      <div aria-live="polite" className="empty:hidden">
        {error ? <ProblemNotice error={error} compact /> : null}
        {!error && isLive && last ? <ResultLine r={last} /> : null}
        {!error && !isLive && preview ? (
          <div className="flex flex-col gap-1">
            <CommentText text={preview.text} parsed={preview.parsed} />
            <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
              <span className="font-medium text-fg">
                {preview.parsed.intent === 'claim' ? (preview.parsed.negated ? 'Not a claim (said no)' : 'Would hold stock') : preview.parsed.intent === 'price' ? 'Price question: answered, never held' : 'Not a claim'}
              </span>
              <ParsedChips parsed={preview.parsed} />
              {preview.error ? <span className="text-down">Code pattern error: {preview.error}</span> : null}
            </div>
          </div>
        ) : null}
      </div>
    </form>
  )
}
