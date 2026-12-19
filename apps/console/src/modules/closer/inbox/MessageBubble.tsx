import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AlertTriangle, Check, CheckCheck, Clock, FileText, Image as ImageIcon, Link2, Mic, MousePointerClick, Video } from 'lucide-react'
import { closer, closerKeys, type Attachment, type Message, type QuickReplyButton } from '@owletly/sdk/modules/closer'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, OwlDot, Tooltip, cn, formatDateTime } from '@owletly/ui'
import { billingFlagHint, billingFlags, flagLabel, intentLabel, languageLabel } from '../lib/labels'
import { langOf, shortUrl, splitLinks } from '../lib/text'

/** Who wrote it, as the merchant reads it. */
export function senderName(m: Pick<Message, 'sender' | 'sender_user_id'>, teamName?: (id: string) => string | undefined): string {
  if (m.sender === 'ai') return 'AI agent'
  if (m.sender === 'human') return (m.sender_user_id && teamName?.(m.sender_user_id)) || 'Team'
  if (m.sender === 'system') return 'Owletly'
  return 'Customer'
}

function Body({ text }: { text: string }) {
  return (
    <>
      {splitLinks(text).map((part, i) =>
        part.href ? (
          <a key={i} href={part.href} target="_blank" rel="noreferrer noopener" title={part.href} className="break-all underline decoration-current/40 underline-offset-2 hover:decoration-current">
            {shortUrl(part.text)}
          </a>
        ) : (
          <span key={i}>{part.text}</span>
        ),
      )}
    </>
  )
}

function AttachmentChip({ a }: { a: Attachment }) {
  const Icon = a.type === 'image' ? ImageIcon : a.type === 'audio' ? Mic : a.type === 'video' ? Video : FileText
  const label = a.type === 'audio' ? 'Voice note' : a.type === 'image' ? 'Photo' : a.type === 'video' ? 'Video' : 'File'
  return (
    <span className="inline-flex items-center gap-1 rounded-sm bg-fg/6 px-1.5 py-0.5 text-xs text-fg-muted">
      <Icon className="size-3.5" aria-hidden="true" />
      {a.caption || label}
    </span>
  )
}

function Attachments({ m }: { m: Message }) {
  if (!m.attachments?.length) return null
  return (
    <div className="mt-1.5 flex flex-wrap gap-1.5">
      {m.attachments.map((a, i) =>
        a.type === 'image' && a.url?.startsWith('https://') ? (
          <ImageAttachment key={i} url={a.url} caption={a.caption} />
        ) : a.type === 'image' && a.id && !a.url && m.channel === 'whatsapp' ? (
          <ProxiedImage key={i} messageId={m.id} n={i} a={a} />
        ) : (
          <AttachmentChip key={i} a={a} />
        ),
      )}
    </div>
  )
}

/**
 * A WhatsApp photo: it carries a media id only, whose bytes need the account's token, so Owletly fetches it from
 * WhatsApp (closer.attachmentImage, BUG-1044) and it is shown from a blob: URL (the console's img-src allows blob:). The
 * chip while it loads, and for good when Owletly cannot get it (expired at WhatsApp, not a photo). The URL is made and
 * revoked in an effect and set on the elements directly, so each mount owns exactly one URL.
 */
function ProxiedImage({ messageId, n, a }: { messageId: string; n: number; a: Attachment }) {
  const photo = useOwletlyQuery(closerKeys.attachmentImage(messageId, n), (c, { signal }) => closer.attachmentImage(c, messageId, n, { signal }), {
    retry: false,
    staleTime: 5 * 60_000,
  })
  const [broken, setBroken] = useState(false)
  const img = useRef<HTMLImageElement>(null)
  const link = useRef<HTMLAnchorElement>(null)
  const blob = photo.data
  useEffect(() => {
    if (!blob || !img.current) return
    const src = URL.createObjectURL(blob)
    img.current.src = src
    if (link.current) link.current.href = src
    return () => URL.revokeObjectURL(src)
  }, [blob, broken])
  if (!blob || broken) return <AttachmentChip a={a} />
  return (
    <a ref={link} target="_blank" rel="noreferrer noopener" className="block overflow-hidden rounded-md border border-line">
      <img ref={img} alt={a.caption || 'Photo from the customer'} className="max-h-40 max-w-56 object-cover" onError={() => setBroken(true)} />
    </a>
  )
}

/** A photo; when it cannot be loaded (expired CDN link, blocked host) it degrades to a labelled chip. */
function ImageAttachment({ url, caption }: { url: string; caption?: string }) {
  const [broken, setBroken] = useState(false)
  if (broken) {
    return (
      <a href={url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 rounded-sm bg-fg/6 px-1.5 py-0.5 text-xs text-fg-muted underline-offset-2 hover:underline">
        <ImageIcon className="size-3.5" aria-hidden="true" />
        {caption || 'Photo'}
      </a>
    )
  }
  return (
    <a href={url} target="_blank" rel="noreferrer noopener" className="block overflow-hidden rounded-md border border-line">
      <img src={url} alt={caption || 'Photo from the customer'} className="max-h-40 max-w-56 object-cover" loading="lazy" onError={() => setBroken(true)} />
    </a>
  )
}

function quickRepliesOf(m: Message): QuickReplyButton[] {
  const qr = m.payload?.quick_replies
  return Array.isArray(qr) ? (qr as QuickReplyButton[]).filter((b) => b && typeof b.title === 'string') : []
}

function DeliveryState({ m }: { m: Message }) {
  if (m.direction !== 'out') return null
  const map: Record<string, { icon: ReactNode; label: string }> = {
    queued: { icon: <Clock className="size-3" aria-hidden="true" />, label: 'Queued' },
    sent: { icon: <Check className="size-3" aria-hidden="true" />, label: 'Sent' },
    delivered: { icon: <CheckCheck className="size-3" aria-hidden="true" />, label: 'Delivered' },
    read: { icon: <CheckCheck className="size-3" aria-hidden="true" />, label: 'Read' },
    failed: { icon: <AlertTriangle className="size-3" aria-hidden="true" />, label: 'Not delivered' },
  }
  const s = map[m.status]
  if (!s) return null
  return (
    <span className={cn('inline-flex items-center gap-0.5', m.status === 'failed' && 'font-medium text-down')} title={s.label}>
      {s.icon}
      <span className={m.status === 'failed' ? '' : 'sr-only'}>{s.label}</span>
    </span>
  )
}

/** Understanding chips under an inbound message: intent (+confidence), language, agent flags. */
export function UnderstandingChips({ m, className }: { m: Pick<Message, 'intent' | 'confidence' | 'language' | 'flags'>; className?: string }) {
  if (!m.intent && !m.language && !m.flags?.length) return null
  const conf = typeof m.confidence === 'number' ? Math.round(m.confidence * 100) : null
  const low = conf !== null && conf < 45
  return (
    <div className={cn('mt-1 flex flex-wrap items-center gap-1', className)}>
      {m.intent ? (
        <Tooltip content={conf !== null ? `Detected intent, ${conf}% confident` : 'Detected intent'}>
          <Badge tone={m.intent === 'complaint' || m.intent === 'human_handoff' ? 'degraded' : 'neutral'} tabIndex={0}>
            {intentLabel(m.intent)}
            {conf !== null ? <span className={cn('tabular-nums', low ? 'text-down' : 'text-fg-subtle')}>{conf}%</span> : null}
          </Badge>
        </Tooltip>
      ) : null}
      {m.language ? <Badge>{languageLabel(m.language)}</Badge> : null}
      {m.flags?.map((f) => (
        <Badge key={f} tone="degraded">
          {flagLabel(f)}
        </Badge>
      ))}
    </div>
  )
}

/**
 * Billing chips under one of the agent's replies (2026-12-12): the reply that opened a customer conversation says what
 * the conversation is charged as ("Auto-reply conversation" / "AI chat conversation"), an AI reply that upgraded one says
 * so, and the holding reply sent at a zero balance is named.
 */
export function BillingChips({ m, className }: { m: Pick<Message, 'direction' | 'flags'>; className?: string }) {
  const flags = billingFlags(m)
  if (!flags.length) return null
  return (
    <div className={cn('mt-1 flex flex-wrap items-center justify-end gap-1', className)}>
      {flags.map((f) => (
        <Badge key={f} tone={f === 'tokens_exhausted' ? 'degraded' : f === 'auto_reply' ? 'neutral' : 'accent'} title={billingFlagHint(f)}>
          {flagLabel(f)}
        </Badge>
      ))}
    </div>
  )
}

export interface MessageBubbleProps {
  m: Message
  teamName?: (id: string) => string | undefined
  /** Show understanding chips under inbound messages (inbox: yes; sandbox renders its own trace). */
  showUnderstanding?: boolean
  /** Render quick-reply buttons as actionable (sandbox) instead of inert chips. */
  onQuickReply?: (b: QuickReplyButton) => void
  compactMeta?: boolean
  /** Customer's-eye view (sandbox): the customer's own messages sit on the right. */
  mirror?: boolean
}

/**
 * One chat message. Inbound sits left on the surface; the AI agent's replies sit right on a warm wash with
 * the owletly dot; a teammate's replies sit right in ink so a human voice is never mistaken for the agent.
 */
export function MessageBubble({ m, teamName, showUnderstanding = true, onQuickReply, compactMeta, mirror }: MessageBubbleProps) {
  if (m.sender === 'system' || m.type === 'system') {
    return (
      <div className="flex justify-center py-1">
        <p lang={langOf(m.body)} className="max-w-[80%] rounded-full bg-fg/5 px-3 py-1 text-center text-xs text-fg-muted">
          {m.body}
        </p>
      </div>
    )
  }
  const out = m.direction === 'out'
  const right = mirror ? !out : out
  const ai = m.sender === 'ai'
  const human = m.sender === 'human'
  const bn = langOf(m.body)
  const buttons = quickRepliesOf(m)
  const template = m.type === 'template' ? (m.payload?.template as { name?: string } | undefined) : undefined
  return (
    <div className={cn('flex flex-col', right ? 'items-end' : 'items-start')}>
      <div
        className={cn(
          'relative max-w-[min(85%,34rem)] rounded-2xl px-3.5 py-2 text-[14px] shadow-xs',
          bn ? 'leading-[1.65]' : 'leading-[1.45]',
          !out && cn(mirror ? 'bg-inverse text-on-inverse' : 'border border-line bg-surface text-fg', right ? 'rounded-br-md' : 'rounded-bl-md'),
          ai && cn('border border-accent/25 bg-accent-soft text-fg', right ? 'rounded-br-md' : 'rounded-bl-md'),
          human && cn('bg-inverse text-on-inverse', right ? 'rounded-br-md' : 'rounded-bl-md'),
          m.status === 'failed' && 'ring-1 ring-down/50',
        )}
      >
        {template ? (
          <p className="mb-1 flex items-center gap-1 text-xs opacity-75">
            <FileText className="size-3" aria-hidden="true" />
            Template {template.name ? <span className="font-medium">{template.name}</span> : null}
          </p>
        ) : null}
        {m.type === 'link' ? <Link2 className="float-right ml-2 mt-1 size-3.5 opacity-60" aria-label="Contains a link" /> : null}
        {m.type === 'comment' ? (
          <p className="mb-1 flex items-center gap-1 text-xs opacity-75">
            <MousePointerClick className="size-3" aria-hidden="true" />
            Public comment
          </p>
        ) : null}
        {m.body ? (
          <p lang={bn} className="whitespace-pre-wrap break-words">
            <Body text={m.body} />
          </p>
        ) : m.attachments?.length ? null : (
          <p className="italic opacity-70">{m.flags?.includes('erased') ? 'Message erased on request' : 'No text'}</p>
        )}
        <Attachments m={m} />
      </div>
      {buttons.length ? (
        <div className={cn('mt-1.5 flex max-w-[85%] flex-wrap gap-1.5', right ? 'justify-end' : 'justify-start')}>
          {buttons.map((b) =>
            onQuickReply ? (
              <button
                key={b.payload + b.title}
                type="button"
                onClick={() => onQuickReply(b)}
                lang={langOf(b.title)}
                className="rounded-full border border-line-strong bg-surface px-3 py-1 text-sm text-fg shadow-xs transition-colors hover:border-fg-faint hover:bg-surface-2"
              >
                {b.title}
              </button>
            ) : (
              <span key={b.payload + b.title} lang={langOf(b.title)} className="rounded-full border border-line px-2.5 py-0.5 text-xs text-fg-muted">
                {b.title}
              </span>
            ),
          )}
        </div>
      ) : null}
      <div className={cn('mt-1 flex items-center gap-1.5 px-1 text-2xs text-fg-subtle', right && 'flex-row-reverse')}>
        {ai ? <OwlDot size={7} /> : null}
        {!compactMeta || out ? <span className={cn(ai && 'font-medium text-fg-muted')}>{mirror && !out ? 'You' : senderName(m, teamName)}</span> : null}
        <time dateTime={m.created_at} title={`${formatDateTime(m.created_at, 'datetime')} (Dhaka)`}>
          {formatDateTime(m.created_at, 'time')}
        </time>
        <DeliveryState m={m} />
      </div>
      {m.status === 'failed' && m.error ? <p className="px-1 text-2xs text-down">{m.error}</p> : null}
      {showUnderstanding && !out ? <UnderstandingChips m={m} className="px-0.5" /> : null}
      {out ? <BillingChips m={m} className={cn('px-0.5', !right && 'justify-start')} /> : null}
    </div>
  )
}
