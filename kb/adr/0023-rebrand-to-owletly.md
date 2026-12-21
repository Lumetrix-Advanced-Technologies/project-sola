---
status: "accepted"
date: 2026-12-03
accepted: 2026-12-03
decision-makers: ["Founders", "Platform architect"]
consulted: ["Brand/design", "Frontend lead", "Backend lead (owlEDU, rename depth)", "Checkout lead (shopper pages)", "Ops lead"]
informed: ["All engineers", "Product", "Marketing", "Finance (invoice numbering)"]
supersedes: ["ADR-0017"]
superseded-by: ""
amended-by: ["ADR-0024 (§6 rename depth: internal identifiers renamed too, D-738)"]
tags: [brand, naming, design-system, motion, owlEDU, product-family, shopper-pages, rename]
---

# ADR-0023: Rebrand Sola to owletly — the owl identity, a five-product family with the new owlEDU academy, an owl-mascot motion language, and a user-facing rename that keeps internal identifiers

> **Naming in this record.** The company and parent mark are written lowercase, **owletly**, everywhere, including at the
> start of a sentence ([brand guidelines §3.2](../brand/brand-guidelines.md)). The decision-log rows D-661 to D-664 and the
> founders' brief capitalise it ("Owletly"); it is the same name. "Sola" below is the former code name.

> **Note (2026-12-19, BUG-0651).** The founders answered the open item "the written form of the name in running prose"
> on 2026-12-07 (B-01, [D-1081](../decisions/decision-log.md)): the name is written **Owletly** in text everywhere (the
> product, invoices, legal pages and the documents), and the public issuer is "Lumetrix · Owletly team". That supersedes
> this record's lower-case rule for text ("Name" in the Decision Outcome and the naming note above); brand guidelines §3.2
> and the KB follow it, applied by the pass in [name-casing-inventory](../product/name-casing-inventory.md). The logo stays
> the lower-case wordmark `owletly` until the founders answer CF-16. This record is otherwise kept as written.

## Context and Problem Statement

The product was built under the code name **Sola**, with a flat `s●la` identity ([ADR-0017](0017-brand-system-flat-family.md),
D-018) and ten product names (sola, sola books, stock, closer, shield, live, pulse, try, play and ops). On 2026-12-03
the founders chose a different company and product name, **owletly** (owletly.com), because it was the name that was
available to them, and supplied three reference images: the wordmark whose "o" is an owl face, the owlKEEPER app icon with
its slogan, and the parent mark with ear tufts above a family of five products (`brand/source/owletly-*.png`). They also asked
for "cute and nice loading animations and interactions in the entire system" (D-661).

Five questions follow:

1. What is the identity, and how is it written in text and in UI (the name, the mark, the palette, the type)?
2. How do the ten existing product names and the sixteen technical modules map to the five-product family?
3. What is **owlEDU**, the fifth product, which has no code yet?
4. How deep does the rename go: every `sola` in the repository, or only what people see?
5. What does owletly look like to **shoppers**, given the binding rule that it is a dashboard for business owners and never
   takes buyer payments (D-587, [ADR-0021](0021-payment-providers.md))?

A sixth, smaller one: what motion language fits the founders' request without breaking the checkout's 100 KB gzipped JavaScript
budget, accessibility and the "nothing on an interaction path takes more than 400 ms" bar of a tool that owners use all day?

## Decision Drivers

* The founders' samples are the source of truth for the look; geometry and typeface are **measured** from them, not eyeballed.
* **Legal and operational safety of the rename:** issued tax-invoice numbers, API keys, webhook signatures, stored rows,
  idempotency keys, event subjects and database objects must not change under live or soon-to-be-live integrations.
* **D-587:** owletly never takes, holds or forwards buyer payments and is never the seller. Shopper pages must show the
  merchant, not the vendor.
* Accessibility: WCAG 2.2 AA. Several of the new product colours fail 4.5:1 as text on mist (teal 3.42:1, sky 3.76:1), so
  text-safe variants are required.
* The rename lands next to an open pull request and four more build phases; a mechanical rename of identifiers would conflict
  with all of them and risks outages.
* Performance budgets: checkout route below 100 KB gzipped JS; motion on the GPU only (`transform`, `opacity`); reduced motion
  respected everywhere.
* One source of truth for the brand (`brand/tokens.json`), consumed by `@sola/ui`, not hex values scattered over apps.

## Considered Options

Identity and rename depth:

* **A. Rebrand everything people see to owletly; keep internal identifiers; record both lists here** (chosen)
* B. Rename every identifier too (Go module path, schemas, env prefix, npm names, subjects, headers, repository)
* C. Rebrand only marketing and the sign-in pages; leave the product UI as Sola
* D. Keep the Sola flat family and swap only the parent name

Product family:

* **E. Fold the ten sub-brands into five products, add owlEDU, keep module ids** (chosen)
* F. Keep ten sub-brands under the new name (owlBOOKS, owlSHIELD, …)

owlEDU:

* **G. A merchant academy: bilingual lessons for business owners and their teams, authored by the owletly team** (chosen)
* H. A shopper-facing learning product, or a marketplace for third-party courses

Motion:

* **I. An owl-mascot motion language in CSS and SVG only, with tokens and tests** (chosen)
* J. An animation library (Lottie or a spring library) with richer characters
* K. Static brand, standard spinners

## Decision Outcome

Chosen: **A + E + G + I**, because together they satisfy the founders' brief without touching anything that stores state,
signs a message or prints on a legal document, keep the checkout inside its budget, and leave every module id, schema and
migration where it is. The detailed rules follow; the brand document and the tokens carry the numbers.

### 1. The name and the mark

* **Name.** **owletly** (owletly.com). Always lowercase in the wordmark, in running text and in titles ("owletly ops",
  "Powered by owletly"); the exception is a legal-entity name, which follows its registration. Products are written
  **`owl` + SUFFIX in capitals**: owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR. Inside a product, features keep plain names
  (Books, Stock, Order risk, Profit, Inbox, Checkout links, Games): "Order risk in owlERP", not "owlERP Shield". A new
  product needs a founders' decision and follows the same pattern ([brand §3.2](../brand/brand-guidelines.md)).
* **Wordmark.** Lowercase `owletly` in heavy geometric sans, ink `#0E2E32`, whose "o" is an **owl face**: a filled circle in
  owl teal `#239588`, two white eyes with ink pupils, a small gold beak `#FCBF5A`. The **parent mark** adds two pointed ear
  tufts. The **app icon** is an ink rounded square holding the teal owl with ears.
* **Palette.** Mist `#F3F8F7` background, ink `#0E2E32`, secondary text `#26474B`, muted text `#415F62`, teal `#239588`,
  beak `#FCBF5A`, white `#FFFFFF`. Dark surfaces are ink-based.
* **Typeface.** Poppins SemiBold 600, tracked −40/1000 em, for the wordmark; product suffixes in Poppins Bold capitals. Chosen
  by a scored fit against the sample (`brand/scripts/fit_font.py`; 0.968 against the next best 0.879), not by taste (D-680).
  Body text is Inter, Bangla is Hind Siliguri.
* **Geometry** is measured from the founders' images (a sub-pixel circle fit on the wordmark, pixel profiles of the app
  icon). Where the written brief and the pixels disagree on the pupils, **the pixels win** (D-681).
* **Contrast.** Teal and sky are graphics-only at master strength; text uses derived `-text` variants (`#19756B` for teal,
  `#166EA4` for sky), dark surfaces use `-on-dark` variants, and buttons fill with `accent-fill` and a measured label (white
  on `#19756B` is 5.53:1). Dark marks paint the product owl and suffix in the on-dark colour, because owlERP, owlLIVE and
  owlXR masters fall below 3:1 on ink; the parent owl stays master teal on ink (D-682, D-683). `python3 brand/scripts/palette.py
  --check` fails when a token breaks a rule.
* **Source of truth:** `brand/tokens.json` and the generated `brand/logos/` and `packages/ui/src/brand/wordmark.generated.ts`.
  The retired Sola marks, generator and tokens move to `brand/legacy-sola/` and must not be used (D-692).
  [ADR-0017](0017-brand-system-flat-family.md) is **superseded** by this record, including its rule that the gradient sun is
  marketing hero art: that art belongs to the retired identity.

### 2. The product family and where each module lives (D-662)

| Product | Colour | Modules (ids never change) | Manifest `Product` | Descriptor |
|---|---|---|---|---|
| **owletly** (parent) | ink `#0E2E32`, owl `#239588` | `identity`, `ops` ("owletly ops"), `payments`, `billing` | `owletly` | Business dashboard for shop owners; the control plane; online payments from shoppers straight to merchants; merchants' subscriptions |
| **owlERP** | green `#228041` | `books`, `stock`, `shield` (delivery and the COD gate), `pulse` (profit) | `erp` | Business, stock and accounts |
| **owlKEEPER** | owl teal `#239588` | `crm`, `sales`, `closer` (AI agent and inbox), `checkout`, `play` (vouchers and games) | `keeper` | AI sales agent: "Your AI shopkeeper that never sleeps." |
| **owlLIVE** | blue `#2450D3` | `live` | `live` | Live selling |
| **owlEDU** | sky `#1D85C4` | `edu` (new) | `edu` | Learning |
| **owlXR** | indigo `#5048E0` | `try` | `xr` | AR try-on and 3D |

Manifest names read "<product> · <module>" (`owlERP · Books`, `owlKEEPER · Inbox & AI agent`, `owlEDU · Academy`), `ops` is
"owletly ops", and every module carries its product's colour (D-665). Product ids in `@sola/ui` keep their Sola-era aliases
(`ProductId = BrandProductId | LegacyProductId`, `PRODUCTS.books === PRODUCTS.erp`) so the apps could move over one at a time
(D-684). owlLIVE and owlXR are the closest pair (OKLab ΔE 5.3): the product name must always be shown next to its colour.
Payment features are named by function inside the parent and never become a product of their own (contract §1).

### 3. owlEDU, the merchant academy (D-663)

A new module **`edu`** (owlEDU, tier `suite`, depends on `identity`; [`modules/edu.md`](../architecture/modules/edu.md)) teaches
business owners and their teams to run the shop on owletly: short lessons of three to seven minutes in **Bangla and English**,
contextual tips on the screens where people work, quizzes graded on the server, and progress and streaks per person.

* **Content is global**, written once by the owletly team in the ops console (`/ops/v1/edu/*`, permissions `ops.edu.read` and
  `ops.edu.manage`, through the new port `contracts.Academy`, contract §7) and read by every workspace. Its tables carry no `tenant_id`, row-level security is **enabled and forced**
  with a `read_published` policy for workspaces and a `platform_all` policy gated on `app.bypass_rls` (D-674, D-675). Progress
  tables are ordinary tenant tables.
* A starter academy ships in the binary and is installed by seed, by the action `edu.reseed_starter_content` and on worker
  start; operator edits survive upgrades (D-676). Quiz answer keys never leave the server (D-678). A learner's own progress is
  not audited but publishes `edu.lesson.completed` and `edu.course.completed` in the same transaction (D-677).
* owlEDU is in every default billing plan, the free plan included (D-673).

### 4. owletly's role and shopper-facing pages (D-587)

owletly is a dashboard for business owners. It never takes buyer payments, and it is never the seller.

* **Shopper pages present the merchant as the seller** (checkout, payment, advance-fee, order status, play and try pages, SMS,
  chat). owletly appears at most as a small, plain **"Powered by owletly"** footer line. It is the checkout setting
  **`show_powered_by`, default on, which the owner can turn off** (`PUT /v1/checkout/settings`, permission
  `checkout.settings.manage`, accepts only that key, audited; D-671, D-712). With it off, no owletly name, logo, colour or owl
  appears to the shopper.
* Shopper pages wear the **merchant's colour**; without one they use neutral ink on mist, never owl teal (D-679, D-704,
  D-713). They show **no mascot**: loading uses the neutral one-colour `OwlSpinner` or a plain skeleton, and success shows a
  de-branded "shop face" in the merchant's colour (D-690, D-702). The tab title and favicon are neutral or drawn from the shop
  (D-706).
* **The AI agent speaks as the shop's assistant**, never as owletly or owlKEEPER: `closer` `persona_name` empty means
  "<shop name> assistant", saved values "Sola" or "Owletly" are treated as unset (D-669), the brain's prompt makes the agent the
  shop's assistant, and a new guardrail violation **`vendor_named`** rejects a model reply that names the vendor and falls back
  to the safe template (D-670). The voice-confirmation calls speak as the shop too.
* Problem titles and card notes a shopper can see are in the merchant's voice ("You pay the shop directly on SSLCommerz's secure
  page"), never with an internal or vendor name (D-711).

### 5. Motion: the owl is the motion

The full specification is [`kb/brand/motion.md`](../brand/motion.md); the tokens are in `brand/tokens.json` → `motion` and
`packages/ui/src/styles/motion.css`.

* **The owl's mood is the state.** `OwlMark` has nine states: idle blink, look around (loading), follow the pointer (sign-in),
  thinking (the AI is composing, owner's inbox only), happy hop with two tiny wings (rare wins only), sleepy but awake (empty
  states: "never sleeps"), wink, shy (a password field has focus) and static. Around them: a branded skeleton sheen, a springy
  button press, switch, checkbox and tab indicator, route fades, an owl toast, and a one-colour owl spinner for buttons.
* **Rules, enforced by tests and review:** micro-interactions 120–250 ms and nothing on an interaction path above 400 ms;
  loops calm (at least 1.6 s a cycle); **only `transform` and `opacity` animate**; no layout shift; **`prefers-reduced-motion`
  is respected everywhere** (a static owl, no loops, no particles, opacity feedback only); loaders are `role="status"` with
  `aria-busy` and a label in words; **no meaning rides on motion or on the owl's mood alone**.
* **CSS and SVG only, no animation library**, with springs baked into CSS `linear()` (D-685). The owl geometry sits in its own
  generated module so the checkout's entry chunk stays small (D-686); the checkout's critical path measured **98.1 KB gzipped
  JavaScript on 2026-12-03, under the 100 KB budget**.
* **Where motion is not allowed:** anything keyboard-driven hundreds of times a day, data people read (tables, numbers, charts),
  money, risk and error moments (the owl is still or absent), shopper pages beyond the neutral spinner and skeleton, and loops
  outside the owl components.

### 6. Rename depth (D-664): what changes and exactly what stays

**Everything user-facing says owletly:** UI text, page titles and tab titles, logos, favicons and web-app manifests, colours,
the manifest names, tagline and colours that ops and the console render, problem titles and notices, emails and invoice
copy, demo and dev logins and example domains, shopper pages, the docs and this knowledge base. Where an internal identifier
reaches people it is **translated**, not left:

| Where people see it | Now | Decision |
|---|---|---|
| Problem `type` URI in API errors (the `code` field is unchanged) | `urn:owletly:problem:<code>` | D-667 |
| Demo platform administrator | `ops@owletly.local`; the seed renames an existing `ops@sola.local` in place | D-672 |
| Number of **new** platform invoices and credit notes | `OWL-BD-…`, `OWL-INT-…`, `OWL-BD-CN-…`; issued `SOLA-…` numbers are never rewritten | D-666 |
| Production hostnames in config examples | `app.owletly.com`, `ops.owletly.com`, `pay.owletly.com` | `.env.example` |
| Default shopper-page colours and the `closer` persona | merchant colour or neutral; "<shop> assistant" | D-679, D-713, D-669 |
| Ops UI names for services | the owletly name first, the real process name in parentheses | D-707, D-710, D-720 |

**Kept on purpose** (changing any of these would break stored data, signatures, issued documents, running processes or open
branches; a mechanical internal rename is a separate future job, to be planned with a migration path):

| Identifier | Kept value | Why it stays |
|---|---|---|
| Go module path | `github.com/patihash/sola/core` | Every import in `services/core` and every open branch; no user sees it |
| Module ids | `books`, `stock`, `crm`, `sales`, `checkout`, `shield`, `closer`, `live`, `pulse`, `try`, `play`, `identity`, `ops`, `payments`, `billing`, `edu` | They are URL segments (`/v1/<id>`), permission and setting keys, flag names, event prefixes and schema names; the brand maps onto them (§2) |
| Database | schemas, tables and columns, roles (`sola_app`), the `sola` database and user, migration file names | Migrations are immutable once applied; renaming needs data migrations with no user benefit |
| Settings prefix | `SOLA_` (for example `SOLA_ENV`, `SOLA_INTEGRATIONS_MODE`, `SOLA_SEED_PASSWORD`, `SOLA_TEST_DATABASE_URL`) | Deployed and developer environments; secret stores |
| npm package names | `@sola/ui`, `@sola/sdk`, `@sola/console`, `@sola/ops`, `@sola/checkout`, `sola-workspace` | Imports in every app and the lockfile; the code, not the product |
| Service and binary names | `sola-core`, `sola-brain`, the `sola` CLI, `/healthz` service names, log fields, `.sola-core.log`, container names | Process managers, runbooks, dashboards. The ops console shows the real name beside the owletly label |
| Makefile targets, repository name, document file names | `make …` targets, `Project SOLA`, `Project SOLA Draft.docx`, `Project SOLA PRD v2.docx`, ADR and runbook file names such as `0011-sola-brain-ai-service.md` | Muscle memory, links and the open pull request |
| Events | NATS stream `SOLA`, subjects `sola.<type>`, durable consumer names, the idempotency key format `sola:<tenant>:…` | Consumers and in-flight messages; changing a subject loses events |
| Credentials and signatures | the `sola_sk_` API-key prefix, the JWT issuer `sola`, the `X-Sola-*` webhook headers | Existing keys, tokens and receivers' signature checks |
| Stored and provider values | provider metadata keys `sola_*`, the refund origin `sola`, the collection value `sola_managed`, the JSON field `sola_takes_cut`, the `SOLA` prefix of the Nagad order id | Stored rows and ids the providers already hold (D-668) |
| Browser storage keys | `sola.ops.session`, `sola.ops.theme`, `sola.checkout.*`, `sola.console.edu.lang` | Renaming would sign everyone out and lose preferences (D-710, D-700) |
| Issued invoice numbers | `SOLA-BD-…`, `SOLA-INT-…` | Printed on legal tax invoices; they must never change (D-666) |
| Demo password | `sola-dev-password` (value of `SOLA_SEED_PASSWORD`) | The seed never resets existing users' passwords, so changing it would break logins on the shared dev database and in the e2e suite; raised as a founders' question (D-717) |
| Sola-era product ids in `@sola/ui` | `books`, `closer`, `shield`, `try` … as aliases; `SolaDot` as a deprecated alias of `OwlDot` | Compatibility while the apps moved over (D-684) |

Anything in the kept list that a person could read is explained in the UI or a runbook; none appears in shopper-facing text
(a test fails if "Sola" reaches a shopper, see Confirmation).

### 7. Historical records keep their wording

This knowledge base distinguishes living documents (rebranded) from dated records (not rewritten). Kept as they were, with a
dated "Sola is now owletly" note where a reader could be misled: the decision log, the logbook (bugs and incidents), the
changelog's older entries, the bodies of accepted ADRs, the PRD v1 mirror, the evaluation of v1, the founders' questions and the
legal and provider research. ADR-0017 gets its status changed and a dated note; its body is untouched.

### Consequences

* Good, because every screen, document and shopper page uses one identity that matches the founders' samples, with measured
  contrast and a token pipeline, and the product family is five names instead of ten.
* Good, because nothing that stores state, signs a message, prints on a legal document or sits in a process manager changed:
  the rename shipped as text, assets and manifests, with a migration only for the new `edu` schema.
* Good, because the vendor never speaks to a shopper: the optional footer, the shop-voiced agent and the guardrail make D-587
  visible, and the owner can turn the footer off.
* Good, because motion is CSS and SVG with tests, so the checkout stays under budget and reduced motion is honoured by default.
* Good, because owlEDU gives every merchant, free plan included, a way to learn the product, and a place for operators to teach
  it without a deployment.
* Bad, because two vocabularies exist side by side for a while: people say owlKEEPER, code says `closer`, `crm`, `sales`;
  documentation must show the mapping (§2, contract §1, glossary).
* Bad, because `sola` stays visible to developers, in stack traces, URLs of the repository, headers and environment variables,
  until the mechanical rename is done.
* Bad, because lowercase "owletly" at the start of a sentence is unusual in English prose; the brand rule is deliberate, and the
  founders' brief and the decision log do not follow it (an open question).
* Neutral, because new platform invoices start new gapless series (`OWL-BD-2026` from 000001) beside the old `SOLA-BD-2026`
  series; both are valid and an operator override of `invoice_prefixes` still wins.

### Confirmation

* **Tokens and palette:** `packages/ui/src/tokens.test.ts` fails if the CSS and `brand/tokens.json` drift or a motion budget is
  broken; `python3 brand/scripts/palette.py --check` fails if a colour breaks a contrast rule; `packages/ui/src/focus.test.ts`
  bans faint focus rings.
* **Product map:** `apps/ops/src/lib/family.test.ts` and `apps/console/src/shell/nav.test.ts` assert the grouping (erp, keeper,
  live, edu, xr); the manifests of the 16 modules carry the product ids (`go run ./cmd/sola modules --json`).
* **Shopper pages and role:** `apps/checkout/src/lib/merchant.test.ts` ("no owletly branding on shopper pages beyond the optional
  footer", "never says Sola to a shopper"); `apps/checkout/src/lib/nocarddata.test.ts`; `TestMerchantTurnsPoweredByOff`
  (checkout, services/core); `TestPersonaNameSpeaksForTheShop` (closer); `test_guardrail_rejects_vendor_name` (sola-brain).
* **Rename depth:** the e2e suite asserts the `OWL-BD-` invoice prefix (`e2e/billing_test.go`, `e2e/tax_revenue_test.go`);
  `internal/platform/apperr` tests cover the `urn:owletly:problem:` type. The kept-identifier table above and contract §1 are the
  list a reviewer checks a rename pull request against.
* **Documents:** contract §1 carries the product map and both lists; this ADR is linked from the KB index, the glossary and the
  README; every relative link and Mermaid block touched by the rebrand was checked by hand as in [KB README §7](../README.md).

## Pros and Cons of the Options

### A. Rebrand what people see, keep internal identifiers

* Good, because it ships a complete visible rebrand without a flag day, a data migration or a rewrite of imports.
* Good, because the kept list is explicit and reviewable, and the mechanical rename stays possible later.
* Bad, because developers still read `sola` in code, and new engineers need the mapping.

### B. Rename every identifier

* Good, because the codebase and the brand would agree.
* Bad, because it touches the Go module path, schemas, the event stream, API keys, webhook headers and stored values; it needs
  coordinated data and credential migrations, risks outages and issued-document inconsistencies and collides with an open pull
  request and every parallel build. No user gains anything from it.

### C. Rebrand marketing and sign-in only

* Good, because it is cheap.
* Bad, because a founders' brief that says "the entire system" would be missed and the product would carry two names.

### D. Keep the Sola flat family, swap the parent name

* Good, because the ten sub-brands already exist in code and docs.
* Bad, because the founders' samples define a different identity (owl, five products, new palette); a half-new family would
  satisfy neither.

### E. Five products, module ids unchanged

* Good, because it matches the samples, keeps URLs, permissions and schemas stable and gives owners a family they can say.
* Bad, because one product spans several modules (owlERP is four, owlKEEPER is five), so some screens need the module's plain
  name next to the product's.

### F. Ten sub-brands under the new name

* Good, because it maps one to one to the old names.
* Bad, because it contradicts the founders' family and the naming grammar of one `owl` plus a short suffix.

### G. A merchant academy

* Good, because it serves the owners who pay, it reduces support load and it fits the "never sleeps" promise of a colleague that
  explains.
* Bad, because content must be written and kept current; it ships with a starter set and an authoring tool in ops.

### H. A shopper-facing or marketplace product

* Bad, because it would add a seller-like surface that conflicts with D-587 and a content-moderation burden nobody asked for.

### I. CSS and SVG owl motion

* Good, because it is cheap, GPU-friendly, testable by grep and by unit tests, works on the checkout and honours reduced motion
  by construction.
* Bad, because richer character animation (a body, props) is not possible without a library; the mascot has a fixed set of moods
  by design.

### J. An animation library

* Good, because it allows richer characters and sequences.
* Bad, because it would push the checkout past its JavaScript budget, invite loops that break the reduced-motion rule and add a
  dependency to maintain.

### K. Static brand, standard spinners

* Good, because it adds no work.
* Bad, because it ignores the founders' request.

## More Information

* **Decisions:** D-661 (rebrand), D-662 (product map), D-663 (owlEDU), D-664 (rename depth) by the founders on 2026-12-03;
  D-665 to D-679 backend and owlEDU; D-680 to D-692 brand, tokens and motion; D-693 to D-701 console; D-702 to D-710 shopper
  pages and ops; D-711 to D-720 independent review; D-587 owletly never takes buyer payments (a binding input to §4).
* **Brand:** [`kb/brand/brand-guidelines.md`](../brand/brand-guidelines.md), [`kb/brand/motion.md`](../brand/motion.md),
  [`brand/README.md`](../../brand/README.md), [`brand/tokens.json`](../../brand/tokens.json), the founders' samples in
  [`brand/source/`](../../brand/source/), the retired identity in [`brand/legacy-sola/`](../../brand/legacy-sola/).
* **Contract changes made by this ADR** ([contract](../architecture/00-architecture-contract.md) header: changes need an ADR): §1 (the product family and the rename-depth rule), §4 (the module tier table gains `edu`, the `Manifest.Product` values), §7 (the port `contracts.Academy`).
* **Contract and modules:** [contract §1](../architecture/00-architecture-contract.md), [`modules/edu.md`](../architecture/modules/edu.md),
  [`modules/checkout.md`](../architecture/modules/checkout.md), [`modules/closer.md`](../architecture/modules/closer.md),
  [`modules/ops.md`](../architecture/modules/ops.md).
* **Status:** built on the branch `feat/owletly-rebrand` (2026-12-03 to 2026-12-04), in simulator mode; nothing is deployed.
  The result of the full test suites is reported by the build, not asserted here.
* **Open items** (carried into the founders' questions): trademark clearance for "owletly" and the five product names in
  Bangladesh (classes 9, 35, 42); the Bangla spelling of the company name; the written form of the name in running prose
  (lowercase per brand §3.2, capitalised in the founders' brief); the demo password; whether and when to run the mechanical
  internal rename; mono-ink and mono-white logo variants for thermal receipts; a custom-drawn wordmark (the letters are Poppins
  today).
* **Fixes:** BUG-0614 (links to the moved Sola brand files) is resolved in the KB by this change.
