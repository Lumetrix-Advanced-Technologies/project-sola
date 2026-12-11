# Official Owletly apps for Zapier, Make and n8n (scaffolds)

> Status: scaffolds, **nothing submitted** · Owner: platform team (open-platform engineer) · Created 2026-12-07
> Decision: founders' NEW-27 "publish official Zapier, Make and n8n apps" (D-1109), alpha-plan P2r ·
> API and webhooks: [open-platform.md](../../kb/architecture/open-platform.md) §2-§3, §6

Each app uses only Owletly's public API and its signed outbound webhooks, with an API key the owner creates in
**Developer → Create key → "Automations (Zapier, Make, n8n)"** (scopes `read`, `write`, `webhooks:manage`; role
Sales by default, Admin only when the owner picks it, NEW-18). Instant triggers register a webhook endpoint for the
chosen event (`POST /v1/connect/webhook-endpoints`), delete it when switched off, and check every delivery's
`X-Owletly-Signature` (`t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>`, five minutes' tolerance, two `v1`
values for 24 hours after a rotation). Creating actions send an `Idempotency-Key`, so a retried run never doubles an
order.

| | Zapier (`zapier/`) | Make (`make/`) | n8n (`n8n/`) |
|---|---|---|---|
| Format | Zapier Platform CLI app (CommonJS, `zapier-platform-core` 17) | Make custom app in the Apps SDK layout (IML JSON) | n8n community node package `n8n-nodes-owletly` (TypeScript, no runtime dependencies) |
| Auth | custom: API key field, tested on `GET /v1/identity/me`; connection label = workspace (key name) | connection `owletly-api-key`, same test; the key is sanitised from logs | credential `owletlyApi` (bearer), same test |
| Triggers | New Order, Order Dispatched, Stock Running Low (REST hooks) | Watch Events (instant; dedicated webhook with attach / detach) | Owletly Trigger (webhook; activation registers, deactivation deletes) |
| Actions | Create Order, Adjust Stock | Create an Order, Get an Order, Make an API Call (universal) | Order: Create / Get / Get Many; Product: Search; Stock: Adjust |
| Searches | Find Product, Find Order | Search Products (with `limit`) | (Product: Search) |
| Tests | `node --test` (fake `z`; signature, idempotency, auth headers, review wording) | `node --test` (every file parses, review prerequisites, signature function) | `node --test` (Node 24 runs the TypeScript; request building, signature, package rules) |

Run all three: `node --test 'integrations/apps/*/test/*.test.*'` (CI: the web job).

## What each vendor's review needs (checked 2026-12-07)

### Zapier — [integration publishing requirements](https://docs.zapier.com/platform/publish/integration-publishing-requirements)

* The submitter works for (or is contracted by) the company that owns the API, and at least one admin of the Zapier
  team has an email at the app's domain (an `@owletly.com` role mailbox under Lumetrix, not a person's address).
* Name exactly "Owletly" (no ™, no domain); description in the form "Owletly is a …" without marketing words or other
  app names (the one in `package.json` follows it).
* HTTPS only; credentials only through the authentication fields; a connection label without secrets (done).
* A working test account for `integration-testing@zapier.com`: an Owletly workspace on the production API with sample
  orders and products (the alpha runs in simulator mode, so this waits for the live epoch, ADR-0026 §1).
* Every trigger, action and search tested with successful Zap runs on the production API; public API documentation.
* Not allowed: financial transactions or moving money (Owletly's actions create orders and stock moves only; no
  payment, refund or payout action is offered — D-587).
* English user-facing text; Zapier reviews the integration before it is public (allow several weeks).

### Make — [app review prerequisites](https://developers.make.com/custom-apps-documentation/app-review/prerequisites)

* A web service not already in Make; correct base and connection URLs; sensitive data sanitised (`log.sanitize`, done);
  error handling (`base.imljson` maps 401 / 429 / 5xx, done).
* A universal module (Make an API Call, done); labels and descriptions on every module and parameter; output interfaces;
  dates formatted; search modules with `limit` and pagination (done).
* Test scenarios for every module, a separate error-handling scenario and pagination logs without personal data, run
  just before submitting (logs expire).
* The webhook signature check uses a custom IML function (`functions/verifyOwletlySignature.js`); custom functions need
  Make to enable them for the app. Without them the instant trigger still works (its URL is unguessable) but cannot
  verify signatures: ask Make during review.
* Request the review from the app's page in Make once it is private and complete.

### n8n — [verification guidelines](https://docs.n8n.io/integrations/creating-nodes/build/reference/verification-guidelines/)

* Package `n8n-nodes-*`, keyword `n8n-community-node-package`, MIT licence, **no runtime dependencies** (done).
* One service only, not an existing n8n node, no environment-variable or file-system access (done).
* `npx @n8n/scan-community-package n8n-nodes-owletly` passes; English README with usage and authentication.
* A public GitHub repository matching the npm package; from 1 May 2026 published by a GitHub Action with provenance.
* Submit through the n8n Creator Portal.

## Needed before submitting (founders / ops)

1. Developer accounts at Zapier, Make and n8n (Creator Portal) and an npm organisation, owned by Lumetrix with a role
   mailbox and two-step login (A-16, NEW-1); a public GitHub organisation for the n8n package.
2. Public documentation pages (`https://owletly.com/docs/automations`, `/docs/ai-assistants`) — referenced by the apps.
3. A reviewer workspace on the live API (after graduation) with sample data, and the reviewers' test credentials kept
   in the password manager.
4. Brand assets at each vendor's sizes (the n8n SVG here is a placeholder; CF-16 decides the wordmark).
