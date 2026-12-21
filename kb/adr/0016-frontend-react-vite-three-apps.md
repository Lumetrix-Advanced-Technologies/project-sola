---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Frontend lead"]
consulted: ["Brand/design", "Ops lead"]
informed: ["All engineers"]
tags: [frontend, react, design-system]
---

# ADR-0016: Frontend — React + Vite + TypeScript + Tailwind; three apps (console / ops / checkout) on shared `@owletly/ui` and `@owletly/sdk`

## Context and Problem Statement

Owletly has three very different web surfaces: (1) the **merchant console** — a dense, data-heavy
workspace for all products (books, stock, closer inbox, shield queue, live control room, pulse
dashboards); (2) the **ops control plane** — platform-admin only, manifest-driven forms (ADR-0014);
(3) the **checkout page** — public, mobile-first, opened from Messenger/WhatsApp in-app browsers on
low-end Android phones over 3G/4G, where every kilobyte and second costs conversions. They must share
brand tokens (ADR-0017) and API types but have different security and performance profiles. How do we
build the frontend?

## Decision Drivers

* Checkout: tiny bundle, fast first paint on low-end devices, no auth surface shared with console.
* Console/ops: rich interactivity, data fetching/caching, charts, forms from JSON Schema.
* Shared brand system and typed API client to avoid drift.
* Separate deployables so the public checkout and the ops console have independent exposure and CSP.
* Pre-approved stack (contract §3): React 19, Vite, TS strict, Tailwind v4, TanStack Query v5,
  React Router v7, lucide-react, recharts; npm workspaces.

## Considered Options

* **Three Vite SPAs** (`apps/console`, `apps/ops`, `apps/checkout`) + `packages/ui` (`@owletly/ui`) + `packages/sdk` (`@owletly/sdk`) in npm workspaces
* One SPA with role-based sections (console + ops + checkout together)
* Next.js (SSR) monorepo app
* Server-rendered templates from Go (htmx-style) for all surfaces

## Decision Outcome

Chosen option: **three Vite SPAs with shared packages**, because separating the apps isolates the
public checkout (small, cacheable, no merchant/admin code shipped) and the ops console (different
audience, stricter access) while `@owletly/ui` and `@owletly/sdk` keep brand and API types consistent.

* `@owletly/ui`: React components and Tailwind theme built from `brand/tokens.json` (product colours,
  cream/ink base, Poppins/Inter), the `s●la` wordmark component with product-colour dot, accessible
  primitives (buttons, inputs, tables, dialogs, toasts), money/date formatting (`৳`, Bengali numerals
  optional), JSON-Schema-driven form renderer used by ops.
* `@owletly/sdk`: typed fetch client for `/v1`, `/public/v1`, `/ops/v1`; problem+json errors as typed
  exceptions; cursor pagination helpers; `Idempotency-Key` generation for creating POSTs; minor-unit helpers.
* `apps/checkout` budget: ≤ 100 KB gzipped JS on first load (target), no charts library, works in Meta
  in-app browsers, Bengali + English, no cookies required (signed link token — security.md §4).
* Dev ports 5173 / 5174 / 5175 (contract §3).

### Consequences

* Good, because checkout performance and attack surface are independent of the console.
* Good, because one design system and one API client across apps.
* Good, because static builds deploy to any CDN/object storage; no Node server in production.
* Bad, because three build pipelines and some duplicated app scaffolding.
* Bad, because no SSR: SEO is irrelevant for these surfaces, but first paint for checkout relies on a
  small bundle and good caching (and optionally pre-rendered shell HTML).

### Confirmation

* CI: `tsc --noEmit` and `vite build` per workspace; vitest for logic (contract §13).
* Bundle-size check for `apps/checkout` (fail CI above budget; threshold tracked in its package.json script).
* Lint/review: apps import API types only from `@owletly/sdk` and brand values only from `@owletly/ui`
  (no hard-coded hex colours in apps).
* Lighthouse (mobile, throttled) on checkout before GA: performance ≥ 90 (target).

## Pros and Cons of the Options

### Three Vite SPAs + shared packages

* Good, because isolation, performance per surface, shared tokens and types.
* Bad, because more build/deploy units.

### One SPA for everything

* Good, because one app to build.
* Bad, because the public checkout would ship (or lazy-load) admin code; harder CSP; larger bundles.

### Next.js SSR

* Good, because SSR/streaming and file routing.
* Bad, because Node runtime in production, heavier framework, not on the approved list; SSR benefits are small here.

### Go server-rendered (htmx)

* Good, because minimal JS.
* Bad, because rich console/ops interactions (inbox, live control room, charts) are harder; splits UI
  knowledge across Go templates and JS.

## More Information

* Contract §2 (apps/, packages/), §3 (frontend stack and ports). Brand: ADR-0017.
* Decision log: D-017.
