import { Navigate, createBrowserRouter, type RouteObject } from 'react-router'
import { basenameOf } from '../../../../deploy/web/runtime'
import { OwlLoader } from '@owletly/ui'
import { OpsLayout } from '../shell/OpsLayout'
import { RouteError } from '../shell/RouteError'
import { LoginPage } from '../pages/LoginPage'
import { OverviewPage } from '../pages/OverviewPage'
import { ModulesPage } from '../pages/ModulesPage'
import { NotFoundPage } from '../pages/NotFoundPage'
import { RequireAdmin } from './RequireAdmin'

/** First load of a deep link: the owl looks around over its shadow (it appears only after 150 ms, so fast loads never flash). */
function BootFallback() {
  return <OwlLoader variant="page" label="Opening Owletly ops…" />
}

/** Each control-plane section loads as its own chunk (SchemaForm, Markdown and mermaid stay out of the entry). */
const routes: RouteObject[] = [
  { path: '/login', element: <LoginPage /> },
  {
    path: '/',
    element: (
      <RequireAdmin>
        <OpsLayout />
      </RequireAdmin>
    ),
    errorElement: <RouteError />,
    // Shown while a lazily loaded page (first visit to a deep link) is fetched.
    hydrateFallbackElement: <BootFallback />,
    children: [
      { index: true, element: <OverviewPage /> },
      { path: 'modules', element: <ModulesPage /> },
      { path: 'modules/:id', lazy: () => import('../pages/module/ModuleDetailPage').then((m) => ({ Component: m.ModuleDetailPage })) },
      { path: 'alpha', lazy: () => import('../pages/alpha/AlphaPage').then((m) => ({ Component: m.AlphaPage })) },
      { path: 'feedback', lazy: () => import('../pages/feedback/FeedbackPage').then((m) => ({ Component: m.FeedbackPage })) },
      { path: 'tenants', lazy: () => import('../pages/TenantsPage').then((m) => ({ Component: m.TenantsPage })) },
      { path: 'privacy', lazy: () => import('../pages/privacy/PrivacyPage').then((m) => ({ Component: m.PrivacyPage })) },
      { path: 'tenants/:tid', lazy: () => import('../pages/TenantDetailPage').then((m) => ({ Component: m.TenantDetailPage })) },
      { path: 'connect', lazy: () => import('../pages/connect/ConnectPage').then((m) => ({ Component: m.ConnectPage })) },
      { path: 'academy', lazy: () => import('../pages/academy/AcademyPage').then((m) => ({ Component: m.AcademyPage })) },
      { path: 'academy/courses/:cid', lazy: () => import('../pages/academy/CoursePage').then((m) => ({ Component: m.CoursePage })) },
      { path: 'academy/lessons/:lid', lazy: () => import('../pages/academy/LessonEditorPage').then((m) => ({ Component: m.LessonEditorPage })) },
      { path: 'payments', element: <Navigate to="/payments/contingency" replace /> },
      { path: 'payments/contingency', lazy: () => import('../pages/contingency/ContingencyPage').then((m) => ({ Component: m.ContingencyPage })) },
      { path: 'pricing', lazy: () => import('../pages/pricing/PricingPage').then((m) => ({ Component: m.PricingPage })) },
      { path: 'billing', lazy: () => import('../pages/billing/BillingDeskPage').then((m) => ({ Component: m.BillingDeskPage })) },
      { path: 'revenue', lazy: () => import('../pages/RevenuePage').then((m) => ({ Component: m.RevenuePage })) },
      { path: 'tax', lazy: () => import('../pages/TaxPage').then((m) => ({ Component: m.TaxPage })) },
      { path: 'jobs', lazy: () => import('../pages/JobsPage').then((m) => ({ Component: m.JobsPage })) },
      { path: 'events', lazy: () => import('../pages/EventsPage').then((m) => ({ Component: m.EventsPage })) },
      { path: 'audit', lazy: () => import('../pages/AuditPage').then((m) => ({ Component: m.AuditPage })) },
      { path: 'incidents', lazy: () => import('../pages/IncidentsPage').then((m) => ({ Component: m.IncidentsPage })) },
      { path: 'incidents/:code', lazy: () => import('../pages/IncidentDetailPage').then((m) => ({ Component: m.IncidentDetailPage })) },
      { path: 'kb', lazy: () => import('../pages/KbPage').then((m) => ({ Component: m.KbPage })) },
      { path: 'kb/*', lazy: () => import('../pages/KbPage').then((m) => ({ Component: m.KbPage })) },
      { path: 'system', lazy: () => import('../pages/SystemPage').then((m) => ({ Component: m.SystemPage })) },
      { path: '*', element: <NotFoundPage /> },
    ],
  },
]

/**
 * The ops console's router under the build's base path (deploy/web/runtime.ts, WEB-7). main.tsx creates it once the page
 * may start (the shareable demo first starts its recorded API).
 */
export const createRouter = () => createBrowserRouter(routes, { basename: basenameOf(import.meta.env.BASE_URL) })
