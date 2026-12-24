import { Outlet, type RouteObject } from 'react-router'
import { OwlLoader } from '@owletly/ui'
import { RouteError } from '../shell/RouteError'
import { RequireTillAuth } from './RequireTillAuth'

/**
 * The POS app (owlERP POS, public beta B4): a full-screen route tree beside the console's frame, not inside it — a
 * till is keyboard-first, has no sidebar, and must start offline from the precached shell. It shares the console's
 * sign-in, API client and design system, so no second app is built or deployed (kb/architecture/modules/pos.md §12).
 *
 *   /pos                          the register picker (the registers of my branches)
 *   /pos/setup                    registers: receipt texts and paper, payment methods, the bKash number and QR, …
 *   /pos/r/:registerId            the till: open a session, then sell
 *   /pos/r/:registerId/close      count the till and close the session
 *   /pos/r/:registerId/returns    take a sale back
 *   /pos/r/:registerId/manager    held offline sales, sales past the stock, late syncs
 *   /pos/r/:registerId/sessions/:sessionId   the session report
 */
export const posRoutes: RouteObject = {
  path: '/pos',
  element: (
    <RequireTillAuth>
      <Outlet />
    </RequireTillAuth>
  ),
  errorElement: <RouteError />,
  hydrateFallbackElement: <OwlLoader variant="page" label="Opening the till…" />,
  children: [
    {
      lazy: () => import('./PosRoot'),
      children: [
        { index: true, lazy: () => import('./pages/RegisterPicker') },
        { path: 'setup', lazy: () => import('./pages/Setup') },
        {
          path: 'r/:registerId',
          lazy: () => import('./pages/TillLayout'),
          children: [
            { index: true, lazy: () => import('./pages/Sell') },
            { path: 'close', lazy: () => import('./pages/Close') },
            { path: 'returns', lazy: () => import('./pages/Returns') },
            { path: 'manager', lazy: () => import('./pages/Manager') },
            { path: 'sessions/:sessionId', lazy: () => import('./pages/Report') },
          ],
        },
      ],
    },
  ],
}
