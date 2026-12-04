import { useMemo, useState } from 'react'
import { Dices, RotateCcw } from 'lucide-react'
import { segmentAngle, type CampaignKind, type PrizeType, type Theme } from '@owletly/sdk/modules/play'
import { Button, TabList, Tabs, cn } from '@owletly/ui'
import { isHex, textOn } from '../lib/color'
import { cryptoIntn } from '../lib/odds'
import { prizeValue } from '../lib/format'
import { ScratchCard } from './ScratchCard'
import { Wheel } from './Wheel'

export interface PreviewPrize {
  id: string
  label: string
  label_bn: string
  type: PrizeType
  value: number
  max_discount_minor: number | null
  min_order_minor: number
  color: string
  /** Chance on the next play (0 = not on the wheel right now). */
  chance: number
}

/** A preview outcome with the configured chances (crypto.getRandomValues, no modulo bias). */
function pickWeighted(segments: PreviewPrize[]): PreviewPrize | null {
  if (!segments.length) return null
  const weights = segments.map((s) => Math.max(1, Math.round(s.chance * 1_000_000)))
  const roll = cryptoIntn()(weights.reduce((a, b) => a + b, 0))
  let acc = 0
  for (let i = 0; i < segments.length; i++) {
    acc += weights[i]!
    if (roll < acc) return segments[i]!
  }
  return segments[segments.length - 1]!
}

/**
 * What the customer's game page will look like, in the campaign's own theme: the wheel (equal segments, only
 * prizes that can come up right now, in display order) or the scratch card. "Try it" draws a preview outcome
 * with the configured chances; nothing is recorded and no voucher is made.
 */
export function GamePreview({ kind, theme, prizes, currency, className }: { kind: CampaignKind; theme: Theme; prizes: PreviewPrize[]; currency: string; className?: string }) {
  const [lang, setLang] = useState<'bn' | 'en'>('bn')
  const [rotation, setRotation] = useState(0)
  const [spinning, setSpinning] = useState(false)
  const [result, setResult] = useState<PreviewPrize | null>(null)
  const [scratchKey, setScratchKey] = useState(0)
  const [revealed, setRevealed] = useState(false)
  const [pending, setPending] = useState<PreviewPrize | null>(null)

  const segments = useMemo(() => prizes.filter((p) => p.chance > 0), [prizes])
  const bg = isHex(theme.background) ? theme.background : undefined
  const fg = isHex(theme.text) ? theme.text : undefined
  const primary = isHex(theme.primary) ? theme.primary : undefined
  const secondary = isHex(theme.secondary) ? theme.secondary : undefined
  const bn = lang === 'bn'
  const title = (bn ? theme.title_bn || theme.title : theme.title || theme.title_bn) || (kind === 'spin_wheel' ? 'Spin and win' : 'Scratch and win')
  const subtitle = bn ? theme.subtitle_bn || theme.subtitle : theme.subtitle || theme.subtitle_bn
  const cta = (bn ? theme.cta_label_bn || theme.cta_label : theme.cta_label || theme.cta_label_bn) || (kind === 'spin_wheel' ? (bn ? 'ঘুরান' : 'Spin') : bn ? 'ঘষুন' : 'Scratch')
  const label = (p: PreviewPrize) => (bn ? p.label_bn || p.label : p.label)

  const draw = () => pickWeighted(segments)

  function spin() {
    const won = draw()
    if (!won) return
    const i = segments.indexOf(won)
    const reduced = typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    const base = rotation - (rotation % 360)
    setResult(null)
    setPending(won)
    setSpinning(!reduced)
    setRotation(base + 360 * 5 + segmentAngle(i, segments.length))
    if (reduced) {
      setResult(won)
      setPending(null)
    }
  }

  function scratchAgain() {
    setPending(draw())
    setRevealed(false)
    setResult(null)
    setScratchKey((k) => k + 1)
  }

  // a scratch card hides a drawn outcome from the start (re-drawn when the prizes change)
  const firstCard = useMemo(() => pickWeighted(segments), [segments])

  const shown = kind === 'scratch_card' ? (pending ?? firstCard) : result
  // once revealed, the card keeps its prize even if the prize list re-renders
  const reveal = () => {
    setRevealed(true)
    setPending((p) => p ?? firstCard)
  }
  return (
    <div className={cn('flex flex-col items-center gap-3', className)}>
      <div className="flex w-full items-center justify-between gap-2">
        <span className="text-xs text-fg-subtle">Customer view</span>
        <Tabs value={lang} onValueChange={(v) => setLang(v as 'bn' | 'en')}>
          <TabList aria-label="Preview language" items={[{ value: 'bn', label: 'বাংলা' }, { value: 'en', label: 'English' }]} />
        </Tabs>
      </div>
      <div
        className="flex w-full max-w-[340px] flex-col items-center gap-3 rounded-[28px] border border-line px-5 pb-5 pt-4 text-center shadow-sm"
        style={{ background: bg ?? 'var(--color-surface)', color: fg ?? 'var(--color-fg)' }}
      >
        <p className="text-xs font-medium opacity-75">{theme.brand_name || 'Your shop'}</p>
        <p lang={bn ? 'bn' : undefined} className={cn('font-display font-semibold', bn ? 'text-[19px] leading-[1.5]' : 'text-lg leading-6')}>
          {title}
        </p>
        {subtitle ? (
          <p lang={bn ? 'bn' : undefined} className={cn('opacity-80', bn ? 'text-[14px] leading-[1.6]' : 'text-sm')}>
            {subtitle}
          </p>
        ) : null}

        {kind === 'spin_wheel' ? (
          <Wheel
            segments={segments.map((s) => ({ id: s.id, label: label(s), color: s.color || 'var(--color-fg-faint)' }))}
            rotation={rotation}
            spinning={spinning}
            size={250}
            rim={fg ?? 'var(--color-fg)'}
            hub={primary ?? 'var(--color-product)'}
            lang={lang}
            onSpinEnd={() => {
              setSpinning(false)
              setResult(pending)
              setPending(null)
            }}
          />
        ) : (
          <ScratchCard
            foil={secondary ?? 'var(--color-fg-muted)'}
            key={scratchKey}
            revealed={revealed}
            onReveal={reveal}
            label={bn ? 'এখানে ঘষুন' : 'Scratch here'}
            className="w-full"
          >
            {shown ? (
              <div className="flex flex-col items-center gap-1">
                <span lang={bn ? 'bn' : undefined} className={cn('font-display font-semibold', bn ? 'text-[22px] leading-[1.5]' : 'text-2xl')}>
                  {label(shown)}
                </span>
                <span className="text-xs opacity-75">{shown.type === 'nothing' ? (bn ? 'পরের বার আবার চেষ্টা করুন' : 'Better luck next time') : prizeValue(shown, currency, { withMinimum: true })}</span>
              </div>
            ) : (
              <span className="text-sm opacity-75">Add a prize to see the card</span>
            )}
          </ScratchCard>
        )}

        <div aria-live="polite" className={cn('text-sm', kind === 'scratch_card' ? 'sr-only' : 'min-h-10')}>
          {kind === 'scratch_card' ? (
            revealed && shown ? <p>{label(shown)}</p> : null
          ) : result ? (
            <p>
              <span lang={bn ? 'bn' : undefined} className="font-semibold">
                {label(result)}
              </span>
              {result.type !== 'nothing' ? <span className="block text-xs opacity-75">{prizeValue(result, currency, { withMinimum: true })}</span> : null}
            </p>
          ) : kind === 'spin_wheel' && segments.length ? (
            <p className="text-xs opacity-70">{segments.length} segments, equal size. The server draws the result; the wheel only animates to it.</p>
          ) : null}
        </div>

        {kind === 'spin_wheel' ? (
          <button
            type="button"
            onClick={spin}
            disabled={spinning || !segments.length}
            lang={bn ? 'bn' : undefined}
            className="inline-flex h-11 min-w-32 items-center justify-center gap-2 rounded-full px-6 text-[15px] font-semibold outline-none transition-[filter] hover:brightness-105 focus-visible:ring-2 focus-visible:ring-offset-2 disabled:opacity-60"
            style={{
              background: primary ?? 'var(--play-fill)',
              color: primary ? (textOn(primary) === 'light' ? '#fff' : 'var(--color-ink)') : '#fff',
            }}
          >
            {cta}
          </button>
        ) : null}
      </div>
      {kind === 'scratch_card' ? (
        <div className="flex gap-2">
          <Button size="sm" variant="secondary" icon={<Dices />} onClick={reveal} disabled={revealed || !segments.length}>
            Reveal
          </Button>
          <Button size="sm" variant="ghost" icon={<RotateCcw />} onClick={scratchAgain} disabled={!segments.length}>
            New card
          </Button>
        </div>
      ) : null}
      <p className="max-w-[340px] text-center text-xs text-fg-subtle">Preview only: outcomes here follow the configured chances, are not recorded and make no voucher.</p>
    </div>
  )
}
