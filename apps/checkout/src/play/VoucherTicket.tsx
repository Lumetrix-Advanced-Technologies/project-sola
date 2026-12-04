import { useEffect, useRef, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { copyText, cn } from '@owletly/ui'
import { formatVoucherCode, type PublicPrize, type PublicVoucher } from '@owletly/sdk/modules/play'
import { fmtFor, type Lang } from '../lib/lang'
import { PLAY_COPY } from './copy'

/** The won voucher as a ticket: what it is worth on top, the code to copy on the stub. */
export function VoucherTicket({ prize, voucher, lang, shop, heading }: { prize: PublicPrize | null; voucher: PublicVoucher; lang: Lang; shop: string; heading: string }) {
  const t = PLAY_COPY[lang]
  const f = fmtFor(lang)
  const code = voucher.display_code || formatVoucherCode(voucher.code)
  const worth = prize ? f.pick(prize.label, prize.label_bn) : (t.prizeType[voucher.type]?.(voucher.type === 'percent_off' ? f.num(voucher.value / 100) : f.money(voucher.value, voucher.currency)) ?? '')
  const terms = [
    voucher.min_order_minor > 0 ? t.minOrder(f.money(voucher.min_order_minor, voucher.currency)) : null,
    prize?.type === 'percent_off' && prize.max_discount_minor ? t.upTo(f.money(prize.max_discount_minor, voucher.currency)) : null,
  ].filter(Boolean) as string[]

  return (
    <div className="relative mx-auto w-full max-w-[380px] rounded-2xl bg-surface shadow-md ring-1 ring-line">
      <div className="px-6 pb-6 pt-5">
        <p className="text-sm text-fg-muted">{heading}</p>
        <p className="mt-1 font-display text-4xl font-semibold leading-tight tracking-[-0.02em] text-fg">{worth}</p>
        {terms.length ? (
          <ul className="mt-2 flex flex-col gap-0.5 text-sm text-fg-muted">
            {terms.map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
        ) : null}
      </div>

      {/* Perforation with notches: the stub tears off here. */}
      <div aria-hidden="true" className="relative h-0">
        <span className="absolute -left-3.5 -top-3.5 z-10 size-7 rounded-full bg-bg" />
        <span className="absolute -right-3.5 -top-3.5 z-10 size-7 rounded-full bg-bg" />
        <span className="absolute inset-x-5 top-0 border-t-2 border-dashed border-line-strong" />
      </div>

      <div className="rounded-b-2xl bg-product-soft px-6 pb-5 pt-5">
        <p className="text-sm text-fg-muted">{t.codeLabel}</p>
        <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-3">
          <p className="whitespace-nowrap font-mono text-[26px] font-medium tracking-[0.08em] text-fg" lang="en">
            <span aria-hidden="true">{code}</span>
            <span className="sr-only">{code.replace(/-/g, '').split('').join(' ')}</span>
          </p>
          <CopyCode code={voucher.code} label={t.copyCode} done={t.copied} />
        </div>
        <p className="mt-3 text-sm font-medium text-fg">{t.useBy(f.date(voucher.expires_at, 'date'))}</p>
        <p className="mt-1 text-sm text-fg-muted">{t.howToUse(shop)}</p>
      </div>
    </div>
  )
}

function CopyCode({ code, label, done }: { code: string; label: string; done: string }) {
  const [ok, setOk] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])
  return (
    <button
      type="button"
      onClick={async () => {
        if (await copyText(code)) {
          setOk(true)
          clearTimeout(timer.current)
          timer.current = setTimeout(() => setOk(false), 1800)
        }
      }}
      className={cn(
        'flex h-11 shrink-0 items-center gap-2 rounded-full border px-4 text-sm font-medium transition-colors',
        ok ? 'border-ok/40 bg-surface text-ok' : 'border-line-strong bg-surface text-fg hover:bg-surface-2',
      )}
    >
      {ok ? <Check className="size-4" aria-hidden="true" /> : <Copy className="size-4" aria-hidden="true" />}
      <span aria-live="polite">{ok ? done : label}</span>
    </button>
  )
}
