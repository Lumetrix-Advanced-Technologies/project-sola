import { Outlet, createBrowserRouter, type RouteObject } from 'react-router'
import { OwlLoader } from '@owletly/ui'
import { MODULES } from '../modules'
import { ConsoleLayout } from '../shell/ConsoleLayout'
import { RouteError } from '../shell/RouteError'
import { HomePage } from '../pages/HomePage'
import { LoginPage } from '../pages/LoginPage'
import { NotFoundPage } from '../pages/NotFoundPage'
import { RequireAuth } from './RequireAuth'

const routes: RouteObject[] = [
  { path: '/login', element: <LoginPage /> },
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
      // Every module's pages, from src/modules/<id>/routes.tsx.
      ...MODULES.flatMap((m) => m.routes.map((r) => ({ ...r, errorElement: r.errorElement ?? <RouteError /> }))),
      { path: '*', element: <NotFoundPage /> },
    ],
  },
]

export const router = createBrowserRouter(routes)
