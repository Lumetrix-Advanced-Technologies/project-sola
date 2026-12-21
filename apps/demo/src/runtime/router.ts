import { createBrowserRouter, type RouteObject } from 'react-router'

export type DataRouter = ReturnType<typeof createBrowserRouter>

/**
 * The app's router served under a path (/app, /ops) instead of the origin's root. The apps build their router at import
 * time with no basename (their production hosts are app.owletly.com and ops.owletly.com); the demo hosts all of them on
 * one origin, so the demo layer disposes of that router before it renders anything and builds the same routes again
 * with the basename. Nothing has run on the first router: its initial match is the catch-all (no loaders, no lazy
 * route), because no route path starts with /app or /ops.
 */
export function rebase(router: DataRouter, base: string): DataRouter {
  const basename = base.replace(/\/+$/, '')
  if (!basename) return router
  router.dispose()
  return createBrowserRouter(router.routes as RouteObject[], { basename })
}
