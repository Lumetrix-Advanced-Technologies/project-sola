import { Outlet, createBrowserRouter, type RouteObject } from 'react-router'
import { basenameOf } from '../../../../deploy/web/runtime'
import { OwlLoader } from '@owletly/ui'
import { MODULES } from '../modules'
import { ConsoleLayout } from '../shell/ConsoleLayout'
import { RouteError } from '../shell/RouteError'
import { HomePage } from '../pages/HomePage'
import { LoginPage } from '../pages/LoginPage'
import { ForgotPage } from '../pages/ForgotPage'
import { ResetPage } from '../pages/ResetPage'
import { VerifyPage } from '../pages/VerifyPage'
import { SignupPage } from '../pages/SignupPage'
import { NotFoundPage } from '../pages/NotFoundPage'
import { RequireAuth } from './RequireAuth'
import { posRoutes } from '../pos/routes'

const routes: RouteObject[] = [
  { path: '/login', element: <LoginPage /> },
  // public sign-up (beta E3): open to Bangladesh and Australia, the waiting list for everyone else
  { path: '/signup', element: <SignupPage /> },
  // the emailed links of a sign-up's verification and a password reset, and the pages that ask for them (beta E1, E2)
  { path: '/forgot', element: <ForgotPage /> },
  { path: '/reset', element: <ResetPage /> },
  { path: '/verify', element: <VerifyPage /> },
  // the AI-assistant consent screen (NEW-27): signed in, but outside the console frame (it is a decision page)
  {
    element: (
      <RequireAuth>
        <Outlet />
      </RequireAuth>
    ),
    errorElement: <RouteError />,
    hydrateFallbackElement: <OwlLoader variant="page" label="Opening Owletly…" />,
    children: [{ path: '/oauth/consent', lazy: () => import('../pages/OAuthConsent') }],
  },
  // the point of sale (owlERP POS, beta B4): full-screen and offline-capable, outside the console frame (src/pos)
  posRoutes,
  {
    path: '/',
    element: (
      <RequireAuth>
        <ConsoleLayout />
      </RequireAuth>
    ),
    errorElement: <RouteError />,
    // first load straight into a lazy page: the owl looks around while that page's code arrives
    hydrateFallbackElement: <OwlLoader variant="page" label="Opening Owletly…" />,
    children: [
      { index: true, element: <HomePage /> },
      { path: 'settings', lazy: () => import('../pages/SettingsPage') },
      // the team: roles and the branches each member works in (public beta, B2)
      { path: 'settings/team', lazy: () => import('../pages/settings/TeamPage') },
      // the owners' privacy requests: export and close the workspace (beta E7); the emailed confirmation link lands here
      { path: 'settings/privacy', lazy: () => import('../pages/settings/PrivacyPage') },
      // the workspace's activity log for owners and admins (beta E17)
      { path: 'settings/activity', lazy: () => import('../pages/settings/ActivityPage') },
      // each person's own notifications: email categories, a verified SMS phone, quiet hours (BUG-1428)
      { path: 'settings/notifications', lazy: () => import('../pages/settings/NotificationsPage') },
      // Every module's pages, from src/modules/<id>/routes.tsx.
      ...MODULES.flatMap((m) => m.routes.map((r) => ({ ...r, errorElement: r.errorElement ?? <RouteError /> }))),
      { path: '*', element: <NotFoundPage /> },
    ],
  },
]

/**
 * The console's router under the build's base path (deploy/web/runtime.ts, WEB-7). main.tsx creates it once the page may
 * start (the shareable demo first starts its recorded API).
 */
export const createRouter = () => createBrowserRouter(routes, { basename: basenameOf(import.meta.env.BASE_URL) })
