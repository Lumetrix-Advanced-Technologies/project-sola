import { useEffect } from 'react'
import { Link, Outlet } from 'react-router'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { EmptyState, buttonClass } from '@owletly/ui'
import { ModuleLocked } from '../shell/ModuleLocked'
import { hasPermission } from '../modules/stock/lib/permissions'
import { usePosCopy, usePosLang } from './lib/i18n'
import { useKeepTillSignedIn } from './lib/signin'
import { registerPosWorker } from './lib/sw'
import './pos.css'

/**
 * The POS app's frame: the whole screen, no console sidebar. It registers the service worker that precaches the shell
 * (D-1680), and stops a workspace without owlERP POS or a member without `pos.read` with a plain page. Offline, /me is
 * unknown: the till goes on with what it remembers (till.tsx); its sign-in is renewed while online (lib/signin.ts). The till's language (lib/i18n.ts) sets the page's `lang`
 * and, in Bangla, the Bengali font.
 */
export function Component() {
  const [lang] = usePosLang()
  const c = usePosCopy().root
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { staleTime: 5 * 60_000, retry: false })
  useEffect(() => registerPosWorker(), [])
  useKeepTillSignedIn() // the till's token renewed while online, so a shift never ends at the sign-in page (BUG-1333)
  const locked = me.data?.modules.some((m) => m.id === 'pos' && !m.enabled)
  const denied = me.data && !hasPermission(me.data.permissions, 'pos.read')
  return (
    <div lang={lang} className={lang === 'bn' ? 'min-h-dvh bg-bg font-bengali text-fg' : 'min-h-dvh bg-bg text-fg'}>
      {locked ? (
        <div className="mx-auto max-w-3xl p-6">
          <ModuleLocked moduleId="pos" />
        </div>
      ) : denied ? (
        <div className="mx-auto max-w-xl p-6">
          <EmptyState
            title={c.noAccess}
            description={c.noAccessHelp}
            action={
              <Link to="/" className={buttonClass()}>
                {c.backToConsole}
              </Link>
            }
          />
        </div>
      ) : (
        <Outlet />
      )}
    </div>
  )
}
