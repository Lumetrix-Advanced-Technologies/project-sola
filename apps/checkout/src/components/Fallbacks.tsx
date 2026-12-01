import type { ReactNode } from 'react'
import { Link2Off, RotateCw, WifiOff } from 'lucide-react'
import { Button, EmptyState } from '@sola/ui'
import { ProblemError } from '@sola/sdk'
import type { Lang } from '../lib/lang'

/**
 * Pages for links that do not work and loads that failed. A separate chunk: most visits never need it.
 * Errors here are directions, not apologies: what happened, what to do next.
 */
const en = {
  deadTitle: {
    link_expired: 'This link has expired',
    link_revoked: 'This link was turned off',
    link_not_found: 'This link is not valid',
  } as Record<string, string>,
  deadText: 'Ask the shop for a new link in the chat. It only takes a moment.',
  noLinkTitle: 'Open the link the shop sent you',
  noLinkText: 'This page works with the personal link you get in the chat.',
  offlineTitle: 'Could not reach the shop',
  offlineText: 'Check your internet connection and try again.',
  failedTitle: 'Something went wrong on our side',
  failedText: 'Nothing was charged or ordered. Try again in a moment.',
  busyTitle: 'Too many tries in a short time',
  busyText: (mins: string) => `Wait ${mins} and try again.`,
  minutes: (n: string) => (n === '1' ? '1 minute' : `${n} minutes`),
  retry: 'Try again',
}

export type FallbackCopy = typeof en

const bn: FallbackCopy = {
  deadTitle: {
    link_expired: 'এই লিংকের মেয়াদ শেষ',
    link_revoked: 'এই লিংকটি বন্ধ করা হয়েছে',
    link_not_found: 'এই লিংকটি সঠিক নয়',
  },
  deadText: 'চ্যাটে দোকানের কাছে নতুন লিংক চেয়ে নিন। এক মিনিটও লাগবে না।',
  noLinkTitle: 'দোকানের পাঠানো লিংকটি খুলুন',
  noLinkText: 'চ্যাটে পাওয়া আপনার নিজের লিংক দিয়ে এই পেজটি খোলে।',
  offlineTitle: 'দোকানের সাথে যোগাযোগ করা যাচ্ছে না',
  offlineText: 'ইন্টারনেট সংযোগ দেখে আবার চেষ্টা করুন।',
  failedTitle: 'আমাদের দিকে একটি সমস্যা হয়েছে',
  failedText: 'কোনো টাকা কাটা বা অর্ডার হয়নি। একটু পরে আবার চেষ্টা করুন।',
  busyTitle: 'অল্প সময়ে অনেকবার চেষ্টা হয়েছে',
  busyText: (mins) => `${mins} অপেক্ষা করে আবার চেষ্টা করুন।`,
  minutes: (n) => `${n} মিনিট`,
  retry: 'আবার চেষ্টা করুন',
}

export const FALLBACK_COPY: Record<Lang, FallbackCopy> = { en, bn }

export function DeadLink({ lang, code }: { lang: Lang; code?: string }) {
  const t = FALLBACK_COPY[lang]
  return <EmptyState size="lg" icon={<Link2Off aria-hidden="true" />} title={t.deadTitle[code ?? ''] ?? t.deadTitle.link_not_found} description={t.deadText} />
}

export function NoLink({ lang }: { lang: Lang }) {
  const t = FALLBACK_COPY[lang]
  return <EmptyState size="lg" title={t.noLinkTitle} description={t.noLinkText} />
}

/** A failed load that is not a dead link: offline, rate limited or a server error. Always offers a retry. */
export function LoadError({ lang, error, onRetry }: { lang: Lang; error: unknown; onRetry: () => void }) {
  const t = FALLBACK_COPY[lang]
  const p = error instanceof ProblemError ? error : null
  let title = t.failedTitle
  let text: ReactNode = t.failedText
  if (p?.isNetwork) {
    title = t.offlineTitle
    text = t.offlineText
  } else if (p?.status === 429) {
    title = t.busyTitle
    text = t.busyText(t.minutes(String(retryMinutes(p))))
  }
  return (
    <div role="alert">
      <EmptyState
        size="lg"
        icon={p?.isNetwork ? <WifiOff aria-hidden="true" /> : undefined}
        title={title}
        description={
          <>
            {text}
            {p && !p.isNetwork && p.status !== 429 ? <span className="mt-1 block text-xs text-fg-faint">{p.code}</span> : null}
          </>
        }
        action={
          <Button variant="secondary" size="lg" icon={<RotateCw />} onClick={onRetry}>
            {t.retry}
          </Button>
        }
      />
    </div>
  )
}

/** Minutes to wait from a 429's retry_after (seconds), at least one. */
export function retryMinutes(p: ProblemError): number {
  const s = Number(p.problem.retry_after ?? p.problem.retry_after_seconds ?? 60)
  return Math.max(1, Math.ceil((Number.isFinite(s) ? s : 60) / 60))
}
