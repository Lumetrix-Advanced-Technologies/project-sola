# How the name is written: inventory for founders' question B-01

> **Status:** Living (a snapshot plus the tool that refreshes it) · **Owner:** Product strategy · **Created:** 2026-12-05 (BUG-0651)
> **Question:** B-01 in the decision report = [Q76](founder-questions-v0.3.md) · **Answered** 2026-12-07 by the founders ([D-1081](../decisions/decision-log.md)):
> answer **C**, "Owletly" everywhere. The code took it in the alpha work of 2026-12-07 (D-1218, D-1230); the KB and the READMEs were changed by
> `--apply C` on **2026-12-19** (BUG-0651). Still open: the logo wordmark (CF-16).
> **Related:** [brand guidelines §3.2](../brand/brand-guidelines.md) · [ADR-0023](../adr/0023-rebrand-to-owletly.md) · [ADR-0024](../adr/0024-full-rename-to-owletly.md) ·
> [founders' questions Q76, Q77, Q84](founder-questions-v0.3.md) · bugs BUG-0651, BUG-0618, BUG-0626 ([logbook](../logbook/bugs.md))
> **Tool:** `kb/product/tools/name_casing_scan.py` (standard library only) counts every spelling, sorts it into the groups below, shows what
> each answer would change (`--plan A|B|R|C`) and makes that change (`--apply A|B|R|C`, `--under <path>` to limit it). The table in §4 is
> its output on 2026-12-19 after the pass; §4.1 to §4.10 describe the 2026-12-05 snapshot the founders decided on.

This document is about the name, so it spells it in every form on purpose. The tool skips this file and itself.

> **Founders' answer, 2026-12-07 (B-01, [D-1081](../decisions/decision-log.md)):** "Owletly everywhere and it will be Lumetrix .
> Owletly team. No patiHash nowhere." This is none of the three answers below: call it answer **C**, "Owletly" (capitalised) in
> the product, invoices, legal documents and documentation alike, with the issuer "Lumetrix · Owletly team" and no "patiHash"
> anywhere public. What it changed: the product strings, the issuer defaults (both "Lumetrix · Owletly team", D-1218,
> `billing/settings.go`), the manifests ("Owletly ops", "Owletly connect") and the tests were written "Owletly" in the alpha work;
> on 2026-12-19 the tool gained the `C` plan (§5.1) and `--apply C --under kb/ --under README.md` (then `brand/README.md`) wrote
> "Owletly" for 932 words in 63 documents, the "OWLETLY team" / "OWLETLY total" spellings among them; identifiers in §3 never
> change. Still open with the founders: whether the logo wordmark also becomes "Owletly" (brand guidelines §3.2 rule 2 keeps the
> lower-case wordmark until then), and which company issues Bangladeshi invoices. Both are in [alpha-plan §11](alpha-plan.md)
> (CF-16, CF-01).

---

## 1. The question and the answers

Until D-1081 the brand guidelines (§3.2 rule 2) said the company and the parent mark are always **owletly**, lower-case, also at the start of a sentence,
"never Owletly"; the only exception is a legal entity name, which follows its registration. The founders' brief, the decision log and
part of the product capitalise it. The decision report (B-01) asks which way the product, the invoices and the documents should go:

| Answer | Logo, apps, messages, academy, AI (the product) | Invoices, tax documents, contracts, legal pages | Knowledge base and other documents |
|---|---|---|---|
| **A** Always lower-case (brand §3.2, ADR-0023, D-727) | owletly | owletly | owletly |
| **B** Lower-case in the logo and app, "Owletly" in running text, legal documents and invoices | owletly | Owletly | Owletly |
| **R** The report's recommendation: lower-case in the logo and app, "Owletly" in legal documents, contracts and invoices (already so on invoices, D-735); the KB stays lower-case as written | owletly | Owletly | owletly |
| **C** The founders' answer, 2026-12-07 (D-1081): "Owletly" everywhere; the logo wordmark stays lower-case until CF-16 | Owletly | Owletly | Owletly |

Under every answer the logo is the lower-case wordmark, the product names stay owlERP, owlKEEPER, owlLIVE, owlEDU and owlXR, and no
identifier changes (§3). So **the product text becomes lower-case whichever of A, B and R is given** (§5.1); they differ only on
invoices and legal documents, and on the documentation. The founders chose none of them (answer C, below the table).

## 2. Snapshot

* Scanned on 2026-12-05, branch `feat/owletly-connect` (working tree, including the uncommitted owletly connect work and this pass):
  every text file that `git ls-files` lists (tracked and untracked, not ignored), about 2,000 files. Other engineers were editing in the
  same pass, so a later run differs by a few hits; run the tool again before the change, never trust these numbers blindly.
* A **word** is the name standing on its own ("Owletly team", "Owletly's", "Owletly-run", "owletly ops"). An **identifier** is the name
  inside a longer name (`owletly-core`, `OwletlyClient`, `X-Owletly-Signature`, `owletly.com`, `@owletly/ui`) or the stream `OWLETLY`.
* Go, TypeScript, JavaScript, Python, SQL and shell files are lexed, so comments are counted apart from strings; Markdown code spans,
  fences and diagrams are counted apart from prose.

```bash
python3 kb/product/tools/name_casing_scan.py            # the table in §4
python3 kb/product/tools/name_casing_scan.py --files    # per-file counts for every group
python3 kb/product/tools/name_casing_scan.py --list S1  # every hit of one group, file:line: text
```

## 3. What never changes

Identifiers keep their spelling under every answer: **1,735** capitalised, **6,143** lower-case and **966** upper-case hits in
**1,482** files on 2026-12-05. They are the Go module path `github.com/patihash/owletly/core`, settings `OWLETLY_*`, the binaries and
services `owletly-core`, `owletly-brain`, the CLI `owletly`, the Python package `owletly_brain`, the web packages `@owletly/*` and
their exports (`OwletlyClient`, `useOwletlyQuery`, `OwletlyProvider`), the database, roles and test databases, the stream `OWLETLY` and
subjects `owletly.*`, API keys `owletly_sk_…`, the JWT issuer `owletly`, headers `X-Owletly-*`, problem types `urn:owletly:problem:*`,
storage keys `owletly.*`, CSS classes `owletly-*`, the product id `owletly` in manifests, owlEDU and the UI, stored values
(`owletly_managed`, refund origin `owletly`, `catalog_source` `owletly`), idempotency keys `owletly:…`, the Shopify metafield namespace,
invoice prefixes `OWL-BD` / `OWL-INT`, the domain owletly.com, and file names (`owletly PRD v2.docx`, `0024-full-rename-to-owletly.md`).
Append-only records (the decision log, the logbook, the changelog, the PRD v1 mirror, ADR-0017, ADR-0023 and the decision bank) are
never edited either: the decision is recorded as a new row.

## 4. Where the name is written today

On 2026-12-19, after the answer-C pass (2,769 files; other engineers were editing in the same tree, so a later run differs by a few hits):

| Group | What | "Owletly" | "owletly" | "OWLETLY" | Files |
|---|---|---:|---:|---:|---:|
| S1 | Invoice and tax-document strings | 5 | 0 | 0 | 3 |
| S2 | Other product text (core, the apps, the seeds `tax-regimes.proposed.json` and `pricing-v2.json`) | 3180 | 0 | 0 | 316 |
| S3 | owlEDU starter lessons | 46 | 0 | 0 | 1 |
| S4 | Operator-facing text | 146 | 0 | 0 | 52 |
| S5 | AI service | 6 | 0 | 0 | 4 |
| S6 | Developer metadata | 12 | 0 | 0 | 8 |
| S7 | Demo data | 1 | 0 | 0 | 1 |
| T-issuer | Tests pinning the invoice issuer | 120 | 0 | 0 | 40 |
| T-other | Test messages and fixtures | 389 | 123 | 2 | 159 |
| C | Code comments | 653 | 786 | 0 | 605 |
| ART | "OWLETLY team" / "OWLETLY total" (rename artefact) | 0 | 0 | 4 | 1 |
| D | Living documentation prose | 1973 | 31 | 0 | 106 |
| D-k | Documentation code spans and diagrams | 38 | 220 | 0 | 66 |
| R | Append-only records and applied migrations (never edited) | 372 | 442 | 17 | 105 |
| low | Product strings still lower-case | 0 | 385 | 0 | 147 |

What is left lower-case is deliberate: the "owletly" in documentation prose are lines about the name (§5.1, listed by `--plan C`; ten hyphenated compounds — "owletly-hosted", "owletly-run", "owletly-wide" — had been read as identifiers like `owletly-core` and were brought to "Owletly-…" on 2026-12-20, when the tool and the KB guard learnt to tell the name joined to an English word from an identifier):
the logo wordmark and the lockups ("by owletly"), the quoted spelling ("owletly" or "Owletly"), trademark clearance for the word mark.
The 220 in code spans and fences are identifiers and commands (`owletly seed`, the database `owletly`). The 4 ART hits are the KB test
(`kb_docs_test.go`) quoting the spelling it forbids. The 385 "low" strings are mostly identifiers inside strings that the lexer cannot tell from text
(database URLs, file names, hash domains such as `owletly:connect:state:`, the drawn wordmark in the SVGs, names other platforms match on,
§4.6); the console's last two lower-case labels were fixed by hand on 2026-12-19. The 2026-12-05 snapshot, before any pass:

| Group | What | "Owletly" | "owletly" | "OWLETLY" | Files |
|---|---|---:|---:|---:|---:|
| S1 | Invoice and tax-document strings | 5 | 0 | 0 | 3 |
| S2 | Other product text from owletly-core (and the tax-regime seed) | 101 | 0 | 0 | 37 |
| S3 | owlEDU starter lessons | 44 | 0 | 0 | 1 |
| S4 | Operator-facing text | 20 | 0 | 0 | 10 |
| S5 | AI service | 4 | 0 | 0 | 3 |
| S6 | Developer metadata | 10 | 0 | 0 | 8 |
| S7 | Demo data | 1 | 0 | 0 | 1 |
| T-issuer | Tests pinning the invoice issuer | 56 | 0 | 0 | 19 |
| T-other | Test messages and fixtures | 52 | 246 | 0 | 94 |
| C | Code comments | 281 | 721 | 0 | 462 |
| ART | "OWLETLY team" / "OWLETLY total" (rename artefact) | 0 | 0 | 77 | 27 |
| D | Living documentation prose | 394 | 879 | 0 | 78 |
| D-k | Documentation code spans and diagrams | 14 | 189 | 0 | 54 |
| R | Append-only records (never edited) | 329 | 307 | 10 | 8 |
| low | Product strings already lower-case | 0 | 838 | 0 | 286 |

In one sentence: the apps already write **owletly** (838 product strings, 286 files), while 185 product strings served by owletly-core
and owlEDU say **Owletly**, invoices say **Owletly** in the issuer line but **owletly** in the plan line, and the documentation is split
by the era it was written in.

### 4.1 Invoices and tax documents (S1)

The exact strings, all in `services/core/internal/modules/billing/`:

| File | String | Where it shows |
|---|---|---|
| `settings.go` (defaults `issuer_bd`, `issuer_intl`) | `patiHash · Owletly team`, `Lumetrix · Owletly team` | The issuer line of every invoice and Mushak-6.3 tax invoice (stored on the invoice as `legal_issuer` when it is issued), the console's billing pages ("Billed by …"), ops revenue and contingency pages |
| `invoices.go` | `Owletly subscription, invoice <number>` and the line item `Owletly <plan code> <number>` | The provider's hosted payment page and receipt (bKash, Nagad, Stripe) |
| `invoicetax.go` | `<code name> (<regime> <code>), Owletly subscription` | The provider-side tax rate description (Stripe Billing) |

Two more places write the name on an invoice without being S1:

* **Plan names**, billing setting `plans[].name` / `name_bn`: `owletly free`, `owletly suite: Growth`, `owletly suite: Scale` (and their
  Bangla forms) are lower-case and become the invoice line `<plan name> (<period>)` (`invoices.go`). So today one invoice says
  "patiHash · Owletly team" above "owletly suite: Growth (1 Dec 2026 – 31 Dec 2026)". Plan names are product names shown in the app as well,
  so the tool does not change them; §5.3 lists the choice.
* **Ops pages** quote the issuer in their text: `apps/ops/src/pages/RevenuePage.tsx`, `contingency/ContingencyPage.tsx`,
  `contingency/ProcedureDialog.tsx` (counted in S4; the issuer part follows the invoice rule, the rest the app rule).

### 4.2 Product text from owletly-core (S2), 101 in 37 files

Merchant notices and errors, settings and manifest descriptions, permission descriptions, API error details, and the tax-regime seed
`kb/legal/tax-regimes.proposed.json`, which `internal/platform/taxpack` is tested against (so it moves together with `taxpack`).
Under `services/core/internal/`: `modules/billing/` 47 in 17 files (`module.go` 9, `contingency.go` 8, `tax.go` 6, `taxprofile.go` 5,
`actions.go` 3, `bkash.go` 3, `domain.go` 3, `nagad.go` 2, `providers.go` 2, `settings.go` 2, `actionrequired.go`, `creditnotes.go`,
`invoices.go`, `lifecycle.go`, `revenue.go`, `sweep.go` 1 each), `modules/payments/` 14 in 5 files (`domain.go` 5, `settings.go` 5,
`module.go` 2, `cardsafe.go` 1, `connect.go` 1), `modules/shield/` 11 in 5 files (`module.go` 4, `compliance.go` 3, `settings.go` 2,
`advance.go` 1, `advance_payments.go` 1), `modules/books/` 4 (`tax.go` 3, `admin.go` 1), `platform/taxpack/` 3 (`data_au.go` 2,
`taxpack.go` 1), `integrations/payment/` 3 (`simulator.go` 2, `sslcommerz.go` 1), and one each in `modules/checkout/settings.go`,
`modules/closer/settings.go`, `modules/identity/service.go` and `modules/live/settings.go`; plus `kb/legal/tax-regimes.proposed.json` 13.

### 4.3 owlEDU starter lessons (S3), 44 in `services/core/internal/modules/edu/starter_content.go`

English and Bangla lesson bodies, quiz questions and options ("Getting started with Owletly", "Owletly never holds money", the quiz option
text "Owletly", Bangla compounds such as "Owletly-র", "Owletly-তে"). These are BUG-0618 and the casing half of BUG-0626. The Bangla form
of the company name (ওলেটলি) is a separate question, Q84.

### 4.4 Operator-facing text (S4), 20 in 10 files

`services/core/internal/modules/ops/contingency.go` 9 (switch descriptions), `ops/seed.go` 2 and `identity/seed.go` 1 (the seeded
platform admin **"Owletly Ops"**, the actor name in audit entries and ops lists), `ops/settings.go` 1 (the default maintenance message
"Owletly is undergoing scheduled maintenance"), `ops/domain.go` 1, `edu/module.go` 1, and in `apps/ops/src/`: `contingency/ContingencyPage.tsx` 2,
`contingency/ProcedureDialog.tsx` 1, `RevenuePage.tsx` 1, `lib/kbPaths.ts` 1 (a pattern that already accepts both spellings).

### 4.5 AI service (S5), developer metadata (S6), demo data (S7)

* S5, 4 in 3 files under `services/brain/src/owletly_brain/`: the system prompt's "never call yourself Owletly, owlKEEPER or any product
  name" (`reply.py`), two docstrings and the OpenAPI description (`main.py`). The vendor-name guardrail matches case-insensitively
  (`reply.py`), so either spelling stays blocked whatever the answer.
* S6, 10 in 8 files: `Makefile` (help header), `package.json` and `services/brain/pyproject.toml` (descriptions, authors),
  `docker-compose.yml` (comment line), `brand/tokens.json` (2 descriptions), `brand/scripts/build_logos.py`, `brand/scripts/palette.py`,
  `services/brain/src/owletly_brain/__init__.py` (docstrings).
* S7, 1: the demo merchant's expense line "Software subscriptions (Owletly, Canva)" in `services/core/internal/modules/books/seed.go`.

### 4.6 Names other platforms show

These are display text, not the drawn wordmark, so D-1081 ("Owletly everywhere") applies to them (BUG-1142, 2026-12-22; the
earlier "they follow the logo until CF-16" reading was wrong, CF-16 asks only about the logo). Fixed on 2026-12-22 in
`integrations/commerce/`: the WooCommerce key-grant `app_name` default and new webhook names `Owletly <topic>` (`woocommerce.go`;
the webhooks named `owletly <topic>` before that date are still recognised, the prefix is matched without case), the Meta catalog
created as `Owletly` and the Google Merchant data source created as `Owletly` (`meta_catalog.go`, `google.go`; an existing
`owletly` catalog or data source is still preferred, matched without case, so none is duplicated). The Meta data-deletion status
page (`modules/closer/meta_data_deletion.go`) and the simulators' TEST consent pages (`integrations/commerce/simulator_consent.go`,
`modules/closer/meta_consent.go`) already said "Owletly" before this pass. Also fixed on 2026-12-22: the MCP server title
(`modules/connect/mcp.go`, `serverInfo.title`, shown by AI clients) reads `Owletly`; the `name` stays `owletly`, an identifier clients
key on (`mcp_title_test.go` pins both). The live app listings (Shopify App Store, Meta
app, Google OAuth consent screen, Daraz, Amazon, Whop, AliExpress) are configured outside the repository (Q79, F-1 to F-6).

### 4.7 Tests

* **T-issuer, 56 in 19 files**, pin `patiHash · Owletly team` / `Lumetrix · Owletly team`: in `services/core/internal/modules/billing/`
  `contingency_integration_test.go` 8, `bd_integration_test.go` 4, `tax_test.go` 4, `nagad_integration_test.go` 2, `providers_test.go` 2,
  `settings_test.go` 2, `tax_integration_test.go` 2, `ops_integration_test.go` 1; in `modules/ops/` `billing_revenue_integration_test.go` 6,
  `contingency_integration_test.go` 2, `payments_billing_integration_test.go` 1; in `services/core/e2e/` `billing_test.go` 3,
  `tax_revenue_test.go` 2, `payments_ops_test.go` 1; in `apps/ops/src/` `lib/revenue.test.ts` 7, `lib/taxRegimes.test.ts` 3,
  `lib/contingency.test.ts` 2, `pages/contingency/ContingencyPage.test.tsx` 2, `pages/tenant/BillingPanel.test.tsx` 2. They change only
  under answer A.
* **T-other, 52 "Owletly" and 246 "owletly" in 94 files**: test names, failure messages and fixtures. None pins product text that the
  pass changes, and several **must keep both spellings** because they prove that neither reaches a shopper (D-587):
  `apps/checkout/src/lib/merchant.test.ts`, `apps/checkout/src/checkout/online.test.ts`, `services/brain/tests/test_reply.py`,
  `services/core/e2e/brand_test.go` (`noVendorName`). The tool leaves this group alone.

### 4.8 Code comments (C), 281 "Owletly" and 721 "owletly" in 462 files

Not seen by users. "Owletly" by area: `services/core` 230, `packages/sdk` 41 (TSDoc, shown in editors), `apps/ops` 4, `packages/ui` 2,
`apps/checkout`, `services/brain`, `Makefile` and `.env.example` 1 each.

### 4.9 "OWLETLY team" (ART), 77 in 27 files: wrong under every answer

The full rename (D-738) turned "SOLA team" into "OWLETLY team" and "pays SOLA" into "pays OWLETLY". The brand never allows the capitals.
They sit in the console's billing tests, which use the fixture **`patiHash · OWLETLY team`** while owletly-core says
`patiHash · Owletly team` (`apps/console/src/modules/billing/lib/card.test.ts` 6, `lib.test.ts` 6, `pay.test.ts` 1, `tax.test.ts` 1,
`pages/pages.test.tsx` 16, and the comments of `lib/card.ts` 1 and `lib/labels.ts` 3), in `packages/sdk/src/modules/billing.ts` 3,
`billing.test.ts` 3 and `ops.ts` 1, in Go comments (`contracts/billing.go` 3, `billing/contingency.go` 2, and one each in
`integrations/payment/provider.go`, `billing/migrations/0002_init.sql`, `billing/module.go`, `nagad.go`, `providers.go`, `settings.go`,
`tax.go`, `ops/payments_billing.go`, `ops/payments_billing_integration_test.go`), and in the KB: `architecture/modules/billing.md` 8,
`adr/0021-payment-providers.md` 5, `legal/bangladesh-payments-and-bkash.md` 4, `adr/0022-tax-per-market-country-locked.md` 2,
`product/founder-questions-v0.3.md` 2, `legal/tax-per-market.md` 1. The tool gives the issuer ones (`· OWLETLY team`, 52) the invoice
spelling and the others (25) the documentation spelling.

### 4.10 Documentation

* **Living prose (D): 394 "Owletly" and 879 "owletly" in 78 files.** The capitals come from documents written under the former name, whose
  "Sola" the full rename turned into "Owletly" (often at the start of a sentence): `legal/bangladesh-payments-and-bkash.md` 82,
  `architecture/integrations/sslcommerz.md` 79, `adr/0021-payment-providers.md` 49, `product/founder-questions-v0.3.md` 34,
  `architecture/modules/billing.md` 23, `architecture/integrations/stripe-bd-cardholders.md` 22, `architecture/modules/payments.md` 21,
  `legal/tax-per-market.md` 21, `adr/0022-tax-per-market-country-locked.md` 15, `architecture/modules/edu.md` 6, `modules/ops.md` 5,
  `modules/shield.md` 5, `product/evaluation-v1.md` 3, `kb/README.md` 2 (both quote the spelling), `modules/checkout.md` 2, `modules/live.md` 2, `architecture/security.md` 2,
  `brand/brand-guidelines.md` 2, `runbooks/e2e.md` 2, `services/brain/README.md` 2, one each in ADRs 0001-0004, 0006, 0007, 0011-0014,
  0016, 0019, 0020, `modules/closer.md` and `services/core/README.md`. Everything written since the rebrand (the connect
  documents, the runbooks, the overview, the contract, the PRD, the glossary, the roadmap, both READMEs) is lower-case.
* **Code spans and diagrams (D-k): 14 "Owletly" in 7 files**, of which 8 quote the issuer (`runbooks/payments.md` 5,
  `founder-questions-v0.3.md` 3), 5 are Mermaid labels (ADR-0021 2, ADR-0022, `sslcommerz.md`, `stripe-bd-cardholders.md`)
  and 1 is a shell comment in `runbooks/e2e.md` ("the Owletly brand as people meet it").
* **Records (R): 329 "Owletly", 307 "owletly", 10 "OWLETLY" in 8 files.** Never edited.

### 4.11 Manifests

Every manifest that carries the name, by kind (the counts are already inside the groups above):

| Manifest | Where | Today | Group |
|---|---|---|---|
| Web app manifests (`name`, `short_name`) | `apps/console/public/site.webmanifest`, `apps/ops/public/site.webmanifest`, `brand/logos/favicon/site.webmanifest`, 2 each | owletly | low |
| Page titles and meta descriptions | `apps/console/index.html` 4, `apps/ops/index.html` 3; the checkout's `index.html` has none (shopper pages present the merchant) | owletly | low |
| Module manifests in owletly-core (`Manifest()`: name, tagline, permission and flag descriptions, shown in ops and the console) | "Owletly": `billing/module.go` 9, `shield/module.go` 4, `payments/module.go` 2 (S2), `edu/module.go` 1 (S4); "owletly": `billing`, `connect`, `identity`, `ops`, `payments` 2 each and `checkout` 1 (for example the name "owletly connect", "Powered by owletly") | mixed | S2, S4, low |
| Settings schemas (each module's `settings.go`; part of the manifest that ops renders) | 15: in S2's per-file counts (§4.2: `payments` 5, `billing` 2, `shield` 2, `checkout`, `closer`, `live` 1 each), S4 (`ops/settings.go` 1, the maintenance message) and S1 (the two issuer defaults in `billing/settings.go`) | Owletly | S1, S2, S4 |
| Package metadata | root `package.json` 1 (description) and `services/brain/pyproject.toml` 2 (description, authors); the five workspace `package.json` files carry only `@owletly/*` names | Owletly | S6 |
| API descriptions | owletly-brain's OpenAPI description (`main.py`) 1; owletly-core's problem types `urn:owletly:problem:*` are identifiers; the MCP server's title is `Owletly` since 2026-12-22 (§4.6) | mixed | S5, ID, low |
| App listings on the platforms (Shopify app configuration, Meta app, Google OAuth consent screen, Daraz, Amazon, Whop, AliExpress) | not in the repository | n/a | Q79, F-1 to F-6 |

So the web manifests already follow the logo. In the module manifests that ops shows, 16 descriptions in four `module.go` files
and 13 in the settings schemas say "Owletly"; the pass makes them lower-case under every answer (§5.1). The two issuer defaults
follow the invoice rule (S1).

## 5. The change each answer needs

### 5.1 The rule the tool applies

| Group | A | B | R | C (D-1081) |
|---|---|---|---|---|
| S2 to S7 (the product, operators, AI, metadata, demo data) | owletly | owletly | owletly | Owletly |
| S1, T-issuer and every quoted issuer (`<entity> · … team`) | owletly | Owletly | Owletly | Owletly |
| ART that is not the issuer | owletly | Owletly in documents, owletly in code | owletly | Owletly |
| C (comments) | owletly | unchanged | owletly | unchanged |
| D, D-k diagram labels (documentation prose) | owletly | Owletly | owletly | Owletly |
| D-k code spans and fences | Owletly → owletly | unchanged | Owletly → owletly | unchanged (they quote code) |
| "Powered by owletly" (the footer mark) | owletly | owletly | owletly | Owletly in text (brand §3.2 rule 2); the drawn wordmark waits on CF-16 |
| "low" product strings | unchanged | unchanged | unchanged | counted, by hand (mostly identifiers inside strings) |
| T-other, plan names, identifiers, records | unchanged | unchanged | unchanged | unchanged |
| Lines about the spelling itself (27 lines on 2026-12-05, 69 on 2026-12-20) | by hand | by hand | by hand | by hand |

The "Owletly Ops" admin name becomes "owletly ops" (the surface's name), not "owletly Ops". Lines about the spelling itself are never
changed by the tool and are listed by `--plan`: the brand rule that forbids "Owletly" (`brand-guidelines.md` §3.2), Q76 and Q77,
`security.md`'s vendor-name rows, `apps/ops/src/lib/kbPaths.ts`, the `brand_test.go` comments, and every quoted spelling in the
documentation ("owletly", "Powered by owletly"). Since 2026-12-19 also the text that names the drawn wordmark or a lockup's letters
("the lower-case wordmark **owletly**", "by owletly" in the owlKEEPER lockup, the marks table of `brand/README.md`), the e2e
runbook's "never say owletly or Owletly" and the KB test's comments that quote the spellings it forbids. The tool also tells more
identifiers apart since then: `#owletly`, `owletly:…` hash domains, `owletly.<type>` and `owletly.>` subjects, the product id in a
module table's product cell, Mermaid node ids (only the labels are prose), and a code span that runs over a line break.

### 5.2 The pass

```bash
python3 kb/product/tools/name_casing_scan.py --plan C --under kb/ --under README.md    # C: the founders' answer (D-1081)
python3 kb/product/tools/name_casing_scan.py --apply C --under kb/ --under README.md   # edits the working tree; review `git diff`
python3 kb/product/tools/name_casing_scan.py --plan C                                  # must now say "0 changes"
```

**Answer C, 2026-12-19 (BUG-0651).** The code had taken D-1081 on 2026-12-07 (D-1218, D-1230), so the pass ran on the documents:
`--apply C --under kb/ --under README.md` changed 929 words in 62 files (898 in prose, 16 Mermaid labels, 15 "OWLETLY team" /
"OWLETLY total"), and `--under brand/README.md` 3 more. By hand: "a Owletly" became "an Owletly" (8 files), the contract's quote of
the ops manifest name (`Owletly ops`), security.md's "no Owletly mascot", the KB index (B-01 is answered), the PRD generator's document
text (footer, caption, author, keywords; the file name `owletly PRD v2.docx` is an identifier), ADR-0023's dated note, and the
console's last two lower-case labels ("an Owletly workspace" in connect's problem text, the "Owletly" order source in crm). A second
`--plan C` of the whole repository reports 0 changes. `TestLivingDocsWriteTheNameAsDecided` (`services/core/internal/modules/all`)
keeps the KB and the READMEs that way, Mermaid labels included (node ids are identifiers): run `--apply C --under kb/ --under
README.md` when it fails. A review of the pass then found pages that still described the old rule or the open question, which
no word-level check can see; they were corrected by hand: Q76 ticked with its answer (and Q77, Q85 brought up to date), a dated
note in ADR-0024, the glossary's "Owletly" entry and the brand guidelines' case rule (they still said "always lowercase" for the
name), the onboarding start page and first tasks (they still waited for this pass), and alpha-plan §4.12, whose "77 OWLETLY
team" the tool had changed inside a sentence about fixing that spelling.

At the end of 2026-12-05 the plans were: **A** 989 changes in 207 files, **B** 1,115 changes in 136 files (about 860 of them
documentation prose becoming "Owletly"), **R** 922 changes in 193 files. Each was applied to its own copy of the repository (every
file `git ls-files` lists): a second plan found nothing to change; `gofmt -l` was empty, `go build ./...` and `go vet` of `billing`,
`edu`, `taxpack` and `ops` were clean; the unit tests of `taxpack`, `edu`, `billing`, `closer`, `checkout`, `ops` and
`integrations/payment` passed; the web tests the pass touches passed (console `modules/billing` 49, ops `lib`, `contingency` and
`tenant` 118, the SDK 92); and owletly-brain's `pytest` passed (444). The database-backed Go suites and `make e2e` were not run on
the copies: run them on the real pass (§5.4).

### 5.3 By hand, per answer

**C, the founders' answer (D-1081): done 2026-12-19** (Q76 ticked, the ADR-0023 and ADR-0024 notes written) except three items:
the logo wordmark (CF-16, open with the founders; the SVGs, `<Wordmark/>` and the wordmark in the checkout's footer line follow it;
the names other platforms show do not, §4.6), the Word edition of the PRD (regenerate it with `kb/product/tools/prd_docx.py`, which needs
python-docx), and the decision-log row and the logbook closure of BUG-0651, which the fix round's orchestrator writes.

**Every answer**

1. Go through the 27 lines `--plan` lists as being about the spelling, and the garbled sentences in §6.
2. Record the answer as a decision (decision log), tick Q76 and B-01, and close BUG-0651 and the casing half of BUG-0618 and BUG-0626.
   Add a dated note to ADR-0023 (it decided the lower-case rule).
3. Run the checks in §5.4. Regenerate the Word edition of the PRD (`kb/product/tools/prd_docx.py`) if the PRD changed.

**A, always lower-case**

1. The issuer becomes `patiHash · owletly team` and `Lumetrix · owletly team` (the tool changes the defaults, the tests and the KB). If an
   operator has set `issuer_bd` or `issuer_intl` in the billing settings, change the stored value in ops too. Invoices already issued keep
   the issuer they were issued with.
2. Counsel confirms that "owletly team" may appear on a tax invoice next to the entity name, or tells us the registered form (Q77, NEW-4).
3. The brand guidelines need no change.

**B, "Owletly" in running text, legal documents and invoices**

1. Rewrite brand guidelines §3.2 rule 2 (lower-case only in the logo and the app; "Owletly" in running text, legal documents and invoices)
   and supersede D-727 in the decision log.
2. Plan names on invoices: either keep them as product names (`owletly suite: Growth`) or print "Owletly suite: Growth" on invoices only
   (`invoices.go` builds the line from the plan name; an invoice label needs a code change, not a rename).
3. The documentation pass is large (845 words) and touches compounds people may want lower-case ("owletly ops", "owletly connect"):
   review the diff per directory.
4. Legal pages (P1-19, not written yet) and contracts use "Owletly".

**R, the recommendation**

1. Brand guidelines §3.2 rule 2: extend the exception from legal entity names to "legal documents, contracts and invoices, which write
   Owletly". D-727 stays (the KB is lower-case).
2. Plan names on invoices: as in B, 2. The simplest consistent reading is that plan names are product names and stay lower-case, while the
   issuer line carries the legal "Owletly".
3. Legal pages (P1-19) and contracts use "Owletly".

### 5.4 Checks after the pass

* `python3 kb/product/tools/name_casing_scan.py --plan <answer>` reports 0 changes, and `--list ART` lists only the KB guard's own quoted spellings (`services/core/internal/modules/all/kb_docs_test.go`, which forbids them).
* Go: `gofmt -l`, `go vet ./...`, `make test`, then `make e2e` (in particular `TestOwletlyBrand`, `TestOwlEDU`, `TestBilling*`,
  `TestTaxRevenue`, `TestCardContingency`, `TestPaymentsOps`).
* Web: `npm run typecheck`, `npm test`, `npm run lint` (console billing tests carry the ART fixtures; ops tests pin the issuer).
* Brain: `pytest` (the vendor-name guardrail tests keep both spellings as inputs).
* KB: the relative-link check and the Mermaid parse (diagram labels change in ADR-0021, ADR-0022 and two integration documents).

## 6. Found while counting

These are not casing questions: the full rename (D-738) also rewrote sentences about the former name itself.

| Where | What it says | What it should say | Status |
|---|---|---|---|
| `kb/product/evaluation-v1.md` E-BRA-07 | A US payments company trades as "Owletly"; "Owletly" means "alone" in Spanish; the "owletly topi" helmet | The finding is about the former name Sola | **Restored** 2026-12-05, with a dated note |
| `kb/product/evaluation-v1.md` title and E-VIS-04 | "Project OWLETLY Draft", "Project OWLETLY" | The founders' document is "Project SOLA Draft" | **Restored** 2026-12-05 |
| `kb/README.md` (review line, start-here line, evaluation row), `kb/product/roadmap.md` §3.7 | dated records keep "Owletly"; written under the name Owletly | they keep the former name Sola | **Fixed** 2026-12-05 |
| The Word edition of PRD v2, `README.md`'s file map, roadmap §3.7, ADR-0024 | `Project SOLA PRD v2.docx`, a hand-made copy that said Sola | `owletly PRD v2.docx`, generated from `prd-v2.md` (`tools/prd_docx.py`) | **Fixed** 2026-12-05 (BUG-0650) |
| `README.md` §"owletly rebrand" | "The code name stays in internal identifiers on purpose … `OWLETLY_*`"; "issued `OWLETLY-…` numbers never change" | ADR-0024 renamed every identifier; the issued numbers are `SOLA-BD-…` / `SOLA-INT-…` (ADR-0023) | **Fixed** (checked 2026-12-11: the sentence is gone) |
| `README.md` file map | `packages/ui`: "the npm names keep the code name"; `services/core`: "the 16 modules" | the npm names are `@owletly/*` (ADR-0024); 17 modules since owletly connect | **Fixed** (checked 2026-12-11) |
| `kb/runbooks/local-dev.md` | `cd "/path/to/Project OWLETLY"` | the checkout folder is still `Project SOLA` (ADR-0024) | **Fixed** (checked 2026-12-11) |
| `kb/architecture/security.md` vendor-name row | "(owletly, the owl products, Owletly)" | the former name was the third item; today: "(owletly, Owletly, the owl products)" | **Fixed** (checked 2026-12-11: the row names "owletly, an owl product or the former name Sola") |
| `services/core/e2e/brand_test.go` comments | "neither Owletly nor Owletly", "as Owletly or Owletly" | "neither owletly nor Owletly", one spelling each | **Fixed** 2026-12-11 |
| Console billing tests (§4.9) | fixture `patiHash · OWLETLY team` | the issuer owletly-core sends | **Fixed** (checked 2026-12-19: the fixtures say "Lumetrix · Owletly team"; no "OWLETLY team" is left outside the KB test that forbids it) |
