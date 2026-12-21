import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ShoppingBag, TriangleAlert } from 'lucide-react'
import { Button, Skeleton, cn } from '@owletly/ui'
import { Empty } from '../components/Empty'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { arAssetFor, arPlatform, canOrder, createVisitTracker, discountPercent, tryKeys, tryOn, type Experience, type ViewerMode } from '@owletly/sdk/modules/try'
import { Amount } from '../components/Amount'
import { themedMerchant } from '../checkout/merchantOf'
import { Shell } from '../components/Shell'
import { ShopperFace } from '../components/ShopperFace'
import { DeadLink, LoadError, isDeadLink } from '../components/States'
import { Thumb } from '../components/Thumb'
import { useDocTitle } from '../lib/hooks'
import { fmtFor, type Lang } from '../lib/lang'
import { openIssuedLink } from '../lib/navigate'
import { TRY_COPY } from './copy'
import { ModelStage, Spin360 } from './ModelStage'

const HEARTBEAT_MS = 30_000

/** `/try/<token>`: a product in 3D / 360° / AR with its live price and an order button backed by checkout. */
export default function TryRoute({ token, lang, onLang }: { token: string; lang: Lang; onLang: (l: Lang) => void }) {
  const q = useOwletlyQuery(tryKeys.experience(token), (c, { signal }) => tryOn.experience(c, token, { signal }), {
    staleTime: 5 * 60_000,
    retry: (n, e) => !(e.status >= 400 && e.status < 500) && n < 2,
  })
  const t = TRY_COPY[lang]
  const exp = q.data
  useDocTitle(exp?.product ? `${fmtFor(lang).pick(exp.product.name, exp.product.name_bn)}: ${t.docTitle}` : t.docTitle)

  if (isDeadLink(q.error)) {
    return (
      <Shell merchant={null} lang={lang} onLang={onLang}>
        <DeadLink lang={lang} code={q.error?.code} />
      </Shell>
    )
  }
  if (q.isPending) {
    return (
      <Shell merchant={null} pending lang={lang} onLang={onLang}>
        <StageSkeleton lang={lang} />
      </Shell>
    )
  }
  if (!exp) {
    return (
      <Shell merchant={null} lang={lang} onLang={onLang}>
        <LoadError lang={lang} error={q.error} onRetry={() => void q.refetch()} />
      </Shell>
    )
  }
  return <Experiencer token={token} exp={exp} lang={lang} onLang={onLang} />
}

function Experiencer({ token, exp, lang, onLang }: { token: string; exp: Experience; lang: Lang; onLang: (l: Lang) => void }) {
  const t = TRY_COPY[lang]
  const f = fmtFor(lang)
  const client = useOwletlyClient()
  const tracker = useMemo(() => createVisitTracker(client, token), [client, token])
  const theme = exp.viewer.theme
  // The shop's primary is the page accent (Shell → merchantVars picks the label colour, or ink for the button when
  // neither label reaches AA). No owletly colour on a shopper page (D-587).
  const accent = theme.primary || undefined
  const product = exp.product
  const name = product ? f.pick(product.name, product.name_bn) : ''

  // ── visit analytics: one view per page load, a heartbeat while visible, rotate / AR / order taps ──
  const viewed = useRef(false)
  useEffect(() => {
    if (viewed.current || exp.state === 'unavailable') return
    viewed.current = true
    void tracker.track('view')
  }, [tracker, exp.state])
  useEffect(() => {
    const beat = () => {
      if (document.visibilityState === 'visible') void tracker.track('heartbeat')
    }
    const id = setInterval(beat, HEARTBEAT_MS)
    const onHide = () => {
      if (document.visibilityState === 'hidden') void tracker.track('heartbeat')
    }
    document.addEventListener('visibilitychange', onHide)
    return () => {
      clearInterval(id)
      document.removeEventListener('visibilitychange', onHide)
    }
  }, [tracker])
  const onRotate = useCallback(() => void tracker.track('rotate'), [tracker])
  const onArTap = useCallback(() => void tracker.track('ar_launch'), [tracker])

  // ── viewer modes ──
  const glb = exp.assets.find((a) => a.kind === 'glb')
  const usdz = exp.assets.find((a) => a.kind === 'usdz')
  const spin = exp.assets.find((a) => a.kind === 'image360')
  const modes = (['3d', '360'] as ViewerMode[]).filter((m) => exp.viewer.modes.includes(m) && (m === '3d' ? glb || usdz : spin))
  const [mode, setMode] = useState<ViewerMode>(() => (modes.includes(exp.viewer.default_mode as ViewerMode) ? (exp.viewer.default_mode as ViewerMode) : (modes[0] ?? '3d')))
  const arEnabled = exp.viewer.modes.includes('ar') && Boolean(arAssetFor(exp.assets, arPlatform(navigator.userAgent)) ?? glb)

  // ── the order button ──
  const [ordering, setOrdering] = useState(false)
  const [orderErr, setOrderErr] = useState(false)
  const orderable = canOrder(exp) && Boolean(product?.available)
  const order = async () => {
    if (ordering) return
    setOrdering(true)
    setOrderErr(false)
    try {
      let url = exp.checkout.url
      if (url) void tracker.track('cta_click')
      else url = await tracker.checkout() // records the tap and issues the cart link
      openIssuedLink(url)
    } catch {
      setOrderErr(true)
      setOrdering(false)
    }
  }

  // The shop as its checkout shows it (footer choice included, BUG-0625), the viewer theme's name / logo / colour on top.
  const merchant = themedMerchant(exp.merchant, theme)

  if (exp.state === 'unavailable' || !product || !product.active) {
    return (
      <Shell merchant={merchant} lang={lang} onLang={onLang} accent={accent}>
        <Empty title={t.unavailableTitle} description={t.unavailableText} />
      </Shell>
    )
  }

  const price = theme.show_price ? product.price : null
  const off = discountPercent(price)
  const ctaLabel = f.pick(exp.checkout.label || t.order, exp.checkout.label_bn || (lang === 'bn' ? t.order : undefined))

  return (
    <Shell merchant={merchant} lang={lang} onLang={onLang} accent={accent} wide barSpace>
      <div className="lg:grid lg:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)] lg:items-start lg:gap-12">
        {/* The stage: full-bleed on phones, a framed square on desktop. */}
        <div className="-mx-4 lg:sticky lg:top-6 lg:mx-0">
          <div
            className="relative h-[min(60svh,560px)] overflow-hidden lg:h-[560px] lg:rounded-2xl lg:border lg:border-line"
            style={{
              background:
                'radial-gradient(120% 70% at 50% 108%, color-mix(in oklab, var(--color-product) 16%, var(--color-sunken)) 0%, var(--color-sunken) 38%, transparent 72%), radial-gradient(90% 80% at 50% 30%, var(--color-surface) 0%, var(--color-surface-2) 100%)',
            }}
          >
            {exp.state === 'no_assets' || modes.length === 0 ? (
              <div className="flex size-full flex-col items-center justify-center gap-4 px-8 text-center">
                <Thumb src={product.images?.[0]} name={product.name} className="size-44 rounded-2xl text-3xl" />
                <p className="max-w-[30ch] text-sm text-fg-muted">{t.noAssets}</p>
              </div>
            ) : mode === '360' && spin ? (
              <Spin360 url={spin.url} frames={spin.metadata.frames} alt={name} lang={lang} onRotate={onRotate} />
            ) : (
              <ModelStage
                glb={glb?.url}
                usdz={usdz?.url}
                poster={glb?.poster_url ?? usdz?.poster_url ?? null}
                alt={name}
                theme={theme}
                arEnabled={arEnabled}
                anchor={glb?.metadata.anchor}
                arScale={glb?.metadata.ar_scale}
                lang={lang}
                onRotate={onRotate}
                onArTap={onArTap}
              />
            )}

            {modes.length > 1 ? (
              <div role="radiogroup" aria-label={t.modes} className="absolute left-4 top-4 flex rounded-full border border-line bg-surface/90 p-0.5 text-xs font-medium shadow-xs backdrop-blur">
                {modes.map((m) => (
                  <button
                    key={m}
                    type="button"
                    role="radio"
                    aria-checked={mode === m}
                    onClick={() => setMode(m)}
                    className={cn('h-10 min-w-12 rounded-full px-3.5 transition-colors', mode === m ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg')}
                  >
                    {m === '3d' ? t.mode3d : t.mode360}
                  </button>
                ))}
              </div>
            ) : null}
          </div>
          {arEnabled && arPlatform(navigator.userAgent) === 'other' && exp.state === 'ready' ? (
            <p className="mt-3 hidden text-center text-xs text-fg-subtle lg:block">{t.arDesktop}</p>
          ) : null}
        </div>

        <div className="pt-6 lg:pt-2">
          {product.category ? <p className="text-sm text-fg-subtle">{product.category}</p> : null}
          <h1 className="mt-1 font-display text-[28px] font-semibold leading-tight tracking-[-0.015em] text-fg">{name}</h1>

          {price ? (
            <div className="mt-4">
              <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <span className="font-display text-3xl font-semibold tabular-nums text-fg">
                  <Amount minor={price.amount_minor} currency={price.currency} lang={lang} />
                </span>
                {price.on_sale && price.list_minor > price.amount_minor ? (
                  <>
                    <span className="text-md text-fg-subtle">
                      <span className="sr-only">{t.was} </span>
                      <Amount minor={price.list_minor} currency={price.currency} lang={lang} strike />
                    </span>
                    {off > 0 ? <span className="self-center rounded-full bg-product px-2.5 py-1 text-xs font-semibold text-white">{t.offTag(f.num(off))}</span> : null}
                  </>
                ) : null}
              </div>
              {price.event_name || price.valid_until ? (
                <p className="mt-2 text-sm text-fg-muted">
                  {price.event_name ? <span className="font-medium text-fg">{price.event_name}</span> : null}
                  {price.event_name && price.valid_until && price.on_sale ? ', ' : null}
                  {price.valid_until && price.on_sale ? t.until(f.date(new Date(new Date(price.valid_until).getTime() - 1), 'date')) : null}
                </p>
              ) : null}
              {price.pre_order ? <p className="mt-2 text-sm font-medium text-info">{t.preOrder}</p> : null}
            </div>
          ) : null}

          {product.description ? <p className="mt-5 max-w-[60ch] leading-relaxed text-fg-muted">{product.description}</p> : null}
          {product.variant_count > 1 ? <p className="mt-3 text-sm text-fg-subtle">{t.variants(f.num(product.variant_count))}</p> : null}

          {!orderable ? (
            <p className="mt-6 rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">{t.orderOff[exp.checkout.reason ?? 'not_sellable'] ?? t.orderOff.not_sellable}</p>
          ) : null}
          {orderErr ? (
            <p role="alert" className="mt-4 flex items-start gap-2 text-sm text-down">
              <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              {t.orderFailed}
            </p>
          ) : null}

          {orderable ? (
            // Desktop only (phones get the bottom bar): the wrapper hides it, as `hidden` on the inline-flex Button lost and
            // phones showed two order buttons (BUG-0270).
            <div className="mt-7 hidden lg:block">
              <Button variant="primary" size="xl" fullWidth className="bg-product! text-white! hover:bg-product! hover:brightness-110" icon={<ShoppingBag />} loading={ordering} onClick={order}>
                {ordering ? t.ordering : ctaLabel}
              </Button>
            </div>
          ) : null}
        </div>
      </div>

      {orderable ? (
        <div className="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-bg/94 pb-[max(12px,env(safe-area-inset-bottom))] pt-3 backdrop-blur-md lg:hidden">
          <div className="mx-auto flex max-w-[520px] items-center gap-4 px-4">
            {price ? (
              <div className="min-w-0 flex-1">
                <p className="truncate text-xs text-fg-subtle">{name}</p>
                <p className="font-display text-xl font-semibold tabular-nums text-fg">
                  <Amount minor={price.amount_minor} currency={price.currency} lang={lang} />
                </p>
              </div>
            ) : (
              <div className="flex-1" />
            )}
            <Button variant="primary" size="xl" className="shrink-0 bg-product! text-white! hover:bg-product! hover:brightness-110" icon={<ShoppingBag />} loading={ordering} onClick={order}>
              {ordering ? t.ordering : ctaLabel}
            </Button>
          </div>
        </div>
      ) : null}
    </Shell>
  )
}

/** The product is on its way: the stage in the page sheen with the shop's face waiting in it, then the facts. */
function StageSkeleton({ lang }: { lang: Lang }) {
  return (
    <div role="status" aria-busy="true" aria-label={lang === 'bn' ? 'লোড হচ্ছে' : 'Loading'} className="pt-2">
      <div className="relative -mx-4 grid h-[52svh] place-items-center">
        <Skeleton className="absolute inset-0 rounded-none" />
        <ShopperFace mood="wait" size={60} className="relative text-fg-faint" />
      </div>
      <Skeleton className="mt-6 h-7 w-3/4" />
      <Skeleton className="mt-3 h-5 w-1/3" />
      <Skeleton className="mt-6 h-16 w-full" />
    </div>
  )
}
