import { useEffect, useRef } from 'react'
import { Link } from 'react-router'
import { ArrowLeft, Bot, Clock, FlaskConical, Hand, Megaphone, PanelRight } from 'lucide-react'
import { closer, type Conversation } from '@owletly/sdk/modules/closer'
import { Avatar, Badge, Button, IconButton, OwlDot, Tooltip, buttonClass, cn, formatDateTime, formatRelative, useToast } from '@owletly/ui'
import { ChannelName } from '../components/ChannelGlyph'
import { problemMessage } from '../components/ProblemNotice'
import { STAGE_LABEL, STAGE_TONE } from '../lib/labels'
import { PERM, type Permissions } from '../lib/permissions'
import { langOf } from '../lib/text'
import { BilledType } from './ConversationList'
import { Composer, windowClosesAt } from './Composer'
import { useConversationAction } from './hooks'
import { MessageList } from './MessageList'

function WindowState({ c }: { c: Conversation }) {
  const closes = windowClosesAt(c)
  if (!closes) return null
  if (c.window_open) {
    return (
      <Tooltip content={`Meta lets you message freely until ${formatDateTime(closes, 'datetime')} (Dhaka).`}>
        <span tabIndex={0} className="inline-flex items-center gap-1 whitespace-nowrap rounded-sm text-xs text-fg-subtle">
          <Clock className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="hidden sm:inline">Reply window closes</span>
          <span className="sm:hidden">Window closes</span> {formatRelative(closes)}
        </span>
      </Tooltip>
    )
  }
  return (
    <span className="inline-flex items-center gap-1 text-xs font-medium text-degraded">
      <Clock className="size-3.5" aria-hidden="true" />
      {c.channel === 'whatsapp' ? '24-hour window closed: templates only' : '24-hour window closed'}
    </span>
  )
}

function AdBanner({ c }: { c: Conversation }) {
  const ad = c.ad_referral
  if (!ad) return null
  return (
    <div className="flex items-start gap-3 border-b border-line bg-surface-2/70 px-4 py-2.5 sm:px-6">
      <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full bg-surface text-fg-muted shadow-xs">
        <Megaphone className="size-3.5" aria-hidden="true" />
      </span>
      <div className="min-w-0 text-sm">
        <p className="text-fg">
          Started from {c.channel === 'whatsapp' ? 'a click-to-WhatsApp ad' : 'an ad'}
          {ad.headline ? (
            <>
              : <span lang={langOf(ad.headline)} className="font-medium">“{ad.headline}”</span>
            </>
          ) : null}
        </p>
        <p className="text-xs text-fg-subtle">
          {[ad.campaign_id && `Campaign ${ad.campaign_id}`, ad.ad_id && `ad ${ad.ad_id}`, ad.at && `clicked ${formatDateTime(ad.at, 'datetime')}`].filter(Boolean).join(', ')}
        </p>
      </div>
    </div>
  )
}

export interface ThreadProps {
  conversation: Conversation
  perms: Permissions
  teamName: (id: string) => string | undefined
  onOpenDetails?: () => void
  showDetailsButton?: boolean
  insert?: { text: string; nonce: number } | null
}

/** Middle pane: who and where, the AI/human state with its one primary action, the thread and the reply box. */
export function Thread({ conversation: c, perms, teamName, onOpenDetails, showDetailsButton, insert }: ThreadProps) {
  const { toast } = useToast()
  const can = perms.can(PERM.conversationManage)
  const name = c.customer_name || c.context?.name || 'Unknown customer'
  const takeOver = useConversationAction((cl) => closer.takeOver(cl, c.id), {
    onSuccess: () => toast({ tone: 'ok', title: 'You took over', description: 'The AI stays quiet in this chat until you hand it back.' }),
  })
  const handBack = useConversationAction((cl) => closer.setAutopilot(cl, c.id, true), {
    onSuccess: () => toast({ tone: 'ok', title: 'Handed back to the AI agent' }),
  })
  const reopen = useConversationAction((cl) => closer.reopen(cl, c.id))
  const markRead = useConversationAction((cl) => closer.markRead(cl, c.id))

  // Opening a chat with unread messages marks it read (once per conversation).
  const marked = useRef<string | null>(null)
  useEffect(() => {
    if (!can || c.unread_count === 0 || marked.current === c.id) return
    marked.current = c.id
    markRead.mutate(undefined)
  }, [c.id, c.unread_count, can, markRead])

  useEffect(() => {
    const e = takeOver.error ?? handBack.error ?? reopen.error
    if (e) toast({ tone: 'down', title: 'That did not work', description: problemMessage(e) })
  }, [takeOver.error, handBack.error, reopen.error, toast])

  const closed = c.status === 'closed'
  return (
    <section aria-label={`Conversation with ${name}`} className="flex min-h-0 min-w-0 flex-1 flex-col">
      <header className="flex items-center gap-3 border-b border-line bg-surface px-3 py-2.5 sm:px-4">
        <Link to="/closer" aria-label="Back to conversations" className={cn(buttonClass({ variant: 'ghost', size: 'md' }), 'px-0! size-8.5 md:hidden')}>
          <ArrowLeft />
        </Link>
        <Avatar name={name} size={34} />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <h2 lang={langOf(name)} className="truncate font-display text-[15px] font-medium text-fg">
              {name}
            </h2>
            {/* The span owns the responsive display: cn() does not merge classes, so `hidden` on a Badge loses to its inline-flex. */}
            <span className="hidden shrink-0 items-center gap-2 sm:inline-flex">
              <Badge tone={STAGE_TONE[c.stage] ?? 'neutral'}>{STAGE_LABEL[c.stage] ?? c.stage}</Badge>
              {c.sandbox ? (
                <Tooltip content="Started from “Try the agent”. Nothing here reached a real customer.">
                  <Badge tabIndex={0} icon={<FlaskConical />}>
                    Test chat
                  </Badge>
                </Tooltip>
              ) : null}
            </span>
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs">
            <ChannelName channel={c.channel} />
            <WindowState c={c} />
            <BilledType c={c} />
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {closed ? null : c.autopilot ? (
            <>
              <span className="hidden items-center gap-1.5 text-xs text-fg-muted lg:inline-flex">
                <OwlDot size={8} />
                Autopilot on
              </span>
              <Tooltip content={can ? 'Stop the AI and answer yourself' : 'Your role can read conversations but not reply.'}>
                <span>
                  <Button
                    size="sm"
                    variant="secondary"
                    icon={<Hand />}
                    aria-label="Take over"
                    onClick={() => takeOver.mutate(undefined)}
                    loading={takeOver.isPending}
                    disabled={!can}
                  >
                    <span className="hidden sm:inline">Take over</span>
                  </Button>
                </span>
              </Tooltip>
            </>
          ) : (
            <Tooltip content={can ? 'The agent picks up from where the chat is now' : 'Your role can read conversations but not change them.'}>
              <span>
                <Button size="sm" variant="accent" icon={<Bot />} onClick={() => handBack.mutate(undefined)} loading={handBack.isPending} disabled={!can}>
                  <span className="hidden sm:inline">Hand back to AI</span>
                  <span className="sm:hidden">To AI</span>
                </Button>
              </span>
            </Tooltip>
          )}
          {showDetailsButton ? (
            <IconButton aria-label="Customer and cart details" variant="secondary" onClick={onOpenDetails}>
              <PanelRight />
            </IconButton>
          ) : null}
        </div>
      </header>
      <AdBanner c={c} />
      <MessageList conversationId={c.id} teamName={teamName} />
      <Composer conversation={c} canReply={can} onReopen={() => reopen.mutate(undefined)} reopening={reopen.isPending} insert={insert} />
    </section>
  )
}
