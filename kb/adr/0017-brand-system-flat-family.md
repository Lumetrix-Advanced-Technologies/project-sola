---
status: "superseded by ADR-0023"
date: 2026-12-03
accepted: 2026-11-17
decision-makers: ["Founders", "Platform architect"]
consulted: ["Brand/design", "Frontend lead"]
informed: ["All engineers", "Marketing"]
supersedes: []
superseded-by: "ADR-0023"
tags: [brand, design-system, naming]
---

# ADR-0017: Brand system — the flat `s●la` product family is the master identity; the gradient sun mark is demoted to marketing hero art; new products shield / stock / pulse / play / ops

> **Superseded on 2026-12-03 by [ADR-0023](0023-rebrand-to-owletly.md).** The founders renamed the product from Sola to
> **owletly** (D-661 to D-664): a new owl identity, a five-product family (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR) and an
> owl-mascot motion language replace the identity, the product names, the colours and the naming rules below. The retired
> Sola art is archived in [`brand/legacy-sola/`](../../brand/legacy-sola/), so the `brand/source/sola-*.png` and
> `brand/logos/svg/sola-*.svg` files cited in this record now live there. The text below is kept as the historical record,
> unchanged; read it as describing the former "Sola" identity.

## Context and Problem Statement

Two brand assets exist:

* `brand/source/sola-brand-family.png` — a **flat** system: lowercase geometric `sola` in ink where the
  `o` is a solid filled circle; "PARENT COMPANY" lock-up with an orange dot; sub-brands `sola closer`
  (orange, "AI sales agent"), `sola books` (teal, "ERP and accounts"), `sola live` (red, "Live selling"),
  `sola try` (violet, "AR try-on") — product name in the product colour, lighter weight; cream background.
* `brand/source/sola-gradient-logo.png` — an older raster **gradient sun** logo: orange→yellow gradient,
  glow/flare and a swoosh through the `o`, different letterforms (rounded-square `s`, `a`).

Additionally the PRD's architecture section calls the product "Project X Mark 2" (BUG-0008), and the
product family lacks names for the platform capabilities Sola now has: fraud & logistics (Shield),
inventory (Stock), analytics/attribution (Pulse), gamification (Play) and the operations console (Ops).
Which identity is canonical in product UI, and how do the new capabilities fit the family?

## Decision Drivers

* Legibility at small sizes (16 px favicon, app icons, chat avatars) and in **monochrome** — thermal
  receipt printers, courier labels and invoices are a core COD-commerce surface.
* Extensibility to many products with one consistent rule.
* Reproducibility in code (SVG/CSS, no raster gradients) and in the design system (`@sola/ui`).
* Accessibility of colour usage in UI (WCAG 2.2 AA).
* Consistent naming across code, docs and marketing.

## Considered Options

* **Flat `s●la` family as master identity**; gradient sun as marketing hero art only; extend family with shield/stock/pulse/play/ops
* Gradient sun as master logo; flat family for sub-brands only
* Two parallel identities (corporate gradient, product flat)
* Rebrand from scratch

## Decision Outcome

Chosen option: **flat `s●la` family is the master identity**, because it is the only asset that works
at 16 px, prints in one colour on a thermal printer, renders as pure SVG/CSS, and extends to any number
of products by one rule: *ink `s●la` + product-coloured dot + product name in the product colour, lighter weight.*

Product family (colours bound in contract §1; this ADR fixes names and roles):

| Product | Colour | Role | Status |
|---|---|---|---|
| **sola** (parent) | ink `#1C1917`, dot orange `#F26B0F` | company, platform, identity | existing |
| **sola closer** | orange `#F26B0F` | AI sales agent, inbox, CRM, sales, checkout | existing |
| **sola books** | teal `#0E8C7E` | ERP and accounts | existing |
| **sola live** | red `#D9363E` | live selling | existing |
| **sola try** | violet `#6E56CF` | AR try-on | existing |
| **sola shield** | blue `#2563EB` | COD fraud protection, voice confirmation, courier gatekeeper | **new** |
| **sola stock** | olive `#4D7C0F` | inventory, catalog, purchasing | **new** |
| **sola pulse** | magenta `#BE185D` | ad attribution, net realised profit | **new** |
| **sola play** | gold `#CA8A04` | in-chat gamification, vouchers | **new** |
| **sola ops** | parent colours (ink, orange dot) | internal operations control plane | **new** (internal) |

Rules:

1. Wordmark: Poppins (geometric), lowercase `sola`; the `o` is a solid circle filled with the product
   colour (parent: orange). Product name follows in the product colour at a lighter weight. Base tokens:
   cream `#FBF8F2`, ink `#1C1917`, muted `#57534E`, hairline `#E5E2DC`.
2. The **gradient sun** is retained only as *marketing hero art* (website hero, pitch decks, launch
   video, social banners) — never in product UI, favicons, invoices, receipts or courier labels, and
   never alongside a sub-brand lock-up.
3. The product name is **Sola** everywhere (code, docs, UI). "Project X Mark 2" is retired (BUG-0008).
4. **Colour accessibility** (measured contrast vs cream `#FBF8F2`): ink 16.5:1, muted 7.2:1, magenta
   5.7:1, violet 5.09:1, blue 4.88:1, olive 4.71:1 pass AA for body text; red 4.36:1 and teal 3.91:1 pass
   only for large text (≥ 24 px, or ≥ 18.66 px bold); **orange 2.88:1 and gold 2.77:1 fail even the 3:1
   large-text/UI threshold**. Therefore product colours are used at full strength for the logo dot,
   wordmarks (logotypes are exempt from WCAG contrast requirements), icons with text labels, charts and
   accents; text, links and filled-button labels use ink or darker, text-safe shades defined in
   `brand/tokens.json` by the brand team (e.g. a `-700` step per product colour).
5. Generated SVG logos live in `brand/logos/`, tokens in `brand/tokens.json`, consumed by `@sola/ui`
   (ADR-0016). Apps never hard-code hex values.

### Consequences

* Good, because one rule covers every present and future product; consistent across UI, print and marketing.
* Good, because SVG/CSS-native: crisp at any size, tiny, themeable; monochrome version is trivial (ink only).
* Good, because the gradient art keeps its emotional value where it works (large hero placements).
* Bad, because orange and gold need darker companions for text — the brand team must define them.
* Bad, because the gradient logo's equity (if already used publicly) is reduced; a transition note in
  marketing guidelines is needed.
* Neutral, because `ops` is internal; it uses parent colours so it never competes with customer products.

### Confirmation

* `@sola/ui` exports a `Wordmark` component parameterised by product; snapshot tests per product.
* Lint/review: no hex colours in `apps/**` source (only tokens); the gradient PNG is not imported by any app.
* Accessibility checks (axe/vitest or manual audit) on console and checkout before GA: text contrast ≥ 4.5:1.
* Brand evaluation recorded in `kb/brand/` by the brand owner; product family table kept in sync with contract §1.

## Pros and Cons of the Options

### Flat family as master

* Good, because scalable, printable, accessible-by-rule, code-native.
* Bad, because less "warm/energetic" than the gradient on its own.

### Gradient sun as master

* Good, because distinctive, warm, sun metaphor for "sola".
* Bad, because illegible at 16 px, fails monochrome printing, raster/gradient-heavy, inconsistent
  letterforms with the sub-brands; no rule for product variants.

### Two parallel identities

* Bad, because dilutes recognition; teams will mix them inconsistently.

### Rebrand

* Bad, because unnecessary: the flat family is strong; time is better spent on product.

## More Information

* Contract §1 (product → module mapping, colours, typeface). Brand sources in `brand/source/`.
* Fixes BUG-0008 (naming). Decision log: D-018.
* Contrast ratios computed with the WCAG 2.x relative-luminance formula (sRGB); recompute if tokens change.
