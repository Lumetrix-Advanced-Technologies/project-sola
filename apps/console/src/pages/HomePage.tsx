import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import { identity, identityKeys } from '@sola/sdk'
import { useSession, useSolaQuery } from '@sola/sdk/react'
import { Card, CardBody, CardHeader, DHAKA_TZ, Kbd, KeyValue, PRODUCTS, PageContainer, Skeleton, StatusPill, Wordmark, formatDateTime } from '@sola/ui'
import { MODULES } from '../modules'
import { buildNavGroups } from '../shell/nav'
import { usePalette } from '../shell/palette'

const GROUPS = buildNavGroups(MODULES)

/** What each product does for the merchant, in their words. */
const PURPOSE: Record<string, string> = {
  books: 'Accounts that post themselves from every order, with VAT ready for filing.',
  stock: 'What you have, where it is, and what is held for orders already promised.',
  closer: 'Every chat answered, every order confirmed, every checkout link sent.',
  shield: 'Risky COD orders caught before the courier leaves.',
  live: 'Comments on a live stream turned into held stock and paid orders.',
  pulse: 'Ad spend matched to delivered orders, so profit is real money.',
  try: 'Customers see the product on themselves before they buy.',
  play: 'Small games in chat that bring customers back.',
}

function greeting(now: Date): string {
  const hour = Number(new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone: DHAKA_TZ }).format(now))
  if (hour < 5) return 'Working late'
  if (hour < 12) return 'Good morning'
  if (hour < 17) return 'Good afternoon'
  return 'Good evening'
}

export function HomePage() {
  const session = useSession()
  const palette = usePalette()
  const me = useSolaQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session) })
  const now = new Date()
  const first = (me.data?.user.name ?? session?.claims.name ?? '').split(' ')[0]

  return (
    <PageContainer>
      <header className="flex flex-col gap-1 pb-8 pt-2">
        <p className="text-sm text-fg-subtle">{formatDateTime(now, 'date')}, Dhaka</p>
        <h1 className="font-display text-3xl font-semibold tracking-[-0.02em] text-fg">
          {greeting(now)}
          {first ? `, ${first}` : ''}
        </h1>
      </header>

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_300px]">
        <section aria-labelledby="products-h" className="min-w-0">
          <div className="mb-3 flex items-baseline justify-between gap-4">
            <h2 id="products-h" className="font-display text-lg font-medium text-fg">
              Your sola
            </h2>
            <p className="text-sm text-fg-subtle">Products come online here as they ship.</p>
          </div>
          <ul className="divide-y divide-line overflow-hidden rounded-xl border border-line bg-surface">
            {GROUPS.map((g) => (
              <li key={g.product} className="flex flex-col gap-1.5 px-5 py-4" style={{ '--product': PRODUCTS[g.product].color } as CSSProperties}>
                <div className="flex items-center justify-between gap-4">
                  <Wordmark product={g.product} size="sm" />
                  <StatusPill status="neutral" label="Coming online" />
                </div>
                <p className="max-w-[64ch] text-sm text-fg-muted">{PURPOSE[g.product]}</p>
                <div className="flex flex-wrap gap-x-4 gap-y-1">
                  {g.items.map((item) => (
                    <Link
                      key={item.to}
                      to={item.to}
                      className="text-sm font-medium text-fg underline decoration-line-strong decoration-1 underline-offset-4 transition-colors hover:decoration-product"
                    >
                      {item.label}
                    </Link>
                  ))}
                </div>
              </li>
            ))}
          </ul>
        </section>

        <aside className="flex flex-col gap-4">
          <Card>
            <CardHeader title="This workspace" />
            <CardBody>
              {me.isPending && session ? (
                <div className="flex flex-col gap-2.5">
                  <Skeleton className="h-4 w-3/4" />
                  <Skeleton className="h-4 w-1/2" />
                  <Skeleton className="h-4 w-2/3" />
                </div>
              ) : me.data ? (
                <KeyValue
                  items={[
                    { label: 'Business', value: me.data.tenant?.name },
                    { label: 'Your role', value: me.data.roles.join(', ') || 'viewer' },
                    { label: 'Currency', value: me.data.tenant?.currency ?? 'BDT' },
                    { label: 'Time zone', value: me.data.tenant?.timezone ?? DHAKA_TZ },
                  ]}
                />
              ) : (
                <p className="text-sm text-fg-muted">Workspace details load when sola-core is reachable.</p>
              )}
            </CardBody>
          </Card>
          <button
            type="button"
            onClick={palette.open}
            className="flex items-center justify-between gap-3 rounded-lg border border-line bg-surface-2/60 px-4 py-3 text-left text-sm text-fg-muted outline-none transition-colors hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-accent/40"
          >
            <span>Jump to any page</span>
            <span className="flex gap-1">
              <Kbd>Ctrl</Kbd>
              <Kbd>K</Kbd>
            </span>
          </button>
        </aside>
      </div>
    </PageContainer>
  )
}
