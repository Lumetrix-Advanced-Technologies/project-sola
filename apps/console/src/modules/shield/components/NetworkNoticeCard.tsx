import { useId, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { shield, shieldKeys } from '@owletly/sdk/modules/shield'
import { Button, Card, CardBody, CardHeader, CodeBlock, Skeleton, Switch, useToast } from '@owletly/ui'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { Gate } from './bits'

/**
 * The shopper fraud-check notice (D-1686): every page Owletly shows a shopper carries it, and only orders taken under
 * the version Owletly's team recorded as current are shared with the network. The merchant's own WooCommerce shop
 * joins once it shows the same notice: the snippet is copied into the shop, then `network_share_woocommerce` is
 * switched on here.
 */
export function NetworkNoticeCard() {
  const perms = usePermissions()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [showSnippet, setShowSnippet] = useState(false)
  const switchId = useId()
  const q = useOwletlyQuery(shieldKeys.networkNotice(), (c, { signal }) => shield.networkNotice(c, { signal }))
  const woo = useOwletlyMutation((c, on: boolean) => shield.updateSettings(c, { network_share_woocommerce: on }), {
    onSuccess: (_, on) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.networkNotice() })
      void qc.invalidateQueries({ queryKey: shieldKeys.settings() })
      toast({ tone: 'ok', title: on ? 'WooCommerce orders join the network' : 'WooCommerce orders stay with you' })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not saved', description: problemMessage(e) }),
  })
  const n = q.data
  return (
    <Card>
      <CardHeader
        title="What shoppers are told"
        description="Every checkout, payment, tracking, try-on and game page shows how the shopper's information is used, in English and Bangla."
      />
      <CardBody className="flex flex-col gap-4">
        {q.error ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} /> : null}
        {q.isPending ? (
          <Skeleton className="h-20 w-full" />
        ) : n ? (
          <>
            <p className="text-sm text-fg">
              {n.current
                ? n.sharing
                  ? `Notice version ${n.shown_version} is shown and recorded: orders your shoppers place on these pages are shared with the Owletly network.`
                  : `Notice version ${n.shown_version} is shown and recorded, but this workspace does not share with the network.`
                : `Notice version ${n.shown_version} is shown, and Owletly has not recorded it yet: no order is shared with the network until it does.`}
            </p>
            <blockquote className="rounded-md border border-line bg-surface-2/60 px-4 py-3 text-sm text-fg-muted">
              <p className="font-medium text-fg">{n.heading.en}</p>
              <p className="mt-1">{n.text.en}</p>
              <p lang="bn" className="mt-3 font-bengali text-[14px] leading-[1.6]">
                {n.text.bn}
              </p>
            </blockquote>
            <section aria-labelledby={`${switchId}-woo`} className="flex flex-col gap-3 border-t border-line pt-4">
              <h3 id={`${switchId}-woo`} className="text-sm font-medium text-fg">
                Your own WooCommerce shop
              </h3>
              <p className="text-sm text-fg-muted">
                Orders from your WooCommerce shop join the network only while it shows the same notice. Add the snippet to the shop (the Code Snippets plugin
                or your child theme), check it appears above “Place order”, then switch this on. Orders from Shopify, Daraz and other platforms are never
                shared.
              </p>
              <div className="flex flex-wrap items-center gap-3">
                <Gate allowed={perms.can(PERM.settings)} reason={NO_PERMISSION}>
                  <Switch
                    id={switchId}
                    checked={n.share_woocommerce}
                    disabled={!perms.can(PERM.settings) || woo.isPending}
                    onCheckedChange={(on) => woo.mutate(on)}
                    aria-label="My WooCommerce shop shows the notice"
                  />
                </Gate>
                <label htmlFor={switchId} className="text-sm text-fg">
                  My WooCommerce shop shows the notice
                </label>
                <Button size="sm" variant="ghost" onClick={() => setShowSnippet((v) => !v)} aria-expanded={showSnippet}>
                  {showSnippet ? 'Hide the snippet' : 'Show the snippet'}
                </Button>
              </div>
              {showSnippet ? <CodeBlock code={n.woocommerce_snippet} language="php" maxHeight={320} /> : null}
            </section>
          </>
        ) : null}
      </CardBody>
    </Card>
  )
}
