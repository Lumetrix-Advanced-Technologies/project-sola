import { createBrowserRouter, type RouteObject } from 'react-router'
import { MODULES } from '../modules'
import { ConsoleLayout } from '../shell/ConsoleLayout'
import { RouteError } from '../shell/RouteError'
import { HomePage } from '../pages/HomePage'
import { LoginPage } from '../pages/LoginPage'
import { NotFoundPage } from '../pages/NotFoundPage'
import { RequireAuth } from './RequireAuth'

const routes: RouteObject[] = [
  { path: '/login', element: <LoginPage /> },
  {
    path: '/',
    element: (
      <RequireAuth>
        <ConsoleLayout />
      </RequireAuth>
    ),
    errorElement: <RouteError />,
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
